package customer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/user"
)

const (
	defaultPerPage       = 20
	defaultOrdersPerPage = 15
	maxPerPage           = 100

	msgCustomerNotFound   = "Customer not found"
	msgUserNotCustomer    = "User is not a customer"
	msgAddressNotFound    = "Address not found"
	msgCustomerRetrieved  = "Customer retrieved successfully"
	msgCustomerActivated  = "Customer activated successfully"
	msgCustomerDeactivate = "Customer deactivated successfully"
	msgAddressCreated     = "Address created successfully"
	msgAddressUpdated     = "Address updated successfully"
	msgAddressDeleted     = "Address deleted successfully"
)

type Store interface {
	List(ctx context.Context, params ListParams) ([]*user.User, int64, error)
	FindByID(ctx context.Context, id int64) (*user.User, error)
	Activate(ctx context.Context, id int64) (*user.User, error)
	Deactivate(ctx context.Context, id int64) (*user.User, error)
	ListOrders(ctx context.Context, customerID int64, params OrderListParams) ([]*Order, int64, error)
	ListAddresses(ctx context.Context, customerID int64) ([]*Address, error)
	CreateAddress(ctx context.Context, customerID int64, params CreateAddressParams) (*Address, error)
	UpdateAddress(ctx context.Context, customerID, addressID int64, params UpdateAddressParams) (*Address, error)
	DeleteAddress(ctx context.Context, customerID, addressID int64) error
}

type HandlerOptions struct {
	Customers Store
}

type Handler struct {
	customers Store
}

func NewHandler(opts HandlerOptions) (*Handler, error) {
	if opts.Customers == nil {
		return nil, errors.New("customer handler: Customers store is required")
	}

	return &Handler{customers: opts.Customers}, nil
}

// AdminList handles GET /api/admin/customers.
func (h *Handler) AdminList(w http.ResponseWriter, r *http.Request) {
	page, perPage := api.ParsePagination(r, defaultPerPage, maxPerPage)
	search := strings.TrimSpace(r.URL.Query().Get("search"))
	sortField, sortDir := parseSort(r.URL.Query().Get("sort"))

	customers, total, err := h.customers.List(r.Context(), ListParams{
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

	api.JSON(w, http.StatusOK, api.NewPage(r, customers, total, page, perPage))
}

// AdminView handles GET /api/admin/customers/{id}.
func (h *Handler) AdminView(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgCustomerNotFound)
		return
	}

	c, err := h.customers.FindByID(r.Context(), id)
	if err != nil {
		writeDomainError(w, r, err)
		return
	}

	writeSuccess(w, http.StatusOK, c, msgCustomerRetrieved)
}

// AdminOrders handles GET /api/admin/customers/{id}/orders.
func (h *Handler) AdminOrders(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgCustomerNotFound)
		return
	}

	page, perPage := api.ParsePagination(r, defaultOrdersPerPage, maxPerPage)
	sortField, sortDir := parseOrderSort(r.URL.Query().Get("sort"))

	orders, total, err := h.customers.ListOrders(r.Context(), id, OrderListParams{
		SortField:     sortField,
		SortDirection: sortDir,
		Page:          page,
		PerPage:       perPage,
	})
	if err != nil {
		writeDomainError(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, api.NewPage(r, orders, total, page, perPage))
}

// AdminAddresses handles GET /api/admin/customers/{id}/addresses.
func (h *Handler) AdminAddresses(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgCustomerNotFound)
		return
	}

	addresses, err := h.customers.ListAddresses(r.Context(), id)
	if err != nil {
		writeDomainError(w, r, err)
		return
	}
	if addresses == nil {
		addresses = []*Address{}
	}

	api.JSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    addresses,
	})
}

// AdminStoreAddress handles POST /api/admin/customers/{id}/addresses.
func (h *Handler) AdminStoreAddress(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgCustomerNotFound)
		return
	}

	var in addressRequest
	if err := api.DecodeAndValidate(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	params, errs := in.toCreateParams()
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	address, err := h.customers.CreateAddress(r.Context(), id, params)
	if err != nil {
		writeDomainError(w, r, err)
		return
	}

	writeSuccess(w, http.StatusCreated, address, msgAddressCreated)
}

// AdminUpdateAddress handles PUT /api/admin/customers/{id}/addresses/{addressId}.
func (h *Handler) AdminUpdateAddress(w http.ResponseWriter, r *http.Request) {
	customerID, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgCustomerNotFound)
		return
	}
	addressID, ok := parseURLID(r, "addressId")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgAddressNotFound)
		return
	}

	var in addressRequest
	if err := api.DecodeAndValidate(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	params, errs := in.toUpdateParams()
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	address, err := h.customers.UpdateAddress(r.Context(), customerID, addressID, params)
	if err != nil {
		writeDomainError(w, r, err)
		return
	}

	writeSuccess(w, http.StatusOK, address, msgAddressUpdated)
}

