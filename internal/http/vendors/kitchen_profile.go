package vendors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/munchdash/go-backend/internal/auth"
	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/kitchen"
	"github.com/munchdash/go-backend/internal/storage"
	"github.com/munchdash/go-backend/internal/user"
)

const (
	// Allow up to 2 images (4 MiB each) plus multipart overhead and form fields.
	maxKitchenPhotoBytes            int64 = 4 << 20
	maxKitchenProfileMultipartBytes int64 = 10 << 20
	kitchenProfileMultipartMemory   int64 = 4 << 20

	kitchenProfilePhotosSubdir = "kitchens/profiles"
	kitchenCoverPhotosSubdir   = "kitchens/covers"

	msgVendorKitchenNotFound = "Kitchen not found."
)

type VendorKitchenStore interface {
	FindByUserID(ctx context.Context, userID int64) (*kitchen.Kitchen, error)
	UpdateByUserID(ctx context.Context, userID int64, params kitchen.UpdateParams, audit kitchen.AuditMetadata) (*kitchen.Kitchen, []string, error)
}

type KitchenImageStore interface {
	SaveImage(ctx context.Context, subdir string, r io.Reader, maxBytes int64) (string, error)
	Delete(publicPath string) error
}

type KitchenProfileHandlerOptions struct {
	Kitchens    VendorKitchenStore
	Images      KitchenImageStore
	CurrentUser func(context.Context) (*user.User, bool)
}

type KitchenProfileHandler struct {
	kitchens    VendorKitchenStore
	images      KitchenImageStore
	currentUser func(context.Context) (*user.User, bool)
}

func NewKitchenProfileHandler(opts KitchenProfileHandlerOptions) (*KitchenProfileHandler, error) {
	if opts.Kitchens == nil {
		return nil, errors.New("vendor kitchen profile handler: Kitchens store is required")
	}
	if opts.Images == nil {
		return nil, errors.New("vendor kitchen profile handler: Images store is required")
	}

	currentUser := opts.CurrentUser
	if currentUser == nil {
		currentUser = auth.UserFromContext
	}

	return &KitchenProfileHandler{
		kitchens:    opts.Kitchens,
		images:      opts.Images,
		currentUser: currentUser,
	}, nil
}

type kitchenProfileResponse struct {
	Message                       string           `json:"message,omitempty"`
	Kitchen                       *kitchen.Kitchen `json:"kitchen"`
	ProfileCompleted              bool             `json:"profile_completed"`
	PayoutCompleted               bool             `json:"payout_completed"`
	BusinessVerificationCompleted bool             `json:"business_verification_completed"`
	BusinessVerified              bool             `json:"business_verified"`
}

func newKitchenProfileResponse(message string, k *kitchen.Kitchen) kitchenProfileResponse {
	return kitchenProfileResponse{
		Message:                       message,
		Kitchen:                       k,
		ProfileCompleted:              k.IsProfileComplete(),
		PayoutCompleted:               k.IsPayoutComplete(),
		BusinessVerificationCompleted: k.IsBusinessVerificationComplete(),
		BusinessVerified:              k.IsBusinessVerified(),
	}
}

// Show handles GET /api/vendor/kitchen.
func (h *KitchenProfileHandler) Show(w http.ResponseWriter, r *http.Request) {
	u, ok := h.currentUser(r.Context())
	if !ok {
		api.Unauthenticated(w)
		return
	}

	k, err := h.kitchens.FindByUserID(r.Context(), u.ID)
	if errors.Is(err, kitchen.ErrNotFound) {
		api.Message(w, http.StatusNotFound, msgVendorKitchenNotFound)
		return
	}
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, newKitchenProfileResponse("", k))
}

