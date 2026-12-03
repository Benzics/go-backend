package admin

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/order"
	"github.com/munchdash/go-backend/internal/user"
)

const (
	msgOrderNotFound       = "Order not found"
	msgOrderRetrieved      = "Order retrieved successfully"
	msgOrderStatsRetrieved = "Order statistics retrieved successfully"
	msgRiderAssigned       = "Rider assignment updated successfully"
	msgInvalidOrderStatus  = "Invalid status"
)

type OrderStore interface {
	List(ctx context.Context, params order.ListParams) ([]*order.Order, int64, error)
	FindByID(ctx context.Context, id int64) (*order.Order, error)
	UpdateStatus(ctx context.Context, id int64, status order.Status, notes *string, audit order.AuditMetadata) (*order.Order, order.Status, error)
	AssignRider(ctx context.Context, id int64, riderID *int64, audit order.AuditMetadata) (*order.Order, error)
	Statistics(ctx context.Context) (*order.Statistics, error)
}

type OrderHandlerOptions struct {
	Orders      OrderStore
	CurrentUser func(context.Context) (*user.User, bool)
}

type OrderHandler struct {
	orders      OrderStore
	currentUser func(context.Context) (*user.User, bool)
}

func NewOrderHandler(opts OrderHandlerOptions) (*OrderHandler, error) {
	if opts.Orders == nil {
		return nil, errors.New("admin order handler: Orders store is required")
	}

	return &OrderHandler{
		orders:      opts.Orders,
		currentUser: opts.CurrentUser,
	}, nil
}

// List handles GET /api/admin/orders.
func (h *OrderHandler) List(w http.ResponseWriter, r *http.Request) {
	page, perPage := api.ParsePagination(r, defaultOrdersPerPage, maxPerPage)
	q := r.URL.Query()
	sortField, sortDir := parseOrderSort(q.Get("sort"))

	errs := api.ValidationErrors{}
	dateFrom := parseQueryDate(errs, "date_from", q.Get("date_from"))
	dateTo := parseQueryDate(errs, "date_to", q.Get("date_to"))
	kitchenID := parseQueryPositiveInt64(errs, "kitchen_id", q.Get("kitchen_id"))
	customerID := parseQueryPositiveInt64(errs, "customer_id", q.Get("customer_id"))
	riderID := parseQueryPositiveInt64(errs, "rider_id", q.Get("rider_id"))
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	orders, total, err := h.orders.List(r.Context(), order.ListParams{
		Search:         strings.TrimSpace(q.Get("search")),
		Status:         strings.TrimSpace(q.Get("status")),
		KitchenID:      kitchenID,
		CustomerID:     customerID,
		RiderID:        riderID,
		DateFrom:       dateFrom,
		DateTo:         dateTo,
		IsUrgent:       parseFlagQuery(q.Get("is_urgent"), q.Get("urgent")),
		IsScheduled:    parseFlagQuery(q.Get("is_scheduled"), q.Get("scheduled")),
		SortField:      sortField,
		SortDirection:  sortDir,
		Page:           page,
		PerPage:        perPage,
		IncludeRatings: true,
	})
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, api.NewPage(r, orders, total, page, perPage))
}

// Show handles GET /api/admin/orders/{id}.
func (h *OrderHandler) Show(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgOrderNotFound)
		return
	}

	o, err := h.orders.FindByID(r.Context(), id)
	if err != nil {
		writeOrderDomainError(w, r, err)
		return
	}

	writeSuccess(w, http.StatusOK, o, msgOrderRetrieved)
}

type updateOrderStatusRequest struct {
	Status order.Status `json:"status" validate:"required,oneof=pending confirmed preparing ready out_for_delivery delivered cancelled"`
	Notes  *string      `json:"notes" validate:"omitempty,max=500"`
}

// UpdateStatus handles PUT /api/admin/orders/{id}/status.
func (h *OrderHandler) UpdateStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgOrderNotFound)
		return
	}

	var in updateOrderStatusRequest
	if err := api.DecodeAndValidate(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	updated, oldStatus, err := h.orders.UpdateStatus(r.Context(), id, in.Status, in.Notes, h.auditMeta(r))
	if err != nil {
		writeOrderDomainError(w, r, err)
		return
	}

	writeSuccess(w, http.StatusOK, updated, fmt.Sprintf("Order status updated from %s to %s", oldStatus, in.Status))
}

type assignRiderRequest struct {
	RiderID optionalInt64 `json:"rider_id"`
}

