package router_test

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/munchdash/go-backend/internal/database"
	"github.com/munchdash/go-backend/internal/http/router"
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
	tokens := auth.NewTokenService(pool, time.Hour)
	cookie := auth.CookieConfig{Name: cookieName, Secure: true, SameSite: http.SameSiteLaxMode, MaxAge: time.Hour}

	authHandler, err := auth.NewHandler(auth.HandlerOptions{
		Users:      users,
		Tokens:     tokens,
		Throttle:   auth.NewLoginThrottle(5, time.Minute),
		Cookie:     cookie,
		BcryptCost: bcrypt.MinCost,
	})
	if err != nil {
		t.Fatal(err)
	}

	handler, err := router.New(router.Options{
		DB:                 pool,
		Users:              users,
		Tokens:             tokens,
		AuthHandler:        authHandler,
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
	body map[string]any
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

	var decoded map[string]any
	_ = json.NewDecoder(res.Body).Decode(&decoded)

	return response{Response: res, body: decoded}
}

func (a *testApp) post(path, cookie string, body any) response {
	a.t.Helper()
	return a.do(request{method: http.MethodPost, path: path, cookie: cookie, origin: frontendOrigin, body: body})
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