// Update handles POST/PUT /api/vendor/kitchen/profile (JSON or multipart/form-data).
func (h *KitchenProfileHandler) Update(w http.ResponseWriter, r *http.Request) {
	u, ok := h.currentUser(r.Context())
	if !ok {
		api.Unauthenticated(w)
		return
	}

	req, files, err := parseKitchenProfileRequest(w, r)
	if err != nil {
		api.Error(w, r, err)
		return
	}

	params, errs := req.toUpdateParams()
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	savedPaths, imgErrs, err := h.saveUploadedPhotos(r, files)
	if err != nil {
		api.Error(w, r, err)
		return
	}
	if len(imgErrs) > 0 {
		api.Error(w, r, imgErrs)
		return
	}

	// Uploaded photos take precedence over remove flags.
	if p, ok := savedPaths["profile_photo"]; ok {
		params.ProfilePhoto = kitchen.NullableField[string]{Set: true, Value: &p}
	}
	if p, ok := savedPaths["cover_photo"]; ok {
		params.CoverPhoto = kitchen.NullableField[string]{Set: true, Value: &p}
	}

	audit := auditMetadata(r)
	uid := u.ID
	audit.UserID = &uid

	updated, replacedPhotos, err := h.kitchens.UpdateByUserID(r.Context(), u.ID, params, audit)
	if err != nil {
		h.cleanupSavedPhotos(savedPaths)
		if errors.Is(err, kitchen.ErrNotFound) {
			api.Message(w, http.StatusNotFound, msgVendorKitchenNotFound)
			return
		}
		api.Error(w, r, err)
		return
	}

	for _, oldPath := range replacedPhotos {
		_ = h.images.Delete(oldPath)
	}

	api.JSON(w, http.StatusOK, newKitchenProfileResponse("Kitchen profile saved successfully.", updated))
}

func (h *KitchenProfileHandler) saveUploadedPhotos(r *http.Request, files map[string]*multipart.FileHeader) (map[string]string, api.ValidationErrors, error) {
	saved := make(map[string]string, len(files))
	errs := api.ValidationErrors{}

	photoSlots := []struct {
		field  string
		subdir string
	}{
		{field: "profile_photo", subdir: kitchenProfilePhotosSubdir},
		{field: "cover_photo", subdir: kitchenCoverPhotosSubdir},
	}

	for _, slot := range photoSlots {
		fh, ok := files[slot.field]
		if !ok || fh == nil {
			continue
		}

		f, err := fh.Open()
		if err != nil {
			h.cleanupSavedPhotos(saved)
			return nil, nil, fmt.Errorf("open uploaded %s: %w", slot.field, err)
		}

		savedPath, saveErr := h.images.SaveImage(r.Context(), slot.subdir, f, maxKitchenPhotoBytes)
		_ = f.Close()

		if saveErr != nil {
			label := strings.ReplaceAll(slot.field, "_", " ")
			switch {
			case errors.Is(saveErr, storage.ErrFileTooLarge):
				errs.Add(slot.field, fmt.Sprintf("The %s field must not be greater than 4MB.", label))
			case errors.Is(saveErr, storage.ErrInvalidImageType):
				errs.Add(slot.field, fmt.Sprintf("The %s field must be an image (JPEG, PNG, WebP, or GIF).", label))
			default:
				h.cleanupSavedPhotos(saved)
				return nil, nil, saveErr
			}
			continue
		}

		saved[slot.field] = savedPath
	}

	if len(errs) > 0 {
		h.cleanupSavedPhotos(saved)
		return nil, errs, nil
	}

	return saved, nil, nil
}

func (h *KitchenProfileHandler) cleanupSavedPhotos(saved map[string]string) {
	for _, p := range saved {
		_ = h.images.Delete(p)
	}
}

type kitchenProfileRequest struct {
	Name               optionalProfileString `json:"name"`
	Description        optionalProfileString `json:"description"`
	Address            optionalProfileString `json:"address"`
	City               optionalProfileString `json:"city"`
	State              optionalProfileString `json:"state"`
	Latitude           optionalProfileCoord  `json:"latitude"`
	Longitude          optionalProfileCoord  `json:"longitude"`
	RemoveProfilePhoto optionalProfileBool   `json:"remove_profile_photo"`
	RemoveCoverPhoto   optionalProfileBool   `json:"remove_cover_photo"`
}

func parseKitchenProfileRequest(w http.ResponseWriter, r *http.Request) (kitchenProfileRequest, map[string]*multipart.FileHeader, error) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType == "multipart/form-data" {
		return parseKitchenProfileMultipart(w, r)
	}

	var req kitchenProfileRequest
	if err := api.DecodeAndValidate(w, r, &req); err != nil {
		return kitchenProfileRequest{}, nil, err
	}

	return req, nil, nil
}

