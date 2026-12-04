package vendors_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/munchdash/go-backend/internal/auth"
	"github.com/munchdash/go-backend/internal/http/vendors"
	"github.com/munchdash/go-backend/internal/kitchen"
	"github.com/munchdash/go-backend/internal/user"
)

type fakeUserFinder struct {
	findByEmailFn func(ctx context.Context, email string) (*user.User, error)
}

func (f *fakeUserFinder) FindByEmail(ctx context.Context, email string) (*user.User, error) {
	if f.findByEmailFn == nil {
		return nil, user.ErrNotFound
	}
	return f.findByEmailFn(ctx, email)
}

type fakeVendorRegistrar struct {
	registerFn func(ctx context.Context, params kitchen.RegisterVendorParams, audit kitchen.AuditMetadata) (*user.User, *kitchen.Kitchen, error)
}

func (f *fakeVendorRegistrar) RegisterVendor(ctx context.Context, params kitchen.RegisterVendorParams, audit kitchen.AuditMetadata) (*user.User, *kitchen.Kitchen, error) {
	if f.registerFn == nil {
		return nil, nil, errors.New("unexpected RegisterVendor call")
	}
	return f.registerFn(ctx, params, audit)
}

type fakeTokenManager struct {
	createFn func(ctx context.Context, userID int64, name string) (string, error)
	deleteFn func(ctx context.Context, tokenID int64) error
}

func (f *fakeTokenManager) Create(ctx context.Context, userID int64, name string) (string, error) {
	if f.createFn == nil {
		return "1|test-secret", nil
	}
	return f.createFn(ctx, userID, name)
}

func (f *fakeTokenManager) Delete(ctx context.Context, tokenID int64) error {
	if f.deleteFn == nil {
		return nil
	}
	return f.deleteFn(ctx, tokenID)
}

type testDeps struct {
	users    *fakeUserFinder
	kitchens *fakeVendorRegistrar
	tokens   *fakeTokenManager
	throttle *auth.LoginThrottle
	actor    *user.User
	token    *auth.AccessToken
}

func newAuthTestRouter(t *testing.T, deps testDeps) http.Handler {
	t.Helper()

	if deps.users == nil {
		deps.users = &fakeUserFinder{}
	}
	if deps.kitchens == nil {
		deps.kitchens = &fakeVendorRegistrar{}
	}
	if deps.tokens == nil {
		deps.tokens = &fakeTokenManager{}
	}
	if deps.throttle == nil {
		deps.throttle = auth.NewLoginThrottle(5, time.Minute)
	}

	h, err := vendors.NewAuthHandler(vendors.AuthHandlerOptions{
		Users:    deps.users,
		Kitchens: deps.kitchens,
		Tokens:   deps.tokens,
		Throttle: deps.throttle,
		CurrentUser: func(_ context.Context) (*user.User, bool) {
			if deps.actor == nil {
				return nil, false
			}
			return deps.actor, true
		},
		CurrentToken: func(_ context.Context) (*auth.AccessToken, bool) {
			if deps.token == nil {
				return nil, false
			}
			return deps.token, true
		},
		BcryptCost: bcrypt.MinCost,
	})
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Route("/api/vendor", func(r chi.Router) {
		r.Post("/register", h.Register)
		r.Post("/login", h.Login)
		r.Post("/logout", h.Logout)
		r.Get("/user", h.CurrentUser)
	})
	return r
}

func doJSON(t *testing.T, h http.Handler, method, target string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()

	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}

	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.RemoteAddr = "127.0.0.1:12345"

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	var decoded map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
	return rec, decoded
}

func expectFieldErr(t *testing.T, body map[string]any, field, want string) {
	t.Helper()
	errs, _ := body["errors"].(map[string]any)
	msgs, _ := errs[field].([]any)
	for _, m := range msgs {
		if m == want {
			return
		}
	}
	t.Fatalf("expected %s error %q, got %v", field, want, body["errors"])
}

