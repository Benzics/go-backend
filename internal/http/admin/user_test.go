package admin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/munchdash/go-backend/internal/http/admin"
	"github.com/munchdash/go-backend/internal/user"
)

type fakeUserStore struct {
	listFn   func(ctx context.Context, params user.ListParams) ([]*user.User, int64, error)
	createFn func(ctx context.Context, params user.CreateParams) (*user.User, error)
	updateFn func(ctx context.Context, id int64, params user.UpdateParams) (*user.User, error)
	deleteFn func(ctx context.Context, id int64) error
	searchFn func(ctx context.Context, query string, limit int) ([]user.SearchResult, error)
}

func (f *fakeUserStore) List(ctx context.Context, params user.ListParams) ([]*user.User, int64, error) {
	return f.listFn(ctx, params)
}

func (f *fakeUserStore) Create(ctx context.Context, params user.CreateParams) (*user.User, error) {
	return f.createFn(ctx, params)
}

func (f *fakeUserStore) Update(ctx context.Context, id int64, params user.UpdateParams) (*user.User, error) {
	return f.updateFn(ctx, id, params)
}

func (f *fakeUserStore) Delete(ctx context.Context, id int64) error {
	return f.deleteFn(ctx, id)
}

func (f *fakeUserStore) Search(ctx context.Context, query string, limit int) ([]user.SearchResult, error) {
	return f.searchFn(ctx, query, limit)
}

func newUserTestRouter(t *testing.T, store *fakeUserStore, actor *user.User) http.Handler {
	t.Helper()

	h, err := admin.NewUserHandler(admin.UserHandlerOptions{
		Users: store,
		CurrentUser: func(_ context.Context) (*user.User, bool) {
			if actor == nil {
				return nil, false
			}
			return actor, true
		},
		BcryptCost: bcrypt.MinCost,
	})
	if err != nil {
		t.Fatal(err)
	}

	passthrough := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r)
		})
	}

	r := chi.NewRouter()
	r.Route("/api", func(r chi.Router) {
		r.Route("/admin", func(r chi.Router) {
			r.Group(func(r chi.Router) {
				r.Use(passthrough)
				r.Group(func(r chi.Router) {
					r.Use(passthrough)
					r.Route("/users", func(r chi.Router) {
						r.Get("/", h.List)
						r.Post("/add", h.Store)
						r.Get("/search", h.Search)
						r.Put("/{id}", h.Update)
						r.Delete("/{id}", h.Destroy)
					})
				})
			})
		})
	})

	return r
}

func doRequest(t *testing.T, h http.Handler, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()

	var reader *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(b)
	} else {
		reader = bytes.NewReader(nil)
	}

	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestUserList(t *testing.T) {
	now := time.Now().UTC()
	var gotParams user.ListParams

	store := &fakeUserStore{
		listFn: func(_ context.Context, params user.ListParams) ([]*user.User, int64, error) {
			gotParams = params
			return []*user.User{
				{ID: 2, Name: "Ada", Email: "ada@munchdash.com", Role: user.RoleAdmin, Status: user.StatusActive, CreatedAt: now, UpdatedAt: now},
			}, 11, nil
		},
	}

	r := newUserTestRouter(t, store, &user.User{ID: 1, Role: user.RoleAdmin})
	rec := doRequest(t, r, http.MethodGet, "http://localhost:8080/api/admin/users?page=2&per_page=10&sort=name:asc&search=ada", nil)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
	}
	if gotParams.Page != 2 || gotParams.PerPage != 10 || gotParams.SortField != "name" || gotParams.SortDirection != "asc" || gotParams.Search != "ada" {
		t.Fatalf("unexpected ListParams: %+v", gotParams)
	}

	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["current_page"] != float64(2) || payload["last_page"] != float64(2) || payload["total"] != float64(11) {
		t.Fatalf("unexpected pagination envelope: %v", payload)
	}
}

