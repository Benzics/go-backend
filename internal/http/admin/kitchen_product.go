package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/kitchen"
	"github.com/munchdash/go-backend/internal/storage"
)

const (
	// Allow up to 3 images (5 MiB each) plus multipart overhead and text fields.
	maxProductMultipartBytes int64 = 20 << 20
	productMultipartMemory   int64 = 4 << 20
	productImagesSubdir            = "products"
	maxPriceWholePart        int64 = 999999
)

// ListMenuProducts handles GET /api/admin/kitchens/{slug}/menus/{menuSlug}/products.
func (h *KitchenHandler) ListMenuProducts(w http.ResponseWriter, r *http.Request) {
	kitchenSlug := strings.TrimSpace(chi.URLParam(r, "slug"))
	menuSlug := strings.TrimSpace(chi.URLParam(r, "menuSlug"))
	if kitchenSlug == "" {
		api.Message(w, http.StatusNotFound, msgKitchenNotFound)
		return
	}
	if menuSlug == "" {
		api.Message(w, http.StatusNotFound, msgMenuNotFound)
		return
	}

	page, perPage := api.ParsePagination(r, defaultMenuProductsPerPage, maxPerPage)

	products, total, err := h.kitchens.ListMenuProducts(r.Context(), kitchenSlug, menuSlug, kitchen.ProductListParams{
		Page:    page,
		PerPage: perPage,
	})
	if err != nil {
		writeKitchenDomainError(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, api.NewPage(r, products, total, page, perPage))
}

// StoreProduct handles POST /api/admin/products (JSON or multipart/form-data).
func (h *KitchenHandler) StoreProduct(w http.ResponseWriter, r *http.Request) {
	req, files, err := parseProductRequest(w, r)
	if err != nil {
		api.Error(w, r, err)
		return
	}

	params, errs := req.toCreateParams()
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	savedPaths, imgErrs, err := h.saveUploadedImages(r, files)
	if err != nil {
		api.Error(w, r, err)
		return
	}
	if len(imgErrs) > 0 {
		api.Error(w, r, imgErrs)
		return
	}

	if p, ok := savedPaths[1]; ok {
		params.Image1URL = &p
	}
	if p, ok := savedPaths[2]; ok {
		params.Image2URL = &p
	}
	if p, ok := savedPaths[3]; ok {
		params.Image3URL = &p
	}

	product, err := h.kitchens.CreateProduct(r.Context(), params)
	if err != nil {
		h.cleanupSavedImages(savedPaths)
		if errors.Is(err, kitchen.ErrNotFound) {
			api.Error(w, r, api.ValidationErrors{"kitchen_id": {"The selected kitchen id is invalid."}})
			return
		}
		writeKitchenDomainError(w, r, err)
		return
	}

	api.JSON(w, http.StatusCreated, product)
}

// UpdateProduct handles PUT /api/admin/kitchens/{slug}/products/{productSlug} (JSON or multipart/form-data).
func (h *KitchenHandler) UpdateProduct(w http.ResponseWriter, r *http.Request) {
	kitchenSlug := strings.TrimSpace(chi.URLParam(r, "slug"))
	productSlug := strings.TrimSpace(chi.URLParam(r, "productSlug"))
	if kitchenSlug == "" {
		api.Message(w, http.StatusNotFound, msgKitchenNotFound)
		return
	}
	if productSlug == "" {
		api.Message(w, http.StatusNotFound, msgProductNotFound)
		return
	}

	req, files, err := parseProductRequest(w, r)
	if err != nil {
		api.Error(w, r, err)
		return
	}

	params, errs := req.toUpdateParams()
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	savedPaths, imgErrs, err := h.saveUploadedImages(r, files)
	if err != nil {
		api.Error(w, r, err)
		return
	}
	if len(imgErrs) > 0 {
		api.Error(w, r, imgErrs)
		return
	}

	// Uploaded images take precedence over remove_image_N, matching Laravel's controller order.
	if p, ok := savedPaths[1]; ok {
		params.Image1URL = kitchen.NullableField[string]{Set: true, Value: &p}
	}
	if p, ok := savedPaths[2]; ok {
		params.Image2URL = kitchen.NullableField[string]{Set: true, Value: &p}
	}
	if p, ok := savedPaths[3]; ok {
		params.Image3URL = kitchen.NullableField[string]{Set: true, Value: &p}
	}

	product, err := h.kitchens.UpdateProduct(r.Context(), kitchenSlug, productSlug, params)
	if err != nil {
		h.cleanupSavedImages(savedPaths)
		writeKitchenDomainError(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, product)
}

// DestroyProduct handles DELETE /api/admin/kitchens/{slug}/products/{productSlug}.
func (h *KitchenHandler) DestroyProduct(w http.ResponseWriter, r *http.Request) {
	kitchenSlug := strings.TrimSpace(chi.URLParam(r, "slug"))
	productSlug := strings.TrimSpace(chi.URLParam(r, "productSlug"))
	if kitchenSlug == "" {
		api.Message(w, http.StatusNotFound, msgKitchenNotFound)
		return
	}
	if productSlug == "" {
		api.Message(w, http.StatusNotFound, msgProductNotFound)
		return
	}

	if err := h.kitchens.DeleteProduct(r.Context(), kitchenSlug, productSlug); err != nil {
		writeKitchenDomainError(w, r, err)
		return
	}

	api.NoContent(w)
}

func (h *KitchenHandler) saveUploadedImages(r *http.Request, files map[int]*multipart.FileHeader) (map[int]string, api.ValidationErrors, error) {
	saved := make(map[int]string, len(files))
	errs := api.ValidationErrors{}

	for _, idx := range []int{1, 2, 3} {
		fh, ok := files[idx]
		if !ok || fh == nil {
			continue
		}

		field := fmt.Sprintf("image_%d", idx)
		f, err := fh.Open()
		if err != nil {
			h.cleanupSavedImages(saved)
			return nil, nil, fmt.Errorf("open uploaded %s: %w", field, err)
		}

		path, saveErr := h.images.SaveImage(r.Context(), productImagesSubdir, f, storage.DefaultMaxImageBytes)
		_ = f.Close()

		if saveErr != nil {
			switch {
			case errors.Is(saveErr, storage.ErrFileTooLarge):
				errs.Add(field, fmt.Sprintf("The %s field must not be greater than 5MB.", strings.ReplaceAll(field, "_", " ")))
			case errors.Is(saveErr, storage.ErrInvalidImageType):
				errs.Add(field, fmt.Sprintf("The %s field must be an image (JPEG, PNG, WebP, or GIF).", strings.ReplaceAll(field, "_", " ")))
			default:
				h.cleanupSavedImages(saved)
				return nil, nil, saveErr
			}
			continue
		}

		saved[idx] = path
	}

	if len(errs) > 0 {
		h.cleanupSavedImages(saved)
		return nil, errs, nil
	}

	return saved, nil, nil
}

func (h *KitchenHandler) cleanupSavedImages(saved map[int]string) {
	for _, p := range saved {
		_ = h.images.Delete(p)
	}
}

type productRequest struct {
	KitchenID           optionalInt64      `json:"kitchen_id"`
	Name                optionalString     `json:"name"`
	Description         optionalString     `json:"description"`
	Price               optionalPrice      `json:"price"`
	IsAvailable         optionalBool       `json:"is_available"`
	IsPickupAvailable   optionalBool       `json:"is_pickup_available"`
	IsDeliveryAvailable optionalBool       `json:"is_delivery_available"`
	MenuIDs             optionalInt64Slice `json:"menu_ids"`
	RemoveImage1        optionalBool       `json:"remove_image_1"`
	RemoveImage2        optionalBool       `json:"remove_image_2"`
	RemoveImage3        optionalBool       `json:"remove_image_3"`
}

func parseProductRequest(w http.ResponseWriter, r *http.Request) (productRequest, map[int]*multipart.FileHeader, error) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType == "multipart/form-data" {
		return parseProductMultipart(w, r)
	}

	var req productRequest
	if err := api.DecodeAndValidate(w, r, &req); err != nil {
		return productRequest{}, nil, err
	}

	return req, nil, nil
}

func parseProductMultipart(w http.ResponseWriter, r *http.Request) (productRequest, map[int]*multipart.FileHeader, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxProductMultipartBytes)
	if err := r.ParseMultipartForm(productMultipartMemory); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return productRequest{}, nil, &api.MalformedRequestError{
				Status:  http.StatusRequestEntityTooLarge,
				Message: "Request body too large.",
			}
		}
		return productRequest{}, nil, &api.MalformedRequestError{
			Status:  http.StatusBadRequest,
			Message: "Request body must be valid multipart form data.",
		}
	}

	values := r.MultipartForm.Value
	var req productRequest

	if vals, ok := values["kitchen_id"]; ok && len(vals) > 0 {
		req.KitchenID = parseFormInt64(vals[0])
	}
	if vals, ok := values["name"]; ok && len(vals) > 0 {
		req.Name = optionalString{set: true, value: vals[0]}
	}
	if vals, ok := values["description"]; ok && len(vals) > 0 {
		req.Description = optionalString{set: true, value: vals[0]}
	}
	if vals, ok := values["price"]; ok && len(vals) > 0 {
		req.Price = parseFormPrice(vals[0])
	}
	if vals, ok := values["is_available"]; ok && len(vals) > 0 {
		req.IsAvailable = parseFormBool(vals[0])
	}
	if vals, ok := values["is_pickup_available"]; ok && len(vals) > 0 {
		req.IsPickupAvailable = parseFormBool(vals[0])
	}
	if vals, ok := values["is_delivery_available"]; ok && len(vals) > 0 {
		req.IsDeliveryAvailable = parseFormBool(vals[0])
	}
	if vals, ok := values["remove_image_1"]; ok && len(vals) > 0 {
		req.RemoveImage1 = parseFormBool(vals[0])
	}
	if vals, ok := values["remove_image_2"]; ok && len(vals) > 0 {
		req.RemoveImage2 = parseFormBool(vals[0])
	}
	if vals, ok := values["remove_image_3"]; ok && len(vals) > 0 {
		req.RemoveImage3 = parseFormBool(vals[0])
	}

	req.MenuIDs = parseFormMenuIDs(values)

	files := make(map[int]*multipart.FileHeader, 3)
	for _, idx := range []int{1, 2, 3} {
		key := fmt.Sprintf("image_%d", idx)
		if fhs, ok := r.MultipartForm.File[key]; ok && len(fhs) > 0 {
			files[idx] = fhs[0]
		}
	}

	return req, files, nil
}

