package vendors_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/http/vendors"
	"github.com/munchdash/go-backend/internal/kitchen"
	"github.com/munchdash/go-backend/internal/storage"
	"github.com/munchdash/go-backend/internal/user"
)

type fakeVendorKYBStore struct {
	markUnregisteredFn func(ctx context.Context, userID int64, audit kitchen.AuditMetadata) (*kitchen.Kitchen, error)
	submitKYBFn        func(ctx context.Context, userID int64, params kitchen.SubmitKYBParams, audit kitchen.AuditMetadata) (*kitchen.Kitchen, *kitchen.KYBSubmission, []string, error)
}

func (f *fakeVendorKYBStore) MarkBusinessUnregisteredByUserID(ctx context.Context, userID int64, audit kitchen.AuditMetadata) (*kitchen.Kitchen, error) {
	if f.markUnregisteredFn == nil {
		return nil, errors.New("unexpected MarkBusinessUnregisteredByUserID call")
	}
	return f.markUnregisteredFn(ctx, userID, audit)
}

func (f *fakeVendorKYBStore) SubmitKYBByUserID(ctx context.Context, userID int64, params kitchen.SubmitKYBParams, audit kitchen.AuditMetadata) (*kitchen.Kitchen, *kitchen.KYBSubmission, []string, error) {
	if f.submitKYBFn == nil {
		return nil, nil, nil, errors.New("unexpected SubmitKYBByUserID call")
	}
	return f.submitKYBFn(ctx, userID, params, audit)
}

type fakeKYBDocumentStore struct {
	saveFn   func(ctx context.Context, subdir string, r io.Reader, maxBytes int64) (string, error)
	deleteFn func(publicPath string) error
	deleted  []string
}

func (f *fakeKYBDocumentStore) SaveDocument(ctx context.Context, subdir string, r io.Reader, maxBytes int64) (string, error) {
	if f.saveFn == nil {
		return "storage/" + subdir + "/cac.pdf", nil
	}
	return f.saveFn(ctx, subdir, r, maxBytes)
}

func (f *fakeKYBDocumentStore) Delete(publicPath string) error {
	f.deleted = append(f.deleted, publicPath)
	if f.deleteFn != nil {
		return f.deleteFn(publicPath)
	}
	return nil
}

