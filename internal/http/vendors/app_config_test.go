package vendors_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/http/vendors"
)

type fakeAppConfigProvider struct {
	fn func(ctx context.Context) (map[string]string, error)
}

func (f *fakeAppConfigProvider) AppConfig(ctx context.Context) (map[string]string, error) {
	return f.fn(ctx)
}

func newAppConfigTestRouter(t *testing.T, provider vendors.AppConfigProvider) http.Handler {
	t.Helper()

	h, err := vendors.NewAppConfigHandler(vendors.AppConfigHandlerOptions{
		Config: provider,
	})
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Route("/api/vendor/app-config", func(r chi.Router) {
		r.Get("/", h.Show)
	})

	return r
}

func TestNewAppConfigHandlerRequiresProvider(t *testing.T) {
	if _, err := vendors.NewAppConfigHandler(vendors.AppConfigHandlerOptions{}); err == nil {
		t.Fatal("expected error when Config provider is nil")
	}
}

func TestAppConfigShow(t *testing.T) {
	t.Run("returns flat key-value JSON object matching Laravel pluck", func(t *testing.T) {
		provider := &fakeAppConfigProvider{
			fn: func(_ context.Context) (map[string]string, error) {
				return map[string]string{
					"currency":  "NGN",
					"site_name": "MunchDash",
				}, nil
			},
		}

		req := httptest.NewRequest(http.MethodGet, "/api/vendor/app-config", nil)
		rec := httptest.NewRecorder()
		newAppConfigTestRouter(t, provider).ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal response: %v (body=%s)", err, rec.Body.String())
		}
		if body["currency"] != "NGN" || body["site_name"] != "MunchDash" || len(body) != 2 {
			t.Fatalf("unexpected app config body: %v", body)
		}
	})

	t.Run("returns empty JSON object when provider returns nil map", func(t *testing.T) {
		provider := &fakeAppConfigProvider{
			fn: func(_ context.Context) (map[string]string, error) {
				return nil, nil
			},
		}

		req := httptest.NewRequest(http.MethodGet, "/api/vendor/app-config", nil)
		rec := httptest.NewRecorder()
		newAppConfigTestRouter(t, provider).ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if got := strings.TrimSpace(rec.Body.String()); got != "{}" {
			t.Fatalf("body = %q, want {}", got)
		}
	})

	t.Run("returns 500 on provider error without leaking internal details", func(t *testing.T) {
		provider := &fakeAppConfigProvider{
			fn: func(_ context.Context) (map[string]string, error) {
				return nil, errors.New("db connection dropped")
			},
		}

		req := httptest.NewRequest(http.MethodGet, "/api/vendor/app-config", nil)
		rec := httptest.NewRecorder()
		newAppConfigTestRouter(t, provider).ServeHTTP(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500, body = %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "db connection dropped") {
			t.Fatalf("internal error leaked in body: %s", rec.Body.String())
		}
	})
}
