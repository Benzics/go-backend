package admin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/http/admin"
	"github.com/munchdash/go-backend/internal/transaction"
)

type fakeTransactionStore struct {
	listFn       func(ctx context.Context, params transaction.ListParams) ([]*transaction.Transaction, int64, error)
	findByUUIDFn func(ctx context.Context, uuid string) (*transaction.Transaction, error)
}

func (f *fakeTransactionStore) List(ctx context.Context, params transaction.ListParams) ([]*transaction.Transaction, int64, error) {
	return f.listFn(ctx, params)
}

func (f *fakeTransactionStore) FindByUUID(ctx context.Context, uuid string) (*transaction.Transaction, error) {
	return f.findByUUIDFn(ctx, uuid)
}

func newTransactionTestRouter(t *testing.T, store *fakeTransactionStore) http.Handler {
	t.Helper()

	h, err := admin.NewTransactionHandler(admin.TransactionHandlerOptions{
		Transactions: store,
	})
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Route("/api/admin/transactions", func(r chi.Router) {
		r.Get("/", h.List)
		r.Get("/{uuid}", h.Show)
	})

	return r
}

func TestTransactionList(t *testing.T) {
	t.Run("uses Laravel default per_page=15 and initiated_at:desc sort", func(t *testing.T) {
		var gotParams transaction.ListParams
		store := &fakeTransactionStore{
			listFn: func(_ context.Context, params transaction.ListParams) ([]*transaction.Transaction, int64, error) {
				gotParams = params
				return []*transaction.Transaction{}, 0, nil
			},
		}

		rec := doRequest(t, newTransactionTestRouter(t, store), http.MethodGet, "/api/admin/transactions", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if gotParams.Page != 1 || gotParams.PerPage != 15 {
			t.Fatalf("pagination = (%d, %d), want (1, 15)", gotParams.Page, gotParams.PerPage)
		}
		if gotParams.SortField != "initiated_at" || gotParams.SortDirection != "desc" {
			t.Fatalf("sort = (%q, %q), want (initiated_at, desc)", gotParams.SortField, gotParams.SortDirection)
		}
	})

	t.Run("parses pagination, sort, search, and all filter parameters", func(t *testing.T) {
		now := time.Now().UTC()
		var gotParams transaction.ListParams

		store := &fakeTransactionStore{
			listFn: func(_ context.Context, params transaction.ListParams) ([]*transaction.Transaction, int64, error) {
				gotParams = params
				return []*transaction.Transaction{
					{
						ID:          1,
						UUID:        "550e8400-e29b-41d4-a716-446655440000",
						Type:        transaction.TypeCharge,
						Direction:   transaction.DirectionCredit,
						Status:      transaction.StatusSettled,
						Amount:      "4500.00",
						NetAmount:   "4400.00",
						Currency:    "NGN",
						InitiatedAt: &now,
					},
				}, 1, nil
			},
		}

		url := "http://localhost:8080/api/admin/transactions?page=2&per_page=25&sort=amount:asc&search=PAY-1&status=settled&type=charge&direction=credit&payment_provider=paystack&payment_method=card&currency=NGN&customer_id=3&kitchen_id=4&rider_id=5&reference_type=App%5CModels%5COrder&reference_id=6&date_from=2026-11-01&date_to=2026-11-30&processed_from=2026-11-02&processed_to=2026-11-28&min_amount=100.50&max_amount=9000"
		rec := doRequest(t, newTransactionTestRouter(t, store), http.MethodGet, url, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}

		if gotParams.Page != 2 || gotParams.PerPage != 25 {
			t.Fatalf("unexpected pagination: %+v", gotParams)
		}
		if gotParams.SortField != "amount" || gotParams.SortDirection != "asc" {
			t.Fatalf("unexpected sort: %+v", gotParams)
		}
		if gotParams.Search != "PAY-1" ||
			gotParams.Status != "settled" ||
			gotParams.Type != "charge" ||
			gotParams.Direction != "credit" ||
			gotParams.PaymentProvider != "paystack" ||
			gotParams.PaymentMethod != "card" ||
			gotParams.Currency != "NGN" ||
			gotParams.ReferenceType != `App\Models\Order` {
			t.Fatalf("unexpected string filters: %+v", gotParams)
		}
		if gotParams.CustomerID == nil || *gotParams.CustomerID != 3 ||
			gotParams.KitchenID == nil || *gotParams.KitchenID != 4 ||
			gotParams.RiderID == nil || *gotParams.RiderID != 5 ||
			gotParams.ReferenceID == nil || *gotParams.ReferenceID != 6 {
			t.Fatalf("unexpected id filters: %+v", gotParams)
		}
		if gotParams.DateFrom != "2026-11-01" || gotParams.DateTo != "2026-11-30" ||
			gotParams.ProcessedFrom != "2026-11-02" || gotParams.ProcessedTo != "2026-11-28" {
			t.Fatalf("unexpected date filters: %+v", gotParams)
		}
		if gotParams.MinAmount != "100.50" || gotParams.MaxAmount != "9000" {
			t.Fatalf("unexpected amount filters: %+v", gotParams)
		}
	})

	t.Run("rejects invalid dates, ids, and amounts with 422", func(t *testing.T) {
		url := "/api/admin/transactions?customer_id=abc&reference_id=0&date_from=nope&processed_to=bad&min_amount=NaN&max_amount=1e5"
		rec := doRequest(t, newTransactionTestRouter(t, &fakeTransactionStore{}), http.MethodGet, url, nil)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		errs := body["errors"].(map[string]any)
		for _, field := range []string{"customer_id", "reference_id", "date_from", "processed_to", "min_amount", "max_amount"} {
			if errs[field] == nil {
				t.Errorf("expected validation error for %s, got %v", field, errs)
			}
		}
	})
}

func TestTransactionShow(t *testing.T) {
	const validUUID = "550e8400-e29b-41d4-a716-446655440000"

	t.Run("returns transaction detail envelope", func(t *testing.T) {
		phone := "08012345678"
		slug := "jollof-palace"
		store := &fakeTransactionStore{
			findByUUIDFn: func(_ context.Context, uuid string) (*transaction.Transaction, error) {
				return &transaction.Transaction{
					ID:              12,
					UUID:            uuid,
					Type:            transaction.TypeCharge,
					Direction:       transaction.DirectionCredit,
					Status:          transaction.StatusCaptured,
					ProviderPayload: json.RawMessage(`{"channel":"card"}`),
					Amount:          "3500.00",
					FeeAmount:       "100.00",
					TaxAmount:       "0.00",
					TipAmount:       "0.00",
					DiscountAmount:  "0.00",
					NetAmount:       "3400.00",
					Currency:        "NGN",
					Customer:        &transaction.CustomerSummary{ID: 7, Name: "Ada", Email: "ada@example.com", Phone: &phone},
					Kitchen:         &transaction.KitchenSummary{ID: 8, Name: "Jollof Palace", Slug: &slug},
				}, nil
			},
		}

		rec := doRequest(t, newTransactionTestRouter(t, store), http.MethodGet, "/api/admin/transactions/"+validUUID, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != true || body["message"] != "Transaction retrieved successfully" {
			t.Fatalf("unexpected envelope: %v", body)
		}
		data := body["data"].(map[string]any)
		if data["uuid"] != validUUID || data["amount"] != "3500.00" {
			t.Fatalf("unexpected transaction payload: %v", data)
		}
		if data["customer"].(map[string]any)["phone"] != phone {
			t.Fatalf("unexpected customer: %v", data["customer"])
		}
		if data["kitchen"].(map[string]any)["slug"] != slug {
			t.Fatalf("unexpected kitchen: %v", data["kitchen"])
		}
	})

	t.Run("returns 404 on invalid uuid or missing transaction", func(t *testing.T) {
		store := &fakeTransactionStore{
			findByUUIDFn: func(_ context.Context, _ string) (*transaction.Transaction, error) {
				return nil, transaction.ErrNotFound
			},
		}
		r := newTransactionTestRouter(t, store)

		for _, target := range []string{"/api/admin/transactions/not-a-uuid", "/api/admin/transactions/" + validUUID} {
			rec := doRequest(t, r, http.MethodGet, target, nil)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s status = %d, want 404, body = %s", target, rec.Code, rec.Body.String())
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body["success"] != false || body["message"] != "Transaction not found" {
				t.Fatalf("GET %s unexpected body: %v", target, body)
			}
		}
	})
}