func TestUserStore(t *testing.T) {
	t.Run("creates a user and returns 201 bare user JSON", func(t *testing.T) {
		var gotParams user.CreateParams
		store := &fakeUserStore{
			createFn: func(_ context.Context, params user.CreateParams) (*user.User, error) {
				gotParams = params
				return &user.User{ID: 42, Name: params.Name, Email: params.Email, Role: params.Role, Status: user.StatusActive}, nil
			},
		}

		r := newUserTestRouter(t, store, &user.User{ID: 1, Role: user.RoleAdmin})
		rec := doRequest(t, r, http.MethodPost, "/api/admin/users/add", map[string]any{
			"name":     "  Jane Doe  ",
			"email":    "Jane@MunchDash.com",
			"password": "secret123",
			"role":     "kitchen",
		})

		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201, body = %s", rec.Code, rec.Body.String())
		}
		if gotParams.Name != "Jane Doe" || gotParams.Email != "jane@munchdash.com" || gotParams.Role != user.RoleKitchen {
			t.Fatalf("unexpected CreateParams: %+v", gotParams)
		}
		if err := bcrypt.CompareHashAndPassword([]byte(gotParams.PasswordHash), []byte("secret123")); err != nil {
			t.Fatalf("password was not bcrypt hashed: %v", err)
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["id"] != float64(42) || body["email"] != "jane@munchdash.com" {
			t.Fatalf("unexpected response body: %v", body)
		}
		if _, leaked := body["password"]; leaked {
			t.Fatal("password must not be serialized")
		}
	})

	t.Run("rejects duplicate email with 422", func(t *testing.T) {
		store := &fakeUserStore{
			createFn: func(_ context.Context, _ user.CreateParams) (*user.User, error) {
				return nil, user.ErrEmailTaken
			},
		}
		r := newUserTestRouter(t, store, &user.User{ID: 1, Role: user.RoleAdmin})
		rec := doRequest(t, r, http.MethodPost, "/api/admin/users/add", map[string]any{
			"name":     "Jane",
			"email":    "jane@munchdash.com",
			"password": "secret123",
			"role":     "rider",
		})

		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422, body = %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("validates required fields and role enum", func(t *testing.T) {
		r := newUserTestRouter(t, &fakeUserStore{}, &user.User{ID: 1, Role: user.RoleAdmin})
		rec := doRequest(t, r, http.MethodPost, "/api/admin/users/add", map[string]any{
			"name":     "",
			"email":    "not-an-email",
			"password": "123",
			"role":     "boss",
		})

		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422, body = %s", rec.Code, rec.Body.String())
		}
	})
}

func TestUserUpdate(t *testing.T) {
	t.Run("ignores empty password and updates partial fields", func(t *testing.T) {
		var gotID int64
		var gotParams user.UpdateParams
		store := &fakeUserStore{
			updateFn: func(_ context.Context, id int64, params user.UpdateParams) (*user.User, error) {
				gotID = id
				gotParams = params
				return &user.User{ID: id, Name: *params.Name, Email: "existing@munchdash.com", Role: *params.Role, Status: user.StatusActive}, nil
			},
		}

		r := newUserTestRouter(t, store, &user.User{ID: 1, Role: user.RoleAdmin})
		rec := doRequest(t, r, http.MethodPut, "/api/admin/users/7", map[string]any{
			"name":     "Updated Name",
			"password": "",
			"role":     "rider",
		})

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if gotID != 7 || gotParams.Name == nil || *gotParams.Name != "Updated Name" || gotParams.PasswordHash != nil {
			t.Fatalf("unexpected update call: id=%d params=%+v", gotID, gotParams)
		}
	})

	t.Run("rejects blank name, empty email, short password, and invalid role together", func(t *testing.T) {
		r := newUserTestRouter(t, &fakeUserStore{}, &user.User{ID: 1, Role: user.RoleAdmin})
		rec := doRequest(t, r, http.MethodPut, "/api/admin/users/7", map[string]any{
			"name":     "   ",
			"email":    "",
			"password": "123",
			"role":     "owner",
		})

		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		errs := body["errors"].(map[string]any)
		for _, field := range []string{"name", "email", "password", "role"} {
			if _, ok := errs[field]; !ok {
				t.Fatalf("expected validation error for %s, got %v", field, errs)
			}
		}
	})

	t.Run("hashes non-empty password on update", func(t *testing.T) {
		var gotHash *string
		store := &fakeUserStore{
			updateFn: func(_ context.Context, id int64, params user.UpdateParams) (*user.User, error) {
				gotHash = params.PasswordHash
				return &user.User{ID: id, Name: "Ada", Email: "ada@munchdash.com", Role: user.RoleAdmin, Status: user.StatusActive}, nil
			},
		}

		r := newUserTestRouter(t, store, &user.User{ID: 1, Role: user.RoleAdmin})
		rec := doRequest(t, r, http.MethodPut, "/api/admin/users/7", map[string]any{
			"password": "newsecret123",
		})

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if gotHash == nil || bcrypt.CompareHashAndPassword([]byte(*gotHash), []byte("newsecret123")) != nil {
			t.Fatalf("expected updated password to be bcrypt hashed")
		}
	})

	t.Run("returns 404 on invalid or missing user id", func(t *testing.T) {
		store := &fakeUserStore{
			updateFn: func(_ context.Context, _ int64, _ user.UpdateParams) (*user.User, error) {
				return nil, user.ErrNotFound
			},
		}
		r := newUserTestRouter(t, store, &user.User{ID: 1, Role: user.RoleAdmin})

		if rec := doRequest(t, r, http.MethodPut, "/api/admin/users/abc", map[string]any{"name": "X"}); rec.Code != http.StatusNotFound {
			t.Fatalf("invalid id status = %d, want 404", rec.Code)
		}
		if rec := doRequest(t, r, http.MethodPut, "/api/admin/users/999", map[string]any{"name": "X"}); rec.Code != http.StatusNotFound {
			t.Fatalf("missing user status = %d, want 404", rec.Code)
		}
	})
}

func TestUserDestroy(t *testing.T) {
	t.Run("forbids deleting own account", func(t *testing.T) {
		deleted := false
		store := &fakeUserStore{
			deleteFn: func(_ context.Context, _ int64) error {
				deleted = true
				return nil
			},
		}
		r := newUserTestRouter(t, store, &user.User{ID: 1, Role: user.RoleAdmin})
		rec := doRequest(t, r, http.MethodDelete, "/api/admin/users/1", nil)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403, body = %s", rec.Code, rec.Body.String())
		}
		if deleted {
			t.Fatal("Delete must not be called when deleting own account")
		}

		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["message"] != "You cannot delete your own account." {
			t.Fatalf("message = %q", body["message"])
		}
	})

	t.Run("deletes another user and returns 204", func(t *testing.T) {
		var deletedID int64
		store := &fakeUserStore{
			deleteFn: func(_ context.Context, id int64) error {
				deletedID = id
				return nil
			},
		}
		r := newUserTestRouter(t, store, &user.User{ID: 1, Role: user.RoleAdmin})
		rec := doRequest(t, r, http.MethodDelete, "/api/admin/users/2", nil)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204", rec.Code)
		}
		if deletedID != 2 {
			t.Fatalf("deletedID = %d, want 2", deletedID)
		}
	})
}