func TestVendorRegister(t *testing.T) {
	t.Run("registers vendor, creates kitchen, and returns bearer token and user", func(t *testing.T) {
		var gotParams kitchen.RegisterVendorParams
		var gotTokenUserID int64
		var gotDeviceName string

		h := newAuthTestRouter(t, testDeps{
			kitchens: &fakeVendorRegistrar{
				registerFn: func(_ context.Context, params kitchen.RegisterVendorParams, _ kitchen.AuditMetadata) (*user.User, *kitchen.Kitchen, error) {
					gotParams = params
					u := &user.User{
						ID:                 42,
						Name:               params.Name,
						Email:              params.Email,
						Role:               user.RoleKitchen,
						Status:             user.StatusActive,
						OnboardingComplete: false,
					}
					k := &kitchen.Kitchen{ID: 7, UserID: u.ID, Name: params.KitchenName}
					return u, k, nil
				},
			},
			tokens: &fakeTokenManager{
				createFn: func(_ context.Context, userID int64, name string) (string, error) {
					gotTokenUserID = userID
					gotDeviceName = name
					return "9|vendor-secret-token", nil
				},
			},
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/register", map[string]string{
			"name":                  "  Ada Chef  ",
			"kitchen_name":          "  Ada's Kitchen  ",
			"email":                 "  Ada@Kitchen.COM ",
			"password":              "secret123",
			"password_confirmation": "secret123",
			"device_name":           "Apple iPhone 15",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}

		if gotParams.Name != "Ada Chef" {
			t.Fatalf("Name = %q, want %q", gotParams.Name, "Ada Chef")
		}
		if gotParams.KitchenName != "Ada's Kitchen" {
			t.Fatalf("KitchenName = %q, want %q", gotParams.KitchenName, "Ada's Kitchen")
		}
		if gotParams.Email != "ada@kitchen.com" {
			t.Fatalf("Email = %q, want %q", gotParams.Email, "ada@kitchen.com")
		}
		if bcrypt.CompareHashAndPassword([]byte(gotParams.PasswordHash), []byte("secret123")) != nil {
			t.Fatal("stored password hash does not match password")
		}
		if gotTokenUserID != 42 || gotDeviceName != "Apple iPhone 15" {
			t.Fatalf("token create got user=%d device=%q", gotTokenUserID, gotDeviceName)
		}
		if body["token"] != "9|vendor-secret-token" {
			t.Fatalf("token = %v, want 9|vendor-secret-token", body["token"])
		}
		u := body["user"].(map[string]any)
		if u["email"] != "ada@kitchen.com" || u["role"] != "kitchen" || u["onboarding_complete"] != false {
			t.Fatalf("unexpected user payload: %v", u)
		}
		if _, leaked := u["password"]; leaked {
			t.Fatal("password must not be serialized")
		}
	})

	t.Run("defaults blank device_name to vendor-token", func(t *testing.T) {
		var gotDeviceName string
		h := newAuthTestRouter(t, testDeps{
			kitchens: &fakeVendorRegistrar{
				registerFn: func(_ context.Context, params kitchen.RegisterVendorParams, _ kitchen.AuditMetadata) (*user.User, *kitchen.Kitchen, error) {
					return &user.User{ID: 1, Name: params.Name, Email: params.Email, Role: user.RoleKitchen, Status: user.StatusActive}, &kitchen.Kitchen{ID: 1}, nil
				},
			},
			tokens: &fakeTokenManager{
				createFn: func(_ context.Context, _ int64, name string) (string, error) {
					gotDeviceName = name
					return "1|abc", nil
				},
			},
		})

		rec, _ := doJSON(t, h, http.MethodPost, "/api/vendor/register", map[string]string{
			"name":                  "Ada",
			"kitchen_name":          "Ada Kitchen",
			"email":                 "ada@example.com",
			"password":              "secret123",
			"password_confirmation": "secret123",
			"device_name":           "   ",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if gotDeviceName != "vendor-token" {
			t.Fatalf("device_name = %q, want vendor-token", gotDeviceName)
		}
	})

	t.Run("returns 422 on duplicate email", func(t *testing.T) {
		h := newAuthTestRouter(t, testDeps{
			kitchens: &fakeVendorRegistrar{
				registerFn: func(_ context.Context, _ kitchen.RegisterVendorParams, _ kitchen.AuditMetadata) (*user.User, *kitchen.Kitchen, error) {
					return nil, nil, user.ErrEmailTaken
				},
			},
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/register", map[string]string{
			"name":                  "Ada",
			"kitchen_name":          "Ada Kitchen",
			"email":                 "taken@example.com",
			"password":              "secret123",
			"password_confirmation": "secret123",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "email", "The email has already been taken.")
	})

	t.Run("validates required fields, whitespace, short password, and confirmation", func(t *testing.T) {
		h := newAuthTestRouter(t, testDeps{})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/register", map[string]string{
			"name":                  "   ",
			"kitchen_name":          "   ",
			"email":                 "not-an-email",
			"password":              "short",
			"password_confirmation": "different",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "name", "The name field is required.")
		expectFieldErr(t, body, "kitchen_name", "The kitchen name field is required.")
		expectFieldErr(t, body, "email", "The email field must be a valid email address.")
		expectFieldErr(t, body, "password", "The password field must be at least 8 characters.")
		expectFieldErr(t, body, "password", "The password field confirmation does not match.")
	})
}

func TestVendorLogin(t *testing.T) {
	rawHash, err := bcrypt.GenerateFromPassword([]byte("password123"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	laravelHash := "$2y$" + string(rawHash)[4:]

	kitchenUser := &user.User{
		ID:                 10,
		Name:               "Kitchen Owner",
		Email:              "chef@munchdash.com",
		Password:           laravelHash,
		Role:               user.RoleKitchen,
		Status:             user.StatusActive,
		OnboardingComplete: true,
	}

	t.Run("authenticates kitchen user with Laravel $2y$ hash and returns token and user", func(t *testing.T) {
		var gotDevice string
		h := newAuthTestRouter(t, testDeps{
			users: &fakeUserFinder{
				findByEmailFn: func(_ context.Context, email string) (*user.User, error) {
					if email == kitchenUser.Email {
						return kitchenUser, nil
					}
					return nil, user.ErrNotFound
				},
			},
			tokens: &fakeTokenManager{
				createFn: func(_ context.Context, userID int64, name string) (string, error) {
					if userID != kitchenUser.ID {
						t.Fatalf("userID = %d, want %d", userID, kitchenUser.ID)
					}
					gotDevice = name
					return "5|secret", nil
				},
			},
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/login", map[string]any{
			"email":       "Chef@MunchDash.com",
			"password":    "password123",
			"remember":    true,
			"device_name": "Samsung Pixel",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if gotDevice != "Samsung Pixel" {
			t.Fatalf("device_name = %q, want Samsung Pixel", gotDevice)
		}
		if body["token"] != "5|secret" {
			t.Fatalf("token = %v, want 5|secret", body["token"])
		}
		u := body["user"].(map[string]any)
		if u["email"] != kitchenUser.Email || u["role"] != "kitchen" {
			t.Fatalf("unexpected user: %v", u)
		}
		if _, leaked := u["password"]; leaked {
			t.Fatal("password must not be serialized")
		}
	})

	t.Run("rejects wrong password", func(t *testing.T) {
		h := newAuthTestRouter(t, testDeps{
			users: &fakeUserFinder{
				findByEmailFn: func(_ context.Context, _ string) (*user.User, error) {
					return kitchenUser, nil
				},
			},
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/login", map[string]any{
			"email":    kitchenUser.Email,
			"password": "wrong-password",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "email", "These credentials do not match our records.")
	})

	t.Run("rejects unknown email", func(t *testing.T) {
		h := newAuthTestRouter(t, testDeps{})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/login", map[string]any{
			"email":    "ghost@munchdash.com",
			"password": "password123",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "email", "These credentials do not match our records.")
	})

	t.Run("rejects non-kitchen user with vendor access message", func(t *testing.T) {
		customerUser := &user.User{
			ID:       11,
			Email:    "customer@munchdash.com",
			Password: string(rawHash),
			Role:     user.RoleCustomer,
			Status:   user.StatusActive,
		}
		h := newAuthTestRouter(t, testDeps{
			users: &fakeUserFinder{
				findByEmailFn: func(_ context.Context, _ string) (*user.User, error) {
					return customerUser, nil
				},
			},
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/login", map[string]any{
			"email":    customerUser.Email,
			"password": "password123",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "email", "You do not have access to the vendor system.")
	})

	t.Run("rejects deactivated kitchen user", func(t *testing.T) {
		inactiveUser := &user.User{
			ID:       12,
			Email:    "inactive@munchdash.com",
			Password: string(rawHash),
			Role:     user.RoleKitchen,
			Status:   user.StatusInactive,
		}
		h := newAuthTestRouter(t, testDeps{
			users: &fakeUserFinder{
				findByEmailFn: func(_ context.Context, _ string) (*user.User, error) {
					return inactiveUser, nil
				},
			},
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/login", map[string]any{
			"email":    inactiveUser.Email,
			"password": "password123",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "email", "Your account has been deactivated. Please contact support.")
	})

	t.Run("throttles after repeated failed attempts", func(t *testing.T) {
		h := newAuthTestRouter(t, testDeps{
			users: &fakeUserFinder{
				findByEmailFn: func(_ context.Context, _ string) (*user.User, error) {
					return kitchenUser, nil
				},
			},
			throttle: auth.NewLoginThrottle(5, time.Minute),
		})

		for range 5 {
			doJSON(t, h, http.MethodPost, "/api/vendor/login", map[string]any{
				"email":    kitchenUser.Email,
				"password": "wrong",
			})
		}

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/login", map[string]any{
			"email":    kitchenUser.Email,
			"password": "password123",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		msg, _ := body["message"].(string)
		if !strings.HasPrefix(msg, "Too many login attempts") {
			t.Fatalf("message = %q, want throttle prefix", msg)
		}
	})
}

func TestVendorLogoutAndCurrentUser(t *testing.T) {
	t.Run("logout deletes current token and returns 204", func(t *testing.T) {
		var deletedID int64
		h := newAuthTestRouter(t, testDeps{
			token: &auth.AccessToken{ID: 77, UserID: 10},
			tokens: &fakeTokenManager{
				deleteFn: func(_ context.Context, tokenID int64) error {
					deletedID = tokenID
					return nil
				},
			},
		})

		rec, _ := doJSON(t, h, http.MethodPost, "/api/vendor/logout", nil)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204", rec.Code)
		}
		if deletedID != 77 {
			t.Fatalf("deleted token ID = %d, want 77", deletedID)
		}
	})

	t.Run("current user returns bare user JSON", func(t *testing.T) {
		h := newAuthTestRouter(t, testDeps{
			actor: &user.User{
				ID:                 10,
				Name:               "Chef",
				Email:              "chef@munchdash.com",
				Role:               user.RoleKitchen,
				Status:             user.StatusActive,
				OnboardingComplete: false,
			},
		})

		rec, body := doJSON(t, h, http.MethodGet, "/api/vendor/user", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if body["email"] != "chef@munchdash.com" || body["onboarding_complete"] != false {
			t.Fatalf("unexpected user payload: %v", body)
		}
	})
}