func (req *productRequest) toCreateParams() (kitchen.CreateProductParams, api.ValidationErrors) {
	errs := api.ValidationErrors{}

	kitchenID := validateRequiredPositiveInt64(errs, "kitchen_id", req.KitchenID)
	name := validateRequiredString(errs, "name", req.Name, 255)
	price := validateRequiredPrice(errs, "price", req.Price)
	description := toKitchenNullable(validateNullableString(errs, "description", req.Description, 5000))
	isAvailablePtr := validateOptionalBool(errs, "is_available", req.IsAvailable)
	isPickupPtr := validateOptionalBool(errs, "is_pickup_available", req.IsPickupAvailable)
	isDeliveryPtr := validateOptionalBool(errs, "is_delivery_available", req.IsDeliveryAvailable)
	menuIDs := validateOptionalMenuIDs(errs, "menu_ids", req.MenuIDs)

	isAvailable := true
	if isAvailablePtr != nil {
		isAvailable = *isAvailablePtr
	}
	isPickup := true
	if isPickupPtr != nil {
		isPickup = *isPickupPtr
	}
	isDelivery := true
	if isDeliveryPtr != nil {
		isDelivery = *isDeliveryPtr
	}

	return kitchen.CreateProductParams{
		KitchenID:           kitchenID,
		Name:                name,
		Description:         description.Value,
		Price:               price,
		IsAvailable:         isAvailable,
		IsPickupAvailable:   isPickup,
		IsDeliveryAvailable: isDelivery,
		MenuIDs:             menuIDs,
	}, errs
}

