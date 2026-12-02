package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/customer"
	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/kitchen"
	"github.com/munchdash/go-backend/internal/user"
)

const (
	defaultMenuProductsPerPage = 10

	msgKitchenNotFound = "Kitchen not found."
	msgMenuNotFound    = "Menu not found."
	msgProductNotFound = "Product not found."
)

type KitchenStore interface {
	List(ctx context.Context, params kitchen.ListParams) ([]*kitchen.Kitchen, int64, error)
	FindBySlug(ctx context.Context, slug string) (*kitchen.Kitchen, error)
	Create(ctx context.Context, params kitchen.CreateParams, audit kitchen.AuditMetadata) (*kitchen.Kitchen, error)
	Update(ctx context.Context, slug string, params kitchen.UpdateParams, audit kitchen.AuditMetadata) (*kitchen.Kitchen, error)
	Delete(ctx context.Context, slug string, audit kitchen.AuditMetadata) error

	ListMenus(ctx context.Context, kitchenSlug string) ([]*kitchen.Menu, error)
	CreateMenu(ctx context.Context, kitchenSlug string, params kitchen.CreateMenuParams) (*kitchen.Menu, error)
	FindMenuBySlug(ctx context.Context, kitchenSlug, menuSlug string) (*kitchen.Menu, error)
	UpdateMenu(ctx context.Context, kitchenSlug, menuSlug string, params kitchen.UpdateMenuParams) (*kitchen.Menu, error)
	DeleteMenu(ctx context.Context, kitchenSlug, menuSlug string) error

	ListMenuProducts(ctx context.Context, kitchenSlug, menuSlug string, params kitchen.ProductListParams) ([]*kitchen.Product, int64, error)
	CreateProduct(ctx context.Context, params kitchen.CreateProductParams) (*kitchen.Product, error)
	UpdateProduct(ctx context.Context, kitchenSlug, productSlug string, params kitchen.UpdateProductParams) (*kitchen.Product, error)
	DeleteProduct(ctx context.Context, kitchenSlug, productSlug string) error
}

type ImageStore interface {
	SaveImage(ctx context.Context, subdir string, r io.Reader, maxBytes int64) (string, error)
	Delete(publicPath string) error
}

type KitchenHandlerOptions struct {
	Kitchens    KitchenStore
	Images      ImageStore
	CurrentUser func(context.Context) (*user.User, bool)
}

type KitchenHandler struct {
	kitchens    KitchenStore
	images      ImageStore
	currentUser func(context.Context) (*user.User, bool)
}

func NewKitchenHandler(opts KitchenHandlerOptions) (*KitchenHandler, error) {
	if opts.Kitchens == nil {
		return nil, errors.New("admin kitchen handler: Kitchens store is required")
	}
	if opts.Images == nil {
		return nil, errors.New("admin kitchen handler: Images store is required")
	}

	return &KitchenHandler{
		kitchens:    opts.Kitchens,
		images:      opts.Images,
		currentUser: opts.CurrentUser,
	}, nil
}

// List handles GET /api/admin/kitchens.
func (h *KitchenHandler) List(w http.ResponseWriter, r *http.Request) {
	page, perPage := api.ParsePagination(r, defaultPerPage, maxPerPage)
	search := strings.TrimSpace(r.URL.Query().Get("search"))
	sortField, sortDir := parseSort(r.URL.Query().Get("sort"))

	kitchens, total, err := h.kitchens.List(r.Context(), kitchen.ListParams{
		Search:        search,
		SortField:     sortField,
		SortDirection: sortDir,
		Page:          page,
		PerPage:       perPage,
	})
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, api.NewPage(r, kitchens, total, page, perPage))
}

