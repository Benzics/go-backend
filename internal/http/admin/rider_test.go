package admin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/http/admin"
	"github.com/munchdash/go-backend/internal/rider"
	"github.com/munchdash/go-backend/internal/user"
)

type fakeRiderStore struct {
	listFn                 func(ctx context.Context, params rider.ListParams) ([]*user.User, int64, error)
	findByIDFn             func(ctx context.Context, id int64) (*user.User, error)
	activateFn             func(ctx context.Context, id int64) (*user.User, error)
	deactivateFn           func(ctx context.Context, id int64) (*user.User, error)
	updateDeliveryStatusFn func(ctx context.Context, id int64, status rider.DeliveryStatus) (*user.User, error)
	listOrdersFn           func(ctx context.Context, riderID int64, params rider.OrderListParams) ([]*rider.Order, int64, error)
}

func (f *fakeRiderStore) List(ctx context.Context, params rider.ListParams) ([]*user.User, int64, error) {
	return f.listFn(ctx, params)
}

func (f *fakeRiderStore) FindByID(ctx context.Context, id int64) (*user.User, error) {
	return f.findByIDFn(ctx, id)
}

func (f *fakeRiderStore) Activate(ctx context.Context, id int64) (*user.User, error) {
	return f.activateFn(ctx, id)
}

func (f *fakeRiderStore) Deactivate(ctx context.Context, id int64) (*user.User, error) {
	return f.deactivateFn(ctx, id)
}

func (f *fakeRiderStore) UpdateDeliveryStatus(ctx context.Context, id int64, status rider.DeliveryStatus) (*user.User, error) {
	return f.updateDeliveryStatusFn(ctx, id, status)
}

func (f *fakeRiderStore) ListOrders(ctx context.Context, riderID int64, params rider.OrderListParams) ([]*rider.Order, int64, error) {
	return f.listOrdersFn(ctx, riderID, params)
}

func newRiderTestRouter(t *testing.T, store *fakeRiderStore) http.Handler {
	t.Helper()

	h, err := admin.NewRiderHandler(admin.RiderHandlerOptions{Riders: store})
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Route("/api/admin/riders", func(r chi.Router) {
		r.Get("/", h.List)
		r.Route("/{id}", func(r chi.Router) {
			r.Get("/", h.View)
			r.Get("/orders", h.Orders)
			r.Post("/activate", h.Activate)
			r.Post("/deactivate", h.Deactivate)
			r.Put("/delivery-status", h.UpdateDeliveryStatus)
		})
	})

	return r
}

