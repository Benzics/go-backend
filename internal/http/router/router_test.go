package router_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/munchdash/go-backend/internal/auth"
	"github.com/munchdash/go-backend/internal/customer"
	"github.com/munchdash/go-backend/internal/database"
	"github.com/munchdash/go-backend/internal/http/admin"
	"github.com/munchdash/go-backend/internal/http/router"
	"github.com/munchdash/go-backend/internal/rider"
	"github.com/munchdash/go-backend/internal/user"
)

const (
	testPassword   = "password123"
	cookieName     = "munchdash_admin_token"
	frontendOrigin = "http://localhost:3000"
)

type testApp struct {
	t      *testing.T
	server *httptest.Server
	pool   *pgxpool.Pool
	users  *user.Repository
	tokens *auth.TokenService
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()

	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping integration test")
	}

	if err := database.MigrateUp(databaseURL); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	ctx := context.Background()
	pool, err := database.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)

	if _, err := pool.Exec(ctx, `TRUNCATE users, personal_access_tokens RESTART IDENTITY CASCADE`); err != nil {
		t.Fatalf("truncate: %v", err)
	}

	users := user.NewRepository(pool)
	customers := customer.NewRepository(pool)
	riders := rider.NewRepository(pool)
	tokens := auth.NewTokenService(pool, time.Hour)
	cookie := auth.CookieConfig{Name: cookieName, Secure: true, SameSite: http.SameSiteLaxMode, MaxAge: time.Hour}

	authHandler, err := admin.NewAuthHandler(admin.AuthHandlerOptions{
		Users:      users,
		Tokens:     tokens,
		Throttle:   auth.NewLoginThrottle(5, time.Minute),
		Cookie:     cookie,
		BcryptCost: bcrypt.MinCost,
	})
	if err != nil {
		t.Fatal(err)
	}

	userHandler, err := admin.NewUserHandler(admin.UserHandlerOptions{
		Users:       users,
		CurrentUser: auth.UserFromContext,
		BcryptCost:  bcrypt.MinCost,
	})
	if err != nil {
		t.Fatal(err)
	}

	customerHandler, err := admin.NewCustomerHandler(admin.CustomerHandlerOptions{
		Customers: customers,
	})
	if err != nil {
		t.Fatal(err)
	}

	riderHandler, err := admin.NewRiderHandler(admin.RiderHandlerOptions{
		Riders: riders,
	})
	if err != nil {
		t.Fatal(err)
	}

	handler, err := router.New(router.Options{
		DB:     pool,
		Users:  users,
		Tokens: tokens,
		Admin: admin.Handlers{
			Auth:      authHandler,
			Users:     userHandler,
			Customers: customerHandler,
			Riders:    riderHandler,
		},
		AuthCookie:         cookie,
		CORSAllowedOrigins: []string{frontendOrigin},
		RequestTimeout:     10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	return &testApp{t: t, server: server, pool: pool, users: users, tokens: tokens}
}

func (a *testApp) createUser(email string, role user.Role, status user.Status) *user.User {
	a.t.Helper()

	hash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	if err != nil {
		a.t.Fatal(err)
	}

	u, err := a.users.Create(context.Background(), user.CreateParams{
		Name: "Test " + string(role), Email: email, PasswordHash: string(hash), Role: role, Status: status,
	})
	if err != nil {
		a.t.Fatalf("create user: %v", err)
	}

	return u
}

// bearerToken issues a token directly, the way a future mobile login would.
func (a *testApp) bearerToken(u *user.User) string {
	a.t.Helper()

	token, err := a.tokens.Create(context.Background(), u.ID, "test-token")
	if err != nil {
		a.t.Fatal(err)
	}

	return token
}

type request struct {
	method string
	path   string
	cookie string
	bearer string
	origin string
	body   any
}

type response struct {
	*http.Response
	body    map[string]any
	rawBody []byte
}

func (r response) authCookie() *http.Cookie {
	for _, c := range r.Cookies() {
		if c.Name == cookieName {
			return c
		}
	}

	return nil
}

func (a *testApp) do(r request) response {
	a.t.Helper()

	var reader io.Reader
	if r.body != nil {
		payload, err := json.Marshal(r.body)
		if err != nil {
			a.t.Fatal(err)
		}
		reader = bytes.NewReader(payload)
	}

	req, err := http.NewRequest(r.method, a.server.URL+r.path, reader)
	if err != nil {
		a.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if r.cookie != "" {
		req.AddCookie(&http.Cookie{Name: cookieName, Value: r.cookie})
	}
	if r.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+r.bearer)
	}
	if r.origin != "" {
		req.Header.Set("Origin", r.origin)
		req.Header.Set("Sec-Fetch-Site", "same-site")
	}

	res, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer res.Body.Close()

	rawBody, err := io.ReadAll(res.Body)
	if err != nil {
		a.t.Fatal(err)
	}

	var decoded map[string]any
	_ = json.Unmarshal(rawBody, &decoded)

	return response{Response: res, body: decoded, rawBody: rawBody}
}

func (a *testApp) post(path, cookie string, body any) response {
	a.t.Helper()
	return a.do(request{method: http.MethodPost, path: path, cookie: cookie, origin: frontendOrigin, body: body})
}

func (a *testApp) put(path, cookie string, body any) response {
	a.t.Helper()
	return a.do(request{method: http.MethodPut, path: path, cookie: cookie, origin: frontendOrigin, body: body})
}

func (a *testApp) delete(path, cookie string) response {
	a.t.Helper()
	return a.do(request{method: http.MethodDelete, path: path, cookie: cookie, origin: frontendOrigin})
}

func (a *testApp) get(path, cookie string) response {
	a.t.Helper()
	return a.do(request{method: http.MethodGet, path: path, cookie: cookie, origin: frontendOrigin})
}

// login signs in through the API and returns the auth cookie value.
func (a *testApp) login(email string) string {
	a.t.Helper()

	res := a.post("/api/admin/login", "", map[string]string{"email": email, "password": testPassword})
	if res.StatusCode != http.StatusOK {
		a.t.Fatalf("login status = %d, body = %v", res.StatusCode, res.body)
	}

	c := res.authCookie()
	if c == nil {
		a.t.Fatal("login did not set the auth cookie")
	}

	return c.Value
}

func expectStatus(t *testing.T, res response, want int) {
	t.Helper()

	if res.StatusCode != want {
		t.Fatalf("status = %d, want %d, body = %v", res.StatusCode, want, res.body)
	}
}

