package vendors_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/http/vendors"
	"github.com/munchdash/go-backend/internal/kitchen"
	"github.com/munchdash/go-backend/internal/user"
)

func newKitchenPayoutRouter(t *testing.T, deps kitchenProfileTestDeps) http.Handler {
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
		r.Post("/kitchen/payout", h.UpdatePayout)
		r.Put("/kitchen/payout", h.UpdatePayout)
	})
	return r
}

func TestVendorKitchenPayoutUpdate(t *testing.T) {
	actor := &user.User{
		ID:     42,
		Name:   "Chef Ada",
		Email:  "chef@example.com",
		Role:   user.RoleKitchen,
		Status: user.StatusActive,
	}

	t.Run("requires authenticated user", func(t *testing.T) {
		h := newKitchenPayoutRouter(t, kitchenProfileTestDeps{})
		req := httptest.NewRequest(http.MethodPost, "/api/vendor/kitchen/payout", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("validates required fields and bank account number format", func(t *testing.T) {
		tests := []struct {
			name       string
			payload    string
			wantFields []string
		}{
			{
				name:       "missing all fields",
				payload:    `{}`,
				wantFields: []string{"bank_name", "bank_account_name", "bank_account_number"},
			},
			{
				name:       "short names and non-digit account number",
				payload:    `{"bank_name":"A","bank_account_name":"B","bank_account_number":"01234ABCD9"}`,
				wantFields: []string{"bank_name", "bank_account_name", "bank_account_number"},
			},
			{
				name:       "fewer than 10 digits",
				payload:    `{"bank_name":"GTBank","bank_account_name":"Ada Okafor","bank_account_number":"123456789"}`,
				wantFields: []string{"bank_account_number"},
			},
			{
				name:       "more than 10 digits",
				payload:    `{"bank_name":"GTBank","bank_account_name":"Ada Okafor","bank_account_number":"12345678901"}`,
				wantFields: []string{"bank_account_number"},
			},
			{
				name:       "non-string account number rejected",
				payload:    `{"bank_name":"GTBank","bank_account_name":"Ada Okafor","bank_account_number":1234567890}`,
				wantFields: []string{"bank_account_number"},
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				h := newKitchenPayoutRouter(t, kitchenProfileTestDeps{currentUser: actor})
				req := httptest.NewRequest(http.MethodPost, "/api/vendor/kitchen/payout", strings.NewReader(tt.payload))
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
				for _, field := range tt.wantFields {
					if len(body.Errors[field]) == 0 {
						t.Errorf("expected validation error for %q, got %v", field, body.Errors)
					}
				}
			})
		}
	})

	t.Run("saves payout details via POST and preserves leading zeros", func(t *testing.T) {
		var capturedParams kitchen.UpdateParams
		now := time.Now().UTC()

		h := newKitchenPayoutRouter(t, kitchenProfileTestDeps{
			currentUser: actor,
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
						Name:               "Ada's Kitchen",
						Address:            "14 Admiralty Way",
						ProfileCompletedAt: &now,
						BankName:           params.BankName.Value,
						BankAccountName:    params.BankAccountName.Value,
						BankAccountNumber:  params.BankAccountNumber.Value,
						PayoutCompletedAt:  &now,
					}, nil, nil
				},
			},
		})

		payload := `{"bank_name":"  Guaranty Trust Bank  ","bank_account_name":"  Ada's Kitchen Ltd  ","bank_account_number":" 0123456789 "}`
		req := httptest.NewRequest(http.MethodPost, "/api/vendor/kitchen/payout", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		if !capturedParams.MarkPayoutCompleted {
			t.Fatal("expected MarkPayoutCompleted to be true")
		}
		if capturedParams.BankName.Value == nil || *capturedParams.BankName.Value != "Guaranty Trust Bank" {
			t.Fatalf("unexpected bank_name param: %+v", capturedParams.BankName)
		}
		if capturedParams.BankAccountName.Value == nil || *capturedParams.BankAccountName.Value != "Ada's Kitchen Ltd" {
			t.Fatalf("unexpected bank_account_name param: %+v", capturedParams.BankAccountName)
		}
		if capturedParams.BankAccountNumber.Value == nil || *capturedParams.BankAccountNumber.Value != "0123456789" {
			t.Fatalf("unexpected bank_account_number param: %+v", capturedParams.BankAccountNumber)
		}

		var body struct {
			Message          string           `json:"message"`
			Kitchen          *kitchen.Kitchen `json:"kitchen"`
			ProfileCompleted bool             `json:"profile_completed"`
			PayoutCompleted  bool             `json:"payout_completed"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if !body.PayoutCompleted {
			t.Fatal("expected payout_completed to be true")
		}
		if !body.ProfileCompleted {
			t.Fatal("expected profile_completed to be true")
		}
		if body.Kitchen == nil || body.Kitchen.BankAccountNumber == nil || *body.Kitchen.BankAccountNumber != "0123456789" {
			t.Fatalf("unexpected kitchen payload: %+v", body.Kitchen)
		}
	})

	t.Run("supports PUT and maps missing kitchen to 404", func(t *testing.T) {
		h := newKitchenPayoutRouter(t, kitchenProfileTestDeps{
			currentUser: actor,
			kitchens: &fakeVendorKitchenStore{
				updateByUserIDFn: func(_ context.Context, _ int64, _ kitchen.UpdateParams, _ kitchen.AuditMetadata) (*kitchen.Kitchen, []string, error) {
					return nil, nil, kitchen.ErrNotFound
				},
			},
		})

		payload := `{"bank_name":"Access Bank","bank_account_name":"Ada Okafor","bank_account_number":"0011223344"}`
		req := httptest.NewRequest(http.MethodPut, "/api/vendor/kitchen/payout", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("Show returns payout_completed true when payout_completed_at is set", func(t *testing.T) {
		now := time.Now().UTC()
		bankName := "Zenith Bank"
		accountName := "Ada's Kitchen"
		accountNumber := "2012345678"

		h := newKitchenPayoutRouter(t, kitchenProfileTestDeps{
			currentUser: actor,
			kitchens: &fakeVendorKitchenStore{
				findByUserIDFn: func(_ context.Context, _ int64) (*kitchen.Kitchen, error) {
					return &kitchen.Kitchen{
						ID:                10,
						UserID:            42,
						Name:              "Ada's Kitchen",
						BankName:          &bankName,
						BankAccountName:   &accountName,
						BankAccountNumber: &accountNumber,
						PayoutCompletedAt: &now,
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
			PayoutCompleted  bool `json:"payout_completed"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if body.ProfileCompleted {
			t.Fatal("expected profile_completed to be false")
		}
		if !body.PayoutCompleted {
			t.Fatal("expected payout_completed to be true")
		}
	})
}
