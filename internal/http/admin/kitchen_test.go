package admin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/http/admin"
	"github.com/munchdash/go-backend/internal/kitchen"
	"github.com/munchdash/go-backend/internal/storage"
	"github.com/munchdash/go-backend/internal/user"
)

// Minimal valid 1x1 PNG file bytes.
var testPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

type fakeKitchenStore struct {
	listFn             func(ctx context.Context, params kitchen.ListParams) ([]*kitchen.Kitchen, int64, error)
	findBySlugFn       func(ctx context.Context, slug string) (*kitchen.Kitchen, error)
	createFn           func(ctx context.Context, params kitchen.CreateParams, audit kitchen.AuditMetadata) (*kitchen.Kitchen, error)
	updateFn           func(ctx context.Context, slug string, params kitchen.UpdateParams, audit kitchen.AuditMetadata) (*kitchen.Kitchen, error)
	deleteFn           func(ctx context.Context, slug string, audit kitchen.AuditMetadata) error
	listMenusFn        func(ctx context.Context, kitchenSlug string) ([]*kitchen.Menu, error)
	createMenuFn       func(ctx context.Context, kitchenSlug string, params kitchen.CreateMenuParams) (*kitchen.Menu, error)
	findMenuBySlugFn   func(ctx context.Context, kitchenSlug, menuSlug string) (*kitchen.Menu, error)
	updateMenuFn       func(ctx context.Context, kitchenSlug, menuSlug string, params kitchen.UpdateMenuParams) (*kitchen.Menu, error)
	deleteMenuFn       func(ctx context.Context, kitchenSlug, menuSlug string) error
	listMenuProductsFn func(ctx context.Context, kitchenSlug, menuSlug string, params kitchen.ProductListParams) ([]*kitchen.Product, int64, error)
	createProductFn    func(ctx context.Context, params kitchen.CreateProductParams) (*kitchen.Product, error)
	updateProductFn    func(ctx context.Context, kitchenSlug, productSlug string, params kitchen.UpdateProductParams) (*kitchen.Product, error)
	deleteProductFn    func(ctx context.Context, kitchenSlug, productSlug string) error
}

func (f *fakeKitchenStore) List(ctx context.Context, params kitchen.ListParams) ([]*kitchen.Kitchen, int64, error) {
	return f.listFn(ctx, params)
}

func (f *fakeKitchenStore) FindBySlug(ctx context.Context, slug string) (*kitchen.Kitchen, error) {
	return f.findBySlugFn(ctx, slug)
}

func (f *fakeKitchenStore) Create(ctx context.Context, params kitchen.CreateParams, audit kitchen.AuditMetadata) (*kitchen.Kitchen, error) {
	return f.createFn(ctx, params, audit)
}

func (f *fakeKitchenStore) Update(ctx context.Context, slug string, params kitchen.UpdateParams, audit kitchen.AuditMetadata) (*kitchen.Kitchen, error) {
	return f.updateFn(ctx, slug, params, audit)
}

func (f *fakeKitchenStore) Delete(ctx context.Context, slug string, audit kitchen.AuditMetadata) error {
	return f.deleteFn(ctx, slug, audit)
}

func (f *fakeKitchenStore) ListMenus(ctx context.Context, kitchenSlug string) ([]*kitchen.Menu, error) {
	return f.listMenusFn(ctx, kitchenSlug)
}

func (f *fakeKitchenStore) CreateMenu(ctx context.Context, kitchenSlug string, params kitchen.CreateMenuParams) (*kitchen.Menu, error) {
	return f.createMenuFn(ctx, kitchenSlug, params)
}

func (f *fakeKitchenStore) FindMenuBySlug(ctx context.Context, kitchenSlug, menuSlug string) (*kitchen.Menu, error) {
	return f.findMenuBySlugFn(ctx, kitchenSlug, menuSlug)
}