// Show handles GET /api/admin/kitchens/{slug}.
func (h *KitchenHandler) Show(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimSpace(chi.URLParam(r, "slug"))
	if slug == "" {
		api.Message(w, http.StatusNotFound, msgKitchenNotFound)
		return
	}

	k, err := h.kitchens.FindBySlug(r.Context(), slug)
	if err != nil {
		writeKitchenDomainError(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, k)
}

// Store handles POST /api/admin/kitchens/add.
func (h *KitchenHandler) Store(w http.ResponseWriter, r *http.Request) {
	var in kitchenRequest
	if err := api.DecodeAndValidate(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	params, errs := in.toCreateParams()
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	k, err := h.kitchens.Create(r.Context(), params, h.auditMeta(r))
	if errors.Is(err, kitchen.ErrOwnerNotFound) {
		api.Error(w, r, api.ValidationErrors{"user_id": {"The selected user id is invalid."}})
		return
	}
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusCreated, k)
}

// Update handles PUT /api/admin/kitchens/{slug}.
func (h *KitchenHandler) Update(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimSpace(chi.URLParam(r, "slug"))
	if slug == "" {
		api.Message(w, http.StatusNotFound, msgKitchenNotFound)
		return
	}

	var in kitchenRequest
	if err := api.DecodeAndValidate(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	params, errs := in.toUpdateParams()
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	k, err := h.kitchens.Update(r.Context(), slug, params, h.auditMeta(r))
	if errors.Is(err, kitchen.ErrOwnerNotFound) {
		api.Error(w, r, api.ValidationErrors{"user_id": {"The selected user id is invalid."}})
		return
	}
	if err != nil {
		writeKitchenDomainError(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, k)
}

// Destroy handles DELETE /api/admin/kitchens/{slug}.
func (h *KitchenHandler) Destroy(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimSpace(chi.URLParam(r, "slug"))
	if slug == "" {
		api.Message(w, http.StatusNotFound, msgKitchenNotFound)
		return
	}

	if err := h.kitchens.Delete(r.Context(), slug, h.auditMeta(r)); err != nil {
		writeKitchenDomainError(w, r, err)
		return
	}

	api.NoContent(w)
}

func (h *KitchenHandler) auditMeta(r *http.Request) kitchen.AuditMetadata {
	var userID *int64
	if h.currentUser != nil {
		if u, ok := h.currentUser(r.Context()); ok && u != nil {
			id := u.ID
			userID = &id
		}
	}

	ip := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(ip); err == nil {
		ip = host
	}

	url := r.URL.RequestURI()
	if r.Host != "" {
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		url = scheme + "://" + r.Host + url
	}

	return kitchen.AuditMetadata{
		UserID:    userID,
		URL:       url,
		IPAddress: ip,
		UserAgent: r.UserAgent(),
	}
}

func writeKitchenDomainError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, kitchen.ErrNotFound):
		api.Message(w, http.StatusNotFound, msgKitchenNotFound)
	case errors.Is(err, kitchen.ErrMenuNotFound):
		api.Message(w, http.StatusNotFound, msgMenuNotFound)
	case errors.Is(err, kitchen.ErrProductNotFound):
		api.Message(w, http.StatusNotFound, msgProductNotFound)
	case errors.Is(err, kitchen.ErrInvalidMenus):
		api.Error(w, r, api.ValidationErrors{"menu_ids": {"One or more selected menus are invalid for this kitchen."}})
	default:
		api.Error(w, r, err)
	}
}

type kitchenRequest struct {
	UserID       optionalInt64      `json:"user_id"`
	Name         optionalString     `json:"name"`
	Description  optionalString     `json:"description"`
	Address      optionalString     `json:"address"`
	City         optionalString     `json:"city"`
	State        optionalString     `json:"state"`
	Latitude     optionalCoordinate `json:"latitude"`
	Longitude    optionalCoordinate `json:"longitude"`
	CoverPhoto   optionalString     `json:"cover_photo"`
	ProfilePhoto optionalString     `json:"profile_photo"`
	IsActive     optionalBool       `json:"is_active"`
}

