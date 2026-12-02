package admin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/customer"
	"github.com/munchdash/go-backend/internal/http/admin"
	"github.com/munchdash/go-backend/internal/user"
)

type fakeCustomerStore struct {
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

func (f *fakeCustomerStore) List(ctx context.Context, params customer.ListParams) ([]*user.User, int64, error) {
	return f.listFn(ctx, params)
}

func (f *fakeCustomerStore) FindByID(ctx context.Context, id int64) (*user.User, error) {
	return f.findByIDFn(ctx, id)
}

func (f *fakeCustomerStore) Activate(ctx context.Context, id int64) (*user.User, error) {
	return f.activateFn(ctx, id)
}

func (f *fakeCustomerStore) Deactivate(ctx context.Context, id int64) (*user.User, error) {
	return f.deactivateFn(ctx, id)
}

func (f *fakeCustomerStore) ListOrders(ctx context.Context, customerID int64, params customer.OrderListParams) ([]*customer.Order, int64, error) {
	return f.listOrdersFn(ctx, customerID, params)
}

func (f *fakeCustomerStore) ListAddresses(ctx context.Context, customerID int64) ([]*customer.Address, error) {
	return f.listAddressesFn(ctx, customerID)
}

func (f *fakeCustomerStore) CreateAddress(ctx context.Context, customerID int64, params customer.CreateAddressParams) (*customer.Address, error) {
	return f.createAddressFn(ctx, customerID, params)
}

func (f *fakeCustomerStore) UpdateAddress(ctx context.Context, customerID, addressID int64, params customer.UpdateAddressParams) (*customer.Address, error) {
	return f.updateAddressFn(ctx, customerID, addressID, params)
}

func (f *fakeCustomerStore) DeleteAddress(ctx context.Context, customerID, addressID int64) error {
	return f.deleteAddressFn(ctx, customerID, addressID)
}

func newCustomerTestRouter(t *testing.T, store *fakeCustomerStore) http.Handler {
	t.Helper()

	h, err := admin.NewCustomerHandler(admin.CustomerHandlerOptions{Customers: store})
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Route("/api/admin/customers", func(r chi.Router) {
		r.Get("/", h.List)
		r.Route("/{id}", func(r chi.Router) {
			r.Get("/", h.View)
			r.Get("/orders", h.Orders)
			r.Get("/addresses", h.Addresses)
			r.Post("/addresses", h.StoreAddress)
			r.Put("/addresses/{addressId}", h.UpdateAddress)
			r.Delete("/addresses/{addressId}", h.DestroyAddress)
			r.Post("/activate", h.Activate)
			r.Post("/deactivate", h.Deactivate)
		})
	})

	return r
}

func TestCustomerList(t *testing.T) {
	now := time.Now().UTC()
	var gotParams customer.ListParams

	store := &fakeCustomerStore{
		listFn: func(_ context.Context, params customer.ListParams) ([]*user.User, int64, error) {
			gotParams = params
			return []*user.User{
				{ID: 3, Name: "Ada Customer", Email: "ada@munchdash.com", Role: user.RoleCustomer, Status: user.StatusActive, CreatedAt: now, UpdatedAt: now},
			}, 11, nil
		},
	}

	r := newCustomerTestRouter(t, store)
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

func TestCustomerView(t *testing.T) {
	t.Run("returns customer envelope", func(t *testing.T) {
		store := &fakeCustomerStore{
			findByIDFn: func(_ context.Context, id int64) (*user.User, error) {
				return &user.User{ID: id, Name: "Jane", Email: "jane@munchdash.com", Role: user.RoleCustomer, Status: user.StatusActive}, nil
			},
		}

		rec := doRequest(t, newCustomerTestRouter(t, store), http.MethodGet, "/api/admin/customers/5", nil)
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
		store := &fakeCustomerStore{
			findByIDFn: func(_ context.Context, _ int64) (*user.User, error) {
				return nil, customer.ErrNotCustomer
			},
		}

		rec := doRequest(t, newCustomerTestRouter(t, store), http.MethodGet, "/api/admin/customers/5", nil)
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
		store := &fakeCustomerStore{
			findByIDFn: func(_ context.Context, _ int64) (*user.User, error) {
				return nil, customer.ErrNotFound
			},
		}
		r := newCustomerTestRouter(t, store)

		if rec := doRequest(t, r, http.MethodGet, "/api/admin/customers/abc", nil); rec.Code != http.StatusNotFound {
			t.Fatalf("invalid id status = %d, want 404", rec.Code)
		}
		if rec := doRequest(t, r, http.MethodGet, "/api/admin/customers/999", nil); rec.Code != http.StatusNotFound {
			t.Fatalf("missing customer status = %d, want 404", rec.Code)
		}
	})
}

func TestCustomerOrders(t *testing.T) {
	var gotCustomerID int64
	var gotParams customer.OrderListParams

	store := &fakeCustomerStore{
		listOrdersFn: func(_ context.Context, customerID int64, params customer.OrderListParams) ([]*customer.Order, int64, error) {
			gotCustomerID = customerID
			gotParams = params
			return []*customer.Order{
				{ID: 10, OrderNumber: "ORD-001", Status: "delivered", CustomerID: customerID, TotalAmount: "45.00", OrderItems: []customer.OrderItem{}},
			}, 1, nil
		},
	}

	rec := doRequest(t, newCustomerTestRouter(t, store), http.MethodGet, "http://localhost:8080/api/admin/customers/7/orders?page=1&per_page=15&sort=total_amount:asc", nil)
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

func TestCustomerAddressesCRUD(t *testing.T) {
	t.Run("lists addresses inside success envelope", func(t *testing.T) {
		store := &fakeCustomerStore{
			listAddressesFn: func(_ context.Context, _ int64) ([]*customer.Address, error) {
				return []*customer.Address{}, nil
			},
		}

		rec := doRequest(t, newCustomerTestRouter(t, store), http.MethodGet, "/api/admin/customers/4/addresses", nil)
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
		store := &fakeCustomerStore{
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

		rec := doRequest(t, newCustomerTestRouter(t, store), http.MethodPost, "/api/admin/customers/4/addresses", map[string]any{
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
		rec := doRequest(t, newCustomerTestRouter(t, &fakeCustomerStore{}), http.MethodPost, "/api/admin/customers/4/addresses", map[string]any{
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
		store := &fakeCustomerStore{
			updateAddressFn: func(_ context.Context, customerID, addressID int64, params customer.UpdateAddressParams) (*customer.Address, error) {
				gotParams = params
				return &customer.Address{ID: addressID, UserID: customerID, Address: "Old", City: "Lagos", State: "Lagos"}, nil
			},
		}

		rec := doRequest(t, newCustomerTestRouter(t, store), http.MethodPut, "/api/admin/customers/4/addresses/9", map[string]any{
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
		rec := doRequest(t, newCustomerTestRouter(t, &fakeCustomerStore{}), http.MethodPut, "/api/admin/customers/4/addresses/9", map[string]any{
			"address": "",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422, body = %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("returns 404 when deleting missing or unowned address", func(t *testing.T) {
		store := &fakeCustomerStore{
			deleteAddressFn: func(_ context.Context, _, _ int64) error {
				return customer.ErrAddressNotFound
			},
		}

		rec := doRequest(t, newCustomerTestRouter(t, store), http.MethodDelete, "/api/admin/customers/4/addresses/99", nil)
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
		store := &fakeCustomerStore{
			deleteAddressFn: func(_ context.Context, _, _ int64) error {
				return nil
			},
		}

		rec := doRequest(t, newCustomerTestRouter(t, store), http.MethodDelete, "/api/admin/customers/4/addresses/9", nil)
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

func TestCustomerActivateAndDeactivate(t *testing.T) {
	store := &fakeCustomerStore{
		activateFn: func(_ context.Context, id int64) (*user.User, error) {
			return &user.User{ID: id, Name: "Jane", Email: "jane@munchdash.com", Role: user.RoleCustomer, Status: user.StatusActive}, nil
		},
		deactivateFn: func(_ context.Context, id int64) (*user.User, error) {
			return &user.User{ID: id, Name: "Jane", Email: "jane@munchdash.com", Role: user.RoleCustomer, Status: user.StatusInactive}, nil
		},
	}
	r := newCustomerTestRouter(t, store)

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
