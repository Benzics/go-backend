package admin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/http/admin"
	"github.com/munchdash/go-backend/internal/order"
	"github.com/munchdash/go-backend/internal/user"
)

type fakeOrderStore struct {
	listFn         func(ctx context.Context, params order.ListParams) ([]*order.Order, int64, error)
	findByIDFn     func(ctx context.Context, id int64) (*order.Order, error)
	updateStatusFn func(ctx context.Context, id int64, status order.Status, notes *string, audit order.AuditMetadata) (*order.Order, order.Status, error)
	assignRiderFn  func(ctx context.Context, id int64, riderID *int64, audit order.AuditMetadata) (*order.Order, error)
	statisticsFn   func(ctx context.Context) (*order.Statistics, error)
}

func (f *fakeOrderStore) List(ctx context.Context, params order.ListParams) ([]*order.Order, int64, error) {
	return f.listFn(ctx, params)
}

func (f *fakeOrderStore) FindByID(ctx context.Context, id int64) (*order.Order, error) {
	return f.findByIDFn(ctx, id)
}

func (f *fakeOrderStore) UpdateStatus(ctx context.Context, id int64, status order.Status, notes *string, audit order.AuditMetadata) (*order.Order, order.Status, error) {
	return f.updateStatusFn(ctx, id, status, notes, audit)
}

func (f *fakeOrderStore) AssignRider(ctx context.Context, id int64, riderID *int64, audit order.AuditMetadata) (*order.Order, error) {
	return f.assignRiderFn(ctx, id, riderID, audit)
}

func (f *fakeOrderStore) Statistics(ctx context.Context) (*order.Statistics, error) {
	return f.statisticsFn(ctx)
}