func expectFieldError(t *testing.T, res response, field, want string) {
	t.Helper()

	errs, _ := res.body["errors"].(map[string]any)
	messages, _ := errs[field].([]any)
	for _, m := range messages {
		if m == want {
			return
		}
	}

	t.Fatalf("expected %s error %q, got %v", field, want, res.body["errors"])
}

func expectCookieCleared(t *testing.T, res response) {
	t.Helper()

	c := res.authCookie()
	if c == nil || c.MaxAge >= 0 || c.Value != "" {
		t.Fatalf("expected the auth cookie to be cleared, got %+v", c)
	}
}

func TestAdminLogin(t *testing.T) {
	app := newTestApp(t)
	admin := app.createUser("admin@munchdash.com", user.RoleAdmin, user.StatusActive)
	app.createUser("inactive@munchdash.com", user.RoleAdmin, user.StatusInactive)
	app.createUser("customer@munchdash.com", user.RoleCustomer, user.StatusActive)

	t.Run("sets an httpOnly cookie and returns the user without a token", func(t *testing.T) {
		res := app.post("/api/admin/login", "", map[string]string{"email": "Admin@MunchDash.com", "password": testPassword})
		expectStatus(t, res, http.StatusOK)

		if _, leaked := res.body["token"]; leaked {
			t.Fatal("token must not be exposed in the response body")
		}

		u := res.body["user"].(map[string]any)
		if u["email"] != admin.Email || u["role"] != "admin" {
			t.Fatalf("unexpected user payload: %v", u)
		}
		if _, leaked := u["password"]; leaked {
			t.Fatal("password must not be serialized")
		}

		c := res.authCookie()
		if c == nil {
			t.Fatal("auth cookie not set")
		}
		if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/api" {
			t.Fatalf("unexpected cookie attributes: %+v", c)
		}
		if c.MaxAge != int(time.Hour.Seconds()) {
			t.Fatalf("cookie MaxAge = %d, want %d", c.MaxAge, int(time.Hour.Seconds()))
		}
		if _, _, ok := auth.ParsePlainTextToken(c.Value); !ok {
			t.Fatalf("cookie value %q is not a valid token", c.Value)
		}
	})

	t.Run("rejects a wrong password", func(t *testing.T) {
		res := app.post("/api/admin/login", "", map[string]string{"email": admin.Email, "password": "nope"})
		expectStatus(t, res, http.StatusUnprocessableEntity)
		expectFieldError(t, res, "email", "These credentials do not match our records.")
		if res.authCookie() != nil {
			t.Fatal("failed login must not set a cookie")
		}
	})

	t.Run("rejects an unknown email", func(t *testing.T) {
		res := app.post("/api/admin/login", "", map[string]string{"email": "ghost@munchdash.com", "password": testPassword})
		expectStatus(t, res, http.StatusUnprocessableEntity)
		expectFieldError(t, res, "email", "These credentials do not match our records.")
	})

	t.Run("rejects an inactive admin", func(t *testing.T) {
		res := app.post("/api/admin/login", "", map[string]string{"email": "inactive@munchdash.com", "password": testPassword})
		expectStatus(t, res, http.StatusUnprocessableEntity)
		expectFieldError(t, res, "email", "Your account has been deactivated. Please contact support.")
	})

	t.Run("rejects a non-admin user", func(t *testing.T) {
		res := app.post("/api/admin/login", "", map[string]string{"email": "customer@munchdash.com", "password": testPassword})
		expectStatus(t, res, http.StatusUnprocessableEntity)
		expectFieldError(t, res, "email", "These credentials do not match our records.")
	})

	t.Run("validates the payload", func(t *testing.T) {
		res := app.post("/api/admin/login", "", map[string]string{})
		expectStatus(t, res, http.StatusUnprocessableEntity)
		expectFieldError(t, res, "email", "The email field is required.")
		expectFieldError(t, res, "password", "The password field is required.")
	})
}

func TestAdminLoginThrottlesFailedAttempts(t *testing.T) {
	app := newTestApp(t)
	admin := app.createUser("admin@munchdash.com", user.RoleAdmin, user.StatusActive)

	for range 5 {
		app.post("/api/admin/login", "", map[string]string{"email": admin.Email, "password": "wrong"})
	}

	res := app.post("/api/admin/login", "", map[string]string{"email": admin.Email, "password": testPassword})
	expectStatus(t, res, http.StatusUnprocessableEntity)

	message, _ := res.body["message"].(string)
	if !strings.HasPrefix(message, "Too many login attempts") {
		t.Fatalf("expected throttle message, got %q", message)
	}
}

func TestCrossOriginProtection(t *testing.T) {
	app := newTestApp(t)
	admin := app.createUser("admin@munchdash.com", user.RoleAdmin, user.StatusActive)
	session := app.login(admin.Email)
	credentials := map[string]string{"email": admin.Email, "password": testPassword}

	t.Run("rejects a state-changing request from an untrusted site", func(t *testing.T) {
		res := app.do(request{method: http.MethodPost, path: "/api/admin/logout", cookie: session, origin: "https://evil.example"})
		expectStatus(t, res, http.StatusForbidden)

		// The session must survive the rejected request.
		expectStatus(t, app.get("/api/admin/user", session), http.StatusOK)
	})

	t.Run("rejects a cross-site login attempt", func(t *testing.T) {
		res := app.do(request{method: http.MethodPost, path: "/api/admin/login", origin: "https://evil.example", body: credentials})
		expectStatus(t, res, http.StatusForbidden)
	})

	t.Run("allows the trusted frontend origin", func(t *testing.T) {
		res := app.do(request{method: http.MethodPost, path: "/api/admin/login", origin: frontendOrigin, body: credentials})
		expectStatus(t, res, http.StatusOK)
	})

	t.Run("allows non-browser clients", func(t *testing.T) {
		res := app.do(request{method: http.MethodPost, path: "/api/admin/login", body: credentials})
		expectStatus(t, res, http.StatusOK)
	})
}