func (req *productRequest) toUpdateParams() (kitchen.UpdateProductParams, api.ValidationErrors) {
	errs := api.ValidationErrors{}

	params := kitchen.UpdateProductParams{
		Description:         toKitchenNullable(validateNullableString(errs, "description", req.Description, 5000)),
		IsAvailable:         validateOptionalBool(errs, "is_available", req.IsAvailable),
		IsPickupAvailable:   validateOptionalBool(errs, "is_pickup_available", req.IsPickupAvailable),
		IsDeliveryAvailable: validateOptionalBool(errs, "is_delivery_available", req.IsDeliveryAvailable),
	}

	if req.Name.set {
		v := validateRequiredString(errs, "name", req.Name, 255)
		params.Name = &v
	}
	if req.Price.set {
		v := validateRequiredPrice(errs, "price", req.Price)
		params.Price = &v
	}
	if req.MenuIDs.set {
		params.MenuIDsSet = true
		params.MenuIDs = validateOptionalMenuIDs(errs, "menu_ids", req.MenuIDs)
	}

	if rm := validateOptionalBool(errs, "remove_image_1", req.RemoveImage1); rm != nil && *rm {
		params.Image1URL = kitchen.NullableField[string]{Set: true, Value: nil}
	}
	if rm := validateOptionalBool(errs, "remove_image_2", req.RemoveImage2); rm != nil && *rm {
		params.Image2URL = kitchen.NullableField[string]{Set: true, Value: nil}
	}
	if rm := validateOptionalBool(errs, "remove_image_3", req.RemoveImage3); rm != nil && *rm {
		params.Image3URL = kitchen.NullableField[string]{Set: true, Value: nil}
	}

	return params, errs
}

