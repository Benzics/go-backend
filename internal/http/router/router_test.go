package router_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/munchdash/go-backend/internal/auth"
	"github.com/munchdash/go-backend/internal/customer"
	"github.com/munchdash/go-backend/internal/database"
	"github.com/munchdash/go-backend/internal/http/admin"
	"github.com/munchdash/go-backend/internal/http/router"
	"github.com/munchdash/go-backend/internal/http/vendors"
	"github.com/munchdash/go-backend/internal/kitchen"
	"github.com/munchdash/go-backend/internal/mail"
	"github.com/munchdash/go-backend/internal/order"
	"github.com/munchdash/go-backend/internal/rider"
	"github.com/munchdash/go-backend/internal/setting"
	"github.com/munchdash/go-backend/internal/storage"
	"github.com/munchdash/go-backend/internal/transaction"
	"github.com/munchdash/go-backend/internal/user"
)

const (
	testPassword   = "password123"
	cookieName     = "munchdash_admin_token"
	frontendOrigin = "http://localhost:3000"
)

type recordingMailer struct {
	mu   sync.Mutex
	sent []mail.Message
}

func (m *recordingMailer) Send(_ context.Context, msg mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, msg)
	return nil
}

func (m *recordingMailer) last() (mail.Message, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sent) == 0 {
		return mail.Message{}, false
	}
	return m.sent[len(m.sent)-1], true
}