func TestAdminLogout(t *testing.T) {
	app := newTestApp(t)
	admin := app.createUser("admin@munchdash.com", user.RoleAdmin, user.StatusActive)

	t.Run("requires a session", func(t *testing.T) {
		expectStatus(t, app.post("/api/admin/logout", "", nil), http.StatusUnauthorized)
	})

	t.Run("clears a stale cookie", func(t *testing.T) {
		res := app.post("/api/admin/logout", "999|not-a-real-token", nil)
		expectStatus(t, res, http.StatusUnauthorized)
		expectCookieCleared(t, res)
	})

	t.Run("revokes the current session and clears the cookie", func(t *testing.T) {
		session := app.login(admin.Email)
		other := app.login(admin.Email)

		res := app.post("/api/admin/logout", session, nil)
		expectStatus(t, res, http.StatusNoContent)
		expectCookieCleared(t, res)

		expectStatus(t, app.get("/api/admin/user", session), http.StatusUnauthorized)
		expectStatus(t, app.get("/api/admin/user", other), http.StatusOK)
	})

	t.Run("works for a deactivated admin", func(t *testing.T) {
		session := app.login(admin.Email)
		if _, err := app.pool.Exec(context.Background(), `UPDATE users SET status = 'inactive' WHERE id = $1`, admin.ID); err != nil {
			t.Fatal(err)
		}

		res := app.post("/api/admin/logout", session, nil)
		expectStatus(t, res, http.StatusNoContent)
		expectCookieCleared(t, res)
	})
}