func validateRequiredPrice(errs api.ValidationErrors, field string, opt optionalPrice) string {
	attr := strings.ReplaceAll(field, "_", " ")
	if !opt.set || opt.null {
		errs.Add(field, fmt.Sprintf("The %s field is required.", attr))
		return ""
	}
	if opt.invalid {
		errs.Add(field, fmt.Sprintf("The %s field must be a valid non-negative amount with up to 2 decimal places.", attr))
		return ""
	}
	return opt.value
}

func validateOptionalMenuIDs(errs api.ValidationErrors, field string, opt optionalInt64Slice) []int64 {
	if !opt.set || opt.null {
		return []int64{}
	}
	if opt.invalid {
		errs.Add(field, "The menu ids field must be an array of valid menu IDs.")
		return nil
	}
	return opt.values
}

func parseFormInt64(raw string) optionalInt64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return optionalInt64{set: true, null: true}
	}
	n, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return optionalInt64{set: true, invalid: true}
	}
	return optionalInt64{set: true, value: n}
}

func parseFormPrice(raw string) optionalPrice {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return optionalPrice{set: true, null: true}
	}
	formatted, ok := parseDecimalPrice(trimmed)
	if !ok {
		return optionalPrice{set: true, invalid: true}
	}
	return optionalPrice{set: true, value: formatted}
}

func parseFormBool(raw string) optionalBool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1", "yes", "on":
		return optionalBool{set: true, value: true}
	case "false", "0", "no", "off":
		return optionalBool{set: true, value: false}
	case "":
		return optionalBool{set: true, null: true}
	default:
		return optionalBool{set: true, invalid: true}
	}
}