func TestRiderList(t *testing.T) {
	now := time.Now().UTC()
	var gotParams rider.ListParams

	store := &fakeRiderStore{
		listFn: func(_ context.Context, params rider.ListParams) ([]*user.User, int64, error) {
			gotParams = params
			return []*user.User{
				{ID: 3, Name: "Tunde Rider", Email: "tunde@munchdash.com", Role: user.RoleRider, Status: user.StatusActive, CreatedAt: now, UpdatedAt: now},
			}, 11, nil
		},
	}

	r := newRiderTestRouter(t, store)
	rec := doRequest(t, r, http.MethodGet, "http://localhost:8080/api/admin/riders?page=2&per_page=10&sort=name:asc&search=tunde", nil)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
	}
	if gotParams.Page != 2 || gotParams.PerPage != 10 || gotParams.SortField != "name" || gotParams.SortDirection != "asc" || gotParams.Search != "tunde" {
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

func TestRiderView(t *testing.T) {
	t.Run("returns rider envelope without sensitive fields", func(t *testing.T) {
		status := "online"
		store := &fakeRiderStore{
			findByIDFn: func(_ context.Context, id int64) (*user.User, error) {
				return &user.User{
					ID:             id,
					Name:           "Chidi",
					Email:          "chidi@munchdash.com",
					Password:       "secret-hash",
					Role:           user.RoleRider,
					Status:         user.StatusActive,
					DeliveryStatus: &status,
				}, nil
			},
		}

		rec := doRequest(t, newRiderTestRouter(t, store), http.MethodGet, "/api/admin/riders/5", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != true || body["message"] != "Rider retrieved successfully" {
			t.Fatalf("unexpected envelope: %v", body)
		}
		data := body["data"].(map[string]any)
		if data["id"] != float64(5) || data["email"] != "chidi@munchdash.com" || data["delivery_status"] != "online" {
			t.Fatalf("unexpected data: %v", data)
		}
		if _, leaked := data["password"]; leaked {
			t.Fatal("password must not be serialized")
		}
		if _, leaked := data["remember_token"]; leaked {
			t.Fatal("remember_token must not be serialized")
		}
	})

	t.Run("returns 404 when user is not a rider", func(t *testing.T) {
		store := &fakeRiderStore{
			findByIDFn: func(_ context.Context, _ int64) (*user.User, error) {
				return nil, rider.ErrNotRider
			},
		}

		rec := doRequest(t, newRiderTestRouter(t, store), http.MethodGet, "/api/admin/riders/5", nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != false || body["message"] != "User is not a rider" {
			t.Fatalf("unexpected error payload: %v", body)
		}
	})

	t.Run("returns 404 on invalid or missing rider id", func(t *testing.T) {
		store := &fakeRiderStore{
			findByIDFn: func(_ context.Context, _ int64) (*user.User, error) {
				return nil, rider.ErrNotFound
			},
		}
		r := newRiderTestRouter(t, store)

		if rec := doRequest(t, r, http.MethodGet, "/api/admin/riders/abc", nil); rec.Code != http.StatusNotFound {
			t.Fatalf("invalid id status = %d, want 404", rec.Code)
		}
		if rec := doRequest(t, r, http.MethodGet, "/api/admin/riders/999", nil); rec.Code != http.StatusNotFound {
			t.Fatalf("missing rider status = %d, want 404", rec.Code)
		}
	})
}

func TestRiderOrders(t *testing.T) {
	t.Run("returns paginated rider orders with parsed sort and pagination", func(t *testing.T) {
		var gotRiderID int64
		var gotParams rider.OrderListParams

		store := &fakeRiderStore{
			listOrdersFn: func(_ context.Context, riderID int64, params rider.OrderListParams) ([]*rider.Order, int64, error) {
				gotRiderID = riderID
				gotParams = params
				return []*rider.Order{
					{
						ID:          10,
						OrderNumber: "ORD-001",
						Status:      "delivered",
						RiderID:     &riderID,
						TotalAmount: "45.00",
						Customer:    &rider.OrderCustomer{ID: 2, Name: "Alice", Email: "alice@munchdash.com"},
						OrderItems:  []rider.OrderItem{},
					},
				}, 1, nil
			},
		}

		rec := doRequest(t, newRiderTestRouter(t, store), http.MethodGet, "http://localhost:8080/api/admin/riders/7/orders?page=1&per_page=15&sort=delivered_at:asc", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if gotRiderID != 7 || gotParams.PerPage != 15 || gotParams.SortField != "delivered_at" || gotParams.SortDirection != "asc" {
			t.Fatalf("unexpected order list args: id=%d params=%+v", gotRiderID, gotParams)
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["total"] != float64(1) || body["per_page"] != float64(15) {
			t.Fatalf("unexpected pagination response: %v", body)
		}
	})

	t.Run("returns 404 when user is not a rider", func(t *testing.T) {
		store := &fakeRiderStore{
			listOrdersFn: func(_ context.Context, _ int64, _ rider.OrderListParams) ([]*rider.Order, int64, error) {
				return nil, 0, rider.ErrNotRider
			},
		}

		rec := doRequest(t, newRiderTestRouter(t, store), http.MethodGet, "/api/admin/riders/7/orders", nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

func TestRiderActivateAndDeactivate(t *testing.T) {
	store := &fakeRiderStore{
		activateFn: func(_ context.Context, id int64) (*user.User, error) {
			return &user.User{ID: id, Name: "Chidi", Email: "chidi@munchdash.com", Role: user.RoleRider, Status: user.StatusActive}, nil
		},
		deactivateFn: func(_ context.Context, id int64) (*user.User, error) {
			return &user.User{ID: id, Name: "Chidi", Email: "chidi@munchdash.com", Role: user.RoleRider, Status: user.StatusInactive}, nil
		},
	}
	r := newRiderTestRouter(t, store)

	actRec := doRequest(t, r, http.MethodPost, "/api/admin/riders/4/activate", nil)
	if actRec.Code != http.StatusOK {
		t.Fatalf("activate status = %d, want 200", actRec.Code)
	}
	var actBody map[string]any
	if err := json.Unmarshal(actRec.Body.Bytes(), &actBody); err != nil {
		t.Fatal(err)
	}
	if actBody["success"] != true || actBody["message"] != "Rider activated successfully" {
		t.Fatalf("unexpected activate body: %v", actBody)
	}

	deactRec := doRequest(t, r, http.MethodPost, "/api/admin/riders/4/deactivate", nil)
	if deactRec.Code != http.StatusOK {
		t.Fatalf("deactivate status = %d, want 200", deactRec.Code)
	}
	var deactBody map[string]any
	if err := json.Unmarshal(deactRec.Body.Bytes(), &deactBody); err != nil {
		t.Fatal(err)
	}
	if deactBody["success"] != true || deactBody["message"] != "Rider deactivated successfully" {
		t.Fatalf("unexpected deactivate body: %v", deactBody)
	}
}

func TestRiderUpdateDeliveryStatus(t *testing.T) {
	t.Run("updates delivery status and returns success envelope", func(t *testing.T) {
		var gotID int64
		var gotStatus rider.DeliveryStatus

		store := &fakeRiderStore{
			updateDeliveryStatusFn: func(_ context.Context, id int64, status rider.DeliveryStatus) (*user.User, error) {
				gotID = id
				gotStatus = status
				s := string(status)
				return &user.User{
					ID:             id,
					Name:           "Chidi",
					Email:          "chidi@munchdash.com",
					Role:           user.RoleRider,
					Status:         user.StatusActive,
					DeliveryStatus: &s,
				}, nil
			},
		}

		rec := doRequest(t, newRiderTestRouter(t, store), http.MethodPut, "/api/admin/riders/4/delivery-status", map[string]any{
			"delivery_status": "busy",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if gotID != 4 || gotStatus != rider.DeliveryStatusBusy {
			t.Fatalf("unexpected update args: id=%d status=%q", gotID, gotStatus)
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != true || body["message"] != "Rider delivery status updated successfully" {
			t.Fatalf("unexpected body: %v", body)
		}
		data := body["data"].(map[string]any)
		if data["delivery_status"] != "busy" {
			t.Fatalf("unexpected data: %v", data)
		}
	})

	t.Run("validates missing and invalid delivery status", func(t *testing.T) {
		r := newRiderTestRouter(t, &fakeRiderStore{})

		missingRec := doRequest(t, r, http.MethodPut, "/api/admin/riders/4/delivery-status", map[string]any{})
		if missingRec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("missing status = %d, want 422, body = %s", missingRec.Code, missingRec.Body.String())
		}
		var missingBody map[string]any
		if err := json.Unmarshal(missingRec.Body.Bytes(), &missingBody); err != nil {
			t.Fatal(err)
		}
		missingErrs := missingBody["errors"].(map[string]any)["delivery_status"].([]any)
		if missingErrs[0] != "The delivery status field is required." {
			t.Fatalf("unexpected missing error: %v", missingBody)
		}

		invalidRec := doRequest(t, r, http.MethodPut, "/api/admin/riders/4/delivery-status", map[string]any{
			"delivery_status": "driving",
		})
		if invalidRec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid status = %d, want 422, body = %s", invalidRec.Code, invalidRec.Body.String())
		}
		var invalidBody map[string]any
		if err := json.Unmarshal(invalidRec.Body.Bytes(), &invalidBody); err != nil {
			t.Fatal(err)
		}
		invalidErrs := invalidBody["errors"].(map[string]any)["delivery_status"].([]any)
		if invalidErrs[0] != "The selected delivery status is invalid." {
			t.Fatalf("unexpected invalid error: %v", invalidBody)
		}
	})

	t.Run("returns 404 when user is not a rider", func(t *testing.T) {
		store := &fakeRiderStore{
			updateDeliveryStatusFn: func(_ context.Context, _ int64, _ rider.DeliveryStatus) (*user.User, error) {
				return nil, rider.ErrNotRider
			},
		}

		rec := doRequest(t, newRiderTestRouter(t, store), http.MethodPut, "/api/admin/riders/4/delivery-status", map[string]any{
			"delivery_status": "offline",
		})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != false || body["message"] != "User is not a rider" {
			t.Fatalf("unexpected error payload: %v", body)
		}
	})
}