func TestAdminCurrentUser(t *testing.T) {
	app := newTestApp(t)
	admin := app.createUser("admin@munchdash.com", user.RoleAdmin, user.StatusActive)
	rider := app.createUser("rider@munchdash.com", user.RoleRider, user.StatusActive)
	session := app.login(admin.Email)

	t.Run("returns the authenticated admin from the cookie", func(t *testing.T) {
		res := app.get("/api/admin/user", session)
		expectStatus(t, res, http.StatusOK)

		if res.body["email"] != admin.Email || res.body["role"] != "admin" || res.body["id"] != float64(admin.ID) {
			t.Fatalf("unexpected user payload: %v", res.body)
		}
		if _, leaked := res.body["password"]; leaked {
			t.Fatal("password must not be serialized")
		}
	})

	t.Run("accepts a bearer token from non-browser clients", func(t *testing.T) {
		res := app.do(request{method: http.MethodGet, path: "/api/admin/user", bearer: app.bearerToken(admin)})
		expectStatus(t, res, http.StatusOK)
	})

	t.Run("requires a session", func(t *testing.T) {
		expectStatus(t, app.get("/api/admin/user", ""), http.StatusUnauthorized)
	})

	t.Run("forbids non-admin users", func(t *testing.T) {
		res := app.do(request{method: http.MethodGet, path: "/api/admin/user", bearer: app.bearerToken(rider)})
		expectStatus(t, res, http.StatusForbidden)
	})

	t.Run("forbids an admin deactivated after login", func(t *testing.T) {
		other := app.createUser("other@munchdash.com", user.RoleAdmin, user.StatusActive)
		otherSession := app.login(other.Email)

		if _, err := app.pool.Exec(context.Background(), `UPDATE users SET status = 'inactive' WHERE id = $1`, other.ID); err != nil {
			t.Fatal(err)
		}

		expectStatus(t, app.get("/api/admin/user", otherSession), http.StatusForbidden)
	})

	t.Run("rejects an expired token and clears the cookie", func(t *testing.T) {
		expiring := app.login(admin.Email)
		id, _, _ := auth.ParsePlainTextToken(expiring)
		if _, err := app.pool.Exec(context.Background(), `UPDATE personal_access_tokens SET expires_at = NOW() - INTERVAL '1 minute' WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}

		res := app.get("/api/admin/user", expiring)
		expectStatus(t, res, http.StatusUnauthorized)
		expectCookieCleared(t, res)
	})
}

func TestAdminRegister(t *testing.T) {
	app := newTestApp(t)
	admin := app.createUser("admin@munchdash.com", user.RoleAdmin, user.StatusActive)
	kitchen := app.createUser("kitchen@munchdash.com", user.RoleKitchen, user.StatusActive)

	newAdmin := map[string]string{
		"name":                  "New Admin",
		"email":                 "New.Admin@MunchDash.com",
		"password":              testPassword,
		"password_confirmation": testPassword,
	}

	t.Run("requires a session", func(t *testing.T) {
		expectStatus(t, app.post("/api/admin/register", "", newAdmin), http.StatusUnauthorized)
	})

	t.Run("forbids non-admin users", func(t *testing.T) {
		res := app.do(request{method: http.MethodPost, path: "/api/admin/register", bearer: app.bearerToken(kitchen), body: newAdmin})
		expectStatus(t, res, http.StatusForbidden)
	})

	session := app.login(admin.Email)

	t.Run("creates an admin without switching the session", func(t *testing.T) {
		res := app.post("/api/admin/register", session, newAdmin)
		expectStatus(t, res, http.StatusCreated)

		u := res.body["user"].(map[string]any)
		if u["email"] != "new.admin@munchdash.com" || u["role"] != "admin" || u["status"] != "active" {
			t.Fatalf("unexpected user payload: %v", u)
		}
		if res.authCookie() != nil {
			t.Fatal("register must not change the caller's auth cookie")
		}

		app.login("new.admin@munchdash.com")
	})

	t.Run("rejects a duplicate email", func(t *testing.T) {
		res := app.post("/api/admin/register", session, newAdmin)
		expectStatus(t, res, http.StatusUnprocessableEntity)
		expectFieldError(t, res, "email", "The email has already been taken.")
	})

	t.Run("rejects a mismatched confirmation", func(t *testing.T) {
		res := app.post("/api/admin/register", session, map[string]string{
			"name":                  "Another",
			"email":                 "another@munchdash.com",
			"password":              "secret123",
			"password_confirmation": "different",
		})
		expectStatus(t, res, http.StatusUnprocessableEntity)
		expectFieldError(t, res, "password", "The password field confirmation does not match.")
	})

	t.Run("rejects a short password", func(t *testing.T) {
		res := app.post("/api/admin/register", session, map[string]string{
			"name":                  "Another",
			"email":                 "another@munchdash.com",
			"password":              "123",
			"password_confirmation": "123",
		})
		expectStatus(t, res, http.StatusUnprocessableEntity)
		expectFieldError(t, res, "password", "The password field must be at least 6 characters.")
	})
}

func TestHealth(t *testing.T) {
	app := newTestApp(t)
	expectStatus(t, app.get("/health", ""), http.StatusOK)
}

func TestAdminUsersRoutesMatchWithoutTrailingSlash(t *testing.T) {
	authHandler, err := admin.NewAuthHandler(admin.AuthHandlerOptions{BcryptCost: bcrypt.MinCost})
	if err != nil {
		t.Fatal(err)
	}
	userHandler, err := admin.NewUserHandler(admin.UserHandlerOptions{
		Users:       user.NewRepository(nil),
		CurrentUser: auth.UserFromContext,
		BcryptCost:  bcrypt.MinCost,
	})
	if err != nil {
		t.Fatal(err)
	}
	customerHandler, err := admin.NewCustomerHandler(admin.CustomerHandlerOptions{
		Customers: customer.NewRepository(nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	riderHandler, err := admin.NewRiderHandler(admin.RiderHandlerOptions{
		Riders: rider.NewRepository(nil),
	})
	if err != nil {
		t.Fatal(err)
	}

	h, err := router.New(router.Options{
		Admin: admin.Handlers{
			Auth:      authHandler,
			Users:     userHandler,
			Customers: customerHandler,
			Riders:    riderHandler,
		},
		AuthCookie:         auth.CookieConfig{Name: cookieName},
		CORSAllowedOrigins: []string{frontendOrigin},
		RequestTimeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		method string
		target string
	}{
		{http.MethodGet, "/api/admin/users?page=1&per_page=20"},
		{http.MethodGet, "/api/admin/users/?page=1&per_page=20"},
		{http.MethodPost, "/api/admin/users/add"},
		{http.MethodGet, "/api/admin/users/search?q=ada"},
		{http.MethodPut, "/api/admin/users/1"},
		{http.MethodDelete, "/api/admin/users/1"},
		{http.MethodGet, "/api/admin/customers?page=1&per_page=10"},
		{http.MethodGet, "/api/admin/customers/?page=1&per_page=10"},
		{http.MethodGet, "/api/admin/customers/1"},
		{http.MethodGet, "/api/admin/customers/1/orders?page=1&per_page=15"},
		{http.MethodGet, "/api/admin/customers/1/addresses"},
		{http.MethodPost, "/api/admin/customers/1/addresses"},
		{http.MethodPut, "/api/admin/customers/1/addresses/2"},
		{http.MethodDelete, "/api/admin/customers/1/addresses/2"},
		{http.MethodPost, "/api/admin/customers/1/activate"},
		{http.MethodPost, "/api/admin/customers/1/deactivate"},
		{http.MethodGet, "/api/admin/riders?page=1&per_page=10"},
		{http.MethodGet, "/api/admin/riders/?page=1&per_page=10"},
		{http.MethodGet, "/api/admin/riders/1"},
		{http.MethodGet, "/api/admin/riders/1/orders?page=1&per_page=15"},
		{http.MethodPost, "/api/admin/riders/1/activate"},
		{http.MethodPost, "/api/admin/riders/1/deactivate"},
		{http.MethodPut, "/api/admin/riders/1/delivery-status"},
	}

	for _, tt := range tests {
		t.Run(tt.method+" "+tt.target, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.target, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			// Auth middleware should intercept all matched routes with 401, never 404.
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401 (route did not match!), body = %s", rec.Code, rec.Body.String())
			}
		})
	}

	t.Run("unknown route returns 404", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/admin/does-not-exist", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404, body = %s", rec.Code, rec.Body.String())
		}
	})
}

func TestAdminUsersCRUDAndSearch(t *testing.T) {
	app := newTestApp(t)
	admin := app.createUser("admin@munchdash.com", user.RoleAdmin, user.StatusActive)
	rider := app.createUser("rider@munchdash.com", user.RoleRider, user.StatusActive)
	session := app.login(admin.Email)

	t.Run("requires admin auth across user endpoints", func(t *testing.T) {
		expectStatus(t, app.get("/api/admin/users", ""), http.StatusUnauthorized)
		expectStatus(t, app.post("/api/admin/users/add", "", map[string]any{}), http.StatusUnauthorized)
		expectStatus(t, app.get("/api/admin/users/search?q=admin", ""), http.StatusUnauthorized)
		expectStatus(t, app.put(fmt.Sprintf("/api/admin/users/%d", rider.ID), "", map[string]any{}), http.StatusUnauthorized)
		expectStatus(t, app.delete(fmt.Sprintf("/api/admin/users/%d", rider.ID), ""), http.StatusUnauthorized)

		riderToken := app.bearerToken(rider)
		expectStatus(t, app.do(request{method: http.MethodGet, path: "/api/admin/users", bearer: riderToken}), http.StatusForbidden)
	})

	var createdID int64

	t.Run("adds a user and returns 201 bare user JSON", func(t *testing.T) {
		res := app.post("/api/admin/users/add", session, map[string]any{
			"name":     "Zara Kitchen",
			"email":    "Zara@MunchDash.com",
			"password": testPassword,
			"role":     "kitchen",
		})
		expectStatus(t, res, http.StatusCreated)

		if res.body["email"] != "zara@munchdash.com" || res.body["role"] != "kitchen" || res.body["status"] != "active" {
			t.Fatalf("unexpected user payload: %v", res.body)
		}
		if _, leaked := res.body["password"]; leaked {
			t.Fatal("password must not be serialized")
		}
		createdID = int64(res.body["id"].(float64))
	})

	t.Run("rejects duplicate email when adding user", func(t *testing.T) {
		res := app.post("/api/admin/users/add", session, map[string]any{
			"name":     "Another Zara",
			"email":    "zara@munchdash.com",
			"password": testPassword,
			"role":     "customer",
		})
		expectStatus(t, res, http.StatusUnprocessableEntity)
		expectFieldError(t, res, "email", "The email has already been taken.")
	})

	t.Run("lists users with pagination, sorting, and search", func(t *testing.T) {
		res := app.get("/api/admin/users?page=1&per_page=2&sort=email:asc", session)
		expectStatus(t, res, http.StatusOK)

		if res.body["total"] != float64(3) || res.body["per_page"] != float64(2) || res.body["last_page"] != float64(2) {
			t.Fatalf("unexpected pagination metadata: %v", res.body)
		}
		data := res.body["data"].([]any)
		if len(data) != 2 {
			t.Fatalf("expected 2 users on page 1, got %d", len(data))
		}
		first := data[0].(map[string]any)
		if first["email"] != "admin@munchdash.com" {
			t.Fatalf("expected sorted first user to be admin@munchdash.com, got %v", first["email"])
		}

		filtered := app.get("/api/admin/users?search=zara", session)
		expectStatus(t, filtered, http.StatusOK)
		if filtered.body["total"] != float64(1) {
			t.Fatalf("expected 1 filtered user, got %v", filtered.body["total"])
		}
	})

	t.Run("updates user with empty password leaving password intact", func(t *testing.T) {
		res := app.put(fmt.Sprintf("/api/admin/users/%d", createdID), session, map[string]any{
			"name":     "Zara Updated",
			"password": "",
			"role":     "admin",
		})
		expectStatus(t, res, http.StatusOK)
		if res.body["name"] != "Zara Updated" || res.body["role"] != "admin" {
			t.Fatalf("unexpected updated user: %v", res.body)
		}

		// Original password should still work after promoting to admin.
		app.login("zara@munchdash.com")
	})

	t.Run("searches users and returns only id, name, and email", func(t *testing.T) {
		empty := app.get("/api/admin/users/search", session)
		expectStatus(t, empty, http.StatusOK)
		if strings.TrimSpace(string(empty.rawBody)) != "[]" {
			t.Fatalf("expected [], got %s", string(empty.rawBody))
		}

		res := app.get("/api/admin/users/search?q=zara", session)
		expectStatus(t, res, http.StatusOK)

		var items []map[string]any
		if err := json.Unmarshal(res.rawBody, &items); err != nil {
			t.Fatal(err)
		}
		if len(items) != 1 || len(items[0]) != 3 || items[0]["email"] != "zara@munchdash.com" {
			t.Fatalf("unexpected search results: %v", items)
		}
	})

	t.Run("prevents self-deletion and deletes other users along with their tokens", func(t *testing.T) {
		selfRes := app.delete(fmt.Sprintf("/api/admin/users/%d", admin.ID), session)
		expectStatus(t, selfRes, http.StatusForbidden)
		if selfRes.body["message"] != "You cannot delete your own account." {
			t.Fatalf("unexpected message: %v", selfRes.body)
		}

		targetSession := app.login("zara@munchdash.com")
		delRes := app.delete(fmt.Sprintf("/api/admin/users/%d", createdID), session)
		expectStatus(t, delRes, http.StatusNoContent)

		// Deleted user's session must no longer authenticate.
		expectStatus(t, app.get("/api/admin/user", targetSession), http.StatusUnauthorized)

		// Deleting again returns 404.
		expectStatus(t, app.delete(fmt.Sprintf("/api/admin/users/%d", createdID), session), http.StatusNotFound)
	})
}

func TestAdminCustomersEndpoints(t *testing.T) {
	app := newTestApp(t)
	ctx := context.Background()

	admin := app.createUser("admin@munchdash.com", user.RoleAdmin, user.StatusActive)
	rider := app.createUser("rider@munchdash.com", user.RoleRider, user.StatusActive)
	kitchenOwner := app.createUser("kitchen@munchdash.com", user.RoleKitchen, user.StatusActive)
	custA := app.createUser("alice@munchdash.com", user.RoleCustomer, user.StatusActive)
	custB := app.createUser("bob@munchdash.com", user.RoleCustomer, user.StatusActive)
	session := app.login(admin.Email)

	t.Run("requires admin auth across customer endpoints", func(t *testing.T) {
		expectStatus(t, app.get("/api/admin/customers", ""), http.StatusUnauthorized)
		expectStatus(t, app.get(fmt.Sprintf("/api/admin/customers/%d", custA.ID), ""), http.StatusUnauthorized)
		expectStatus(t, app.post(fmt.Sprintf("/api/admin/customers/%d/deactivate", custA.ID), "", nil), http.StatusUnauthorized)

		riderToken := app.bearerToken(rider)
		expectStatus(t, app.do(request{method: http.MethodGet, path: "/api/admin/customers", bearer: riderToken}), http.StatusForbidden)
	})

	t.Run("lists only customers with search, sort, and pagination", func(t *testing.T) {
		res := app.get("/api/admin/customers?page=1&per_page=10&sort=email:asc", session)
		expectStatus(t, res, http.StatusOK)

		if res.body["total"] != float64(2) {
			t.Fatalf("expected 2 customers only, got total=%v", res.body["total"])
		}
		data := res.body["data"].([]any)
		first := data[0].(map[string]any)
		if first["email"] != "alice@munchdash.com" {
			t.Fatalf("expected alice first, got %v", first["email"])
		}

		filtered := app.get("/api/admin/customers?search=bob", session)
		expectStatus(t, filtered, http.StatusOK)
		if filtered.body["total"] != float64(1) {
			t.Fatalf("expected 1 filtered customer, got %v", filtered.body["total"])
		}
	})

	t.Run("views customer and rejects non-customer with 404", func(t *testing.T) {
		res := app.get(fmt.Sprintf("/api/admin/customers/%d", custA.ID), session)
		expectStatus(t, res, http.StatusOK)
		if res.body["success"] != true || res.body["message"] != "Customer retrieved successfully" {
			t.Fatalf("unexpected view envelope: %v", res.body)
		}
		u := res.body["data"].(map[string]any)
		if u["email"] != custA.Email {
			t.Fatalf("unexpected customer data: %v", u)
		}

		nonCustomer := app.get(fmt.Sprintf("/api/admin/customers/%d", rider.ID), session)
		expectStatus(t, nonCustomer, http.StatusNotFound)
		if nonCustomer.body["success"] != false || nonCustomer.body["message"] != "User is not a customer" {
			t.Fatalf("unexpected non-customer error: %v", nonCustomer.body)
		}
	})

	t.Run("deactivates customer, revokes tokens, and reactivates customer", func(t *testing.T) {
		customerToken := app.bearerToken(custA)

		deact := app.post(fmt.Sprintf("/api/admin/customers/%d/deactivate", custA.ID), session, nil)
		expectStatus(t, deact, http.StatusOK)
		if deact.body["success"] != true || deact.body["message"] != "Customer deactivated successfully" {
			t.Fatalf("unexpected deactivate body: %v", deact.body)
		}
		if deact.body["data"].(map[string]any)["status"] != "inactive" {
			t.Fatalf("expected inactive status, got %v", deact.body["data"])
		}

		// Token must have been revoked from personal_access_tokens.
		if _, err := app.tokens.Resolve(ctx, customerToken); err == nil {
			t.Fatal("expected customer token to be revoked on deactivate")
		}

		act := app.post(fmt.Sprintf("/api/admin/customers/%d/activate", custA.ID), session, nil)
		expectStatus(t, act, http.StatusOK)
		if act.body["success"] != true || act.body["message"] != "Customer activated successfully" {
			t.Fatalf("unexpected activate body: %v", act.body)
		}
		if act.body["data"].(map[string]any)["status"] != "active" {
			t.Fatalf("expected active status, got %v", act.body["data"])
		}
	})

	t.Run("manages customer addresses with default toggling and ownership checks", func(t *testing.T) {
		firstRes := app.post(fmt.Sprintf("/api/admin/customers/%d/addresses", custA.ID), session, map[string]any{
			"label":      "Home",
			"address":    "10 Allen Ave",
			"city":       "Ikeja",
			"state":      "Lagos",
			"latitude":   6.6018,
			"longitude":  3.3515,
			"is_default": true,
		})
		expectStatus(t, firstRes, http.StatusCreated)
		firstAddr := firstRes.body["data"].(map[string]any)
		firstAddrID := int64(firstAddr["id"].(float64))
		if firstAddr["is_default"] != true || firstAddr["latitude"] != "6.60180000" {
			t.Fatalf("unexpected first address: %v", firstAddr)
		}

		secondRes := app.post(fmt.Sprintf("/api/admin/customers/%d/addresses", custA.ID), session, map[string]any{
			"label":      "Office",
			"address":    "22 Broad St",
			"city":       "Lagos Island",
			"state":      "Lagos",
			"is_default": true,
		})
		expectStatus(t, secondRes, http.StatusCreated)
		secondAddrID := int64(secondRes.body["data"].(map[string]any)["id"].(float64))

		// Listing orders default first and previous default must have been cleared.
		listRes := app.get(fmt.Sprintf("/api/admin/customers/%d/addresses", custA.ID), session)
		expectStatus(t, listRes, http.StatusOK)
		addrs := listRes.body["data"].([]any)
		if len(addrs) != 2 {
			t.Fatalf("expected 2 addresses, got %d", len(addrs))
		}
		if int64(addrs[0].(map[string]any)["id"].(float64)) != secondAddrID || addrs[0].(map[string]any)["is_default"] != true {
			t.Fatalf("expected second address to be default first, got %v", addrs[0])
		}
		if addrs[1].(map[string]any)["is_default"] != false {
			t.Fatalf("expected first address is_default to be unset, got %v", addrs[1])
		}

		// Cross-customer update/delete must return 404 Address not found.
		wrongOwnerPut := app.put(fmt.Sprintf("/api/admin/customers/%d/addresses/%d", custB.ID, firstAddrID), session, map[string]any{
			"city": "Abuja",
		})
		expectStatus(t, wrongOwnerPut, http.StatusNotFound)
		if wrongOwnerPut.body["message"] != "Address not found" {
			t.Fatalf("unexpected wrong owner message: %v", wrongOwnerPut.body)
		}

		// Partial update clears nullable label with explicit null and sets firstAddr back as default.
		updRes := app.put(fmt.Sprintf("/api/admin/customers/%d/addresses/%d", custA.ID, firstAddrID), session, map[string]any{
			"label":      nil,
			"is_default": true,
		})
		expectStatus(t, updRes, http.StatusOK)
		updData := updRes.body["data"].(map[string]any)
		if updData["label"] != nil || updData["is_default"] != true || updData["city"] != "Ikeja" {
			t.Fatalf("unexpected updated address: %v", updData)
		}

		delRes := app.delete(fmt.Sprintf("/api/admin/customers/%d/addresses/%d", custA.ID, secondAddrID), session)
		expectStatus(t, delRes, http.StatusOK)
		if delRes.body["success"] != true || delRes.body["message"] != "Address deleted successfully" {
			t.Fatalf("unexpected delete response: %v", delRes.body)
		}
	})

	t.Run("lists customer orders with eager-loaded relations and sorting", func(t *testing.T) {
		var kitchenID, productID, order1ID, order2ID int64
		if err := app.pool.QueryRow(ctx, `
			INSERT INTO kitchens (user_id, name, slug, address, city, state)
			VALUES ($1, 'Mama Put', 'mama-put', '5 Market Rd', 'Lagos', 'Lagos')
			RETURNING id`, kitchenOwner.ID,
		).Scan(&kitchenID); err != nil {
			t.Fatalf("seed kitchen: %v", err)
		}
		if err := app.pool.QueryRow(ctx, `
			INSERT INTO products (kitchen_id, name, slug, price)
			VALUES ($1, 'Jollof Rice', 'jollof-rice', 2500.00)
			RETURNING id`, kitchenID,
		).Scan(&productID); err != nil {
			t.Fatalf("seed product: %v", err)
		}
		if err := app.pool.QueryRow(ctx, `
			INSERT INTO orders (order_number, status, customer_id, kitchen_id, rider_id, subtotal, total_amount, order_placed_at)
			VALUES ('ORD-100', 'delivered', $1, $2, $3, 5000.00, 5500.00, NOW() - INTERVAL '2 hours')
			RETURNING id`, custA.ID, kitchenID, rider.ID,
		).Scan(&order1ID); err != nil {
			t.Fatalf("seed order 1: %v", err)
		}
		if err := app.pool.QueryRow(ctx, `
			INSERT INTO orders (order_number, status, customer_id, kitchen_id, subtotal, total_amount, order_placed_at)
			VALUES ('ORD-200', 'pending', $1, $2, 2500.00, 3000.00, NOW() - INTERVAL '1 hour')
			RETURNING id`, custA.ID, kitchenID,
		).Scan(&order2ID); err != nil {
			t.Fatalf("seed order 2: %v", err)
		}
		if _, err := app.pool.Exec(ctx, `
			INSERT INTO order_items (order_id, product_id, product_name, unit_price, quantity, total_price)
			VALUES ($1, $2, 'Jollof Rice', 2500.00, 2, 5000.00)`, order1ID, productID,
		); err != nil {
			t.Fatalf("seed order item: %v", err)
		}
		if _, err := app.pool.Exec(ctx, `
			INSERT INTO order_delivery_infos (order_id, customer_name, customer_email, delivery_address, delivery_city, delivery_state)
			VALUES ($1, 'Alice', 'alice@munchdash.com', '10 Allen Ave', 'Ikeja', 'Lagos')`, order1ID,
		); err != nil {
			t.Fatalf("seed delivery info: %v", err)
		}
		if _, err := app.pool.Exec(ctx, `
			INSERT INTO order_payment_infos (order_id, payment_method, payment_status, delivery_fee)
			VALUES ($1, 'card', 'paid', 500.00)`, order1ID,
		); err != nil {
			t.Fatalf("seed payment info: %v", err)
		}

		res := app.get(fmt.Sprintf("/api/admin/customers/%d/orders?page=1&per_page=15&sort=total_amount:desc", custA.ID), session)
		expectStatus(t, res, http.StatusOK)

		if res.body["total"] != float64(2) || res.body["per_page"] != float64(15) {
			t.Fatalf("unexpected orders pagination: %v", res.body)
		}
		items := res.body["data"].([]any)
		first := items[0].(map[string]any)
		if first["order_number"] != "ORD-100" || first["total_amount"] != "5500.00" {
			t.Fatalf("unexpected first order: %v", first)
		}
		if first["kitchen"].(map[string]any)["slug"] != "mama-put" {
			t.Fatalf("expected kitchen relation, got %v", first["kitchen"])
		}
		if first["rider"].(map[string]any)["email"] != rider.Email {
			t.Fatalf("expected rider relation, got %v", first["rider"])
		}
		orderItems := first["order_items"].([]any)
		if len(orderItems) != 1 || orderItems[0].(map[string]any)["product"].(map[string]any)["price"] != "2500.00" {
			t.Fatalf("expected order_items with product relation, got %v", orderItems)
		}
		if first["delivery_info"].(map[string]any)["delivery_city"] != "Ikeja" {
			t.Fatalf("expected delivery_info relation, got %v", first["delivery_info"])
		}
		if first["payment_info"].(map[string]any)["payment_status"] != "paid" {
			t.Fatalf("expected payment_info relation, got %v", first["payment_info"])
		}

		second := items[1].(map[string]any)
		if second["order_number"] != "ORD-200" || second["rider"] != nil || len(second["order_items"].([]any)) != 0 {
			t.Fatalf("unexpected second order: %v", second)
		}
		_ = order2ID
	})
}

func TestAdminRidersEndpoints(t *testing.T) {
	app := newTestApp(t)
	ctx := context.Background()

	admin := app.createUser("admin@munchdash.com", user.RoleAdmin, user.StatusActive)
	customerUser := app.createUser("alice@munchdash.com", user.RoleCustomer, user.StatusActive)
	kitchenOwner := app.createUser("kitchen@munchdash.com", user.RoleKitchen, user.StatusActive)
	riderA := app.createUser("chidi@munchdash.com", user.RoleRider, user.StatusActive)
	riderB := app.createUser("tunde@munchdash.com", user.RoleRider, user.StatusActive)
	session := app.login(admin.Email)

	t.Run("requires admin auth across rider endpoints", func(t *testing.T) {
		expectStatus(t, app.get("/api/admin/riders", ""), http.StatusUnauthorized)
		expectStatus(t, app.get(fmt.Sprintf("/api/admin/riders/%d", riderA.ID), ""), http.StatusUnauthorized)
		expectStatus(t, app.post(fmt.Sprintf("/api/admin/riders/%d/deactivate", riderA.ID), "", nil), http.StatusUnauthorized)
		expectStatus(t, app.put(fmt.Sprintf("/api/admin/riders/%d/delivery-status", riderA.ID), "", map[string]any{"delivery_status": "online"}), http.StatusUnauthorized)

		customerToken := app.bearerToken(customerUser)
		expectStatus(t, app.do(request{method: http.MethodGet, path: "/api/admin/riders", bearer: customerToken}), http.StatusForbidden)
	})

	t.Run("lists only riders with search, sort, and pagination", func(t *testing.T) {
		res := app.get("/api/admin/riders?page=1&per_page=10&sort=email:asc", session)
		expectStatus(t, res, http.StatusOK)

		if res.body["total"] != float64(2) {
			t.Fatalf("expected 2 riders only, got total=%v", res.body["total"])
		}
		data := res.body["data"].([]any)
		first := data[0].(map[string]any)
		if first["email"] != "chidi@munchdash.com" {
			t.Fatalf("expected chidi first, got %v", first["email"])
		}

		filtered := app.get("/api/admin/riders?search=tunde", session)
		expectStatus(t, filtered, http.StatusOK)
		if filtered.body["total"] != float64(1) {
			t.Fatalf("expected 1 filtered rider, got %v", filtered.body["total"])
		}
	})

	t.Run("views rider and rejects non-rider with 404", func(t *testing.T) {
		res := app.get(fmt.Sprintf("/api/admin/riders/%d", riderA.ID), session)
		expectStatus(t, res, http.StatusOK)
		if res.body["success"] != true || res.body["message"] != "Rider retrieved successfully" {
			t.Fatalf("unexpected view envelope: %v", res.body)
		}
		u := res.body["data"].(map[string]any)
		if u["email"] != riderA.Email {
			t.Fatalf("unexpected rider data: %v", u)
		}

		nonRider := app.get(fmt.Sprintf("/api/admin/riders/%d", customerUser.ID), session)
		expectStatus(t, nonRider, http.StatusNotFound)
		if nonRider.body["success"] != false || nonRider.body["message"] != "User is not a rider" {
			t.Fatalf("unexpected non-rider error: %v", nonRider.body)
		}
	})

	t.Run("deactivates rider, revokes tokens, and reactivates rider", func(t *testing.T) {
		riderToken := app.bearerToken(riderA)

		deact := app.post(fmt.Sprintf("/api/admin/riders/%d/deactivate", riderA.ID), session, nil)
		expectStatus(t, deact, http.StatusOK)
		if deact.body["success"] != true || deact.body["message"] != "Rider deactivated successfully" {
			t.Fatalf("unexpected deactivate body: %v", deact.body)
		}
		if deact.body["data"].(map[string]any)["status"] != "inactive" {
			t.Fatalf("expected inactive status, got %v", deact.body["data"])
		}

		if _, err := app.tokens.Resolve(ctx, riderToken); err == nil {
			t.Fatal("expected rider token to be revoked on deactivate")
		}

		act := app.post(fmt.Sprintf("/api/admin/riders/%d/activate", riderA.ID), session, nil)
		expectStatus(t, act, http.StatusOK)
		if act.body["success"] != true || act.body["message"] != "Rider activated successfully" {
			t.Fatalf("unexpected activate body: %v", act.body)
		}
		if act.body["data"].(map[string]any)["status"] != "active" {
			t.Fatalf("expected active status, got %v", act.body["data"])
		}
	})

	t.Run("updates rider delivery status and validates input", func(t *testing.T) {
		upd := app.put(fmt.Sprintf("/api/admin/riders/%d/delivery-status", riderA.ID), session, map[string]any{
			"delivery_status": "online",
		})
		expectStatus(t, upd, http.StatusOK)
		if upd.body["success"] != true || upd.body["message"] != "Rider delivery status updated successfully" {
			t.Fatalf("unexpected delivery status response: %v", upd.body)
		}
		if upd.body["data"].(map[string]any)["delivery_status"] != "online" {
			t.Fatalf("expected delivery_status=online, got %v", upd.body["data"])
		}

		invalid := app.put(fmt.Sprintf("/api/admin/riders/%d/delivery-status", riderA.ID), session, map[string]any{
			"delivery_status": "away",
		})
		expectStatus(t, invalid, http.StatusUnprocessableEntity)
		expectFieldError(t, invalid, "delivery_status", "The selected delivery status is invalid.")

		nonRider := app.put(fmt.Sprintf("/api/admin/riders/%d/delivery-status", customerUser.ID), session, map[string]any{
			"delivery_status": "offline",
		})
		expectStatus(t, nonRider, http.StatusNotFound)
		if nonRider.body["message"] != "User is not a rider" {
			t.Fatalf("unexpected non-rider error: %v", nonRider.body)
		}
	})

	t.Run("lists rider orders with eager-loaded relations and sorting", func(t *testing.T) {
		var kitchenID, productID, order1ID, order2ID int64
		if err := app.pool.QueryRow(ctx, `
			INSERT INTO kitchens (user_id, name, slug, address, city, state)
			VALUES ($1, 'Suya Spot', 'suya-spot', '8 Marina Rd', 'Lagos', 'Lagos')
			RETURNING id`, kitchenOwner.ID,
		).Scan(&kitchenID); err != nil {
			t.Fatalf("seed kitchen: %v", err)
		}
		if err := app.pool.QueryRow(ctx, `
			INSERT INTO products (kitchen_id, name, slug, price)
			VALUES ($1, 'Beef Suya', 'beef-suya', 3000.00)
			RETURNING id`, kitchenID,
		).Scan(&productID); err != nil {
			t.Fatalf("seed product: %v", err)
		}
		if err := app.pool.QueryRow(ctx, `
			INSERT INTO orders (order_number, status, customer_id, kitchen_id, rider_id, subtotal, total_amount, order_placed_at, delivered_at)
			VALUES ('ORD-R1', 'delivered', $1, $2, $3, 6000.00, 6500.00, NOW() - INTERVAL '3 hours', NOW() - INTERVAL '2 hours')
			RETURNING id`, customerUser.ID, kitchenID, riderA.ID,
		).Scan(&order1ID); err != nil {
			t.Fatalf("seed order 1: %v", err)
		}
		if err := app.pool.QueryRow(ctx, `
			INSERT INTO orders (order_number, status, customer_id, kitchen_id, rider_id, subtotal, total_amount, order_placed_at, delivered_at)
			VALUES ('ORD-R2', 'delivered', $1, $2, $3, 3000.00, 3500.00, NOW() - INTERVAL '2 hours', NOW() - INTERVAL '1 hour')
			RETURNING id`, customerUser.ID, kitchenID, riderA.ID,
		).Scan(&order2ID); err != nil {
			t.Fatalf("seed order 2: %v", err)
		}
		// Order assigned to another rider should not appear in riderA's orders.
		if _, err := app.pool.Exec(ctx, `
			INSERT INTO orders (order_number, status, customer_id, kitchen_id, rider_id, subtotal, total_amount, order_placed_at)
			VALUES ('ORD-R3', 'pending', $1, $2, $3, 1500.00, 2000.00, NOW() - INTERVAL '30 minutes')`,
			customerUser.ID, kitchenID, riderB.ID,
		); err != nil {
			t.Fatalf("seed order 3: %v", err)
		}
		if _, err := app.pool.Exec(ctx, `
			INSERT INTO order_items (order_id, product_id, product_name, unit_price, quantity, total_price)
			VALUES ($1, $2, 'Beef Suya', 3000.00, 2, 6000.00)`, order1ID, productID,
		); err != nil {
			t.Fatalf("seed order item: %v", err)
		}
		if _, err := app.pool.Exec(ctx, `
			INSERT INTO order_delivery_infos (order_id, customer_name, customer_email, delivery_address, delivery_city, delivery_state)
			VALUES ($1, 'Alice', 'alice@munchdash.com', '10 Allen Ave', 'Ikeja', 'Lagos')`, order1ID,
		); err != nil {
			t.Fatalf("seed delivery info: %v", err)
		}
		if _, err := app.pool.Exec(ctx, `
			INSERT INTO order_payment_infos (order_id, payment_method, payment_status, delivery_fee)
			VALUES ($1, 'card', 'paid', 500.00)`, order1ID,
		); err != nil {
			t.Fatalf("seed payment info: %v", err)
		}

		res := app.get(fmt.Sprintf("/api/admin/riders/%d/orders?page=1&per_page=15&sort=delivered_at:asc", riderA.ID), session)
		expectStatus(t, res, http.StatusOK)

		if res.body["total"] != float64(2) || res.body["per_page"] != float64(15) {
			t.Fatalf("unexpected orders pagination: %v", res.body)
		}
		items := res.body["data"].([]any)
		first := items[0].(map[string]any)
		if first["order_number"] != "ORD-R1" || first["total_amount"] != "6500.00" {
			t.Fatalf("unexpected first order: %v", first)
		}
		if first["kitchen"].(map[string]any)["slug"] != "suya-spot" {
			t.Fatalf("expected kitchen relation, got %v", first["kitchen"])
		}
		if first["customer"].(map[string]any)["email"] != customerUser.Email {
			t.Fatalf("expected customer relation, got %v", first["customer"])
		}
		orderItems := first["order_items"].([]any)
		if len(orderItems) != 1 || orderItems[0].(map[string]any)["product"].(map[string]any)["price"] != "3000.00" {
			t.Fatalf("expected order_items with product relation, got %v", orderItems)
		}
		if first["delivery_info"].(map[string]any)["delivery_city"] != "Ikeja" {
			t.Fatalf("expected delivery_info relation, got %v", first["delivery_info"])
		}
		if first["payment_info"].(map[string]any)["payment_status"] != "paid" {
			t.Fatalf("expected payment_info relation, got %v", first["payment_info"])
		}

		second := items[1].(map[string]any)
		if second["order_number"] != "ORD-R2" || len(second["order_items"].([]any)) != 0 {
			t.Fatalf("unexpected second order: %v", second)
		}
		_ = order2ID
	})
}