func newOrderTestRouter(t *testing.T, store *fakeOrderStore) http.Handler {
	t.Helper()

	h, err := admin.NewOrderHandler(admin.OrderHandlerOptions{
		Orders: store,
		CurrentUser: func(_ context.Context) (*user.User, bool) {
			return &user.User{ID: 99, Name: "Admin", Email: "admin@munchdash.com", Role: user.RoleAdmin}, true
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Route("/api/admin/orders", func(r chi.Router) {
		r.Get("/", h.List)
		r.Get("/statistics", h.Statistics)
		r.Get("/status/{status}", h.ByStatus)
		r.Route("/{id}", func(r chi.Router) {
			r.Get("/", h.Show)
			r.Put("/status", h.UpdateStatus)
			r.Put("/rider", h.AssignRider)
		})
	})

	return r
}

func TestOrderList(t *testing.T) {
	t.Run("parses pagination, sort, search, and all filter parameters", func(t *testing.T) {
		now := time.Now().UTC()
		var gotParams order.ListParams

		ratings := []order.Rating{}
		store := &fakeOrderStore{
			listFn: func(_ context.Context, params order.ListParams) ([]*order.Order, int64, error) {
				gotParams = params
				return []*order.Order{
					{
						ID:            1,
						OrderNumber:   "ORD-100",
						Status:        order.StatusPending,
						Subtotal:      "20.00",
						TotalAmount:   "25.00",
						OrderPlacedAt: now,
						OrderItems:    []order.Item{},
						Ratings:       &ratings,
					},
				}, 1, nil
			},
		}

		url := "http://localhost:8080/api/admin/orders?page=2&per_page=10&sort=total_amount:asc&search=ORD&status=pending&kitchen_id=3&customer_id=4&rider_id=5&date_from=2026-11-01&date_to=2026-11-30&is_urgent=true&is_scheduled=false"
		rec := doRequest(t, newOrderTestRouter(t, store), http.MethodGet, url, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}

		if gotParams.Page != 2 || gotParams.PerPage != 10 {
			t.Fatalf("unexpected pagination: %+v", gotParams)
		}
		if gotParams.SortField != "total_amount" || gotParams.SortDirection != "asc" {
			t.Fatalf("unexpected sort: %+v", gotParams)
		}
		if gotParams.Search != "ORD" || gotParams.Status != "pending" {
			t.Fatalf("unexpected search/status: %+v", gotParams)
		}
		if gotParams.KitchenID == nil || *gotParams.KitchenID != 3 ||
			gotParams.CustomerID == nil || *gotParams.CustomerID != 4 ||
			gotParams.RiderID == nil || *gotParams.RiderID != 5 {
			t.Fatalf("unexpected id filters: %+v", gotParams)
		}
		if gotParams.DateFrom != "2026-11-01" || gotParams.DateTo != "2026-11-30" {
			t.Fatalf("unexpected date filters: %+v", gotParams)
		}
		if gotParams.IsUrgent == nil || !*gotParams.IsUrgent || gotParams.IsScheduled == nil || *gotParams.IsScheduled {
			t.Fatalf("unexpected boolean filters: %+v", gotParams)
		}
		if !gotParams.IncludeRatings {
			t.Fatal("expected IncludeRatings = true for index endpoint")
		}
	})

	t.Run("accepts legacy urgent and scheduled query params", func(t *testing.T) {
		var gotParams order.ListParams
		store := &fakeOrderStore{
			listFn: func(_ context.Context, params order.ListParams) ([]*order.Order, int64, error) {
				gotParams = params
				return []*order.Order{}, 0, nil
			},
		}

		rec := doRequest(t, newOrderTestRouter(t, store), http.MethodGet, "/api/admin/orders?urgent=true&scheduled=1", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if gotParams.IsUrgent == nil || !*gotParams.IsUrgent || gotParams.IsScheduled == nil || !*gotParams.IsScheduled {
			t.Fatalf("expected legacy urgent/scheduled filters to parse as true: %+v", gotParams)
		}
	})

	t.Run("rejects invalid date or id query filters with 422", func(t *testing.T) {
		rec := doRequest(t, newOrderTestRouter(t, &fakeOrderStore{}), http.MethodGet, "/api/admin/orders?date_from=not-a-date&kitchen_id=abc", nil)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422, body = %s", rec.Code, rec.Body.String())
		}
	})
}

func TestOrderShow(t *testing.T) {
	t.Run("returns order detail envelope", func(t *testing.T) {
		phone := "08012345678"
		ratings := []order.Rating{
			{
				ID:          1,
				OrderID:     12,
				RatingType:  "kitchen",
				Rating:      5,
				RatedByID:   7,
				RatedByUser: &order.RatedByUser{ID: 7, Name: "Ada", Phone: &phone},
			},
		}
		store := &fakeOrderStore{
			findByIDFn: func(_ context.Context, id int64) (*order.Order, error) {
				return &order.Order{
					ID:          id,
					OrderNumber: "ORD-012",
					Status:      order.StatusConfirmed,
					OrderItems:  []order.Item{},
					Ratings:     &ratings,
				}, nil
			},
		}

		rec := doRequest(t, newOrderTestRouter(t, store), http.MethodGet, "/api/admin/orders/12", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != true || body["message"] != "Order retrieved successfully" {
			t.Fatalf("unexpected envelope: %v", body)
		}
		data := body["data"].(map[string]any)
		if data["id"] != float64(12) || data["order_number"] != "ORD-012" {
			t.Fatalf("unexpected order payload: %v", data)
		}
		ratedBy := data["ratings"].([]any)[0].(map[string]any)["rated_by"].(map[string]any)
		if ratedBy["name"] != "Ada" || ratedBy["phone"] != phone {
			t.Fatalf("unexpected rated_by payload: %v", ratedBy)
		}
	})

	t.Run("returns 404 on invalid or missing order", func(t *testing.T) {
		store := &fakeOrderStore{
			findByIDFn: func(_ context.Context, _ int64) (*order.Order, error) {
				return nil, order.ErrNotFound
			},
		}
		r := newOrderTestRouter(t, store)

		if rec := doRequest(t, r, http.MethodGet, "/api/admin/orders/abc", nil); rec.Code != http.StatusNotFound {
			t.Fatalf("invalid id status = %d, want 404", rec.Code)
		}
		if rec := doRequest(t, r, http.MethodGet, "/api/admin/orders/999", nil); rec.Code != http.StatusNotFound {
			t.Fatalf("missing order status = %d, want 404", rec.Code)
		}
	})
}

func TestOrderUpdateStatus(t *testing.T) {
	t.Run("updates status and returns formatted transition message", func(t *testing.T) {
		var gotStatus order.Status
		var gotNotes *string
		var gotAudit order.AuditMetadata

		store := &fakeOrderStore{
			updateStatusFn: func(_ context.Context, id int64, status order.Status, notes *string, audit order.AuditMetadata) (*order.Order, order.Status, error) {
				gotStatus = status
				gotNotes = notes
				gotAudit = audit
				return &order.Order{ID: id, OrderNumber: "ORD-1", Status: status, OrderItems: []order.Item{}}, order.StatusPending, nil
			},
		}

		rec := doRequest(t, newOrderTestRouter(t, store), http.MethodPut, "/api/admin/orders/5/status", map[string]any{
			"status": "confirmed",
			"notes":  "Kitchen accepted",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if gotStatus != order.StatusConfirmed || gotNotes == nil || *gotNotes != "Kitchen accepted" {
			t.Fatalf("unexpected args: status=%q notes=%v", gotStatus, gotNotes)
		}
		if gotAudit.UserID == nil || *gotAudit.UserID != 99 {
			t.Fatalf("expected audit user_id = 99, got %+v", gotAudit)
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != true || body["message"] != "Order status updated from pending to confirmed" {
			t.Fatalf("unexpected body: %v", body)
		}
	})

	t.Run("returns 422 on disallowed transition", func(t *testing.T) {
		store := &fakeOrderStore{
			updateStatusFn: func(_ context.Context, _ int64, _ order.Status, _ *string, _ order.AuditMetadata) (*order.Order, order.Status, error) {
				return nil, "", &order.TransitionError{From: order.StatusPending, To: order.StatusDelivered}
			},
		}

		rec := doRequest(t, newOrderTestRouter(t, store), http.MethodPut, "/api/admin/orders/5/status", map[string]any{
			"status": "delivered",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != false || body["message"] != "Cannot transition from pending to delivered" {
			t.Fatalf("unexpected body: %v", body)
		}
	})

	t.Run("validates status and notes length", func(t *testing.T) {
		r := newOrderTestRouter(t, &fakeOrderStore{})

		rec := doRequest(t, r, http.MethodPut, "/api/admin/orders/5/status", map[string]any{
			"status": "invalid",
			"notes":  strings.Repeat("a", 501),
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		errs := body["errors"].(map[string]any)
		if errs["status"] == nil || errs["notes"] == nil {
			t.Fatalf("expected validation errors for status and notes, got %v", errs)
		}
	})
}

func TestOrderAssignRider(t *testing.T) {
	t.Run("assigns rider and supports null unassignment", func(t *testing.T) {
		var gotRiderID *int64
		store := &fakeOrderStore{
			assignRiderFn: func(_ context.Context, id int64, riderID *int64, _ order.AuditMetadata) (*order.Order, error) {
				gotRiderID = riderID
				return &order.Order{ID: id, RiderID: riderID, OrderItems: []order.Item{}}, nil
			},
		}
		r := newOrderTestRouter(t, store)

		rec := doRequest(t, r, http.MethodPut, "/api/admin/orders/8/rider", map[string]any{"rider_id": 4})
		if rec.Code != http.StatusOK {
			t.Fatalf("assign status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if gotRiderID == nil || *gotRiderID != 4 {
			t.Fatalf("gotRiderID = %v, want 4", gotRiderID)
		}

		rec = doRequest(t, r, http.MethodPut, "/api/admin/orders/8/rider", map[string]any{"rider_id": nil})
		if rec.Code != http.StatusOK {
			t.Fatalf("unassign status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if gotRiderID != nil {
			t.Fatalf("gotRiderID = %v, want nil", gotRiderID)
		}
	})

	t.Run("maps missing user and non-rider errors to 422", func(t *testing.T) {
		notFoundStore := &fakeOrderStore{
			assignRiderFn: func(_ context.Context, _ int64, _ *int64, _ order.AuditMetadata) (*order.Order, error) {
				return nil, order.ErrRiderNotFound
			},
		}
		rec := doRequest(t, newOrderTestRouter(t, notFoundStore), http.MethodPut, "/api/admin/orders/8/rider", map[string]any{"rider_id": 999})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("missing rider status = %d, want 422, body = %s", rec.Code, rec.Body.String())
		}

		notRiderStore := &fakeOrderStore{
			assignRiderFn: func(_ context.Context, _ int64, _ *int64, _ order.AuditMetadata) (*order.Order, error) {
				return nil, order.ErrUserNotRider
			},
		}
		rec = doRequest(t, newOrderTestRouter(t, notRiderStore), http.MethodPut, "/api/admin/orders/8/rider", map[string]any{"rider_id": 3})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("non-rider status = %d, want 422, body = %s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != false || body["message"] != "User is not a rider" {
			t.Fatalf("unexpected body: %v", body)
		}
	})

	t.Run("validates non-integer rider_id", func(t *testing.T) {
		rec := doRequest(t, newOrderTestRouter(t, &fakeOrderStore{}), http.MethodPut, "/api/admin/orders/8/rider", map[string]any{"rider_id": "abc"})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422, body = %s", rec.Code, rec.Body.String())
		}
	})
}

func TestOrderStatistics(t *testing.T) {
	store := &fakeOrderStore{
		statisticsFn: func(_ context.Context) (*order.Statistics, error) {
			return &order.Statistics{
				TotalOrders:       10,
				DeliveredOrders:   4,
				TotalRevenue:      "120.50",
				AverageOrderValue: "30.13",
			}, nil
		},
	}

	rec := doRequest(t, newOrderTestRouter(t, store), http.MethodGet, "/api/admin/orders/statistics", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["success"] != true || body["message"] != "Order statistics retrieved successfully" {
		t.Fatalf("unexpected envelope: %v", body)
	}
	data := body["data"].(map[string]any)
	if data["total_orders"] != float64(10) || data["total_revenue"] != "120.50" || data["average_order_value"] != "30.13" {
		t.Fatalf("unexpected statistics payload: %v", data)
	}
}

func TestOrdersByStatus(t *testing.T) {
	t.Run("lists orders for valid status without ratings", func(t *testing.T) {
		var gotParams order.ListParams
		store := &fakeOrderStore{
			listFn: func(_ context.Context, params order.ListParams) ([]*order.Order, int64, error) {
				gotParams = params
				return []*order.Order{{ID: 2, Status: order.StatusReady, OrderItems: []order.Item{}}}, 1, nil
			},
		}

		rec := doRequest(t, newOrderTestRouter(t, store), http.MethodGet, "/api/admin/orders/status/ready?page=1&per_page=10&sort=order_number:asc&search=ORD", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if gotParams.Status != "ready" || gotParams.Search != "ORD" || gotParams.SortField != "order_number" || gotParams.SortDirection != "asc" {
			t.Fatalf("unexpected params: %+v", gotParams)
		}
		if gotParams.IncludeRatings {
			t.Fatal("expected IncludeRatings = false for byStatus endpoint")
		}
	})

	t.Run("returns 422 for invalid status", func(t *testing.T) {
		rec := doRequest(t, newOrderTestRouter(t, &fakeOrderStore{}), http.MethodGet, "/api/admin/orders/status/bogus", nil)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422, body = %s", rec.Code, rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["success"] != false || body["message"] != "Invalid status" {
			t.Fatalf("unexpected body: %v", body)
		}
	})
}
