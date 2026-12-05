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

type fakeVendorKitchenStore struct {
	findByUserIDFn   func(ctx context.Context, userID int64) (*kitchen.Kitchen, error)
	updateByUserIDFn func(ctx context.Context, userID int64, params kitchen.UpdateParams, audit kitchen.AuditMetadata) (*kitchen.Kitchen, []string, error)
}

func (f *fakeVendorKitchenStore) FindByUserID(ctx context.Context, userID int64) (*kitchen.Kitchen, error) {
	if f.findByUserIDFn == nil {
		return nil, kitchen.ErrNotFound
	}
	return f.findByUserIDFn(ctx, userID)
}

func (f *fakeVendorKitchenStore) UpdateByUserID(ctx context.Context, userID int64, params kitchen.UpdateParams, audit kitchen.AuditMetadata) (*kitchen.Kitchen, []string, error) {
	if f.updateByUserIDFn == nil {
		return nil, nil, errors.New("unexpected UpdateByUserID call")
	}
	return f.updateByUserIDFn(ctx, userID, params, audit)
}

type fakeKitchenImageStore struct {
	saveFn   func(ctx context.Context, subdir string, r io.Reader, maxBytes int64) (string, error)
	deleteFn func(publicPath string) error
	deleted  []string
}

func (f *fakeKitchenImageStore) SaveImage(ctx context.Context, subdir string, r io.Reader, maxBytes int64) (string, error) {
	if f.saveFn == nil {
		return "storage/" + subdir + "/saved.jpg", nil
	}
	return f.saveFn(ctx, subdir, r, maxBytes)
}

func (f *fakeKitchenImageStore) Delete(publicPath string) error {
	f.deleted = append(f.deleted, publicPath)
	if f.deleteFn != nil {
		return f.deleteFn(publicPath)
	}
	return nil
}

type kitchenProfileTestDeps struct {
	kitchens    *fakeVendorKitchenStore
	images      *fakeKitchenImageStore
	currentUser *user.User
}