func parseKitchenProfileMultipart(w http.ResponseWriter, r *http.Request) (kitchenProfileRequest, map[string]*multipart.FileHeader, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxKitchenProfileMultipartBytes)
	if err := r.ParseMultipartForm(kitchenProfileMultipartMemory); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return kitchenProfileRequest{}, nil, &api.MalformedRequestError{
				Status:  http.StatusRequestEntityTooLarge,
				Message: "Request body too large.",
			}
		}
		return kitchenProfileRequest{}, nil, &api.MalformedRequestError{
			Status:  http.StatusBadRequest,
			Message: "Request body must be valid multipart form data.",
		}
	}

	values := r.MultipartForm.Value
	var req kitchenProfileRequest

	if vals, ok := values["name"]; ok && len(vals) > 0 {
		req.Name = optionalProfileString{set: true, value: vals[0]}
	}
	if vals, ok := values["description"]; ok && len(vals) > 0 {
		req.Description = optionalProfileString{set: true, value: vals[0]}
	}
	if vals, ok := values["address"]; ok && len(vals) > 0 {
		req.Address = optionalProfileString{set: true, value: vals[0]}
	}
	if vals, ok := values["city"]; ok && len(vals) > 0 {
		req.City = optionalProfileString{set: true, value: vals[0]}
	}
	if vals, ok := values["state"]; ok && len(vals) > 0 {
		req.State = optionalProfileString{set: true, value: vals[0]}
	}
	if vals, ok := values["latitude"]; ok && len(vals) > 0 {
		req.Latitude = parseFormCoord(vals[0])
	}
	if vals, ok := values["longitude"]; ok && len(vals) > 0 {
		req.Longitude = parseFormCoord(vals[0])
	}
	if vals, ok := values["remove_profile_photo"]; ok && len(vals) > 0 {
		req.RemoveProfilePhoto = parseProfileFormBool(vals[0])
	}
	if vals, ok := values["remove_cover_photo"]; ok && len(vals) > 0 {
		req.RemoveCoverPhoto = parseProfileFormBool(vals[0])
	}

	files := make(map[string]*multipart.FileHeader, 2)
	for _, field := range []string{"profile_photo", "cover_photo"} {
		if fhs, ok := r.MultipartForm.File[field]; ok && len(fhs) > 0 {
			files[field] = fhs[0]
		}
	}

	return req, files, nil
}

func (req *kitchenProfileRequest) toUpdateParams() (kitchen.UpdateParams, api.ValidationErrors) {
	errs := api.ValidationErrors{}

	name := validateProfileRequiredString(errs, "name", req.Name, 2, 255)
	description := validateProfileNullableString(errs, "description", req.Description, 5000)
	address := validateProfileRequiredString(errs, "address", req.Address, 3, 255)
	city := validateProfileRequiredString(errs, "city", req.City, 2, 255)
	state := validateProfileRequiredString(errs, "state", req.State, 2, 255)
	latitude := validateProfileCoordinate(errs, "latitude", req.Latitude, -90, 90)
	longitude := validateProfileCoordinate(errs, "longitude", req.Longitude, -180, 180)

	// Require coordinates as a pair when either one is provided.
	if latitude.Value != nil && longitude.Value == nil && len(errs["longitude"]) == 0 {
		errs.Add("longitude", "The longitude field is required when latitude is provided.")
	}
	if longitude.Value != nil && latitude.Value == nil && len(errs["latitude"]) == 0 {
		errs.Add("latitude", "The latitude field is required when longitude is provided.")
	}

	params := kitchen.UpdateParams{
		Name:                 &name,
		Description:          description,
		Address:              &address,
		City:                 kitchen.NullableField[string]{Set: true, Value: &city},
		State:                kitchen.NullableField[string]{Set: true, Value: &state},
		Latitude:             latitude,
		Longitude:            longitude,
		MarkProfileCompleted: true,
	}

	if rm := validateProfileOptionalBool(errs, "remove_profile_photo", req.RemoveProfilePhoto); rm != nil && *rm {
		params.ProfilePhoto = kitchen.NullableField[string]{Set: true, Value: nil}
	}
	if rm := validateProfileOptionalBool(errs, "remove_cover_photo", req.RemoveCoverPhoto); rm != nil && *rm {
		params.CoverPhoto = kitchen.NullableField[string]{Set: true, Value: nil}
	}

	return params, errs
}

func validateProfileRequiredString(errs api.ValidationErrors, field string, opt optionalProfileString, minLen, maxLen int) string {
	attr := strings.ReplaceAll(field, "_", " ")
	if !opt.set || opt.null {
		errs.Add(field, fmt.Sprintf("The %s field is required.", attr))
		return ""
	}
	if opt.invalid {
		errs.Add(field, fmt.Sprintf("The %s field must be a string.", attr))
		return ""
	}
	trimmed := strings.TrimSpace(opt.value)
	if trimmed == "" {
		errs.Add(field, fmt.Sprintf("The %s field is required.", attr))
		return ""
	}
	length := utf8.RuneCountInString(trimmed)
	if minLen > 0 && length < minLen {
		errs.Add(field, fmt.Sprintf("The %s field must be at least %d characters.", attr, minLen))
		return ""
	}
	if length > maxLen {
		errs.Add(field, fmt.Sprintf("The %s field must not be greater than %d characters.", attr, maxLen))
		return ""
	}
	return trimmed
}

