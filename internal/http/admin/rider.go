package admin

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/rider"
	"github.com/munchdash/go-backend/internal/user"
)

const (
	msgRiderNotFound              = "Rider not found"
	msgUserNotRider               = "User is not a rider"
	msgRiderRetrieved             = "Rider retrieved successfully"
	msgRiderActivated             = "Rider activated successfully"
	msgRiderDeactivated           = "Rider deactivated successfully"
	msgRiderDeliveryStatusUpdated = "Rider delivery status updated successfully"
)

type RiderStore interface {
	List(ctx context.Context, params rider.ListParams) ([]*user.User, int64, error)
	FindByID(ctx context.Context, id int64) (*user.User, error)
	Activate(ctx context.Context, id int64) (*user.User, error)
	Deactivate(ctx context.Context, id int64) (*user.User, error)
	UpdateDeliveryStatus(ctx context.Context, id int64, status rider.DeliveryStatus) (*user.User, error)
	ListOrders(ctx context.Context, riderID int64, params rider.OrderListParams) ([]*rider.Order, int64, error)
}

type RiderHandlerOptions struct {
	Riders RiderStore
}

type RiderHandler struct {
	riders RiderStore
}

func NewRiderHandler(opts RiderHandlerOptions) (*RiderHandler, error) {
	if opts.Riders == nil {
		return nil, errors.New("admin rider handler: Riders store is required")
	}

	return &RiderHandler{riders: opts.Riders}, nil
}

// List handles GET /api/admin/riders.
func (h *RiderHandler) List(w http.ResponseWriter, r *http.Request) {
	page, perPage := api.ParsePagination(r, defaultPerPage, maxPerPage)
	search := strings.TrimSpace(r.URL.Query().Get("search"))
	sortField, sortDir := parseSort(r.URL.Query().Get("sort"))

	riders, total, err := h.riders.List(r.Context(), rider.ListParams{
		Search:        search,
		SortField:     sortField,
		SortDirection: sortDir,
		Page:          page,
		PerPage:       perPage,
	})
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, api.NewPage(r, riders, total, page, perPage))
}

// View handles GET /api/admin/riders/{id}.
func (h *RiderHandler) View(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgRiderNotFound)
		return
	}

	u, err := h.riders.FindByID(r.Context(), id)
	if err != nil {
		writeRiderDomainError(w, r, err)
		return
	}

	writeSuccess(w, http.StatusOK, u, msgRiderRetrieved)
}

// Orders handles GET /api/admin/riders/{id}/orders.
func (h *RiderHandler) Orders(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgRiderNotFound)
		return
	}

	page, perPage := api.ParsePagination(r, defaultOrdersPerPage, maxPerPage)
	sortField, sortDir := parseOrderSort(r.URL.Query().Get("sort"))

	orders, total, err := h.riders.ListOrders(r.Context(), id, rider.OrderListParams{
		SortField:     sortField,
		SortDirection: sortDir,
		Page:          page,
		PerPage:       perPage,
	})
	if err != nil {
		writeRiderDomainError(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, api.NewPage(r, orders, total, page, perPage))
}

// Activate handles POST /api/admin/riders/{id}/activate.
func (h *RiderHandler) Activate(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgRiderNotFound)
		return
	}

	u, err := h.riders.Activate(r.Context(), id)
	if err != nil {
		writeRiderDomainError(w, r, err)
		return
	}

	writeSuccess(w, http.StatusOK, u, msgRiderActivated)
}

// Deactivate handles POST /api/admin/riders/{id}/deactivate.
func (h *RiderHandler) Deactivate(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgRiderNotFound)
		return
	}

	u, err := h.riders.Deactivate(r.Context(), id)
	if err != nil {
		writeRiderDomainError(w, r, err)
		return
	}

	writeSuccess(w, http.StatusOK, u, msgRiderDeactivated)
}

type updateDeliveryStatusRequest struct {
	DeliveryStatus rider.DeliveryStatus `json:"delivery_status" validate:"required,oneof=online busy offline"`
}

// UpdateDeliveryStatus handles PUT /api/admin/riders/{id}/delivery-status.
func (h *RiderHandler) UpdateDeliveryStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgRiderNotFound)
		return
	}

	var in updateDeliveryStatusRequest
	if err := api.DecodeAndValidate(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	u, err := h.riders.UpdateDeliveryStatus(r.Context(), id, in.DeliveryStatus)
	if err != nil {
		writeRiderDomainError(w, r, err)
		return
	}

	writeSuccess(w, http.StatusOK, u, msgRiderDeliveryStatusUpdated)
}

func writeRiderDomainError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, rider.ErrNotFound):
		writeFailure(w, http.StatusNotFound, msgRiderNotFound)
	case errors.Is(err, rider.ErrNotRider):
		writeFailure(w, http.StatusNotFound, msgUserNotRider)
	default:
		api.Error(w, r, err)
	}
}