func newKitchenProfileRouter(t *testing.T, deps kitchenProfileTestDeps) http.Handler {
	t.Helper()

	if deps.kitchens == nil {
		deps.kitchens = &fakeVendorKitchenStore{}
	}
	if deps.images == nil {
		deps.images = &fakeKitchenImageStore{}
	}

	h, err := vendors.NewKitchenProfileHandler(vendors.KitchenProfileHandlerOptions{
		Kitchens: deps.kitchens,
		Images:   deps.images,
		CurrentUser: func(context.Context) (*user.User, bool) {
			if deps.currentUser == nil {
				return nil, false
			}
			return deps.currentUser, true
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Route("/api/vendor", func(r chi.Router) {
		r.Get("/kitchen", h.Show)
		r.Post("/kitchen/profile", h.Update)
		r.Put("/kitchen/profile", h.Update)
	})
	return r
}

func TestVendorKitchenProfileShow(t *testing.T) {
	actor := &user.User{
		ID:     42,
		Name:   "Chef Ada",
		Email:  "chef@example.com",
		Role:   user.RoleKitchen,
		Status: user.StatusActive,
	}

	t.Run("requires authenticated user", func(t *testing.T) {
		h := newKitchenProfileRouter(t, kitchenProfileTestDeps{})
		req := httptest.NewRequest(http.MethodGet, "/api/vendor/kitchen", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("returns 404 when kitchen does not exist", func(t *testing.T) {
		h := newKitchenProfileRouter(t, kitchenProfileTestDeps{currentUser: actor})
		req := httptest.NewRequest(http.MethodGet, "/api/vendor/kitchen", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("returns profile_completed false when profile_completed_at is nil", func(t *testing.T) {
		h := newKitchenProfileRouter(t, kitchenProfileTestDeps{
			currentUser: actor,
			kitchens: &fakeVendorKitchenStore{
				findByUserIDFn: func(_ context.Context, userID int64) (*kitchen.Kitchen, error) {
					if userID != 42 {
						t.Fatalf("userID = %d, want 42", userID)
					}
					return &kitchen.Kitchen{
						ID:     10,
						UserID: 42,
						Name:   "Ada's Kitchen",
					}, nil
				},
			},
		})

		req := httptest.NewRequest(http.MethodGet, "/api/vendor/kitchen", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		var body struct {
			Kitchen          *kitchen.Kitchen `json:"kitchen"`
			ProfileCompleted bool             `json:"profile_completed"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if body.ProfileCompleted {
			t.Fatal("expected profile_completed to be false")
		}
		if body.Kitchen == nil || body.Kitchen.Name != "Ada's Kitchen" {
			t.Fatalf("unexpected kitchen payload: %+v", body.Kitchen)
		}
	})

	t.Run("returns profile_completed true when profile_completed_at is set", func(t *testing.T) {
		now := time.Now().UTC()
		h := newKitchenProfileRouter(t, kitchenProfileTestDeps{
			currentUser: actor,
			kitchens: &fakeVendorKitchenStore{
				findByUserIDFn: func(_ context.Context, _ int64) (*kitchen.Kitchen, error) {
					return &kitchen.Kitchen{
						ID:                 10,
						UserID:             42,
						Name:               "Ada's Kitchen",
						Address:            "14 Admiralty Way",
						ProfileCompletedAt: &now,
					}, nil
				},
			},
		})

		req := httptest.NewRequest(http.MethodGet, "/api/vendor/kitchen", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}

		var body struct {
			ProfileCompleted bool `json:"profile_completed"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if !body.ProfileCompleted {
			t.Fatal("expected profile_completed to be true")
		}
	})
}

func TestVendorKitchenProfileUpdate(t *testing.T) {
	actor := &user.User{
		ID:     42,
		Name:   "Chef Ada",
		Email:  "chef@example.com",
		Role:   user.RoleKitchen,
		Status: user.StatusActive,
	}

	t.Run("validates required fields and coordinate pairs", func(t *testing.T) {
		h := newKitchenProfileRouter(t, kitchenProfileTestDeps{currentUser: actor})

		payload := `{"name":"A","address":"","city":"","state":"","latitude":6.5244}`
		req := httptest.NewRequest(http.MethodPost, "/api/vendor/kitchen/profile", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
		}

		var body struct {
			Errors map[string][]string `json:"errors"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode error payload: %v", err)
		}
		for _, field := range []string{"name", "address", "city", "state", "longitude"} {
			if len(body.Errors[field]) == 0 {
				t.Errorf("expected validation error for %q, got %v", field, body.Errors)
			}
		}
	})

	t.Run("validates out of range coordinates", func(t *testing.T) {
		h := newKitchenProfileRouter(t, kitchenProfileTestDeps{currentUser: actor})

		payload := `{"name":"Ada's Kitchen","address":"14 Admiralty Way","city":"Lagos","state":"Lagos","latitude":95.0,"longitude":200.0}`
		req := httptest.NewRequest(http.MethodPost, "/api/vendor/kitchen/profile", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
		}

		var body struct {
			Errors map[string][]string `json:"errors"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode error payload: %v", err)
		}
		if len(body.Errors["latitude"]) == 0 || len(body.Errors["longitude"]) == 0 {
			t.Fatalf("expected latitude and longitude validation errors, got %v", body.Errors)
		}
	})

	t.Run("updates kitchen profile via multipart upload and deletes replaced photos", func(t *testing.T) {
		var capturedParams kitchen.UpdateParams
		images := &fakeKitchenImageStore{}
		now := time.Now().UTC()

		h := newKitchenProfileRouter(t, kitchenProfileTestDeps{
			currentUser: actor,
			images:      images,
			kitchens: &fakeVendorKitchenStore{
				updateByUserIDFn: func(_ context.Context, userID int64, params kitchen.UpdateParams, audit kitchen.AuditMetadata) (*kitchen.Kitchen, []string, error) {
					if userID != 42 {
						t.Fatalf("userID = %d, want 42", userID)
					}
					if audit.UserID == nil || *audit.UserID != 42 {
						t.Fatalf("audit.UserID = %v, want 42", audit.UserID)
					}
					capturedParams = params
					return &kitchen.Kitchen{
						ID:                 10,
						UserID:             42,
						Name:               *params.Name,
						Description:        params.Description.Value,
						Address:            *params.Address,
						City:               params.City.Value,
						State:              params.State.Value,
						Latitude:           params.Latitude.Value,
						Longitude:          params.Longitude.Value,
						ProfilePhoto:       params.ProfilePhoto.Value,
						CoverPhoto:         params.CoverPhoto.Value,
						ProfileCompletedAt: &now,
					}, []string{"storage/kitchens/profiles/old.jpg"}, nil
				},
			},
		})

		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("name", "Ada's Bistro")
		_ = mw.WriteField("description", "Fresh homemade meals")
		_ = mw.WriteField("address", "14 Admiralty Way, Lekki")
		_ = mw.WriteField("city", "Lagos")
		_ = mw.WriteField("state", "Lagos State")
		_ = mw.WriteField("latitude", "6.4474")
		_ = mw.WriteField("longitude", "3.4723")

		pf, _ := mw.CreateFormFile("profile_photo", "profile.jpg")
		_, _ = pf.Write([]byte("fake-jpeg-data"))
		cf, _ := mw.CreateFormFile("cover_photo", "cover.jpg")
		_, _ = cf.Write([]byte("fake-cover-data"))
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/vendor/kitchen/profile", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		if !capturedParams.MarkProfileCompleted {
			t.Fatal("expected MarkProfileCompleted to be true")
		}
		if capturedParams.ProfilePhoto.Value == nil || *capturedParams.ProfilePhoto.Value != "storage/kitchens/profiles/saved.jpg" {
			t.Fatalf("unexpected profile_photo param: %+v", capturedParams.ProfilePhoto)
		}
		if capturedParams.CoverPhoto.Value == nil || *capturedParams.CoverPhoto.Value != "storage/kitchens/covers/saved.jpg" {
			t.Fatalf("unexpected cover_photo param: %+v", capturedParams.CoverPhoto)
		}
		if capturedParams.Latitude.Value == nil || *capturedParams.Latitude.Value != "6.44740000" {
			t.Fatalf("unexpected latitude param: %+v", capturedParams.Latitude)
		}
		if capturedParams.Longitude.Value == nil || *capturedParams.Longitude.Value != "3.47230000" {
			t.Fatalf("unexpected longitude param: %+v", capturedParams.Longitude)
		}
		if len(images.deleted) != 1 || images.deleted[0] != "storage/kitchens/profiles/old.jpg" {
			t.Fatalf("expected old profile photo cleanup, got %v", images.deleted)
		}

		var body struct {
			Message          string           `json:"message"`
			Kitchen          *kitchen.Kitchen `json:"kitchen"`
			ProfileCompleted bool             `json:"profile_completed"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if !body.ProfileCompleted {
			t.Fatal("expected profile_completed to be true")
		}
	})

	t.Run("cleans up newly saved photos when DB update fails", func(t *testing.T) {
		images := &fakeKitchenImageStore{}
		h := newKitchenProfileRouter(t, kitchenProfileTestDeps{
			currentUser: actor,
			images:      images,
			kitchens: &fakeVendorKitchenStore{
				updateByUserIDFn: func(_ context.Context, _ int64, _ kitchen.UpdateParams, _ kitchen.AuditMetadata) (*kitchen.Kitchen, []string, error) {
					return nil, nil, kitchen.ErrNotFound
				},
			},
		})

		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("name", "Ada's Bistro")
		_ = mw.WriteField("address", "14 Admiralty Way")
		_ = mw.WriteField("city", "Lagos")
		_ = mw.WriteField("state", "Lagos")
		pf, _ := mw.CreateFormFile("profile_photo", "profile.jpg")
		_, _ = pf.Write([]byte("fake-jpeg-data"))
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/vendor/kitchen/profile", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		if len(images.deleted) != 1 || images.deleted[0] != "storage/kitchens/profiles/saved.jpg" {
			t.Fatalf("expected saved upload to be cleaned up, got %v", images.deleted)
		}
	})

	t.Run("maps invalid image type error to 422", func(t *testing.T) {
		images := &fakeKitchenImageStore{
			saveFn: func(_ context.Context, _ string, _ io.Reader, _ int64) (string, error) {
				return "", storage.ErrInvalidImageType
			},
		}
		h := newKitchenProfileRouter(t, kitchenProfileTestDeps{
			currentUser: actor,
			images:      images,
		})

		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("name", "Ada's Bistro")
		_ = mw.WriteField("address", "14 Admiralty Way")
		_ = mw.WriteField("city", "Lagos")
		_ = mw.WriteField("state", "Lagos")
		pf, _ := mw.CreateFormFile("profile_photo", "bad.txt")
		_, _ = pf.Write([]byte("not-an-image"))
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/vendor/kitchen/profile", &buf)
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
			t.Fatalf("decode error payload: %v", err)
		}
		if len(body.Errors["profile_photo"]) == 0 {
			t.Fatalf("expected profile_photo validation error, got %v", body.Errors)
		}
	})

	t.Run("maps file too large error to 422", func(t *testing.T) {
		var gotMaxBytes int64
		images := &fakeKitchenImageStore{
			saveFn: func(_ context.Context, _ string, _ io.Reader, maxBytes int64) (string, error) {
				gotMaxBytes = maxBytes
				return "", storage.ErrFileTooLarge
			},
		}
		h := newKitchenProfileRouter(t, kitchenProfileTestDeps{
			currentUser: actor,
			images:      images,
		})

		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("name", "Ada's Bistro")
		_ = mw.WriteField("address", "14 Admiralty Way")
		_ = mw.WriteField("city", "Lagos")
		_ = mw.WriteField("state", "Lagos")
		cf, _ := mw.CreateFormFile("cover_photo", "huge.jpg")
		_, _ = cf.Write([]byte("pretend-huge-file"))
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/vendor/kitchen/profile", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
		}
		if gotMaxBytes != 4<<20 {
			t.Fatalf("maxBytes = %d, want %d (4MiB)", gotMaxBytes, 4<<20)
		}

		var body struct {
			Errors map[string][]string `json:"errors"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode error payload: %v", err)
		}
		if len(body.Errors["cover_photo"]) == 0 || !strings.Contains(body.Errors["cover_photo"][0], "4MB") {
			t.Fatalf("expected 4MB cover_photo validation error, got %v", body.Errors)
		}
	})
}