func (f *fakeKitchenStore) UpdateMenu(ctx context.Context, kitchenSlug, menuSlug string, params kitchen.UpdateMenuParams) (*kitchen.Menu, error) {
	return f.updateMenuFn(ctx, kitchenSlug, menuSlug, params)
}

func (f *fakeKitchenStore) DeleteMenu(ctx context.Context, kitchenSlug, menuSlug string) error {
	return f.deleteMenuFn(ctx, kitchenSlug, menuSlug)
}

func (f *fakeKitchenStore) ListMenuProducts(ctx context.Context, kitchenSlug, menuSlug string, params kitchen.ProductListParams) ([]*kitchen.Product, int64, error) {
	return f.listMenuProductsFn(ctx, kitchenSlug, menuSlug, params)
}

func (f *fakeKitchenStore) CreateProduct(ctx context.Context, params kitchen.CreateProductParams) (*kitchen.Product, error) {
	return f.createProductFn(ctx, params)
}

func (f *fakeKitchenStore) UpdateProduct(ctx context.Context, kitchenSlug, productSlug string, params kitchen.UpdateProductParams) (*kitchen.Product, error) {
	return f.updateProductFn(ctx, kitchenSlug, productSlug, params)
}

func (f *fakeKitchenStore) DeleteProduct(ctx context.Context, kitchenSlug, productSlug string) error {
	return f.deleteProductFn(ctx, kitchenSlug, productSlug)
}

type fakeImageStore struct {
	saveFn  func(ctx context.Context, subdir string, r io.Reader, maxBytes int64) (string, error)
	deleted []string
}

func (f *fakeImageStore) SaveImage(ctx context.Context, subdir string, r io.Reader, maxBytes int64) (string, error) {
	if f.saveFn != nil {
		return f.saveFn(ctx, subdir, r, maxBytes)
	}
	return "storage/products/mock.png", nil
}

func (f *fakeImageStore) Delete(publicPath string) error {
	f.deleted = append(f.deleted, publicPath)
	return nil
}