// AdminDestroyAddress handles DELETE /api/admin/customers/{id}/addresses/{addressId}.
func (h *Handler) AdminDestroyAddress(w http.ResponseWriter, r *http.Request) {
	customerID, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgCustomerNotFound)
		return
	}
	addressID, ok := parseURLID(r, "addressId")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgAddressNotFound)
		return
	}

	if err := h.customers.DeleteAddress(r.Context(), customerID, addressID); err != nil {
		writeDomainError(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": msgAddressDeleted,
	})
}

// AdminActivate handles POST /api/admin/customers/{id}/activate.
func (h *Handler) AdminActivate(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgCustomerNotFound)
		return
	}

	c, err := h.customers.Activate(r.Context(), id)
	if err != nil {
		writeDomainError(w, r, err)
		return
	}

	writeSuccess(w, http.StatusOK, c, msgCustomerActivated)
}

// AdminDeactivate handles POST /api/admin/customers/{id}/deactivate.
func (h *Handler) AdminDeactivate(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		writeFailure(w, http.StatusNotFound, msgCustomerNotFound)
		return
	}

	c, err := h.customers.Deactivate(r.Context(), id)
	if err != nil {
		writeDomainError(w, r, err)
		return
	}

	writeSuccess(w, http.StatusOK, c, msgCustomerDeactivate)
}

func writeSuccess(w http.ResponseWriter, status int, data any, message string) {
	api.JSON(w, status, map[string]any{
		"success": true,
		"data":    data,
		"message": message,
	})
}

func writeFailure(w http.ResponseWriter, status int, message string) {
	api.JSON(w, status, map[string]any{
		"success": false,
		"message": message,
	})
}

func writeDomainError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeFailure(w, http.StatusNotFound, msgCustomerNotFound)
	case errors.Is(err, ErrNotCustomer):
		writeFailure(w, http.StatusNotFound, msgUserNotCustomer)
	case errors.Is(err, ErrAddressNotFound):
		writeFailure(w, http.StatusNotFound, msgAddressNotFound)
	default:
		api.Error(w, r, err)
	}
}

func parseURLID(r *http.Request, param string) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, param), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}

	return id, true
}

func parseSort(raw string) (field, direction string) {
	field, direction, ok := strings.Cut(raw, ":")
	if !ok {
		return "", ""
	}

	return strings.TrimSpace(field), strings.TrimSpace(direction)
}

func parseOrderSort(raw string) (field, direction string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "order_placed_at", "desc"
	}

	field, direction, hasDir := strings.Cut(raw, ":")
	field = strings.TrimSpace(field)
	if !hasDir {
		return field, "desc"
	}

	return field, strings.TrimSpace(direction)
}

type addressRequest struct {
	Label        optionalString     `json:"label"`
	ContactName  optionalString     `json:"contact_name"`
	ContactPhone optionalString     `json:"contact_phone"`
	Address      optionalString     `json:"address"`
	City         optionalString     `json:"city"`
	State        optionalString     `json:"state"`
	PostalCode   optionalString     `json:"postal_code"`
	Latitude     optionalCoordinate `json:"latitude"`
	Longitude    optionalCoordinate `json:"longitude"`
	IsDefault    optionalBool       `json:"is_default"`
}

func (req *addressRequest) toCreateParams() (CreateAddressParams, api.ValidationErrors) {
	errs := api.ValidationErrors{}

	label := validateNullableString(errs, "label", req.Label, 100)
	contactName := validateNullableString(errs, "contact_name", req.ContactName, 255)
	contactPhone := validateNullableString(errs, "contact_phone", req.ContactPhone, 20)
	address := validateRequiredString(errs, "address", req.Address, 500)
	city := validateRequiredString(errs, "city", req.City, 255)
	state := validateRequiredString(errs, "state", req.State, 255)
	postalCode := validateNullableString(errs, "postal_code", req.PostalCode, 20)
	latitude := validateCoordinate(errs, "latitude", req.Latitude, -90, 90)
	longitude := validateCoordinate(errs, "longitude", req.Longitude, -180, 180)
	isDefault := validateOptionalBool(errs, "is_default", req.IsDefault)

	return CreateAddressParams{
		Label:        label.Value,
		ContactName:  contactName.Value,
		ContactPhone: contactPhone.Value,
		Address:      address,
		City:         city,
		State:        state,
		PostalCode:   postalCode.Value,
		Latitude:     latitude.Value,
		Longitude:    longitude.Value,
		IsDefault:    isDefault != nil && *isDefault,
	}, errs
}

func (req *addressRequest) toUpdateParams() (UpdateAddressParams, api.ValidationErrors) {
	errs := api.ValidationErrors{}

	params := UpdateAddressParams{
		Label:        validateNullableString(errs, "label", req.Label, 100),
		ContactName:  validateNullableString(errs, "contact_name", req.ContactName, 255),
		ContactPhone: validateNullableString(errs, "contact_phone", req.ContactPhone, 20),
		PostalCode:   validateNullableString(errs, "postal_code", req.PostalCode, 20),
		Latitude:     validateCoordinate(errs, "latitude", req.Latitude, -90, 90),
		Longitude:    validateCoordinate(errs, "longitude", req.Longitude, -180, 180),
		IsDefault:    validateOptionalBool(errs, "is_default", req.IsDefault),
	}

	if req.Address.set {
		v := validateRequiredString(errs, "address", req.Address, 500)
		params.Address = &v
	}
	if req.City.set {
		v := validateRequiredString(errs, "city", req.City, 255)
		params.City = &v
	}
	if req.State.set {
		v := validateRequiredString(errs, "state", req.State, 255)
		params.State = &v
	}

	return params, errs
}