func validateProfileNullableString(errs api.ValidationErrors, field string, opt optionalProfileString, maxLen int) kitchen.NullableField[string] {
	if !opt.set {
		return kitchen.NullableField[string]{}
	}
	attr := strings.ReplaceAll(field, "_", " ")
	if opt.null {
		return kitchen.NullableField[string]{Set: true, Value: nil}
	}
	if opt.invalid {
		errs.Add(field, fmt.Sprintf("The %s field must be a string.", attr))
		return kitchen.NullableField[string]{Set: true}
	}
	trimmed := strings.TrimSpace(opt.value)
	if trimmed == "" {
		return kitchen.NullableField[string]{Set: true, Value: nil}
	}
	if utf8.RuneCountInString(trimmed) > maxLen {
		errs.Add(field, fmt.Sprintf("The %s field must not be greater than %d characters.", attr, maxLen))
		return kitchen.NullableField[string]{Set: true}
	}
	return kitchen.NullableField[string]{Set: true, Value: &trimmed}
}

func validateProfileCoordinate(errs api.ValidationErrors, field string, opt optionalProfileCoord, minVal, maxVal float64) kitchen.NullableField[string] {
	if !opt.set {
		return kitchen.NullableField[string]{}
	}
	if opt.null {
		return kitchen.NullableField[string]{Set: true, Value: nil}
	}
	attr := strings.ReplaceAll(field, "_", " ")
	if opt.invalid || math.IsNaN(opt.value) || math.IsInf(opt.value, 0) {
		errs.Add(field, fmt.Sprintf("The %s field must be a number.", attr))
		return kitchen.NullableField[string]{Set: true}
	}
	if opt.value < minVal || opt.value > maxVal {
		errs.Add(field, fmt.Sprintf("The %s field must be between %.0f and %.0f.", attr, minVal, maxVal))
		return kitchen.NullableField[string]{Set: true}
	}
	formatted := strconv.FormatFloat(opt.value, 'f', 8, 64)
	return kitchen.NullableField[string]{Set: true, Value: &formatted}
}

func validateProfileOptionalBool(errs api.ValidationErrors, field string, opt optionalProfileBool) *bool {
	if !opt.set {
		return nil
	}
	attr := strings.ReplaceAll(field, "_", " ")
	if opt.null || opt.invalid {
		errs.Add(field, fmt.Sprintf("The %s field must be true or false.", attr))
		return nil
	}
	v := opt.value
	return &v
}

func parseFormCoord(raw string) optionalProfileCoord {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return optionalProfileCoord{set: true, null: true}
	}
	parsed, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return optionalProfileCoord{set: true, invalid: true}
	}
	return optionalProfileCoord{set: true, value: parsed}
}

func parseProfileFormBool(raw string) optionalProfileBool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1", "yes", "on":
		return optionalProfileBool{set: true, value: true}
	case "false", "0", "no", "off":
		return optionalProfileBool{set: true, value: false}
	case "":
		return optionalProfileBool{set: true, null: true}
	default:
		return optionalProfileBool{set: true, invalid: true}
	}
}

type optionalProfileString struct {
	set     bool
	null    bool
	invalid bool
	value   string
}

func (o *optionalProfileString) UnmarshalJSON(data []byte) error {
	o.set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		o.null = true
		return nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		o.invalid = true
		return nil
	}
	o.value = s
	return nil
}

type optionalProfileCoord struct {
	set     bool
	null    bool
	invalid bool
	value   float64
}

func (o *optionalProfileCoord) UnmarshalJSON(data []byte) error {
	o.set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		o.null = true
		return nil
	}

	var f float64
	if err := json.Unmarshal(trimmed, &f); err == nil {
		o.value = f
		return nil
	}

	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" {
			o.null = true
			return nil
		}
		parsed, err := strconv.ParseFloat(s, 64)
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

type optionalProfileBool struct {
	set     bool
	null    bool
	invalid bool
	value   bool
}

func (o *optionalProfileBool) UnmarshalJSON(data []byte) error {
	o.set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		o.null = true
		return nil
	}

	var b bool
	if err := json.Unmarshal(trimmed, &b); err == nil {
		o.value = b
		return nil
	}

	var n int
	if err := json.Unmarshal(trimmed, &n); err == nil && (n == 0 || n == 1) {
		o.value = n == 1
		return nil
	}

	o.invalid = true
	return nil
}