func newKitchenTestRouter(t *testing.T, store *fakeKitchenStore, images admin.ImageStore) http.Handler {
	t.Helper()

	if images == nil {
		local, err := storage.NewLocalStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		images = local
	}

	h, err := admin.NewKitchenHandler(admin.KitchenHandlerOptions{
		Kitchens: store,
		Images:   images,
		CurrentUser: func(_ context.Context) (*user.User, bool) {
			return &user.User{ID: 42, Name: "Admin", Role: user.RoleAdmin}, true
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Route("/api/admin", func(r chi.Router) {
		r.Route("/kitchens", func(r chi.Router) {
			r.Get("/", h.List)
			r.Post("/add", h.Store)
			r.Route("/{slug}", func(r chi.Router) {
				r.Get("/", h.Show)
				r.Put("/", h.Update)
				r.Delete("/", h.Destroy)

				r.Route("/menus", func(r chi.Router) {
					r.Get("/", h.ListMenus)
					r.Post("/", h.StoreMenu)
					r.Route("/{menuSlug}", func(r chi.Router) {
						r.Get("/", h.ShowMenu)
						r.Put("/", h.UpdateMenu)
						r.Delete("/", h.DestroyMenu)
						r.Get("/products", h.ListMenuProducts)
					})
				})

				r.Route("/products/{productSlug}", func(r chi.Router) {
					r.Put("/", h.UpdateProduct)
					r.Delete("/", h.DestroyProduct)
				})
			})
		})
		r.Post("/products", h.StoreProduct)
	})

	return r
}

func doMultipartRequest(t *testing.T, handler http.Handler, method, target string, fields map[string][]string, files map[string][]byte) *httptest.ResponseRecorder {
	t.Helper()

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	for key, vals := range fields {
		for _, v := range vals {
			if err := writer.WriteField(key, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	for field, content := range files {
		part, err := writer.CreateFormFile(field, field+".png")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestKitchenListAndShow(t *testing.T) {
	now := time.Now().UTC()
	slug := "mama-put"

	t.Run("lists kitchens with pagination, sort, and search", func(t *testing.T) {
		var gotParams kitchen.ListParams
		store := &fakeKitchenStore{
			listFn: func(_ context.Context, params kitchen.ListParams) ([]*kitchen.Kitchen, int64, error) {
				gotParams = params
				return []*kitchen.Kitchen{
					{
						ID: 1, UserID: 7, Name: "Mama Put", Slug: &slug, Address: "12 Marina Rd",
						IsActive: true, CreatedAt: now, UpdatedAt: now,
						User: &user.User{ID: 7, Name: "Chef Ada", Email: "ada@munchdash.com", Role: user.RoleKitchen},
					},
				}, 1, nil
			},
		}

		rec := doRequest(t, newKitchenTestRouter(t, store, nil), http.MethodGet, "http://localhost:8080/api/admin/kitchens?page=1&per_page=10&sort=name:asc&search=mama", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if gotParams.Page != 1 || gotParams.PerPage != 10 || gotParams.SortField != "name" || gotParams.SortDirection != "asc" || gotParams.Search != "mama" {
			t.Fatalf("unexpected ListParams: %+v", gotParams)
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["total"] != float64(1) || body["per_page"] != float64(10) {
			t.Fatalf("unexpected pagination body: %v", body)
		}
		item := body["data"].([]any)[0].(map[string]any)
		if _, hasAudits := item["audits"]; hasAudits {
			t.Fatal("list endpoint should omit audits")
		}
		if item["user"].(map[string]any)["email"] != "ada@munchdash.com" {
			t.Fatalf("expected user eager loaded, got %v", item["user"])
		}
	})

	t.Run("shows kitchen with user and empty audits array", func(t *testing.T) {
		emptyAudits := []kitchen.Audit{}
		store := &fakeKitchenStore{
			findBySlugFn: func(_ context.Context, s string) (*kitchen.Kitchen, error) {
				if s != "mama-put" {
					return nil, kitchen.ErrNotFound
				}
				return &kitchen.Kitchen{
					ID: 1, UserID: 7, Name: "Mama Put", Slug: &slug, Address: "12 Marina Rd",
					IsActive: true, CreatedAt: now, UpdatedAt: now,
					User:   &user.User{ID: 7, Name: "Chef Ada", Email: "ada@munchdash.com"},
					Audits: &emptyAudits,
				}, nil
			},
		}

		r := newKitchenTestRouter(t, store, nil)
		rec := doRequest(t, r, http.MethodGet, "/api/admin/kitchens/mama-put", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if audits, ok := body["audits"].([]any); !ok || len(audits) != 0 {
			t.Fatalf("expected empty audits array, got %#v", body["audits"])
		}

		missing := doRequest(t, r, http.MethodGet, "/api/admin/kitchens/unknown", nil)
		if missing.Code != http.StatusNotFound {
			t.Fatalf("missing status = %d, want 404", missing.Code)
		}
	})
}

func TestKitchenCreateUpdateDelete(t *testing.T) {
	slug := "suya-house"

	t.Run("creates kitchen with defaults and records audit metadata", func(t *testing.T) {
		var gotParams kitchen.CreateParams
		var gotAudit kitchen.AuditMetadata
		store := &fakeKitchenStore{
			createFn: func(_ context.Context, params kitchen.CreateParams, audit kitchen.AuditMetadata) (*kitchen.Kitchen, error) {
				gotParams = params
				gotAudit = audit
				return &kitchen.Kitchen{
					ID: 3, UserID: params.UserID, Name: params.Name, Slug: &slug, Address: params.Address,
					City: params.City, State: params.State, IsActive: params.IsActive,
					User: &user.User{ID: params.UserID, Name: "Owner"},
				}, nil
			},
		}

		rec := doRequest(t, newKitchenTestRouter(t, store, nil), http.MethodPost, "/api/admin/kitchens/add", map[string]any{
			"name":    "Suya House",
			"address": "20 Broad St",
			"user_id": 9,
			"city":    "Lagos",
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201, body = %s", rec.Code, rec.Body.String())
		}
		if gotParams.Name != "Suya House" || gotParams.UserID != 9 || !gotParams.IsActive {
			t.Fatalf("unexpected CreateParams: %+v", gotParams)
		}
		if gotAudit.UserID == nil || *gotAudit.UserID != 42 {
			t.Fatalf("expected audit user id 42, got %+v", gotAudit)
		}
	})

	t.Run("validates missing required fields and invalid owner", func(t *testing.T) {
		store := &fakeKitchenStore{
			createFn: func(_ context.Context, _ kitchen.CreateParams, _ kitchen.AuditMetadata) (*kitchen.Kitchen, error) {
				return nil, kitchen.ErrOwnerNotFound
			},
		}
		r := newKitchenTestRouter(t, store, nil)

		invalid := doRequest(t, r, http.MethodPost, "/api/admin/kitchens/add", map[string]any{
			"name":     "  ",
			"latitude": 120,
		})
		if invalid.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422, body = %s", invalid.Code, invalid.Body.String())
		}
		var body map[string]any
		_ = json.Unmarshal(invalid.Body.Bytes(), &body)
		errs := body["errors"].(map[string]any)
		for _, field := range []string{"name", "address", "user_id", "latitude"} {
			if _, ok := errs[field]; !ok {
				t.Fatalf("expected error on %s, got %v", field, errs)
			}
		}

		badOwner := doRequest(t, r, http.MethodPost, "/api/admin/kitchens/add", map[string]any{
			"name":    "Suya House",
			"address": "20 Broad St",
			"user_id": 999,
		})
		if badOwner.Code != http.StatusUnprocessableEntity {
			t.Fatalf("bad owner status = %d, want 422, body = %s", badOwner.Code, badOwner.Body.String())
		}
	})

	t.Run("updates partial fields and deletes kitchen", func(t *testing.T) {
		var gotParams kitchen.UpdateParams
		store := &fakeKitchenStore{
			updateFn: func(_ context.Context, s string, params kitchen.UpdateParams, _ kitchen.AuditMetadata) (*kitchen.Kitchen, error) {
				if s != slug {
					return nil, kitchen.ErrNotFound
				}
				gotParams = params
				return &kitchen.Kitchen{ID: 3, Slug: &slug, Name: *params.Name, IsActive: *params.IsActive}, nil
			},
			deleteFn: func(_ context.Context, s string, _ kitchen.AuditMetadata) error {
				if s != slug {
					return kitchen.ErrNotFound
				}
				return nil
			},
		}
		r := newKitchenTestRouter(t, store, nil)

		upd := doRequest(t, r, http.MethodPut, "/api/admin/kitchens/suya-house", map[string]any{
			"name":        "Suya Palace",
			"description": nil,
			"is_active":   false,
		})
		if upd.Code != http.StatusOK {
			t.Fatalf("update status = %d, want 200, body = %s", upd.Code, upd.Body.String())
		}
		if gotParams.Name == nil || *gotParams.Name != "Suya Palace" || !gotParams.Description.Set || gotParams.Description.Value != nil || gotParams.City.Set {
			t.Fatalf("unexpected UpdateParams: %+v", gotParams)
		}

		del := doRequest(t, r, http.MethodDelete, "/api/admin/kitchens/suya-house", nil)
		if del.Code != http.StatusNoContent {
			t.Fatalf("delete status = %d, want 204", del.Code)
		}
	})
}

func TestKitchenMenusCRUD(t *testing.T) {
	store := &fakeKitchenStore{
		listMenusFn: func(_ context.Context, kitchenSlug string) ([]*kitchen.Menu, error) {
			if kitchenSlug == "missing" {
				return nil, kitchen.ErrNotFound
			}
			return []*kitchen.Menu{}, nil
		},
		createMenuFn: func(_ context.Context, _ string, params kitchen.CreateMenuParams) (*kitchen.Menu, error) {
			return &kitchen.Menu{ID: 1, KitchenID: 5, Name: params.Name, Slug: "breakfast", Description: params.Description, IsActive: params.IsActive}, nil
		},
		findMenuBySlugFn: func(_ context.Context, _, menuSlug string) (*kitchen.Menu, error) {
			if menuSlug != "breakfast" {
				return nil, kitchen.ErrMenuNotFound
			}
			prods := []kitchen.Product{}
			return &kitchen.Menu{ID: 1, Name: "Breakfast", Slug: "breakfast", Kitchen: &kitchen.Kitchen{ID: 5, Name: "Mama Put"}, Products: &prods}, nil
		},
		updateMenuFn: func(_ context.Context, _, _ string, params kitchen.UpdateMenuParams) (*kitchen.Menu, error) {
			prods := []kitchen.Product{}
			return &kitchen.Menu{ID: 1, Name: *params.Name, Slug: "breakfast", IsActive: *params.IsActive, Kitchen: &kitchen.Kitchen{ID: 5}, Products: &prods}, nil
		},
		deleteMenuFn: func(_ context.Context, _, menuSlug string) error {
			if menuSlug != "breakfast" {
				return kitchen.ErrMenuNotFound
			}
			return nil
		},
	}

	r := newKitchenTestRouter(t, store, nil)

	listRec := doRequest(t, r, http.MethodGet, "/api/admin/kitchens/mama-put/menus", nil)
	if listRec.Code != http.StatusOK || strings.TrimSpace(listRec.Body.String()) != "[]" {
		t.Fatalf("list menus got status=%d body=%s", listRec.Code, listRec.Body.String())
	}

	missingRec := doRequest(t, r, http.MethodGet, "/api/admin/kitchens/missing/menus", nil)
	if missingRec.Code != http.StatusNotFound {
		t.Fatalf("missing kitchen menus status = %d, want 404", missingRec.Code)
	}

	badCreate := doRequest(t, r, http.MethodPost, "/api/admin/kitchens/mama-put/menus", map[string]any{"name": ""})
	if badCreate.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad create menu status = %d, want 422", badCreate.Code)
	}

	createRec := doRequest(t, r, http.MethodPost, "/api/admin/kitchens/mama-put/menus", map[string]any{"name": "Breakfast"})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create menu status = %d, want 201, body = %s", createRec.Code, createRec.Body.String())
	}

	showRec := doRequest(t, r, http.MethodGet, "/api/admin/kitchens/mama-put/menus/breakfast", nil)
	if showRec.Code != http.StatusOK {
		t.Fatalf("show menu status = %d, want 200", showRec.Code)
	}
	var showBody map[string]any
	_ = json.Unmarshal(showRec.Body.Bytes(), &showBody)
	if _, ok := showBody["kitchen"].(map[string]any); !ok {
		t.Fatalf("expected kitchen in show menu response, got %v", showBody)
	}
	if _, ok := showBody["products"].([]any); !ok {
		t.Fatalf("expected products array in show menu response, got %v", showBody)
	}

	updRec := doRequest(t, r, http.MethodPut, "/api/admin/kitchens/mama-put/menus/breakfast", map[string]any{
		"name":      "Morning Specials",
		"is_active": true,
	})
	if updRec.Code != http.StatusOK {
		t.Fatalf("update menu status = %d, want 200, body = %s", updRec.Code, updRec.Body.String())
	}

	delRec := doRequest(t, r, http.MethodDelete, "/api/admin/kitchens/mama-put/menus/breakfast", nil)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("delete menu status = %d, want 204", delRec.Code)
	}
}

func TestProductStoreAndUpdate(t *testing.T) {
	t.Run("creates product from JSON with normalized price and menu_ids", func(t *testing.T) {
		var gotParams kitchen.CreateProductParams
		store := &fakeKitchenStore{
			createProductFn: func(_ context.Context, params kitchen.CreateProductParams) (*kitchen.Product, error) {
				gotParams = params
				menus := []kitchen.Menu{{ID: 1, Name: "Lunch"}}
				return &kitchen.Product{
					ID: 10, KitchenID: params.KitchenID, Name: params.Name, Slug: "jollof-rice",
					Price: params.Price, IsAvailable: params.IsAvailable,
					IsPickupAvailable: params.IsPickupAvailable, IsDeliveryAvailable: params.IsDeliveryAvailable,
					Menus: &menus,
				}, nil
			},
		}

		rec := doRequest(t, newKitchenTestRouter(t, store, nil), http.MethodPost, "/api/admin/products", map[string]any{
			"kitchen_id": 2,
			"name":       "Jollof Rice",
			"price":      2500.5,
			"menu_ids":   []int{1, 2},
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201, body = %s", rec.Code, rec.Body.String())
		}
		if gotParams.Price != "2500.50" || !gotParams.IsAvailable || !gotParams.IsPickupAvailable || !gotParams.IsDeliveryAvailable {
			t.Fatalf("unexpected CreateProductParams: %+v", gotParams)
		}
		if !reflect.DeepEqual(gotParams.MenuIDs, []int64{1, 2}) {
			t.Fatalf("menu_ids = %v, want [1 2]", gotParams.MenuIDs)
		}
	})

	t.Run("creates product from multipart form-data with images and cleans up on DB error", func(t *testing.T) {
		imgStore := &fakeImageStore{
			saveFn: func(_ context.Context, subdir string, _ io.Reader, _ int64) (string, error) {
				return "storage/" + subdir + "/uploaded.png", nil
			},
		}
		store := &fakeKitchenStore{
			createProductFn: func(_ context.Context, _ kitchen.CreateProductParams) (*kitchen.Product, error) {
				return nil, kitchen.ErrInvalidMenus
			},
		}

		rec := doMultipartRequest(t, newKitchenTestRouter(t, store, imgStore), http.MethodPost, "/api/admin/products",
			map[string][]string{
				"kitchen_id":   {"2"},
				"name":         {"Fried Rice"},
				"price":        {"3000"},
				"menu_ids[]":   {"1", "99"},
				"is_available": {"true"},
			},
			map[string][]byte{
				"image_1": testPNG,
			},
		)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422, body = %s", rec.Code, rec.Body.String())
		}
		if len(imgStore.deleted) != 1 || imgStore.deleted[0] != "storage/products/uploaded.png" {
			t.Fatalf("expected uploaded image cleanup on DB failure, deleted = %v", imgStore.deleted)
		}
	})

	t.Run("rejects invalid price and invalid uploaded image type", func(t *testing.T) {
		r := newKitchenTestRouter(t, &fakeKitchenStore{}, nil)

		badPrice := doRequest(t, r, http.MethodPost, "/api/admin/products", map[string]any{
			"kitchen_id": 2,
			"name":       "Suya",
			"price":      -50,
		})
		if badPrice.Code != http.StatusUnprocessableEntity {
			t.Fatalf("negative price status = %d, want 422", badPrice.Code)
		}

		badImg := doMultipartRequest(t, r, http.MethodPost, "/api/admin/products",
			map[string][]string{
				"kitchen_id": {"2"},
				"name":       {"Suya"},
				"price":      {"1500"},
			},
			map[string][]byte{
				"image_1": []byte("not an image file"),
			},
		)
		if badImg.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid image status = %d, want 422, body = %s", badImg.Code, badImg.Body.String())
		}
		var body map[string]any
		_ = json.Unmarshal(badImg.Body.Bytes(), &body)
		if _, ok := body["errors"].(map[string]any)["image_1"]; !ok {
			t.Fatalf("expected image_1 error, got %v", body)
		}
	})

	t.Run("updates product preserving menus when menu_ids omitted and handling image removal/replacement", func(t *testing.T) {
		var gotParams kitchen.UpdateProductParams
		store := &fakeKitchenStore{
			updateProductFn: func(_ context.Context, _, _ string, params kitchen.UpdateProductParams) (*kitchen.Product, error) {
				gotParams = params
				menus := []kitchen.Menu{}
				return &kitchen.Product{ID: 10, Slug: "jollof-rice", Menus: &menus}, nil
			},
		}

		rec := doMultipartRequest(t, newKitchenTestRouter(t, store, nil), http.MethodPut, "/api/admin/kitchens/mama-put/products/jollof-rice",
			map[string][]string{
				"name":           {"Smoky Jollof"},
				"remove_image_1": {"true"},
				"remove_image_2": {"true"},
			},
			map[string][]byte{
				"image_2": testPNG,
			},
		)
		if rec.Code != http.StatusOK {
			t.Fatalf("update status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if gotParams.MenuIDsSet {
			t.Fatal("expected MenuIDsSet=false when menu_ids is omitted")
		}
		if !gotParams.Image1URL.Set || gotParams.Image1URL.Value != nil {
			t.Fatalf("expected image_1 cleared to nil, got %+v", gotParams.Image1URL)
		}
		if !gotParams.Image2URL.Set || gotParams.Image2URL.Value == nil || !strings.HasPrefix(*gotParams.Image2URL.Value, "storage/products/") {
			t.Fatalf("expected image_2 upload to override remove_image_2, got %+v", gotParams.Image2URL)
		}
	})

	t.Run("lists menu products with default per_page 10 and deletes product", func(t *testing.T) {
		var gotParams kitchen.ProductListParams
		store := &fakeKitchenStore{
			listMenuProductsFn: func(_ context.Context, _, _ string, params kitchen.ProductListParams) ([]*kitchen.Product, int64, error) {
				gotParams = params
				return []*kitchen.Product{{ID: 1, Name: "Jollof", Price: "2000.00"}}, 1, nil
			},
			deleteProductFn: func(_ context.Context, _, productSlug string) error {
				if productSlug != "jollof" {
					return kitchen.ErrProductNotFound
				}
				return nil
			},
		}
		r := newKitchenTestRouter(t, store, nil)

		listRec := doRequest(t, r, http.MethodGet, "http://localhost:8080/api/admin/kitchens/mama-put/menus/lunch/products?page=1", nil)
		if listRec.Code != http.StatusOK {
			t.Fatalf("list menu products status = %d, want 200", listRec.Code)
		}
		if gotParams.PerPage != 10 {
			t.Fatalf("default perPage = %d, want 10", gotParams.PerPage)
		}

		delOK := doRequest(t, r, http.MethodDelete, "/api/admin/kitchens/mama-put/products/jollof", nil)
		if delOK.Code != http.StatusNoContent {
			t.Fatalf("delete status = %d, want 204", delOK.Code)
		}

		delMissing := doRequest(t, r, http.MethodDelete, "/api/admin/kitchens/mama-put/products/other", nil)
		if delMissing.Code != http.StatusNotFound {
			t.Fatalf("delete missing status = %d, want 404", delMissing.Code)
		}
	})

	t.Run("validates constructor options", func(t *testing.T) {
		if _, err := admin.NewKitchenHandler(admin.KitchenHandlerOptions{}); err == nil {
			t.Fatal("expected error when Kitchens store is nil")
		}
		if _, err := admin.NewKitchenHandler(admin.KitchenHandlerOptions{Kitchens: &fakeKitchenStore{}}); err == nil {
			t.Fatal("expected error when Images store is nil")
		}
		_ = errors.New("ok")
	})
}
