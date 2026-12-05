package vendors

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/munchdash/go-backend/internal/auth"
	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/kitchen"
	"github.com/munchdash/go-backend/internal/storage"
	"github.com/munchdash/go-backend/internal/user"
)

const (
	maxKYBDocumentBytes      int64 = 10 << 20
	maxKYBMultipartBytes     int64 = 12 << 20
	kybMultipartMemory       int64 = 4 << 20
	kitchenKYBSubdir               = "kitchens/kyb"
	msgBusinessAlreadyVerify       = "Your business has already been verified."
)

type VendorKYBStore interface {
	MarkBusinessUnregisteredByUserID(ctx context.Context, userID int64, audit kitchen.AuditMetadata) (*kitchen.Kitchen, error)
	SubmitKYBByUserID(ctx context.Context, userID int64, params kitchen.SubmitKYBParams, audit kitchen.AuditMetadata) (*kitchen.Kitchen, *kitchen.KYBSubmission, []string, error)
}

type KYBDocumentStore interface {
	SaveDocument(ctx context.Context, subdir string, r io.Reader, maxBytes int64) (string, error)
	Delete(publicPath string) error
}

type KitchenKYBHandlerOptions struct {
	Kitchens    VendorKYBStore
	Documents   KYBDocumentStore
	CurrentUser func(context.Context) (*user.User, bool)
}

type KitchenKYBHandler struct {
	kitchens    VendorKYBStore
	documents   KYBDocumentStore
	currentUser func(context.Context) (*user.User, bool)
}

func NewKitchenKYBHandler(opts KitchenKYBHandlerOptions) (*KitchenKYBHandler, error) {
	if opts.Kitchens == nil {
		return nil, errors.New("vendor kitchen kyb handler: Kitchens store is required")
	}
	if opts.Documents == nil {
		return nil, errors.New("vendor kitchen kyb handler: Documents store is required")
	}

	currentUser := opts.CurrentUser
	if currentUser == nil {
		currentUser = auth.UserFromContext
	}

	return &KitchenKYBHandler{
		kitchens:    opts.Kitchens,
		documents:   opts.Documents,
		currentUser: currentUser,
	}, nil
}

type kitchenBusinessVerificationRequest struct {
	IsRegistered     optionalProfileBool   `json:"is_registered"`
	RegistrationType optionalProfileString `json:"registration_type"`
	BNNumber         optionalProfileString `json:"bn_number"`
	TIN              optionalProfileString `json:"tin"`
}

// Submit handles POST/PUT /api/vendor/kitchen/business-verification.
// Supports JSON when marking a business as unregistered, and multipart/form-data when uploading CAC documents.
func (h *KitchenKYBHandler) Submit(w http.ResponseWriter, r *http.Request) {
	u, ok := h.currentUser(r.Context())
	if !ok {
		api.Unauthenticated(w)
		return
	}

	req, cacFile, err := parseBusinessVerificationRequest(w, r)
	if err != nil {
		api.Error(w, r, err)
		return
	}

	errs := api.ValidationErrors{}
	if !req.IsRegistered.set || req.IsRegistered.null || req.IsRegistered.invalid {
		errs.Add("is_registered", "Please indicate whether your business is registered.")
		api.Error(w, r, errs)
		return
	}

	audit := auditMetadata(r)
	uid := u.ID
	audit.UserID = &uid

	if !req.IsRegistered.value {
		updated, err := h.kitchens.MarkBusinessUnregisteredByUserID(r.Context(), u.ID, audit)
		if err != nil {
			writeVendorKYBError(w, r, err)
			return
		}

		api.JSON(w, http.StatusOK, newKitchenProfileResponse("Business verification step completed.", updated))
		return
	}

	regType := validateRegistrationType(errs, req.RegistrationType)
	bnNumber := validateProfileRequiredString(errs, "bn_number", req.BNNumber, 2, 100)
	tin := validateProfileRequiredString(errs, "tin", req.TIN, 2, 100)
	if cacFile == nil {
		errs.Add("cac_document", "The CAC document is required.")
	}
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	f, err := cacFile.Open()
	if err != nil {
		api.Error(w, r, fmt.Errorf("open uploaded cac_document: %w", err))
		return
	}

	savedPath, saveErr := h.documents.SaveDocument(r.Context(), kitchenKYBSubdir, f, maxKYBDocumentBytes)
	_ = f.Close()
	if saveErr != nil {
		switch {
		case errors.Is(saveErr, storage.ErrFileTooLarge):
			errs.Add("cac_document", "The CAC document must not be greater than 10MB.")
			api.Error(w, r, errs)
		case errors.Is(saveErr, storage.ErrInvalidDocumentType):
			errs.Add("cac_document", "The CAC document must be a JPEG, PNG, or PDF file.")
			api.Error(w, r, errs)
		default:
			api.Error(w, r, saveErr)
		}
		return
	}

	updated, _, replacedPaths, err := h.kitchens.SubmitKYBByUserID(r.Context(), u.ID, kitchen.SubmitKYBParams{
		RegistrationType: regType,
		BNNumber:         bnNumber,
		TIN:              tin,
		CACDocument:      savedPath,
	}, audit)
	if err != nil {
		_ = h.documents.Delete(savedPath)
		writeVendorKYBError(w, r, err)
		return
	}

	for _, oldPath := range replacedPaths {
		_ = h.documents.Delete(oldPath)
	}

	api.JSON(w, http.StatusOK, newKitchenProfileResponse("Business registration submitted for approval.", updated))
}

