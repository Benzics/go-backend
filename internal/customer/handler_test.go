package customer_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/customer"
	"github.com/munchdash/go-backend/internal/user"
)

type fakeStore struct {
	listFn          func(ctx context.Context, params customer.ListParams) ([]*user.User, int64, error)
	findByIDFn      func(ctx context.Context, id int64) (*user.User, error)
	activateFn      func(ctx context.Context, id int64) (*user.User, error)
	deactivateFn    func(ctx context.Context, id int64) (*user.User, error)
	listOrdersFn    func(ctx context.Context, customerID int64, params customer.OrderListParams) ([]*customer.Order, int64, error)
	listAddressesFn func(ctx context.Context, customerID int64) ([]*customer.Address, error)
	createAddressFn func(ctx context.Context, customerID int64, params customer.CreateAddressParams) (*customer.Address, error)
	updateAddressFn func(ctx context.Context, customerID, addressID int64, params customer.UpdateAddressParams) (*customer.Address, error)
	deleteAddressFn func(ctx context.Context, customerID, addressID int64) error
}

func (f *fakeStore) List(ctx context.Context, params customer.ListParams) ([]*user.User, int64, error) {
	return f.listFn(ctx, params)
}

func (f *fakeStore) FindByID(ctx context.Context, id int64) (*user.User, error) {
	return f.findByIDFn(ctx, id)
}

func (f *fakeStore) Activate(ctx context.Context, id int64) (*user.User, error) {
	return f.activateFn(ctx, id)
}

func (f *fakeStore) Deactivate(ctx context.Context, id int64) (*user.User, error) {
	return f.deactivateFn(ctx, id)
}

func (f *fakeStore) ListOrders(ctx context.Context, customerID int64, params customer.OrderListParams) ([]*customer.Order, int64, error) {
	return f.listOrdersFn(ctx, customerID, params)
}

func (f *fakeStore) ListAddresses(ctx context.Context, customerID int64) ([]*customer.Address, error) {
	return f.listAddressesFn(ctx, customerID)
}

func (f *fakeStore) CreateAddress(ctx context.Context, customerID int64, params customer.CreateAddressParams) (*customer.Address, error) {
	return f.createAddressFn(ctx, customerID, params)
}

func (f *fakeStore) UpdateAddress(ctx context.Context, customerID, addressID int64, params customer.UpdateAddressParams) (*customer.Address, error) {
	return f.updateAddressFn(ctx, customerID, addressID, params)
}

func (f *fakeStore) DeleteAddress(ctx context.Context, customerID, addressID int64) error {
	return f.deleteAddressFn(ctx, customerID, addressID)
}