type testApp struct {
	t      *testing.T
	server *httptest.Server
	pool   *pgxpool.Pool
	users  *user.Repository
	tokens *auth.TokenService
	mailer *recordingMailer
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

	if _, err := pool.Exec(ctx, `TRUNCATE users, personal_access_tokens, audits, transactions, settings RESTART IDENTITY CASCADE`); err != nil {
		t.Fatalf("truncate: %v", err)
	}

	users := user.NewRepository(pool)
	customers := customer.NewRepository(pool)
	riders := rider.NewRepository(pool)
	kitchens := kitchen.NewRepository(pool)
	orders := order.NewRepository(pool)
	transactions := transaction.NewRepository(pool)
	settings := setting.NewCachedStore(setting.NewRepository(pool), setting.AppConfigCacheTTL)
	tokens := auth.NewTokenService(pool, time.Hour)
	passwordResets := auth.NewPasswordResetService(pool)
	emailVerifications := auth.NewEmailVerificationService(pool)
	mailer := &recordingMailer{}
	localStorage, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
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

	kitchenHandler, err := admin.NewKitchenHandler(admin.KitchenHandlerOptions{
		Kitchens:    kitchens,
		Images:      localStorage,
		CurrentUser: auth.UserFromContext,
	})
	if err != nil {
		t.Fatal(err)
	}

	orderHandler, err := admin.NewOrderHandler(admin.OrderHandlerOptions{
		Orders:      orders,
		CurrentUser: auth.UserFromContext,
	})
	if err != nil {
		t.Fatal(err)
	}

	transactionHandler, err := admin.NewTransactionHandler(admin.TransactionHandlerOptions{
		Transactions: transactions,
	})
	if err != nil {
		t.Fatal(err)
	}

	settingHandler, err := admin.NewSettingHandler(admin.SettingHandlerOptions{
		Settings: settings,
	})
	if err != nil {
		t.Fatal(err)
	}

	vendorAuthHandler, err := vendors.NewAuthHandler(vendors.AuthHandlerOptions{
		Users:      users,
		Kitchens:   kitchens,
		Tokens:     tokens,
		Throttle:   auth.NewLoginThrottle(5, time.Minute),
		BcryptCost: bcrypt.MinCost,
	})
	if err != nil {
		t.Fatal(err)
	}

	vendorPasswordResetHandler, err := vendors.NewPasswordResetHandler(vendors.PasswordResetHandlerOptions{
		Users:      users,
		Resets:     passwordResets,
		Mailer:     mailer,
		BcryptCost: bcrypt.MinCost,
	})
	if err != nil {
		t.Fatal(err)
	}

	vendorEmailVerificationHandler, err := vendors.NewEmailVerificationHandler(vendors.EmailVerificationHandlerOptions{
		Users:         users,
		Verifications: emailVerifications,
		Mailer:        mailer,
	})
	if err != nil {
		t.Fatal(err)
	}

	vendorAppConfigHandler, err := vendors.NewAppConfigHandler(vendors.AppConfigHandlerOptions{
		Config: settings,
	})
	if err != nil {
		t.Fatal(err)
	}

	handler, err := router.New(router.Options{
		DB:        pool,
		Users:     users,
		Tokens:    tokens,
		AppConfig: settings,
		Admin: admin.Handlers{
			Auth:         authHandler,
			Users:        userHandler,
			Customers:    customerHandler,
			Riders:       riderHandler,
			Kitchens:     kitchenHandler,
			Orders:       orderHandler,
			Transactions: transactionHandler,
			Settings:     settingHandler,
		},
		Vendors: vendors.Handlers{
			Auth:              vendorAuthHandler,
			PasswordReset:     vendorPasswordResetHandler,
			EmailVerification: vendorEmailVerificationHandler,
			AppConfig:         vendorAppConfigHandler,
		},
		Storage:            localStorage.HTTPHandler(),
		AuthCookie:         cookie,
		CORSAllowedOrigins: []string{frontendOrigin},
		RequestTimeout:     10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	return &testApp{t: t, server: server, pool: pool, users: users, tokens: tokens, mailer: mailer}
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
	localStorage, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	kitchenHandler, err := admin.NewKitchenHandler(admin.KitchenHandlerOptions{
		Kitchens:    kitchen.NewRepository(nil),
		Images:      localStorage,
		CurrentUser: auth.UserFromContext,
	})
	if err != nil {
		t.Fatal(err)
	}
	orderHandler, err := admin.NewOrderHandler(admin.OrderHandlerOptions{
		Orders:      order.NewRepository(nil),
		CurrentUser: auth.UserFromContext,
	})
	if err != nil {
		t.Fatal(err)
	}
	transactionHandler, err := admin.NewTransactionHandler(admin.TransactionHandlerOptions{
		Transactions: transaction.NewRepository(nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	settingHandler, err := admin.NewSettingHandler(admin.SettingHandlerOptions{
		Settings: setting.NewRepository(nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	vendorAuthHandler, err := vendors.NewAuthHandler(vendors.AuthHandlerOptions{
		Users:      user.NewRepository(nil),
		Kitchens:   kitchen.NewRepository(nil),
		Tokens:     auth.NewTokenService(nil, time.Hour),
		Throttle:   auth.NewLoginThrottle(5, time.Minute),
		BcryptCost: bcrypt.MinCost,
	})
	if err != nil {
		t.Fatal(err)
	}
	vendorPasswordResetHandler, err := vendors.NewPasswordResetHandler(vendors.PasswordResetHandlerOptions{
		Users:      user.NewRepository(nil),
		Resets:     auth.NewPasswordResetService(nil),
		Mailer:     &recordingMailer{},
		BcryptCost: bcrypt.MinCost,
	})
	if err != nil {
		t.Fatal(err)
	}
	vendorEmailVerificationHandler, err := vendors.NewEmailVerificationHandler(vendors.EmailVerificationHandlerOptions{
		Users:         user.NewRepository(nil),
		Verifications: auth.NewEmailVerificationService(nil),
		Mailer:        &recordingMailer{},
	})
	if err != nil {
		t.Fatal(err)
	}
	appConfigProvider := fakeAppConfigProvider{
		fn: func(_ context.Context) (map[string]string, error) {
			return map[string]string{"currency": "NGN"}, nil
		},
	}
	vendorAppConfigHandler, err := vendors.NewAppConfigHandler(vendors.AppConfigHandlerOptions{
		Config: appConfigProvider,
	})
	if err != nil {
		t.Fatal(err)
	}

	h, err := router.New(router.Options{
		AppConfig: appConfigProvider,
		Admin: admin.Handlers{
			Auth:         authHandler,
			Users:        userHandler,
			Customers:    customerHandler,
			Riders:       riderHandler,
			Kitchens:     kitchenHandler,
			Orders:       orderHandler,
			Transactions: transactionHandler,
			Settings:     settingHandler,
		},
		Vendors: vendors.Handlers{
			Auth:              vendorAuthHandler,
			PasswordReset:     vendorPasswordResetHandler,
			EmailVerification: vendorEmailVerificationHandler,
			AppConfig:         vendorAppConfigHandler,
		},
		Storage:            localStorage.HTTPHandler(),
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
		{http.MethodGet, "/api/admin/kitchens?page=1&per_page=10"},
		{http.MethodGet, "/api/admin/kitchens/?page=1&per_page=10"},
		{http.MethodPost, "/api/admin/kitchens/add"},
		{http.MethodGet, "/api/admin/kitchens/mama-put"},
		{http.MethodPut, "/api/admin/kitchens/mama-put"},
		{http.MethodDelete, "/api/admin/kitchens/mama-put"},
		{http.MethodGet, "/api/admin/kitchens/mama-put/menus"},
		{http.MethodPost, "/api/admin/kitchens/mama-put/menus"},
		{http.MethodGet, "/api/admin/kitchens/mama-put/menus/lunch"},
		{http.MethodPut, "/api/admin/kitchens/mama-put/menus/lunch"},
		{http.MethodDelete, "/api/admin/kitchens/mama-put/menus/lunch"},
		{http.MethodGet, "/api/admin/kitchens/mama-put/menus/lunch/products?page=1"},
		{http.MethodPost, "/api/admin/products"},
		{http.MethodPut, "/api/admin/kitchens/mama-put/products/jollof-rice"},
		{http.MethodDelete, "/api/admin/kitchens/mama-put/products/jollof-rice"},
		{http.MethodGet, "/api/admin/orders?page=1&per_page=15"},
		{http.MethodGet, "/api/admin/orders/?page=1&per_page=15"},
		{http.MethodGet, "/api/admin/orders/statistics"},
		{http.MethodGet, "/api/admin/orders/status/pending?page=1&per_page=10"},
		{http.MethodGet, "/api/admin/orders/1"},
		{http.MethodPut, "/api/admin/orders/1/status"},
		{http.MethodPut, "/api/admin/orders/1/rider"},
		{http.MethodGet, "/api/admin/transactions?page=1&per_page=15"},
		{http.MethodGet, "/api/admin/transactions/?page=1&per_page=15"},
		{http.MethodGet, "/api/admin/transactions/550e8400-e29b-41d4-a716-446655440000"},
		{http.MethodGet, "/api/admin/settings"},
		{http.MethodGet, "/api/admin/settings/"},
		{http.MethodPut, "/api/admin/settings"},
		{http.MethodPut, "/api/admin/settings/"},
		{http.MethodGet, "/api/vendor/user"},
		{http.MethodPost, "/api/vendor/logout"},
		{http.MethodGet, "/api/vendor/app-config"},
		{http.MethodGet, "/api/vendor/app-config/"},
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

	t.Run("public app-config route matches with and without trailing slash", func(t *testing.T) {
		for _, target := range []string{"/api/app-config", "/api/app-config/"} {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200, body = %s", target, rec.Code, rec.Body.String())
			}

			var cfg map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
				t.Fatalf("GET %s invalid JSON: %v", target, err)
			}
			if cfg["currency"] != "NGN" {
				t.Fatalf("GET %s body = %v, want currency=NGN", target, cfg)
			}
		}
	})

	t.Run("public app-config returns 500 without leaking internal error", func(t *testing.T) {
		errRouter, err := router.New(router.Options{
			AppConfig: fakeAppConfigProvider{
				fn: func(_ context.Context) (map[string]string, error) {
					return nil, errors.New("secret db failure")
				},
			},
			CORSAllowedOrigins: []string{frontendOrigin},
			RequestTimeout:     5 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}

		req := httptest.NewRequest(http.MethodGet, "/api/app-config", nil)
		rec := httptest.NewRecorder()
		errRouter.ServeHTTP(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500, body = %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "secret db failure") {
			t.Fatalf("internal error leaked: %s", rec.Body.String())
		}
	})

	t.Run("public vendor auth routes match and validate payload", func(t *testing.T) {
		for _, target := range []string{"/api/vendor/register", "/api/vendor/login"} {
			req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("POST %s status = %d, want 422, body = %s", target, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("serves uploaded storage files at both /storage/* and /api/admin/storage/*", func(t *testing.T) {
		validPNG := []byte{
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
		relPath, err := localStorage.SaveImage(context.Background(), "products", bytes.NewReader(validPNG), 1024)
		if err != nil {
			t.Fatal(err)
		}

		for _, target := range []string{"/" + relPath, "/api/admin/" + relPath} {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200", target, rec.Code)
			}
			if !bytes.Equal(rec.Body.Bytes(), validPNG) {
				t.Fatalf("GET %s body mismatch", target)
			}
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

func (a *testApp) doMultipart(method, path, cookie string, fields map[string][]string, files map[string][]byte) response {
	a.t.Helper()

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for key, vals := range fields {
		for _, v := range vals {
			if err := writer.WriteField(key, v); err != nil {
				a.t.Fatal(err)
			}
		}
	}
	for field, content := range files {
		part, err := writer.CreateFormFile(field, field+".png")
		if err != nil {
			a.t.Fatal(err)
		}
		if _, err := part.Write(content); err != nil {
			a.t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		a.t.Fatal(err)
	}

	req, err := http.NewRequest(method, a.server.URL+path, &buf)
	if err != nil {
		a.t.Fatal(err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", frontendOrigin)
	req.Header.Set("Sec-Fetch-Site", "same-site")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: cookieName, Value: cookie})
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

func TestAdminKitchensMenusAndProductsEndpoints(t *testing.T) {
	app := newTestApp(t)
	adminUser := app.createUser("admin@munchdash.com", user.RoleAdmin, user.StatusActive)
	ownerA := app.createUser("owner.a@munchdash.com", user.RoleKitchen, user.StatusActive)
	ownerB := app.createUser("owner.b@munchdash.com", user.RoleKitchen, user.StatusActive)
	customerUser := app.createUser("customer@munchdash.com", user.RoleCustomer, user.StatusActive)
	session := app.login(adminUser.Email)

	validPNG := []byte{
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

	t.Run("requires admin auth across kitchen, menu, and product endpoints", func(t *testing.T) {
		expectStatus(t, app.get("/api/admin/kitchens", ""), http.StatusUnauthorized)
		expectStatus(t, app.post("/api/admin/kitchens/add", "", map[string]any{}), http.StatusUnauthorized)
		expectStatus(t, app.post("/api/admin/products", "", map[string]any{}), http.StatusUnauthorized)

		customerToken := app.bearerToken(customerUser)
		expectStatus(t, app.do(request{method: http.MethodGet, path: "/api/admin/kitchens", bearer: customerToken}), http.StatusForbidden)
	})

	var (
		kitchenAID  int64
		kitchenASlg string
		kitchenBSlg string
		menuAID     int64
		menuBID     int64
		otherMenuID int64
	)

	t.Run("creates kitchens with unique slugs, lists, updates without changing slug, and records audits", func(t *testing.T) {
		resA := app.post("/api/admin/kitchens/add", session, map[string]any{
			"name":    "Jollof Hub",
			"address": "14 Admiralty Way",
			"user_id": ownerA.ID,
			"city":    "Lagos",
			"state":   "Lagos",
		})
		expectStatus(t, resA, http.StatusCreated)
		kitchenAID = int64(resA.body["id"].(float64))
		kitchenASlg = resA.body["slug"].(string)
		if kitchenASlg != "jollof-hub" {
			t.Fatalf("slug = %q, want jollof-hub", kitchenASlg)
		}
		if resA.body["user"].(map[string]any)["email"] != ownerA.Email {
			t.Fatalf("expected owner loaded, got %v", resA.body["user"])
		}

		// Duplicate name produces a unique suffixed slug.
		resB := app.post("/api/admin/kitchens/add", session, map[string]any{
			"name":    "Jollof Hub",
			"address": "22 Wuse II",
			"user_id": ownerB.ID,
			"city":    "Abuja",
		})
		expectStatus(t, resB, http.StatusCreated)
		kitchenBSlg = resB.body["slug"].(string)
		if kitchenBSlg != "jollof-hub-2" {
			t.Fatalf("second slug = %q, want jollof-hub-2", kitchenBSlg)
		}

		// List with search and sort.
		listRes := app.get("/api/admin/kitchens?search=Abuja&sort=name:asc&per_page=10", session)
		expectStatus(t, listRes, http.StatusOK)
		if listRes.body["total"] != float64(1) {
			t.Fatalf("expected 1 Abuja kitchen, got %v", listRes.body["total"])
		}

		// Update kitchen name — slug must stay unchanged.
		updRes := app.put("/api/admin/kitchens/"+kitchenASlg, session, map[string]any{
			"name":      "Jollof Hub Express",
			"is_active": false,
		})
		expectStatus(t, updRes, http.StatusOK)
		if updRes.body["slug"] != kitchenASlg || updRes.body["name"] != "Jollof Hub Express" || updRes.body["is_active"] != false {
			t.Fatalf("unexpected updated kitchen: %v", updRes.body)
		}

		// Show kitchen includes owner and created + updated audit rows with admin user.
		showRes := app.get("/api/admin/kitchens/"+kitchenASlg, session)
		expectStatus(t, showRes, http.StatusOK)
		audits := showRes.body["audits"].([]any)
		if len(audits) != 2 {
			t.Fatalf("expected 2 audit records (created + updated), got %d: %v", len(audits), audits)
		}
		latestAudit := audits[0].(map[string]any)
		if latestAudit["event"] != "updated" || latestAudit["user"].(map[string]any)["email"] != adminUser.Email {
			t.Fatalf("unexpected latest audit: %v", latestAudit)
		}
		if latestAudit["new_values"].(map[string]any)["name"] != "Jollof Hub Express" {
			t.Fatalf("unexpected audit new_values: %v", latestAudit["new_values"])
		}
	})

	t.Run("manages menus scoped per kitchen", func(t *testing.T) {
		m1 := app.post("/api/admin/kitchens/"+kitchenASlg+"/menus", session, map[string]any{"name": "Main Dishes"})
		expectStatus(t, m1, http.StatusCreated)
		menuAID = int64(m1.body["id"].(float64))
		if m1.body["slug"] != "main-dishes" {
			t.Fatalf("menu slug = %v, want main-dishes", m1.body["slug"])
		}

		m2 := app.post("/api/admin/kitchens/"+kitchenASlg+"/menus", session, map[string]any{"name": "Drinks", "is_active": true})
		expectStatus(t, m2, http.StatusCreated)
		menuBID = int64(m2.body["id"].(float64))

		// Another kitchen can reuse the same menu slug.
		otherM := app.post("/api/admin/kitchens/"+kitchenBSlg+"/menus", session, map[string]any{"name": "Main Dishes"})
		expectStatus(t, otherM, http.StatusCreated)
		otherMenuID = int64(otherM.body["id"].(float64))

		listMenus := app.get("/api/admin/kitchens/"+kitchenASlg+"/menus", session)
		expectStatus(t, listMenus, http.StatusOK)
		var menus []map[string]any
		if err := json.Unmarshal(listMenus.rawBody, &menus); err != nil {
			t.Fatal(err)
		}
		if len(menus) != 2 {
			t.Fatalf("expected 2 menus, got %d", len(menus))
		}

		// Show and update menu.
		showMenu := app.get("/api/admin/kitchens/"+kitchenASlg+"/menus/main-dishes", session)
		expectStatus(t, showMenu, http.StatusOK)
		if showMenu.body["kitchen"].(map[string]any)["slug"] != kitchenASlg {
			t.Fatalf("expected kitchen on show menu: %v", showMenu.body)
		}

		updMenu := app.put("/api/admin/kitchens/"+kitchenASlg+"/menus/main-dishes", session, map[string]any{
			"name":      "Signature Mains",
			"is_active": true,
		})
		expectStatus(t, updMenu, http.StatusOK)
		if updMenu.body["slug"] != "main-dishes" || updMenu.body["name"] != "Signature Mains" {
			t.Fatalf("unexpected updated menu: %v", updMenu.body)
		}
	})

	t.Run("creates, updates, lists, serves images, and deletes products with menu syncing", func(t *testing.T) {
		// Rejects attaching a menu from another kitchen.
		badCrossKitchen := app.post("/api/admin/products", session, map[string]any{
			"kitchen_id": kitchenAID,
			"name":       "Party Jollof",
			"price":      3500,
			"menu_ids":   []int64{otherMenuID},
		})
		expectStatus(t, badCrossKitchen, http.StatusUnprocessableEntity)

		// Create product via multipart form-data with image upload.
		created := app.doMultipart(http.MethodPost, "/api/admin/products", session,
			map[string][]string{
				"kitchen_id":  {fmt.Sprintf("%d", kitchenAID)},
				"name":        {"Party Jollof"},
				"description": {"Smoky firewood jollof"},
				"price":       {"3500.50"},
				"menu_ids[]":  {fmt.Sprintf("%d", menuAID)},
			},
			map[string][]byte{
				"image_1": validPNG,
			},
		)
		expectStatus(t, created, http.StatusCreated)
		productSlug := created.body["slug"].(string)
		imgPath := created.body["image_1_url"].(string)
		if !strings.HasPrefix(imgPath, "storage/products/") {
			t.Fatalf("unexpected image_1_url: %q", imgPath)
		}
		if len(created.body["menus"].([]any)) != 1 {
			t.Fatalf("expected 1 attached menu, got %v", created.body["menus"])
		}

		// Public /storage/* route serves the uploaded image without auth.
		imgRes := app.get("/"+imgPath, "")
		expectStatus(t, imgRes, http.StatusOK)
		if !bytes.Equal(imgRes.rawBody, validPNG) {
			t.Fatal("served image bytes did not match uploaded PNG")
		}

		// Menu products endpoint returns paginated products for that menu.
		menuProds := app.get("/api/admin/kitchens/"+kitchenASlg+"/menus/main-dishes/products?page=1", session)
		expectStatus(t, menuProds, http.StatusOK)
		if menuProds.body["total"] != float64(1) || menuProds.body["per_page"] != float64(10) {
			t.Fatalf("unexpected menu products page: %v", menuProds.body)
		}

		// Wrong kitchen cannot update or delete the product.
		expectStatus(t, app.put("/api/admin/kitchens/"+kitchenBSlg+"/products/"+productSlug, session, map[string]any{"name": "Hack"}), http.StatusNotFound)
		expectStatus(t, app.delete("/api/admin/kitchens/"+kitchenBSlg+"/products/"+productSlug, session), http.StatusNotFound)

		// Partial update without menu_ids preserves existing menu link.
		updPrice := app.put("/api/admin/kitchens/"+kitchenASlg+"/products/"+productSlug, session, map[string]any{
			"price": 4000,
		})
		expectStatus(t, updPrice, http.StatusOK)
		if updPrice.body["price"] != "4000.00" || len(updPrice.body["menus"].([]any)) != 1 {
			t.Fatalf("expected price updated and menus preserved: %v", updPrice.body)
		}

		// Multipart update removes image_1 and re-syncs menu_ids to menuB.
		updImgAndMenus := app.doMultipart(http.MethodPut, "/api/admin/kitchens/"+kitchenASlg+"/products/"+productSlug, session,
			map[string][]string{
				"remove_image_1": {"true"},
				"menu_ids[]":     {fmt.Sprintf("%d", menuBID)},
			},
			nil,
		)
		expectStatus(t, updImgAndMenus, http.StatusOK)
		if updImgAndMenus.body["image_1_url"] != nil {
			t.Fatalf("expected image_1_url cleared, got %v", updImgAndMenus.body["image_1_url"])
		}
		syncedMenus := updImgAndMenus.body["menus"].([]any)
		if len(syncedMenus) != 1 || int64(syncedMenus[0].(map[string]any)["id"].(float64)) != menuBID {
			t.Fatalf("expected menus synced to [%d], got %v", menuBID, syncedMenus)
		}

		// Delete product, menu, and kitchen.
		expectStatus(t, app.delete("/api/admin/kitchens/"+kitchenASlg+"/products/"+productSlug, session), http.StatusNoContent)
		expectStatus(t, app.delete("/api/admin/kitchens/"+kitchenASlg+"/menus/main-dishes", session), http.StatusNoContent)
		expectStatus(t, app.delete("/api/admin/kitchens/"+kitchenASlg, session), http.StatusNoContent)
		expectStatus(t, app.get("/api/admin/kitchens/"+kitchenASlg, session), http.StatusNotFound)
	})
}

func TestAdminOrders(t *testing.T) {
	app := newTestApp(t)
	ctx := context.Background()

	adminUser := app.createUser("admin@munchdash.com", user.RoleAdmin, user.StatusActive)
	customerA := app.createUser("customer-a@munchdash.com", user.RoleCustomer, user.StatusActive)
	customerB := app.createUser("customer-b@munchdash.com", user.RoleCustomer, user.StatusActive)
	kitchenOwner := app.createUser("owner@munchdash.com", user.RoleKitchen, user.StatusActive)
	riderUser := app.createUser("rider@munchdash.com", user.RoleRider, user.StatusActive)
	session := app.login(adminUser.Email)

	// Give users phone numbers and distinct names so we can assert show/rider sync payloads.
	if _, err := app.pool.Exec(ctx, `UPDATE users SET name = 'Ada Customer', phone = '08011111111' WHERE id = $1`, customerA.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `UPDATE users SET name = 'Chef Kemi', phone = '08022222222' WHERE id = $1`, kitchenOwner.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `UPDATE users SET name = 'Tunde Rider', phone = '08033333333' WHERE id = $1`, riderUser.ID); err != nil {
		t.Fatal(err)
	}

	var kitchenID int64
	if err := app.pool.QueryRow(ctx, `
		INSERT INTO kitchens (user_id, name, slug, address, city, state, is_active)
		VALUES ($1, 'Jollof Palace', 'jollof-palace', '10 Marina Road', 'Lagos', 'Lagos', TRUE)
		RETURNING id`, kitchenOwner.ID).Scan(&kitchenID); err != nil {
		t.Fatal(err)
	}

	var productID int64
	if err := app.pool.QueryRow(ctx, `
		INSERT INTO products (kitchen_id, name, slug, price, image_1_url)
		VALUES ($1, 'Smoky Jollof', 'smoky-jollof', 3500.00, 'storage/products/jollof.png')
		RETURNING id`, kitchenID).Scan(&productID); err != nil {
		t.Fatal(err)
	}

	var order1ID, order2ID, order3ID int64
	if err := app.pool.QueryRow(ctx, `
		INSERT INTO orders (order_number, status, customer_id, kitchen_id, rider_id, subtotal, total_amount, order_placed_at, is_urgent, is_scheduled, tracking_code)
		VALUES ('ORD-1001', 'pending', $1, $2, NULL, 3500.00, 4000.00, '2026-11-10T10:00:00Z', TRUE, FALSE, 'TRK-AAA')
		RETURNING id`, customerA.ID, kitchenID).Scan(&order1ID); err != nil {
		t.Fatal(err)
	}
	if err := app.pool.QueryRow(ctx, `
		INSERT INTO orders (order_number, status, customer_id, kitchen_id, rider_id, subtotal, total_amount, order_placed_at, delivered_at, is_urgent, is_scheduled, tracking_code)
		VALUES ('ORD-1002', 'delivered', $1, $2, $3, 7000.00, 8000.00, '2026-11-15T12:00:00Z', '2026-11-15T13:00:00Z', FALSE, TRUE, 'TRK-BBB')
		RETURNING id`, customerB.ID, kitchenID, riderUser.ID).Scan(&order2ID); err != nil {
		t.Fatal(err)
	}
	if err := app.pool.QueryRow(ctx, `
		INSERT INTO orders (order_number, status, customer_id, kitchen_id, rider_id, subtotal, total_amount, order_placed_at, delivered_at, is_urgent, is_scheduled, tracking_code)
		VALUES ('ORD-1003', 'delivered', $1, $2, $3, 1800.00, 2000.00, '2026-11-20T14:00:00Z', '2026-11-20T15:00:00Z', FALSE, FALSE, 'TRK-CCC')
		RETURNING id`, customerA.ID, kitchenID, riderUser.ID).Scan(&order3ID); err != nil {
		t.Fatal(err)
	}

	if _, err := app.pool.Exec(ctx, `
		INSERT INTO order_items (order_id, product_id, product_name, unit_price, quantity, total_price)
		VALUES ($1, $2, 'Smoky Jollof', 3500.00, 1, 3500.00)`, order1ID, productID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `
		INSERT INTO order_delivery_infos (order_id, customer_name, customer_email, delivery_address, delivery_city, delivery_state, is_urgent)
		VALUES ($1, 'Ada Customer', $2, '12 Broad St', 'Lagos', 'Lagos', TRUE)`, order1ID, customerA.Email); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `
		INSERT INTO order_payment_infos (order_id, payment_method, payment_status, delivery_fee, service_fee, tax_amount, discount_amount)
		VALUES ($1, 'card', 'paid', 500.00, 0.00, 0.00, 0.00)`, order1ID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `
		INSERT INTO order_ratings (order_id, rating_type, rating, feedback, rated_by)
		VALUES ($1, 'kitchen', 5, 'Delicious!', $2)`, order1ID, customerA.ID); err != nil {
		t.Fatal(err)
	}

	t.Run("requires admin auth across order endpoints", func(t *testing.T) {
		expectStatus(t, app.get("/api/admin/orders", ""), http.StatusUnauthorized)
		expectStatus(t, app.get("/api/admin/orders/statistics", ""), http.StatusUnauthorized)
		expectStatus(t, app.get("/api/admin/orders/status/pending", ""), http.StatusUnauthorized)
		expectStatus(t, app.get(fmt.Sprintf("/api/admin/orders/%d", order1ID), ""), http.StatusUnauthorized)
		expectStatus(t, app.put(fmt.Sprintf("/api/admin/orders/%d/status", order1ID), "", map[string]any{"status": "confirmed"}), http.StatusUnauthorized)
		expectStatus(t, app.put(fmt.Sprintf("/api/admin/orders/%d/rider", order1ID), "", map[string]any{"rider_id": riderUser.ID}), http.StatusUnauthorized)

		customerToken := app.bearerToken(customerA)
		expectStatus(t, app.do(request{method: http.MethodGet, path: "/api/admin/orders", bearer: customerToken}), http.StatusForbidden)
	})

	t.Run("lists orders with filters, search, sorting, and summary relations", func(t *testing.T) {
		res := app.get("/api/admin/orders?page=1&per_page=10&sort=total_amount:asc", session)
		expectStatus(t, res, http.StatusOK)
		if res.body["total"] != float64(3) {
			t.Fatalf("total = %v, want 3", res.body["total"])
		}
		items := res.body["data"].([]any)
		if items[0].(map[string]any)["order_number"] != "ORD-1003" {
			t.Fatalf("expected ORD-1003 first when sorting total_amount:asc, got %v", items[0])
		}

		// Filter by urgent + date range + search by customer name.
		filtered := app.get("/api/admin/orders?is_urgent=true&date_from=2026-11-01&date_to=2026-11-12&search=Ada", session)
		expectStatus(t, filtered, http.StatusOK)
		if filtered.body["total"] != float64(1) {
			t.Fatalf("filtered total = %v, want 1", filtered.body["total"])
		}
		first := filtered.body["data"].([]any)[0].(map[string]any)
		if first["order_number"] != "ORD-1001" {
			t.Fatalf("unexpected filtered order: %v", first)
		}
		// Index ratings serialize rated_by as user id (not expanded object).
		ratings := first["ratings"].([]any)
		if len(ratings) != 1 || ratings[0].(map[string]any)["rated_by"] != float64(customerA.ID) {
			t.Fatalf("unexpected index ratings: %v", ratings)
		}
	})

	t.Run("shows single order with detail relations including rated_by user", func(t *testing.T) {
		res := app.get(fmt.Sprintf("/api/admin/orders/%d", order1ID), session)
		expectStatus(t, res, http.StatusOK)
		if res.body["success"] != true || res.body["message"] != "Order retrieved successfully" {
			t.Fatalf("unexpected envelope: %v", res.body)
		}
		data := res.body["data"].(map[string]any)
		if data["customer"].(map[string]any)["phone"] != "08011111111" {
			t.Fatalf("expected customer phone on show: %v", data["customer"])
		}
		if data["kitchen"].(map[string]any)["address"] != "10 Marina Road" {
			t.Fatalf("expected kitchen address on show: %v", data["kitchen"])
		}
		prod := data["order_items"].([]any)[0].(map[string]any)["product"].(map[string]any)
		if prod["image_1_url"] != "storage/products/jollof.png" {
			t.Fatalf("expected product image_1_url on show: %v", prod)
		}
		ratedBy := data["ratings"].([]any)[0].(map[string]any)["rated_by"].(map[string]any)
		if ratedBy["name"] != "Ada Customer" || ratedBy["phone"] != "08011111111" {
			t.Fatalf("expected expanded rated_by user on show: %v", ratedBy)
		}
	})

	t.Run("returns order statistics", func(t *testing.T) {
		res := app.get("/api/admin/orders/statistics", session)
		expectStatus(t, res, http.StatusOK)
		if res.body["success"] != true || res.body["message"] != "Order statistics retrieved successfully" {
			t.Fatalf("unexpected envelope: %v", res.body)
		}
		stats := res.body["data"].(map[string]any)
		if stats["total_orders"] != float64(3) ||
			stats["pending_orders"] != float64(1) ||
			stats["delivered_orders"] != float64(2) ||
			stats["urgent_orders"] != float64(1) ||
			stats["scheduled_orders"] != float64(1) ||
			stats["total_revenue"] != "10000.00" ||
			stats["average_order_value"] != "5000.00" {
			t.Fatalf("unexpected statistics: %v", stats)
		}
	})

	t.Run("lists orders by status and rejects invalid status", func(t *testing.T) {
		res := app.get("/api/admin/orders/status/delivered?search=TRK-BBB", session)
		expectStatus(t, res, http.StatusOK)
		if res.body["total"] != float64(1) {
			t.Fatalf("byStatus total = %v, want 1", res.body["total"])
		}
		first := res.body["data"].([]any)[0].(map[string]any)
		if _, hasRatings := first["ratings"]; hasRatings {
			t.Fatalf("byStatus should omit ratings relation, got %v", first["ratings"])
		}

		bad := app.get("/api/admin/orders/status/shipped", session)
		expectStatus(t, bad, http.StatusUnprocessableEntity)
		if bad.body["success"] != false || bad.body["message"] != "Invalid status" {
			t.Fatalf("unexpected invalid status body: %v", bad.body)
		}
	})

	t.Run("enforces status transitions and records audit log", func(t *testing.T) {
		// Disallowed transition: pending -> delivered.
		bad := app.put(fmt.Sprintf("/api/admin/orders/%d/status", order1ID), session, map[string]any{"status": "delivered"})
		expectStatus(t, bad, http.StatusUnprocessableEntity)
		if bad.body["success"] != false || bad.body["message"] != "Cannot transition from pending to delivered" {
			t.Fatalf("unexpected disallowed transition body: %v", bad.body)
		}

		// Allowed transition: pending -> confirmed.
		okRes := app.put(fmt.Sprintf("/api/admin/orders/%d/status", order1ID), session, map[string]any{
			"status": "confirmed",
			"notes":  "Verified with kitchen",
		})
		expectStatus(t, okRes, http.StatusOK)
		if okRes.body["success"] != true || okRes.body["message"] != "Order status updated from pending to confirmed" {
			t.Fatalf("unexpected status update body: %v", okRes.body)
		}
		if okRes.body["data"].(map[string]any)["status"] != "confirmed" {
			t.Fatalf("unexpected updated status: %v", okRes.body["data"])
		}

		var auditCount int
		if err := app.pool.QueryRow(ctx, `SELECT COUNT(*) FROM audits WHERE auditable_type = $1 AND auditable_id = $2`, order.ModelType, order1ID).Scan(&auditCount); err != nil {
			t.Fatal(err)
		}
		if auditCount != 1 {
			t.Fatalf("auditCount = %d, want 1", auditCount)
		}
	})

	t.Run("assigns regular rider, supports kitchen owner self-delivery, and unassigns rider", func(t *testing.T) {
		// Rejects non-rider customer.
		nonRider := app.put(fmt.Sprintf("/api/admin/orders/%d/rider", order1ID), session, map[string]any{"rider_id": customerA.ID})
		expectStatus(t, nonRider, http.StatusUnprocessableEntity)
		if nonRider.body["success"] != false || nonRider.body["message"] != "User is not a rider" {
			t.Fatalf("unexpected non-rider body: %v", nonRider.body)
		}

		// Rejects non-existent user id.
		missing := app.put(fmt.Sprintf("/api/admin/orders/%d/rider", order1ID), session, map[string]any{"rider_id": 99999})
		expectStatus(t, missing, http.StatusUnprocessableEntity)
		expectFieldError(t, missing, "rider_id", "The selected rider id is invalid.")

		// Assigns regular rider and syncs delivery info with rider's name and phone.
		assigned := app.put(fmt.Sprintf("/api/admin/orders/%d/rider", order1ID), session, map[string]any{"rider_id": riderUser.ID})
		expectStatus(t, assigned, http.StatusOK)
		deliv := assigned.body["data"].(map[string]any)["delivery_info"].(map[string]any)
		if deliv["rider_name"] != "Tunde Rider" || deliv["rider_phone"] != "08033333333" {
			t.Fatalf("expected delivery_info synced to rider, got %v", deliv)
		}

		// Assigns kitchen owner for self-delivery -> delivery_info.rider_name uses kitchen name.
		selfDelivery := app.put(fmt.Sprintf("/api/admin/orders/%d/rider", order1ID), session, map[string]any{"rider_id": kitchenOwner.ID})
		expectStatus(t, selfDelivery, http.StatusOK)
		deliv = selfDelivery.body["data"].(map[string]any)["delivery_info"].(map[string]any)
		if deliv["rider_name"] != "Jollof Palace" || deliv["rider_phone"] != "08022222222" {
			t.Fatalf("expected delivery_info synced to kitchen name for self-delivery, got %v", deliv)
		}

		// Unassigns rider with null -> clears rider_id and delivery_info rider fields.
		unassigned := app.put(fmt.Sprintf("/api/admin/orders/%d/rider", order1ID), session, map[string]any{"rider_id": nil})
		expectStatus(t, unassigned, http.StatusOK)
		data := unassigned.body["data"].(map[string]any)
		deliv = data["delivery_info"].(map[string]any)
		if data["rider_id"] != nil || data["rider"] != nil || deliv["rider_name"] != nil || deliv["rider_phone"] != nil {
			t.Fatalf("expected rider unassigned and delivery_info cleared, got data=%v deliv=%v", data, deliv)
		}
	})
}

func TestAdminTransactions(t *testing.T) {
	app := newTestApp(t)
	ctx := context.Background()

	adminUser := app.createUser("admin@munchdash.com", user.RoleAdmin, user.StatusActive)
	customerA := app.createUser("customer-a@munchdash.com", user.RoleCustomer, user.StatusActive)
	kitchenOwner := app.createUser("owner@munchdash.com", user.RoleKitchen, user.StatusActive)
	riderUser := app.createUser("rider@munchdash.com", user.RoleRider, user.StatusActive)
	session := app.login(adminUser.Email)

	if _, err := app.pool.Exec(ctx, `UPDATE users SET name = 'Ada Customer', phone = '08011111111' WHERE id = $1`, customerA.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `UPDATE users SET name = 'Tunde Rider', phone = '08033333333' WHERE id = $1`, riderUser.ID); err != nil {
		t.Fatal(err)
	}

	var kitchenID int64
	if err := app.pool.QueryRow(ctx, `
		INSERT INTO kitchens (user_id, name, slug, address, city, state, is_active)
		VALUES ($1, 'Jollof Palace', 'jollof-palace', '10 Marina Road', 'Lagos', 'Lagos', TRUE)
		RETURNING id`, kitchenOwner.ID).Scan(&kitchenID); err != nil {
		t.Fatal(err)
	}

	const (
		tx1UUID     = "11111111-1111-4111-8111-111111111111"
		tx2UUID     = "22222222-2222-4222-8222-222222222222"
		deletedUUID = "33333333-3333-4333-8333-333333333333"
	)

	if _, err := app.pool.Exec(ctx, `
		INSERT INTO transactions (
			uuid, reference_type, reference_id, customer_id, kitchen_id, rider_id,
			type, direction, status, payment_provider, payment_method, provider_reference,
			provider_payload, amount, fee_amount, tax_amount, tip_amount, discount_amount,
			net_amount, currency, initiated_at, processed_at, metadata
		) VALUES
		(
			$1, 'App\Models\Order', 101, $3, $4, $5,
			'charge', 'credit', 'settled', 'paystack', 'card', 'PSK-REF-001',
			'{"channel":"card"}'::jsonb, 4500.00, 100.00, 50.00, 200.00, 0.00,
			4550.00, 'NGN', '2026-11-10T10:00:00Z', '2026-11-10T10:05:00Z', '{"source":"checkout"}'::jsonb
		),
		(
			$2, 'App\Models\PayoutBatch', 202, NULL, $4, NULL,
			'payout', 'debit', 'pending', 'flutterwave', 'bank_transfer', 'FLW-REF-002',
			NULL, 12000.00, 0.00, 0.00, 0.00, 0.00,
			12000.00, 'NGN', '2026-11-15T12:00:00Z', NULL, NULL
		)`,
		tx1UUID, tx2UUID, customerA.ID, kitchenID, riderUser.ID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `
		INSERT INTO transactions (
			uuid, type, direction, status, amount, net_amount, currency, initiated_at, deleted_at
		) VALUES (
			$1, 'refund', 'debit', 'refunded', 500.00, 500.00, 'NGN', '2026-11-20T09:00:00Z', NOW()
		)`,
		deletedUUID,
	); err != nil {
		t.Fatal(err)
	}

	t.Run("requires admin auth across transaction endpoints", func(t *testing.T) {
		expectStatus(t, app.get("/api/admin/transactions", ""), http.StatusUnauthorized)
		expectStatus(t, app.get("/api/admin/transactions/"+tx1UUID, ""), http.StatusUnauthorized)

		customerToken := app.bearerToken(customerA)
		expectStatus(t, app.do(request{method: http.MethodGet, path: "/api/admin/transactions", bearer: customerToken}), http.StatusForbidden)
	})

	t.Run("lists non-deleted transactions with filtering, search, sorting, and relations", func(t *testing.T) {
		res := app.get("/api/admin/transactions?sort=amount:asc", session)
		expectStatus(t, res, http.StatusOK)
		if res.body["total"] != float64(2) {
			t.Fatalf("total = %v, want 2 (soft-deleted must be excluded)", res.body["total"])
		}
		items := res.body["data"].([]any)
		first := items[0].(map[string]any)
		if first["uuid"] != tx1UUID || first["amount"] != "4500.00" || first["net_amount"] != "4550.00" {
			t.Fatalf("unexpected first transaction: %v", first)
		}
		if first["customer"].(map[string]any)["phone"] != "08011111111" {
			t.Fatalf("expected customer relation with phone: %v", first["customer"])
		}
		if first["kitchen"].(map[string]any)["slug"] != "jollof-palace" {
			t.Fatalf("expected kitchen relation with slug: %v", first["kitchen"])
		}
		if first["rider"].(map[string]any)["phone"] != "08033333333" {
			t.Fatalf("expected rider relation with phone: %v", first["rider"])
		}

		// Filter by status, provider, amount range, date range, processed range, and search.
		filtered := app.get(fmt.Sprintf(
			"/api/admin/transactions?status=settled&type=charge&direction=credit&payment_provider=paystack&payment_method=card&currency=NGN&customer_id=%d&kitchen_id=%d&rider_id=%d&reference_id=101&date_from=2026-11-01&date_to=2026-11-12&processed_from=2026-11-10&processed_to=2026-11-10&min_amount=4000&max_amount=5000&search=PSK-REF",
			customerA.ID, kitchenID, riderUser.ID,
		), session)
		expectStatus(t, filtered, http.StatusOK)
		if filtered.body["total"] != float64(1) {
			t.Fatalf("filtered total = %v, want 1", filtered.body["total"])
		}
	})

	t.Run("shows single transaction by UUID and returns 404 for soft-deleted or invalid UUID", func(t *testing.T) {
		res := app.get("/api/admin/transactions/"+tx1UUID, session)
		expectStatus(t, res, http.StatusOK)
		if res.body["success"] != true || res.body["message"] != "Transaction retrieved successfully" {
			t.Fatalf("unexpected envelope: %v", res.body)
		}
		data := res.body["data"].(map[string]any)
		if data["uuid"] != tx1UUID {
			t.Fatalf("uuid = %v, want %s", data["uuid"], tx1UUID)
		}
		if payload := data["provider_payload"].(map[string]any); payload["channel"] != "card" {
			t.Fatalf("unexpected provider_payload: %v", payload)
		}
		if meta := data["metadata"].(map[string]any); meta["source"] != "checkout" {
			t.Fatalf("unexpected metadata: %v", meta)
		}

		// Soft-deleted returns 404.
		deleted := app.get("/api/admin/transactions/"+deletedUUID, session)
		expectStatus(t, deleted, http.StatusNotFound)
		if deleted.body["success"] != false || deleted.body["message"] != "Transaction not found" {
			t.Fatalf("unexpected 404 body: %v", deleted.body)
		}

		// Invalid UUID returns 404.
		invalid := app.get("/api/admin/transactions/not-a-uuid", session)
		expectStatus(t, invalid, http.StatusNotFound)
		if invalid.body["success"] != false || invalid.body["message"] != "Transaction not found" {
			t.Fatalf("unexpected invalid uuid body: %v", invalid.body)
		}
	})
}

func TestAdminSettings(t *testing.T) {
	app := newTestApp(t)
	ctx := context.Background()

	adminUser := app.createUser("admin@munchdash.com", user.RoleAdmin, user.StatusActive)
	customerA := app.createUser("customer-a@munchdash.com", user.RoleCustomer, user.StatusActive)
	session := app.login(adminUser.Email)

	t.Run("requires admin auth across settings endpoints", func(t *testing.T) {
		expectStatus(t, app.get("/api/admin/settings", ""), http.StatusUnauthorized)
		expectStatus(t, app.put("/api/admin/settings", "", map[string]string{"currency": "USD"}), http.StatusUnauthorized)

		customerToken := app.bearerToken(customerA)
		expectStatus(t, app.do(request{method: http.MethodGet, path: "/api/admin/settings", bearer: customerToken}), http.StatusForbidden)
		expectStatus(t, app.do(request{method: http.MethodPut, path: "/api/admin/settings", bearer: customerToken, body: map[string]string{"currency": "USD"}}), http.StatusForbidden)
	})

	t.Run("retrieves empty settings, inserts currency, and updates existing currency while preserving other keys", func(t *testing.T) {
		empty := app.get("/api/admin/settings", session)
		expectStatus(t, empty, http.StatusOK)
		if empty.body["success"] != true || empty.body["message"] != "Settings retrieved successfully" {
			t.Fatalf("unexpected envelope: %v", empty.body)
		}
		if data, ok := empty.body["data"].(map[string]any); !ok || len(data) != 0 {
			t.Fatalf("expected empty object data, got %#v", empty.body["data"])
		}

		// Seed another setting key to ensure PUT preserves unrelated keys.
		if _, err := app.pool.Exec(ctx, `INSERT INTO settings (key, value) VALUES ('support_email', 'help@munchdash.com')`); err != nil {
			t.Fatal(err)
		}

		// Create currency setting via upsert.
		created := app.put("/api/admin/settings", session, map[string]string{"currency": "USD"})
		expectStatus(t, created, http.StatusOK)
		if created.body["success"] != true || created.body["message"] != "Settings updated successfully" {
			t.Fatalf("unexpected update envelope: %v", created.body)
		}
		data := created.body["data"].(map[string]any)
		if data["currency"] != "USD" || data["support_email"] != "help@munchdash.com" {
			t.Fatalf("unexpected settings after create: %v", data)
		}

		// Update existing currency setting via upsert.
		updated := app.put("/api/admin/settings", session, map[string]string{"currency": "NGN"})
		expectStatus(t, updated, http.StatusOK)
		data = updated.body["data"].(map[string]any)
		if data["currency"] != "NGN" || data["support_email"] != "help@munchdash.com" {
			t.Fatalf("unexpected settings after update: %v", data)
		}

		// Verify GET reflects updated state.
		fetched := app.get("/api/admin/settings", session)
		expectStatus(t, fetched, http.StatusOK)
		data = fetched.body["data"].(map[string]any)
		if data["currency"] != "NGN" || data["support_email"] != "help@munchdash.com" {
			t.Fatalf("unexpected settings on fetch: %v", data)
		}
	})

	t.Run("rejects missing and invalid currency with Laravel custom validation messages", func(t *testing.T) {
		missing := app.put("/api/admin/settings", session, map[string]any{})
		expectStatus(t, missing, http.StatusUnprocessableEntity)
		expectFieldError(t, missing, "currency", "Currency is required.")

		invalid := app.put("/api/admin/settings", session, map[string]string{"currency": "EUR"})
		expectStatus(t, invalid, http.StatusUnprocessableEntity)
		expectFieldError(t, invalid, "currency", "Currency must be either NGN or USD.")
	})
}

func TestVendorAuthFlow(t *testing.T) {
	app := newTestApp(t)
	ctx := context.Background()

	t.Run("registers vendor with kitchen, fetches current user, logs in, and logs out", func(t *testing.T) {
		regRes := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/register",
			body: map[string]string{
				"name":                  "Mama Put",
				"kitchen_name":          "Mama Put Kitchen",
				"email":                 "MamaPut@Example.com",
				"password":              testPassword,
				"password_confirmation": testPassword,
				"device_name":           "Apple iPhone 15",
			},
		})
		expectStatus(t, regRes, http.StatusOK)

		token, _ := regRes.body["token"].(string)
		if _, _, ok := auth.ParsePlainTextToken(token); !ok {
			t.Fatalf("expected valid bearer token, got %q", token)
		}

		// Kitchen row should have been created atomically with unique slug and audit log.
		var kitchenName, slug, address string
		var isActive bool
		err := app.pool.QueryRow(ctx, `
			SELECT k.name, k.slug, k.address, k.is_active
			FROM kitchens k
			JOIN users u ON u.id = k.user_id
			WHERE u.email = $1`,
			"mamaput@example.com",
		).Scan(&kitchenName, &slug, &address, &isActive)
		if err != nil {
			t.Fatalf("expected kitchen for registered vendor: %v", err)
		}
		if kitchenName != "Mama Put Kitchen" || slug != "mama-put-kitchen" || address != "" || !isActive {
			t.Fatalf("unexpected kitchen row: name=%q slug=%q address=%q active=%v", kitchenName, slug, address, isActive)
		}

		// Second vendor with identical kitchen name gets a unique slug suffix.
		reg2 := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/register",
			body: map[string]string{
				"name":                  "Second Chef",
				"kitchen_name":          "Mama Put Kitchen",
				"email":                 "mamaput2@example.com",
				"password":              testPassword,
				"password_confirmation": testPassword,
				"device_name":           "Pixel 8",
			},
		})
		expectStatus(t, reg2, http.StatusOK)

		var slug2 string
		if err := app.pool.QueryRow(ctx, `
			SELECT k.slug FROM kitchens k JOIN users u ON u.id = k.user_id WHERE u.email = $1`,
			"mamaput2@example.com",
		).Scan(&slug2); err != nil {
			t.Fatal(err)
		}
		if slug2 != "mama-put-kitchen-2" {
			t.Fatalf("second kitchen slug = %q, want mama-put-kitchen-2", slug2)
		}

		// Duplicate email returns 422.
		dupRes := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/register",
			body: map[string]string{
				"name":                  "Duplicate",
				"kitchen_name":          "Other Kitchen",
				"email":                 "mamaput@example.com",
				"password":              testPassword,
				"password_confirmation": testPassword,
			},
		})
		expectStatus(t, dupRes, http.StatusUnprocessableEntity)
		expectFieldError(t, dupRes, "email", "The email has already been taken.")

		// GET /api/vendor/user returns the authenticated kitchen user.
		meRes := app.do(request{method: http.MethodGet, path: "/api/vendor/user", bearer: token})
		expectStatus(t, meRes, http.StatusOK)
		if meRes.body["email"] != "mamaput@example.com" || meRes.body["role"] != "kitchen" || meRes.body["onboarding_complete"] != false {
			t.Fatalf("unexpected /api/vendor/user payload: %v", meRes.body)
		}

		// POST /api/vendor/login returns a fresh token + user.
		loginRes := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/login",
			body: map[string]any{
				"email":       "mamaput@example.com",
				"password":    testPassword,
				"remember":    true,
				"device_name": "Apple iPhone 15",
			},
		})
		expectStatus(t, loginRes, http.StatusOK)
		loginToken, _ := loginRes.body["token"].(string)
		if _, _, ok := auth.ParsePlainTextToken(loginToken); !ok {
			t.Fatalf("expected valid login token, got %q", loginToken)
		}

		// POST /api/vendor/logout revokes only the current bearer token.
		logoutRes := app.do(request{method: http.MethodPost, path: "/api/vendor/logout", bearer: loginToken})
		expectStatus(t, logoutRes, http.StatusNoContent)

		expectStatus(t, app.do(request{method: http.MethodGet, path: "/api/vendor/user", bearer: loginToken}), http.StatusUnauthorized)
		expectStatus(t, app.do(request{method: http.MethodGet, path: "/api/vendor/user", bearer: token}), http.StatusOK)
	})

	t.Run("enforces vendor role and active status on login and user endpoints", func(t *testing.T) {
		customerUser := app.createUser("cust-vendor-test@example.com", user.RoleCustomer, user.StatusActive)
		inactiveVendor := app.createUser("inactive-vendor@example.com", user.RoleKitchen, user.StatusInactive)

		nonVendorLogin := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/login",
			body:   map[string]string{"email": customerUser.Email, "password": testPassword, "device_name": "Test"},
		})
		expectStatus(t, nonVendorLogin, http.StatusUnprocessableEntity)
		expectFieldError(t, nonVendorLogin, "email", "You do not have access to the vendor system.")

		inactiveLogin := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/login",
			body:   map[string]string{"email": inactiveVendor.Email, "password": testPassword, "device_name": "Test"},
		})
		expectStatus(t, inactiveLogin, http.StatusUnprocessableEntity)
		expectFieldError(t, inactiveLogin, "email", "Your account has been deactivated. Please contact support.")

		expectStatus(t, app.do(request{method: http.MethodGet, path: "/api/vendor/user", bearer: app.bearerToken(customerUser)}), http.StatusForbidden)
		expectStatus(t, app.do(request{method: http.MethodGet, path: "/api/vendor/user", bearer: app.bearerToken(inactiveVendor)}), http.StatusForbidden)
	})
}

type fakeAppConfigProvider struct {
	fn func(ctx context.Context) (map[string]string, error)
}

func (f fakeAppConfigProvider) AppConfig(ctx context.Context) (map[string]string, error) {
	return f.fn(ctx)
}

func TestAppConfigEndpoints(t *testing.T) {
	app := newTestApp(t)
	ctx := context.Background()

	adminUser := app.createUser("admin-cfg@munchdash.com", user.RoleAdmin, user.StatusActive)
	vendorUser := app.createUser("vendor-cfg@munchdash.com", user.RoleKitchen, user.StatusActive)
	inactiveVendor := app.createUser("inactive-vendor-cfg@munchdash.com", user.RoleKitchen, user.StatusInactive)
	customerUser := app.createUser("customer-cfg@munchdash.com", user.RoleCustomer, user.StatusActive)

	adminSession := app.login(adminUser.Email)
	vendorToken := app.bearerToken(vendorUser)

	t.Run("returns empty object when no settings exist", func(t *testing.T) {
		res := app.do(request{method: http.MethodGet, path: "/api/app-config"})
		expectStatus(t, res, http.StatusOK)
		if got := strings.TrimSpace(string(res.rawBody)); got != "{}" {
			t.Fatalf("body = %q, want {}", got)
		}
	})

	t.Run("returns flat key-value map on public and vendor routes and invalidates cache on admin update", func(t *testing.T) {
		if _, err := app.pool.Exec(ctx, `INSERT INTO settings (key, value) VALUES ('support_email', 'help@munchdash.com')`); err != nil {
			t.Fatal(err)
		}

		// Updating via admin PUT both upserts currency and invalidates the app_config cache.
		expectStatus(t, app.put("/api/admin/settings", adminSession, map[string]string{"currency": "NGN"}), http.StatusOK)

		publicRes := app.do(request{method: http.MethodGet, path: "/api/app-config"})
		expectStatus(t, publicRes, http.StatusOK)
		if publicRes.body["currency"] != "NGN" || publicRes.body["support_email"] != "help@munchdash.com" {
			t.Fatalf("unexpected public /api/app-config body: %v", publicRes.body)
		}
		if _, hasEnvelope := publicRes.body["data"]; hasEnvelope {
			t.Fatalf("/api/app-config must return a flat key-value map, not an envelope: %v", publicRes.body)
		}

		vendorRes := app.do(request{method: http.MethodGet, path: "/api/vendor/app-config", bearer: vendorToken})
		expectStatus(t, vendorRes, http.StatusOK)
		if vendorRes.body["currency"] != "NGN" || vendorRes.body["support_email"] != "help@munchdash.com" {
			t.Fatalf("unexpected /api/vendor/app-config body: %v", vendorRes.body)
		}

		// Subsequent admin update invalidates cache immediately.
		expectStatus(t, app.put("/api/admin/settings", adminSession, map[string]string{"currency": "USD"}), http.StatusOK)

		updatedPublic := app.do(request{method: http.MethodGet, path: "/api/app-config"})
		expectStatus(t, updatedPublic, http.StatusOK)
		if updatedPublic.body["currency"] != "USD" || updatedPublic.body["support_email"] != "help@munchdash.com" {
			t.Fatalf("expected updated public /api/app-config after admin PUT, got %v", updatedPublic.body)
		}

		updatedVendor := app.do(request{method: http.MethodGet, path: "/api/vendor/app-config", bearer: vendorToken})
		expectStatus(t, updatedVendor, http.StatusOK)
		if updatedVendor.body["currency"] != "USD" || updatedVendor.body["support_email"] != "help@munchdash.com" {
			t.Fatalf("expected updated /api/vendor/app-config after admin PUT, got %v", updatedVendor.body)
		}
	})

	t.Run("enforces kitchen auth on /api/vendor/app-config", func(t *testing.T) {
		expectStatus(t, app.do(request{method: http.MethodGet, path: "/api/vendor/app-config"}), http.StatusUnauthorized)
		expectStatus(t, app.do(request{method: http.MethodGet, path: "/api/vendor/app-config", bearer: app.bearerToken(customerUser)}), http.StatusForbidden)
		expectStatus(t, app.do(request{method: http.MethodGet, path: "/api/vendor/app-config", bearer: app.bearerToken(inactiveVendor)}), http.StatusForbidden)
	})
}

var otpPattern = regexp.MustCompile(`Your OTP code is: (\d{4})`)

func extractOTPFromEmail(t *testing.T, msg mail.Message) string {
	t.Helper()
	matches := otpPattern.FindStringSubmatch(msg.Text)
	if len(matches) != 2 {
		t.Fatalf("could not extract 4-digit OTP from email text: %q", msg.Text)
	}
	return matches[1]
}

func TestVendorPasswordResetFlow(t *testing.T) {
	app := newTestApp(t)
	ctx := context.Background()

	vendorUser := app.createUser("vendor-reset@example.com", user.RoleKitchen, user.StatusActive)
	phone := "+2348099999999"
	if _, err := app.pool.Exec(ctx, `UPDATE users SET phone = $1 WHERE id = $2`, phone, vendorUser.ID); err != nil {
		t.Fatal(err)
	}
	adminUser := app.createUser("admin-reset@example.com", user.RoleAdmin, user.StatusActive)

	t.Run("completes full email OTP reset flow and allows login with new password", func(t *testing.T) {
		// Step 1: Request OTP.
		forgotRes := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/forgot-password",
			body:   map[string]string{"email": vendorUser.Email},
		})
		expectStatus(t, forgotRes, http.StatusOK)

		msg, ok := app.mailer.last()
		if !ok || len(msg.To) != 1 || msg.To[0] != vendorUser.Email {
			t.Fatalf("expected OTP email to %s, got %+v", vendorUser.Email, msg)
		}
		otp := extractOTPFromEmail(t, msg)

		// Wrong OTP returns 422 and keeps OTP valid.
		wrongOTP := "0000"
		if otp == wrongOTP {
			wrongOTP = "1111"
		}
		badVerify := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/verify-otp",
			body:   map[string]string{"email": vendorUser.Email, "otp": wrongOTP},
		})
		expectStatus(t, badVerify, http.StatusUnprocessableEntity)
		expectFieldError(t, badVerify, "otp", "Invalid OTP code.")

		// Step 2: Verify OTP.
		verifyRes := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/verify-otp",
			body:   map[string]string{"email": vendorUser.Email, "otp": otp},
		})
		expectStatus(t, verifyRes, http.StatusOK)
		resetToken, _ := verifyRes.body["reset_token"].(string)
		if len(resetToken) != 64 {
			t.Fatalf("reset_token length = %d, want 64", len(resetToken))
		}

		// Reusing the consumed OTP must fail.
		reuseOTP := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/verify-otp",
			body:   map[string]string{"email": vendorUser.Email, "otp": otp},
		})
		expectStatus(t, reuseOTP, http.StatusUnprocessableEntity)
		expectFieldError(t, reuseOTP, "otp", "Invalid or expired OTP. Please request a new one.")

		// Step 3: Reset password (sending the exact payload shape from munchdash-vendors).
		resetRes := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/reset-password",
			body: map[string]string{
				"email":                 vendorUser.Email,
				"reset_token":           resetToken,
				"password":              "newsecret123",
				"password_confirmation": "newsecret123",
			},
		})
		expectStatus(t, resetRes, http.StatusOK)

		// Reusing the consumed reset token must fail.
		reuseToken := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/reset-password",
			body: map[string]string{
				"reset_token":           resetToken,
				"password":              "anothersecret123",
				"password_confirmation": "anothersecret123",
			},
		})
		expectStatus(t, reuseToken, http.StatusUnprocessableEntity)
		expectFieldError(t, reuseToken, "reset_token", "Invalid or expired reset token. Please verify your OTP again.")

		// Old password no longer works, new password works.
		oldLogin := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/login",
			body:   map[string]string{"email": vendorUser.Email, "password": testPassword},
		})
		expectStatus(t, oldLogin, http.StatusUnprocessableEntity)

		newLogin := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/login",
			body:   map[string]string{"email": vendorUser.Email, "password": "newsecret123"},
		})
		expectStatus(t, newLogin, http.StatusOK)
	})

	t.Run("completes OTP reset flow with phone identifier and blocks admins", func(t *testing.T) {
		adminRes := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/forgot-password",
			body:   map[string]string{"email": adminUser.Email},
		})
		expectStatus(t, adminRes, http.StatusUnprocessableEntity)
		expectFieldError(t, adminRes, "email", "This account is not authorized to use vendor password reset.")

		forgotRes := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/forgot-password",
			body:   map[string]string{"phone": phone},
		})
		expectStatus(t, forgotRes, http.StatusOK)

		msg, ok := app.mailer.last()
		if !ok {
			t.Fatal("expected OTP email to be sent")
		}
		otp := extractOTPFromEmail(t, msg)

		verifyRes := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/verify-otp",
			body:   map[string]string{"phone": phone, "otp": otp},
		})
		expectStatus(t, verifyRes, http.StatusOK)
		resetToken, _ := verifyRes.body["reset_token"].(string)

		resetRes := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/reset-password",
			body: map[string]string{
				"reset_token":           resetToken,
				"password":              "phonepass123",
				"password_confirmation": "phonepass123",
			},
		})
		expectStatus(t, resetRes, http.StatusOK)
	})

	t.Run("rejects expired OTPs and expired reset tokens", func(t *testing.T) {
		expUser := app.createUser("expiring-vendor@example.com", user.RoleKitchen, user.StatusActive)

		forgotRes := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/forgot-password",
			body:   map[string]string{"email": expUser.Email},
		})
		expectStatus(t, forgotRes, http.StatusOK)
		msg, _ := app.mailer.last()
		otp := extractOTPFromEmail(t, msg)

		if _, err := app.pool.Exec(ctx, `UPDATE password_reset_otps SET expires_at = NOW() - INTERVAL '1 minute' WHERE identifier = $1`, expUser.Email); err != nil {
			t.Fatal(err)
		}

		expiredOTP := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/verify-otp",
			body:   map[string]string{"email": expUser.Email, "otp": otp},
		})
		expectStatus(t, expiredOTP, http.StatusUnprocessableEntity)
		expectFieldError(t, expiredOTP, "otp", "Invalid or expired OTP. Please request a new one.")

		// Request a fresh OTP, verify it, then expire the reset session.
		expectStatus(t, app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/forgot-password",
			body:   map[string]string{"email": expUser.Email},
		}), http.StatusOK)
		msg2, _ := app.mailer.last()
		otp2 := extractOTPFromEmail(t, msg2)

		verifyRes := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/verify-otp",
			body:   map[string]string{"email": expUser.Email, "otp": otp2},
		})
		expectStatus(t, verifyRes, http.StatusOK)
		resetToken, _ := verifyRes.body["reset_token"].(string)

		if _, err := app.pool.Exec(ctx, `UPDATE password_reset_sessions SET expires_at = NOW() - INTERVAL '1 minute' WHERE user_id = $1`, expUser.ID); err != nil {
			t.Fatal(err)
		}

		expiredToken := app.do(request{
			method: http.MethodPost,
			path:   "/api/vendor/reset-password",
			body: map[string]string{
				"reset_token":           resetToken,
				"password":              "freshpass123",
				"password_confirmation": "freshpass123",
			},
		})
		expectStatus(t, expiredToken, http.StatusUnprocessableEntity)
		expectFieldError(t, expiredToken, "reset_token", "Invalid or expired reset token. Please verify your OTP again.")
	})
}