func (req *kitchenRequest) toCreateParams() (kitchen.CreateParams, api.ValidationErrors) {
	errs := api.ValidationErrors{}

	userID := validateRequiredPositiveInt64(errs, "user_id", req.UserID)
	name := validateRequiredString(errs, "name", req.Name, 255)
	address := validateRequiredString(errs, "address", req.Address, 255)
	description := toKitchenNullable(validateNullableString(errs, "description", req.Description, 5000))
	city := toKitchenNullable(validateNullableString(errs, "city", req.City, 255))
	state := toKitchenNullable(validateNullableString(errs, "state", req.State, 255))
	latitude := toKitchenNullable(validateCoordinate(errs, "latitude", req.Latitude, -90, 90))
	longitude := toKitchenNullable(validateCoordinate(errs, "longitude", req.Longitude, -180, 180))
	coverPhoto := toKitchenNullable(validateNullableString(errs, "cover_photo", req.CoverPhoto, 255))
	profilePhoto := toKitchenNullable(validateNullableString(errs, "profile_photo", req.ProfilePhoto, 255))
	isActivePtr := validateOptionalBool(errs, "is_active", req.IsActive)

	isActive := true
	if isActivePtr != nil {
		isActive = *isActivePtr
	}

	return kitchen.CreateParams{
		UserID:       userID,
		Name:         name,
		Description:  description.Value,
		Address:      address,
		City:         city.Value,
		State:        state.Value,
		Latitude:     latitude.Value,
		Longitude:    longitude.Value,
		CoverPhoto:   coverPhoto.Value,
		ProfilePhoto: profilePhoto.Value,
		IsActive:     isActive,
	}, errs
}

func (req *kitchenRequest) toUpdateParams() (kitchen.UpdateParams, api.ValidationErrors) {
	errs := api.ValidationErrors{}

	params := kitchen.UpdateParams{
		Description:  toKitchenNullable(validateNullableString(errs, "description", req.Description, 5000)),
		City:         toKitchenNullable(validateNullableString(errs, "city", req.City, 255)),
		State:        toKitchenNullable(validateNullableString(errs, "state", req.State, 255)),
		Latitude:     toKitchenNullable(validateCoordinate(errs, "latitude", req.Latitude, -90, 90)),
		Longitude:    toKitchenNullable(validateCoordinate(errs, "longitude", req.Longitude, -180, 180)),
		CoverPhoto:   toKitchenNullable(validateNullableString(errs, "cover_photo", req.CoverPhoto, 255)),
		ProfilePhoto: toKitchenNullable(validateNullableString(errs, "profile_photo", req.ProfilePhoto, 255)),
		IsActive:     validateOptionalBool(errs, "is_active", req.IsActive),
	}

	if req.UserID.set {
		id := validateRequiredPositiveInt64(errs, "user_id", req.UserID)
		if id > 0 {
			params.UserID = &id
		}
	}
	if req.Name.set {
		v := validateRequiredString(errs, "name", req.Name, 255)
		params.Name = &v
	}
	if req.Address.set {
		v := validateRequiredString(errs, "address", req.Address, 255)
		params.Address = &v
	}

	return params, errs
}

func toKitchenNullable(f customer.NullableField[string]) kitchen.NullableField[string] {
	return kitchen.NullableField[string]{Set: f.Set, Value: f.Value}
}

func validateRequiredPositiveInt64(errs api.ValidationErrors, field string, opt optionalInt64) int64 {
	attr := strings.ReplaceAll(field, "_", " ")
	if !opt.set || opt.null {
		errs.Add(field, fmt.Sprintf("The %s field is required.", attr))
		return 0
	}
	if opt.invalid || opt.value <= 0 {
		errs.Add(field, fmt.Sprintf("The %s field must be a valid integer.", attr))
		return 0
	}
	return opt.value
}

type optionalInt64 struct {
	set     bool
	null    bool
	invalid bool
	value   int64
}

func (o *optionalInt64) UnmarshalJSON(data []byte) error {
	o.set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		o.null = true
		return nil
	}

	var n int64
	if err := json.Unmarshal(trimmed, &n); err == nil {
		o.value = n
		return nil
	}

	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" {
			o.null = true
			return nil
		}
		parsed, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			o.invalid = true
			return nil
		}
		o.value = parsed
		return nil
	}

	o.invalid = true
	return nil
}