func newKitchenKYBRouter(t *testing.T, store *fakeVendorKYBStore, docs *fakeKYBDocumentStore, actor *user.User) http.Handler {
	t.Helper()
	if store == nil {
		store = &fakeVendorKYBStore{}
	}
	if docs == nil {
		docs = &fakeKYBDocumentStore{}
	}

	h, err := vendors.NewKitchenKYBHandler(vendors.KitchenKYBHandlerOptions{
		Kitchens:  store,
		Documents: docs,
		CurrentUser: func(context.Context) (*user.User, bool) {
			if actor == nil {
				return nil, false
			}
			return actor, true
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Post("/api/vendor/kitchen/business-verification", h.Submit)
	r.Put("/api/vendor/kitchen/business-verification", h.Submit)
	return r
}

func TestVendorKitchenKYBSubmit(t *testing.T) {
	actor := &user.User{
		ID:    42,
		Name:  "Chef Ada",
		Email: "chef@example.com",
		Role:  user.RoleKitchen,
	}

	t.Run("requires authenticated user", func(t *testing.T) {
		h := newKitchenKYBRouter(t, nil, nil, nil)
		req := httptest.NewRequest(http.MethodPost, "/api/vendor/kitchen/business-verification", strings.NewReader(`{"is_registered":false}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("completes step when vendor selects not registered", func(t *testing.T) {
		now := time.Now().UTC()
		store := &fakeVendorKYBStore{
			markUnregisteredFn: func(_ context.Context, userID int64, _ kitchen.AuditMetadata) (*kitchen.Kitchen, error) {
				if userID != 42 {
					t.Fatalf("userID = %d, want 42", userID)
				}
				return &kitchen.Kitchen{
					ID:                              10,
					UserID:                          42,
					Name:                            "Ada's Kitchen",
					IsBusinessRegistered:            false,
					BusinessVerificationStatus:      kitchen.BusinessVerificationUnregistered,
					BusinessVerificationCompletedAt: &now,
				}, nil
			},
		}

		h := newKitchenKYBRouter(t, store, nil, actor)
		req := httptest.NewRequest(http.MethodPost, "/api/vendor/kitchen/business-verification", strings.NewReader(`{"is_registered":false}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		var body struct {
			BusinessVerificationCompleted bool `json:"business_verification_completed"`
			BusinessVerified              bool `json:"business_verified"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if !body.BusinessVerificationCompleted {
			t.Fatal("expected business_verification_completed to be true")
		}
		if body.BusinessVerified {
			t.Fatal("expected business_verified to be false")
		}
	})

	t.Run("submits registered CAC details and document for admin review", func(t *testing.T) {
		now := time.Now().UTC()
		var captured kitchen.SubmitKYBParams
		docs := &fakeKYBDocumentStore{}
		store := &fakeVendorKYBStore{
			submitKYBFn: func(_ context.Context, userID int64, params kitchen.SubmitKYBParams, _ kitchen.AuditMetadata) (*kitchen.Kitchen, *kitchen.KYBSubmission, []string, error) {
				if userID != 42 {
					t.Fatalf("userID = %d, want 42", userID)
				}
				captured = params
				sub := &kitchen.KYBSubmission{
					ID:               5,
					KitchenID:        10,
					RegistrationType: params.RegistrationType,
					BNNumber:         params.BNNumber,
					TIN:              params.TIN,
					CACDocument:      params.CACDocument,
					Status:           kitchen.KYBStatusPending,
				}
				return &kitchen.Kitchen{
					ID:                              10,
					UserID:                          42,
					Name:                            "Ada's Kitchen",
					IsBusinessRegistered:            true,
					BusinessVerificationStatus:      kitchen.BusinessVerificationPending,
					BusinessVerificationCompletedAt: &now,
					LatestKYB:                       sub,
				}, sub, []string{"storage/kitchens/kyb/old.pdf"}, nil
			},
		}

		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("is_registered", "true")
		_ = mw.WriteField("registration_type", "limited_liability_company")
		_ = mw.WriteField("bn_number", "RC1234567")
		_ = mw.WriteField("tin", "10293847-0001")
		part, err := mw.CreateFormFile("cac_document", "cac.pdf")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write([]byte("%PDF-1.4\n%%EOF\n"))
		_ = mw.Close()

		h := newKitchenKYBRouter(t, store, docs, actor)
		req := httptest.NewRequest(http.MethodPost, "/api/vendor/kitchen/business-verification", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if captured.RegistrationType != kitchen.RegistrationLimitedLiabilityCompany ||
			captured.BNNumber != "RC1234567" ||
			captured.TIN != "10293847-0001" ||
			captured.CACDocument != "storage/kitchens/kyb/cac.pdf" {
			t.Fatalf("unexpected captured params: %+v", captured)
		}
		if len(docs.deleted) != 1 || docs.deleted[0] != "storage/kitchens/kyb/old.pdf" {
			t.Fatalf("expected replaced doc cleanup, got %v", docs.deleted)
		}

		var body struct {
			BusinessVerificationCompleted bool `json:"business_verification_completed"`
			BusinessVerified              bool `json:"business_verified"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if !body.BusinessVerificationCompleted {
			t.Fatal("expected business_verification_completed = true")
		}
		if body.BusinessVerified {
			t.Fatal("expected business_verified = false until admin approves")
		}
	})

	t.Run("validates registered business required fields and document type", func(t *testing.T) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("is_registered", "true")
		_ = mw.WriteField("registration_type", "invalid_type")
		_ = mw.Close()

		h := newKitchenKYBRouter(t, nil, nil, actor)
		req := httptest.NewRequest(http.MethodPost, "/api/vendor/kitchen/business-verification", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
		}

		var body struct {
			Errors map[string][]string `json:"errors"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"registration_type", "bn_number", "tin", "cac_document"} {
			if len(body.Errors[field]) == 0 {
				t.Errorf("expected error for %q, got %v", field, body.Errors)
			}
		}
	})

	t.Run("maps invalid document format to 422", func(t *testing.T) {
		docs := &fakeKYBDocumentStore{
			saveFn: func(_ context.Context, _ string, _ io.Reader, _ int64) (string, error) {
				return "", storage.ErrInvalidDocumentType
			},
		}

		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("is_registered", "true")
		_ = mw.WriteField("registration_type", "sole_proprietorship")
		_ = mw.WriteField("bn_number", "BN998877")
		_ = mw.WriteField("tin", "99887766")
		part, _ := mw.CreateFormFile("cac_document", "notes.txt")
		_, _ = part.Write([]byte("not a valid file"))
		_ = mw.Close()

		h := newKitchenKYBRouter(t, nil, docs, actor)
		req := httptest.NewRequest(http.MethodPost, "/api/vendor/kitchen/business-verification", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("returns 409 and deletes uploaded file when business is already verified", func(t *testing.T) {
		docs := &fakeKYBDocumentStore{}
		store := &fakeVendorKYBStore{
			submitKYBFn: func(_ context.Context, _ int64, _ kitchen.SubmitKYBParams, _ kitchen.AuditMetadata) (*kitchen.Kitchen, *kitchen.KYBSubmission, []string, error) {
				return nil, nil, nil, kitchen.ErrBusinessAlreadyVerified
			},
		}

		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("is_registered", "true")
		_ = mw.WriteField("registration_type", "sole_proprietorship")
		_ = mw.WriteField("bn_number", "BN998877")
		_ = mw.WriteField("tin", "99887766")
		part, _ := mw.CreateFormFile("cac_document", "cac.pdf")
		_, _ = part.Write([]byte("%PDF-1.4\n%%EOF\n"))
		_ = mw.Close()

		h := newKitchenKYBRouter(t, store, docs, actor)
		req := httptest.NewRequest(http.MethodPost, "/api/vendor/kitchen/business-verification", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409; body=%s", rec.Code, rec.Body.String())
		}
		if len(docs.deleted) != 1 || docs.deleted[0] != "storage/kitchens/kyb/cac.pdf" {
			t.Fatalf("expected newly saved document to be cleaned up on conflict, got %v", docs.deleted)
		}
	})
}