func newTestRouter(t *testing.T, store *fakeStore) http.Handler {
	t.Helper()

	h, err := customer.NewHandler(customer.HandlerOptions{Customers: store})
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Route("/api/admin/customers", func(r chi.Router) {
		r.Get("/", h.AdminList)
		r.Route("/{id}", func(r chi.Router) {
			r.Get("/", h.AdminView)
			r.Get("/orders", h.AdminOrders)
			r.Get("/addresses", h.AdminAddresses)
			r.Post("/addresses", h.AdminStoreAddress)
			r.Put("/addresses/{addressId}", h.AdminUpdateAddress)
			r.Delete("/addresses/{addressId}", h.AdminDestroyAddress)
			r.Post("/activate", h.AdminActivate)
			r.Post("/deactivate", h.AdminDeactivate)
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

func TestAdminList(t *testing.T) {
	now := time.Now().UTC()
	var gotParams customer.ListParams

	store := &fakeStore{
		listFn: func(_ context.Context, params customer.ListParams) ([]*user.User, int64, error) {
			gotParams = params
			return []*user.User{
				{ID: 3, Name: "Ada Customer", Email: "ada@munchdash.com", Role: user.RoleCustomer, Status: user.StatusActive, CreatedAt: now, UpdatedAt: now},
			}, 11, nil
		},
	}

	r := newTestRouter(t, store)
	rec := doRequest(t, r, http.MethodGet, "http://localhost:8080/api/admin/customers?page=2&per_page=10&sort=name:asc&search=ada", nil)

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

func TestAdminView(t *testing.T) {
	t.Run("returns customer envelope", func(t *testing.T) {
		store := &fakeStore{
			findByIDFn: func(_ context.Context, id int64) (*user.User, error) {
				return &user.User{ID: id, Name: "Jane", Email: "jane@munchdash.com", Role: user.RoleCustomer, Status: user.StatusActive}, nil
			},
		}

		rec := doRequest(t, newTestRouter(t, store), http.MethodGet, "/api/admin/customers/5", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != true || body["message"] != "Customer retrieved successfully" {
			t.Fatalf("unexpected envelope: %v", body)
		}
		data := body["data"].(map[string]any)
		if data["id"] != float64(5) || data["email"] != "jane@munchdash.com" {
			t.Fatalf("unexpected data: %v", data)
		}
		if _, leaked := data["password"]; leaked {
			t.Fatal("password must not be serialized")
		}
	})

	t.Run("returns 404 when user is not a customer", func(t *testing.T) {
		store := &fakeStore{
			findByIDFn: func(_ context.Context, _ int64) (*user.User, error) {
				return nil, customer.ErrNotCustomer
			},
		}

		rec := doRequest(t, newTestRouter(t, store), http.MethodGet, "/api/admin/customers/5", nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != false || body["message"] != "User is not a customer" {
			t.Fatalf("unexpected error payload: %v", body)
		}
	})

	t.Run("returns 404 on invalid or missing customer id", func(t *testing.T) {
		store := &fakeStore{
			findByIDFn: func(_ context.Context, _ int64) (*user.User, error) {
				return nil, customer.ErrNotFound
			},
		}
		r := newTestRouter(t, store)

		if rec := doRequest(t, r, http.MethodGet, "/api/admin/customers/abc", nil); rec.Code != http.StatusNotFound {
			t.Fatalf("invalid id status = %d, want 404", rec.Code)
		}
		if rec := doRequest(t, r, http.MethodGet, "/api/admin/customers/999", nil); rec.Code != http.StatusNotFound {
			t.Fatalf("missing customer status = %d, want 404", rec.Code)
		}
	})
}

func TestAdminOrders(t *testing.T) {
	var gotCustomerID int64
	var gotParams customer.OrderListParams

	store := &fakeStore{
		listOrdersFn: func(_ context.Context, customerID int64, params customer.OrderListParams) ([]*customer.Order, int64, error) {
			gotCustomerID = customerID
			gotParams = params
			return []*customer.Order{
				{ID: 10, OrderNumber: "ORD-001", Status: "delivered", CustomerID: customerID, TotalAmount: "45.00", OrderItems: []customer.OrderItem{}},
			}, 1, nil
		},
	}

	rec := doRequest(t, newTestRouter(t, store), http.MethodGet, "http://localhost:8080/api/admin/customers/7/orders?page=1&per_page=15&sort=total_amount:asc", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
	}
	if gotCustomerID != 7 || gotParams.PerPage != 15 || gotParams.SortField != "total_amount" || gotParams.SortDirection != "asc" {
		t.Fatalf("unexpected order list args: id=%d params=%+v", gotCustomerID, gotParams)
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["total"] != float64(1) || body["per_page"] != float64(15) {
		t.Fatalf("unexpected pagination response: %v", body)
	}
}

func TestAdminAddressesCRUD(t *testing.T) {
	t.Run("lists addresses inside success envelope", func(t *testing.T) {
		store := &fakeStore{
			listAddressesFn: func(_ context.Context, _ int64) ([]*customer.Address, error) {
				return []*customer.Address{}, nil
			},
		}

		rec := doRequest(t, newTestRouter(t, store), http.MethodGet, "/api/admin/customers/4/addresses", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != true {
			t.Fatalf("unexpected body: %v", body)
		}
		if items, ok := body["data"].([]any); !ok || len(items) != 0 {
			t.Fatalf("expected empty data array, got %v", body["data"])
		}
	})

	t.Run("creates address with numeric and string coordinates and returns 201", func(t *testing.T) {
		var gotParams customer.CreateAddressParams
		store := &fakeStore{
			createAddressFn: func(_ context.Context, customerID int64, params customer.CreateAddressParams) (*customer.Address, error) {
				gotParams = params
				return &customer.Address{
					ID:        9,
					UserID:    customerID,
					Label:     params.Label,
					Address:   params.Address,
					City:      params.City,
					State:     params.State,
					Latitude:  params.Latitude,
					Longitude: params.Longitude,
					IsDefault: params.IsDefault,
				}, nil
			},
		}

		rec := doRequest(t, newTestRouter(t, store), http.MethodPost, "/api/admin/customers/4/addresses", map[string]any{
			"label":      "Home",
			"address":    "12 Admiralty Way",
			"city":       "Lagos",
			"state":      "Lagos",
			"latitude":   6.4281,
			"longitude":  "3.4219",
			"is_default": true,
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201, body = %s", rec.Code, rec.Body.String())
		}
		if gotParams.Address != "12 Admiralty Way" || !gotParams.IsDefault || gotParams.Latitude == nil || *gotParams.Latitude != "6.42810000" || gotParams.Longitude == nil || *gotParams.Longitude != "3.42190000" {
			t.Fatalf("unexpected CreateAddressParams: %+v", gotParams)
		}
	})

	t.Run("validates required fields and coordinate bounds on create", func(t *testing.T) {
		rec := doRequest(t, newTestRouter(t, &fakeStore{}), http.MethodPost, "/api/admin/customers/4/addresses", map[string]any{
			"address":    "   ",
			"city":       "",
			"latitude":   95.5,
			"longitude":  "not-a-number",
			"is_default": "yes",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		errs := body["errors"].(map[string]any)
		for _, field := range []string{"address", "city", "state", "latitude", "longitude", "is_default"} {
			if _, ok := errs[field]; !ok {
				t.Fatalf("expected validation error for %s, got %v", field, errs)
			}
		}
	})

	t.Run("updates partial fields and distinguishes explicit null from omitted", func(t *testing.T) {
		var gotParams customer.UpdateAddressParams
		store := &fakeStore{
			updateAddressFn: func(_ context.Context, customerID, addressID int64, params customer.UpdateAddressParams) (*customer.Address, error) {
				gotParams = params
				return &customer.Address{ID: addressID, UserID: customerID, Address: "Old", City: "Lagos", State: "Lagos"}, nil
			},
		}

		rec := doRequest(t, newTestRouter(t, store), http.MethodPut, "/api/admin/customers/4/addresses/9", map[string]any{
			"label":      nil,
			"city":       "Abuja",
			"is_default": true,
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if !gotParams.Label.Set || gotParams.Label.Value != nil {
			t.Fatalf("expected label explicitly set to nil, got %+v", gotParams.Label)
		}
		if gotParams.PostalCode.Set {
			t.Fatalf("expected postal_code omitted, got %+v", gotParams.PostalCode)
		}
		if gotParams.City == nil || *gotParams.City != "Abuja" || gotParams.Address != nil {
			t.Fatalf("unexpected partial update params: %+v", gotParams)
		}
	})

	t.Run("rejects empty required field when supplied on update", func(t *testing.T) {
		rec := doRequest(t, newTestRouter(t, &fakeStore{}), http.MethodPut, "/api/admin/customers/4/addresses/9", map[string]any{
			"address": "",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422, body = %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("returns 404 when deleting missing or unowned address", func(t *testing.T) {
		store := &fakeStore{
			deleteAddressFn: func(_ context.Context, _, _ int64) error {
				return customer.ErrAddressNotFound
			},
		}

		rec := doRequest(t, newTestRouter(t, store), http.MethodDelete, "/api/admin/customers/4/addresses/99", nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != false || body["message"] != "Address not found" {
			t.Fatalf("unexpected body: %v", body)
		}
	})

	t.Run("deletes address and returns 200 success JSON", func(t *testing.T) {
		store := &fakeStore{
			deleteAddressFn: func(_ context.Context, _, _ int64) error {
				return nil
			},
		}

		rec := doRequest(t, newTestRouter(t, store), http.MethodDelete, "/api/admin/customers/4/addresses/9", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != true || body["message"] != "Address deleted successfully" {
			t.Fatalf("unexpected body: %v", body)
		}
	})
}

func TestAdminActivateAndDeactivate(t *testing.T) {
	store := &fakeStore{
		activateFn: func(_ context.Context, id int64) (*user.User, error) {
			return &user.User{ID: id, Name: "Jane", Email: "jane@munchdash.com", Role: user.RoleCustomer, Status: user.StatusActive}, nil
		},
		deactivateFn: func(_ context.Context, id int64) (*user.User, error) {
			return &user.User{ID: id, Name: "Jane", Email: "jane@munchdash.com", Role: user.RoleCustomer, Status: user.StatusInactive}, nil
		},
	}
	r := newTestRouter(t, store)

	actRec := doRequest(t, r, http.MethodPost, "/api/admin/customers/4/activate", nil)
	if actRec.Code != http.StatusOK {
		t.Fatalf("activate status = %d, want 200", actRec.Code)
	}
	var actBody map[string]any
	if err := json.Unmarshal(actRec.Body.Bytes(), &actBody); err != nil {
		t.Fatal(err)
	}
	if actBody["success"] != true || actBody["message"] != "Customer activated successfully" {
		t.Fatalf("unexpected activate body: %v", actBody)
	}

	deactRec := doRequest(t, r, http.MethodPost, "/api/admin/customers/4/deactivate", nil)
	if deactRec.Code != http.StatusOK {
		t.Fatalf("deactivate status = %d, want 200", deactRec.Code)
	}
	var deactBody map[string]any
	if err := json.Unmarshal(deactRec.Body.Bytes(), &deactBody); err != nil {
		t.Fatal(err)
	}
	if deactBody["success"] != true || deactBody["message"] != "Customer deactivated successfully" {
		t.Fatalf("unexpected deactivate body: %v", deactBody)
	}
}