func parseFormMenuIDs(values map[string][]string) optionalInt64Slice {
	// Support menu_ids, menu_ids[], and menu_ids[0], menu_ids[1], ...
	var matchedKeys []string
	for k := range values {
		if k == "menu_ids" || k == "menu_ids[]" || (strings.HasPrefix(k, "menu_ids[") && strings.HasSuffix(k, "]")) {
			matchedKeys = append(matchedKeys, k)
		}
	}
	if len(matchedKeys) == 0 {
		return optionalInt64Slice{}
	}
	sort.Strings(matchedKeys)

	var ids []int64
	for _, k := range matchedKeys {
		for _, raw := range values[k] {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				continue
			}
			// Allow a JSON array string passed in a single multipart field (e.g. "[1,2]").
			if strings.HasPrefix(trimmed, "[") {
				var parsed optionalInt64Slice
				_ = parsed.UnmarshalJSON([]byte(trimmed))
				if parsed.invalid {
					return optionalInt64Slice{set: true, invalid: true}
				}
				ids = append(ids, parsed.values...)
				continue
			}
			n, err := strconv.ParseInt(trimmed, 10, 64)
			if err != nil || n <= 0 {
				return optionalInt64Slice{set: true, invalid: true}
			}
			ids = append(ids, n)
		}
	}

	if ids == nil {
		ids = []int64{}
	}
	return optionalInt64Slice{set: true, values: ids}
}

type optionalPrice struct {
	set     bool
	null    bool
	invalid bool
	value   string
}

func (o *optionalPrice) UnmarshalJSON(data []byte) error {
	o.set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		o.null = true
		return nil
	}

	var raw string
	if len(trimmed) > 0 && trimmed[0] == '"' {
		if err := json.Unmarshal(trimmed, &raw); err != nil {
			o.invalid = true
			return nil
		}
		raw = strings.TrimSpace(raw)
		if raw == "" {
			o.null = true
			return nil
		}
	} else {
		raw = string(trimmed)
	}

	formatted, ok := parseDecimalPrice(raw)
	if !ok {
		o.invalid = true
		return nil
	}
	o.value = formatted
	return nil
}

// parseDecimalPrice validates and normalizes a non-negative price string to 2 decimal places
// without using floating-point arithmetic.
func parseDecimalPrice(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "-") {
		return "", false
	}
	s = strings.TrimPrefix(s, "+")
	if s == "" {
		return "", false
	}

	wholeStr, fracStr, hasDot := strings.Cut(s, ".")
	if hasDot && fracStr == "" {
		return "", false
	}
	if strings.Contains(fracStr, ".") {
		return "", false
	}
	if wholeStr == "" && fracStr == "" {
		return "", false
	}
	if wholeStr == "" {
		wholeStr = "0"
	}
	if !allDigits(wholeStr) || !allDigits(fracStr) {
		return "", false
	}
	if len(fracStr) > 2 {
		// Allow trailing zeros beyond 2 decimal places (e.g. "10.500") only if they are all '0'.
		if strings.TrimRight(fracStr[2:], "0") != "" {
			return "", false
		}
		fracStr = fracStr[:2]
	}

	whole, err := strconv.ParseInt(wholeStr, 10, 64)
	if err != nil || whole < 0 || whole > maxPriceWholePart {
		return "", false
	}

	switch len(fracStr) {
	case 0:
		fracStr = "00"
	case 1:
		fracStr += "0"
	}

	return fmt.Sprintf("%d.%s", whole, fracStr), true
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

type optionalInt64Slice struct {
	set     bool
	null    bool
	invalid bool
	values  []int64
}

func (o *optionalInt64Slice) UnmarshalJSON(data []byte) error {
	o.set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		o.null = true
		return nil
	}

	var rawItems []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawItems); err != nil {
		o.invalid = true
		return nil
	}

	ids := make([]int64, 0, len(rawItems))
	for _, raw := range rawItems {
		var item optionalInt64
		_ = item.UnmarshalJSON(raw)
		if item.null || item.invalid || item.value <= 0 {
			o.invalid = true
			return nil
		}
		ids = append(ids, item.value)
	}

	o.values = ids
	return nil
}