func parseBusinessVerificationRequest(w http.ResponseWriter, r *http.Request) (kitchenBusinessVerificationRequest, *multipart.FileHeader, error) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType == "multipart/form-data" {
		return parseBusinessVerificationMultipart(w, r)
	}

	var req kitchenBusinessVerificationRequest
	if err := api.DecodeAndValidate(w, r, &req); err != nil {
		return kitchenBusinessVerificationRequest{}, nil, err
	}
	return req, nil, nil
}

func parseBusinessVerificationMultipart(w http.ResponseWriter, r *http.Request) (kitchenBusinessVerificationRequest, *multipart.FileHeader, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxKYBMultipartBytes)
	if err := r.ParseMultipartForm(kybMultipartMemory); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return kitchenBusinessVerificationRequest{}, nil, &api.MalformedRequestError{
				Status:  http.StatusRequestEntityTooLarge,
				Message: "Request body too large.",
			}
		}
		return kitchenBusinessVerificationRequest{}, nil, &api.MalformedRequestError{
			Status:  http.StatusBadRequest,
			Message: "Request body must be valid multipart form data.",
		}
	}

	values := r.MultipartForm.Value
	var req kitchenBusinessVerificationRequest

	if vals, ok := values["is_registered"]; ok && len(vals) > 0 {
		req.IsRegistered = parseProfileFormBool(vals[0])
	}
	if vals, ok := values["registration_type"]; ok && len(vals) > 0 {
		req.RegistrationType = optionalProfileString{set: true, value: vals[0]}
	}
	if vals, ok := values["bn_number"]; ok && len(vals) > 0 {
		req.BNNumber = optionalProfileString{set: true, value: vals[0]}
	}
	if vals, ok := values["tin"]; ok && len(vals) > 0 {
		req.TIN = optionalProfileString{set: true, value: vals[0]}
	}

	var cacFile *multipart.FileHeader
	if fhs, ok := r.MultipartForm.File["cac_document"]; ok && len(fhs) > 0 {
		cacFile = fhs[0]
	}

	return req, cacFile, nil
}

func validateRegistrationType(errs api.ValidationErrors, opt optionalProfileString) kitchen.RegistrationType {
	if !opt.set || opt.null {
		errs.Add("registration_type", "Please select how you registered your business.")
		return ""
	}
	if opt.invalid {
		errs.Add("registration_type", "The registration type field must be a string.")
		return ""
	}
	trimmed := strings.TrimSpace(opt.value)
	if trimmed == "" {
		errs.Add("registration_type", "Please select how you registered your business.")
		return ""
	}
	if !kitchen.IsValidRegistrationType(trimmed) {
		errs.Add("registration_type", "Registration type must be Sole Proprietorship or Limited Liability Company.")
		return ""
	}
	return kitchen.RegistrationType(trimmed)
}

func writeVendorKYBError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, kitchen.ErrNotFound):
		api.Message(w, http.StatusNotFound, msgVendorKitchenNotFound)
	case errors.Is(err, kitchen.ErrBusinessAlreadyVerified):
		api.Message(w, http.StatusConflict, msgBusinessAlreadyVerify)
	default:
		api.Error(w, r, err)
	}
}
