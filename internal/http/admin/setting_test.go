package admin_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/http/admin"
)

type fakeSettingStore struct {
	allFn       func(ctx context.Context) (map[string]string, error)
	setValuesFn func(ctx context.Context, values map[string]string) (map[string]string, error)
}

func (f *fakeSettingStore) All(ctx context.Context) (map[string]string, error) {
	return f.allFn(ctx)
}

func (f *fakeSettingStore) SetValues(ctx context.Context, values map[string]string) (map[string]string, error) {
	return f.setValuesFn(ctx, values)
}

func newSettingTestRouter(t *testing.T, store *fakeSettingStore) http.Handler {
	t.Helper()

	h, err := admin.NewSettingHandler(admin.SettingHandlerOptions{
		Settings: store,
	})
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Route("/api/admin/settings", func(r chi.Router) {
		r.Get("/", h.Index)
		r.Put("/", h.Update)
	})

	return r
}

func TestNewSettingHandlerRequiresStore(t *testing.T) {
	if _, err := admin.NewSettingHandler(admin.SettingHandlerOptions{}); err == nil {
		t.Fatal("expected error when Settings store is nil")
	}
}

func TestSettingIndex(t *testing.T) {
	t.Run("returns all settings as key-value map in standard envelope", func(t *testing.T) {
		store := &fakeSettingStore{
			allFn: func(_ context.Context) (map[string]string, error) {
				return map[string]string{
					"currency":  "NGN",
					"site_name": "MunchDash",
				}, nil
			},
		}

		rec := doRequest(t, newSettingTestRouter(t, store), http.MethodGet, "/api/admin/settings", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != true || body["message"] != "Settings retrieved successfully" {
			t.Fatalf("unexpected envelope: %v", body)
		}
		data := body["data"].(map[string]any)
		if data["currency"] != "NGN" || data["site_name"] != "MunchDash" {
			t.Fatalf("unexpected settings data: %v", data)
		}
	})

	t.Run("returns empty JSON object when store returns nil map", func(t *testing.T) {
		store := &fakeSettingStore{
			allFn: func(_ context.Context) (map[string]string, error) {
				return nil, nil
			},
		}

		rec := doRequest(t, newSettingTestRouter(t, store), http.MethodGet, "/api/admin/settings", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		data, ok := body["data"].(map[string]any)
		if !ok || len(data) != 0 {
			t.Fatalf("expected empty JSON object for data, got %#v", body["data"])
		}
	})

	t.Run("returns 500 on store error without leaking internal details", func(t *testing.T) {
		store := &fakeSettingStore{
			allFn: func(_ context.Context) (map[string]string, error) {
				return nil, errors.New("db connection dropped")
			},
		}

		rec := doRequest(t, newSettingTestRouter(t, store), http.MethodGet, "/api/admin/settings", nil)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500, body = %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "db connection dropped") {
			t.Fatalf("internal error leaked in body: %s", rec.Body.String())
		}
	})
}

func TestSettingUpdate(t *testing.T) {
	t.Run("updates currency and returns all settings in standard envelope", func(t *testing.T) {
		tests := []struct {
			name     string
			payload  map[string]any
			wantCurr string
		}{
			{
				name:     "accepts NGN",
				payload:  map[string]any{"currency": "NGN"},
				wantCurr: "NGN",
			},
			{
				name:     "accepts USD",
				payload:  map[string]any{"currency": "USD"},
				wantCurr: "USD",
			},
			{
				name:     "trims whitespace and ignores unknown keys like Laravel validated()",
				payload:  map[string]any{"currency": " USD ", "extra_key": "ignored"},
				wantCurr: "USD",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				var gotValues map[string]string
				store := &fakeSettingStore{
					setValuesFn: func(_ context.Context, values map[string]string) (map[string]string, error) {
						gotValues = values
						return map[string]string{
							"currency": values["currency"],
							"existing": "kept",
						}, nil
					},
				}

				rec := doRequest(t, newSettingTestRouter(t, store), http.MethodPut, "/api/admin/settings", tt.payload)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
				}

				if len(gotValues) != 1 || gotValues["currency"] != tt.wantCurr {
					t.Fatalf("SetValues received %v, want map[currency:%s]", gotValues, tt.wantCurr)
				}

				var body map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				if body["success"] != true || body["message"] != "Settings updated successfully" {
					t.Fatalf("unexpected envelope: %v", body)
				}
				data := body["data"].(map[string]any)
				if data["currency"] != tt.wantCurr || data["existing"] != "kept" {
					t.Fatalf("unexpected settings data: %v", data)
				}
			})
		}
	})

	t.Run("validates currency with Laravel custom error messages", func(t *testing.T) {
		tests := []struct {
			name    string
			payload any
			wantMsg string
		}{
			{
				name:    "empty body",
				payload: nil,
				wantMsg: "Currency is required.",
			},
			{
				name:    "missing currency key",
				payload: map[string]any{},
				wantMsg: "Currency is required.",
			},
			{
				name:    "null currency",
				payload: map[string]any{"currency": nil},
				wantMsg: "Currency is required.",
			},
			{
				name:    "empty string currency",
				payload: map[string]any{"currency": ""},
				wantMsg: "Currency is required.",
			},
			{
				name:    "whitespace-only currency",
				payload: map[string]any{"currency": "   "},
				wantMsg: "Currency is required.",
			},
			{
				name:    "non-string currency",
				payload: map[string]any{"currency": 123},
				wantMsg: "The currency field must be a string.",
			},
			{
				name:    "unsupported currency code",
				payload: map[string]any{"currency": "EUR"},
				wantMsg: "Currency must be either NGN or USD.",
			},
			{
				name:    "lowercase currency rejected like Laravel in:NGN,USD",
				payload: map[string]any{"currency": "ngn"},
				wantMsg: "Currency must be either NGN or USD.",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				called := false
				store := &fakeSettingStore{
					setValuesFn: func(_ context.Context, _ map[string]string) (map[string]string, error) {
						called = true
						return nil, nil
					},
				}

				rec := doRequest(t, newSettingTestRouter(t, store), http.MethodPut, "/api/admin/settings", tt.payload)
				if rec.Code != http.StatusUnprocessableEntity {
					t.Fatalf("status = %d, want 422, body = %s", rec.Code, rec.Body.String())
				}
				if called {
					t.Fatal("SetValues must not be called when validation fails")
				}

				var body map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				if body["message"] != tt.wantMsg {
					t.Fatalf("message = %q, want %q", body["message"], tt.wantMsg)
				}
				errs := body["errors"].(map[string]any)
				currErrs := errs["currency"].([]any)
				if len(currErrs) != 1 || currErrs[0] != tt.wantMsg {
					t.Fatalf("errors.currency = %v, want [%q]", currErrs, tt.wantMsg)
				}
			})
		}
	})

	t.Run("returns 400 on malformed JSON", func(t *testing.T) {
		r := newSettingTestRouter(t, &fakeSettingStore{})
		req := httptest.NewRequest(http.MethodPut, "/api/admin/settings", strings.NewReader("{bad json"))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("returns 500 on store error", func(t *testing.T) {
		store := &fakeSettingStore{
			setValuesFn: func(_ context.Context, _ map[string]string) (map[string]string, error) {
				return nil, errors.New("write failed")
			},
		}

		rec := doRequest(t, newSettingTestRouter(t, store), http.MethodPut, "/api/admin/settings", map[string]any{"currency": "USD"})
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500, body = %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("updates unregistered_sales_limit alongside currency", func(t *testing.T) {
		var gotValues map[string]string
		store := &fakeSettingStore{
			setValuesFn: func(_ context.Context, values map[string]string) (map[string]string, error) {
				gotValues = values
				return values, nil
			},
		}

		rec := doRequest(t, newSettingTestRouter(t, store), http.MethodPut, "/api/admin/settings", map[string]any{
			"currency":                 "NGN",
			"unregistered_sales_limit": "750000.50",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if gotValues["unregistered_sales_limit"] != "750000.5" {
			t.Fatalf("got unregistered_sales_limit = %q, want 750000.5", gotValues["unregistered_sales_limit"])
		}
	})

	t.Run("rejects invalid unregistered_sales_limit values", func(t *testing.T) {
		invalidValues := []any{"", "-100", "abc", "12.345", nil, true}
		for _, val := range invalidValues {
			store := &fakeSettingStore{
				setValuesFn: func(_ context.Context, _ map[string]string) (map[string]string, error) {
					t.Fatal("SetValues must not be called on invalid limit")
					return nil, nil
				},
			}
			rec := doRequest(t, newSettingTestRouter(t, store), http.MethodPut, "/api/admin/settings", map[string]any{
				"currency":                 "NGN",
				"unregistered_sales_limit": val,
			})
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("value %#v: status = %d, want 422; body=%s", val, rec.Code, rec.Body.String())
			}
		}
	})
}