func TestUserSearch(t *testing.T) {
	t.Run("returns empty JSON array when q is missing without querying store", func(t *testing.T) {
		called := false
		store := &fakeUserStore{
			searchFn: func(_ context.Context, _ string, _ int) ([]user.SearchResult, error) {
				called = true
				return nil, nil
			},
		}
		r := newUserTestRouter(t, store, &user.User{ID: 1, Role: user.RoleAdmin})
		rec := doRequest(t, r, http.MethodGet, "/api/admin/users/search", nil)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if called {
			t.Fatal("store.Search should not be called for empty q")
		}
		if bytes.TrimSpace(rec.Body.Bytes()) == nil || string(bytes.TrimSpace(rec.Body.Bytes())) != "[]" {
			t.Fatalf("body = %q, want []", rec.Body.String())
		}
	})

	t.Run("returns only id, name, and email", func(t *testing.T) {
		var gotQuery string
		var gotLimit int
		store := &fakeUserStore{
			searchFn: func(_ context.Context, query string, limit int) ([]user.SearchResult, error) {
				gotQuery = query
				gotLimit = limit
				return []user.SearchResult{{ID: 5, Name: "Ada", Email: "ada@munchdash.com"}}, nil
			},
		}
		r := newUserTestRouter(t, store, &user.User{ID: 1, Role: user.RoleAdmin})
		rec := doRequest(t, r, http.MethodGet, "/api/admin/users/search?q=ada", nil)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if gotQuery != "ada" || gotLimit != 10 {
			t.Fatalf("got query=%q limit=%d", gotQuery, gotLimit)
		}

		var items []map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
			t.Fatal(err)
		}
		if len(items) != 1 || len(items[0]) != 3 || items[0]["id"] != float64(5) || items[0]["name"] != "Ada" || items[0]["email"] != "ada@munchdash.com" {
			t.Fatalf("unexpected search payload: %v", items)
		}
	})
}