// AssignRider handles PUT /api/admin/orders/{id}/rider.
func (h *OrderHandler) AssignRider(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgOrderNotFound)
		return
	}

	var in assignRiderRequest
	if err := api.DecodeAndValidate(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	var riderID *int64
	if in.RiderID.set && !in.RiderID.null {
		if in.RiderID.invalid {
			api.Error(w, r, api.ValidationErrors{"rider_id": {"The rider id field must be an integer."}})
			return
		}
		if in.RiderID.value <= 0 {
			api.Error(w, r, api.ValidationErrors{"rider_id": {"The selected rider id is invalid."}})
			return
		}
		v := in.RiderID.value
		riderID = &v
	}

	updated, err := h.orders.AssignRider(r.Context(), id, riderID, h.auditMeta(r))
	if err != nil {
		writeOrderDomainError(w, r, err)
		return
	}

	writeSuccess(w, http.StatusOK, updated, msgRiderAssigned)
}

// Statistics handles GET /api/admin/orders/statistics.
func (h *OrderHandler) Statistics(w http.ResponseWriter, r *http.Request) {
	stats, err := h.orders.Statistics(r.Context())
	if err != nil {
		api.Error(w, r, err)
		return
	}

	writeSuccess(w, http.StatusOK, stats, msgOrderStatsRetrieved)
}

// ByStatus handles GET /api/admin/orders/status/{status}.
func (h *OrderHandler) ByStatus(w http.ResponseWriter, r *http.Request) {
	status := order.Status(strings.TrimSpace(chi.URLParam(r, "status")))
	if !order.IsValidStatus(status) {
		writeFailure(w, http.StatusUnprocessableEntity, msgInvalidOrderStatus)
		return
	}

	page, perPage := api.ParsePagination(r, defaultOrdersPerPage, maxPerPage)
	q := r.URL.Query()
	sortField, sortDir := parseOrderSort(q.Get("sort"))

	orders, total, err := h.orders.List(r.Context(), order.ListParams{
		Search:         strings.TrimSpace(q.Get("search")),
		Status:         string(status),
		SortField:      sortField,
		SortDirection:  sortDir,
		Page:           page,
		PerPage:        perPage,
		IncludeRatings: false,
	})
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, api.NewPage(r, orders, total, page, perPage))
}

func (h *OrderHandler) auditMeta(r *http.Request) order.AuditMetadata {
	var userID *int64
	if h.currentUser != nil {
		if u, ok := h.currentUser(r.Context()); ok && u != nil {
			id := u.ID
			userID = &id
		}
	}

	ip := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(ip); err == nil {
		ip = host
	}

	url := r.URL.RequestURI()
	if r.Host != "" {
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		url = scheme + "://" + r.Host + url
	}

	return order.AuditMetadata{
		UserID:    userID,
		URL:       url,
		IPAddress: ip,
		UserAgent: r.UserAgent(),
	}
}

func writeOrderDomainError(w http.ResponseWriter, r *http.Request, err error) {
	var transitionErr *order.TransitionError

	switch {
	case errors.Is(err, order.ErrNotFound):
		writeFailure(w, http.StatusNotFound, msgOrderNotFound)
	case errors.As(err, &transitionErr):
		writeFailure(w, http.StatusUnprocessableEntity, transitionErr.Error())
	case errors.Is(err, order.ErrRiderNotFound):
		api.Error(w, r, api.ValidationErrors{"rider_id": {"The selected rider id is invalid."}})
	case errors.Is(err, order.ErrUserNotRider):
		writeFailure(w, http.StatusUnprocessableEntity, msgUserNotRider)
	default:
		api.Error(w, r, err)
	}
}

func parseQueryPositiveInt64(errs api.ValidationErrors, field, raw string) *int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		errs.Add(field, fmt.Sprintf("The %s field must be a valid integer.", strings.ReplaceAll(field, "_", " ")))
		return nil
	}

	return &v
}

func parseQueryDate(errs api.ValidationErrors, field, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}

	if parsed, err := time.Parse("2006-01-02", raw); err == nil {
		return parsed.Format("2006-01-02")
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		return parsed.UTC().Format("2006-01-02")
	}

	errs.Add(field, fmt.Sprintf("The %s field must be a valid date.", strings.ReplaceAll(field, "_", " ")))
	return ""
}

// parseFlagQuery supports both the frontend's boolean query params (is_urgent=true/false,
// is_scheduled=true/false) and Laravel's legacy truthy params (urgent=true/1, scheduled=true/1).
func parseFlagQuery(primary, legacy string) *bool {
	if raw := strings.TrimSpace(primary); raw != "" {
		switch strings.ToLower(raw) {
		case "true", "1":
			v := true
			return &v
		case "false", "0":
			v := false
			return &v
		}
	}

	if raw := strings.TrimSpace(legacy); raw != "" {
		switch strings.ToLower(raw) {
		case "true", "1":
			v := true
			return &v
		}
	}

	return nil
}