var verificationOTPPattern = regexp.MustCompile(`Your verification code is: (\d{4})`)

func extractVerificationOTPFromEmail(t *testing.T, msg mail.Message) string {
	t.Helper()
	matches := verificationOTPPattern.FindStringSubmatch(msg.Text)
	if len(matches) != 2 {
		t.Fatalf("could not extract 4-digit verification OTP from email text: %q", msg.Text)
	}
	return matches[1]
}

func TestVendorEmailVerificationFlow(t *testing.T) {
	app := newTestApp(t)
	ctx := context.Background()

	vendorUser := app.createUser("verify-vendor@example.com", user.RoleKitchen, user.StatusActive)
	token, err := app.tokens.Create(ctx, vendorUser.ID, "test-device")
	if err != nil {
		t.Fatal(err)
	}

	// Unauthenticated requests are rejected.
	expectStatus(t, app.do(request{
		method: http.MethodPost,
		path:   "/api/vendor/email/verification-code",
	}), http.StatusUnauthorized)

	// Send verification code.
	sendRes := app.do(request{
		method: http.MethodPost,
		path:   "/api/vendor/email/verification-code",
		bearer: token,
	})
	expectStatus(t, sendRes, http.StatusOK)

	msg, ok := app.mailer.last()
	if !ok {
		t.Fatal("expected verification email to be sent")
	}
	otp := extractVerificationOTPFromEmail(t, msg)

	// Resend cooldown prevents immediate re-send.
	expectStatus(t, app.do(request{
		method: http.MethodPost,
		path:   "/api/vendor/email/verification-code",
		bearer: token,
	}), http.StatusTooManyRequests)

	// Wrong code fails with 422.
	wrongOTP := "0000"
	if otp == wrongOTP {
		wrongOTP = "9999"
	}
	wrongRes := app.do(request{
		method: http.MethodPost,
		path:   "/api/vendor/email/verify",
		bearer: token,
		body:   map[string]string{"otp": wrongOTP},
	})
	expectStatus(t, wrongRes, http.StatusUnprocessableEntity)
	expectFieldError(t, wrongRes, "otp", "Invalid verification code.")

	// Correct code verifies the email and sets email_verified_at.
	verifyRes := app.do(request{
		method: http.MethodPost,
		path:   "/api/vendor/email/verify",
		bearer: token,
		body:   map[string]string{"otp": otp},
	})
	expectStatus(t, verifyRes, http.StatusOK)
	userObj, ok := verifyRes.body["user"].(map[string]any)
	if !ok || userObj["email_verified_at"] == nil {
		t.Fatalf("expected verified user in response, got %v", verifyRes.body)
	}

	// GET /api/vendor/user reflects email_verified_at.
	meRes := app.do(request{
		method: http.MethodGet,
		path:   "/api/vendor/user",
		bearer: token,
	})
	expectStatus(t, meRes, http.StatusOK)
	if meRes.body["email_verified_at"] == nil {
		t.Fatalf("expected /api/vendor/user email_verified_at to be set, got %v", meRes.body)
	}

	// Requesting another code after verification reports already_verified.
	alreadyRes := app.do(request{
		method: http.MethodPost,
		path:   "/api/vendor/email/verification-code",
		bearer: token,
	})
	expectStatus(t, alreadyRes, http.StatusOK)
	if alreadyRes.body["already_verified"] != true {
		t.Fatalf("expected already_verified=true, got %v", alreadyRes.body)
	}
}