func validateRequiredString(errs api.ValidationErrors, field string, opt optionalString, maxLen int) string {
	attr := strings.ReplaceAll(field, "_", " ")
	if !opt.set || opt.null {
		errs.Add(field, fmt.Sprintf("The %s field is required.", attr))
		return ""
	}
	if opt.invalid {
		errs.Add(field, fmt.Sprintf("The %s field must be a string.", attr))
		return ""
	}
	trimmed := strings.TrimSpace(opt.value)
	if trimmed == "" {
		errs.Add(field, fmt.Sprintf("The %s field is required.", attr))
		return ""
	}
	if utf8.RuneCountInString(trimmed) > maxLen {
		errs.Add(field, fmt.Sprintf("The %s field must not be greater than %d characters.", attr, maxLen))
		return ""
	}
	return trimmed
}

func validateNullableString(errs api.ValidationErrors, field string, opt optionalString, maxLen int) NullableField[string] {
	if !opt.set {
		return NullableField[string]{}
	}
	attr := strings.ReplaceAll(field, "_", " ")
	if opt.null {
		return NullableField[string]{Set: true, Value: nil}
	}
	if opt.invalid {
		errs.Add(field, fmt.Sprintf("The %s field must be a string.", attr))
		return NullableField[string]{Set: true}
	}
	trimmed := strings.TrimSpace(opt.value)
	if trimmed == "" {
		return NullableField[string]{Set: true, Value: nil}
	}
	if utf8.RuneCountInString(trimmed) > maxLen {
		errs.Add(field, fmt.Sprintf("The %s field must not be greater than %d characters.", attr, maxLen))
		return NullableField[string]{Set: true}
	}
	return NullableField[string]{Set: true, Value: &trimmed}
}

func validateCoordinate(errs api.ValidationErrors, field string, opt optionalCoordinate, minVal, maxVal float64) NullableField[string] {
	if !opt.set {
		return NullableField[string]{}
	}
	if opt.null {
		return NullableField[string]{Set: true, Value: nil}
	}
	attr := strings.ReplaceAll(field, "_", " ")
	if opt.invalid || math.IsNaN(opt.value) || math.IsInf(opt.value, 0) {
		errs.Add(field, fmt.Sprintf("The %s field must be a number.", attr))
		return NullableField[string]{Set: true}
	}
	if opt.value < minVal || opt.value > maxVal {
		errs.Add(field, fmt.Sprintf("The %s field must be between %.0f and %.0f.", attr, minVal, maxVal))
		return NullableField[string]{Set: true}
	}
	formatted := strconv.FormatFloat(opt.value, 'f', 8, 64)
	return NullableField[string]{Set: true, Value: &formatted}
}

func validateOptionalBool(errs api.ValidationErrors, field string, opt optionalBool) *bool {
	if !opt.set {
		return nil
	}
	attr := strings.ReplaceAll(field, "_", " ")
	if opt.null || opt.invalid {
		errs.Add(field, fmt.Sprintf("The %s field must be true or false.", attr))
		return nil
	}
	v := opt.value
	return &v
}

type optionalString struct {
	set     bool
	null    bool
	invalid bool
	value   string
}

func (o *optionalString) UnmarshalJSON(data []byte) error {
	o.set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		o.null = true
		return nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		o.invalid = true
		return nil
	}
	o.value = s
	return nil
}

type optionalCoordinate struct {
	set     bool
	null    bool
	invalid bool
	value   float64
}

func (o *optionalCoordinate) UnmarshalJSON(data []byte) error {
	o.set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		o.null = true
		return nil
	}

	var f float64
	if err := json.Unmarshal(trimmed, &f); err == nil {
		o.value = f
		return nil
	}

	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" {
			o.null = true
			return nil
		}
		parsed, err := strconv.ParseFloat(s, 64)
		if err != nil {
			o.invalid = true
			return nil
		}
		o.value = parsed
		return nil
	}

	o.invalid = true
	return nil
}

type optionalBool struct {
	set     bool
	null    bool
	invalid bool
	value   bool
}

func (o *optionalBool) UnmarshalJSON(data []byte) error {
	o.set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		o.null = true
		return nil
	}

	var b bool
	if err := json.Unmarshal(trimmed, &b); err == nil {
		o.value = b
		return nil
	}

	var n int
	if err := json.Unmarshal(trimmed, &n); err == nil && (n == 0 || n == 1) {
		o.value = n == 1
		return nil
	}

	o.invalid = true
	return nil
}
