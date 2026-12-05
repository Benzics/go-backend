package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/setting"
)

const (
	msgSettingsRetrieved = "Settings retrieved successfully"
	msgSettingsUpdated   = "Settings updated successfully"
	msgCurrencyRequired  = "Currency is required."
	msgCurrencyInvalid   = "Currency must be either NGN or USD."
	msgSalesLimitInvalid = "Unregistered business sales limit must be a valid non-negative amount."
)

type SettingStore interface {
	All(ctx context.Context) (map[string]string, error)
	SetValues(ctx context.Context, values map[string]string) (map[string]string, error)
}

type SettingHandlerOptions struct {
	Settings SettingStore
}

type SettingHandler struct {
	settings SettingStore
}

func NewSettingHandler(opts SettingHandlerOptions) (*SettingHandler, error) {
	if opts.Settings == nil {
		return nil, errors.New("admin setting handler: Settings store is required")
	}

	return &SettingHandler{settings: opts.Settings}, nil
}

// Index handles GET /api/admin/settings.
func (h *SettingHandler) Index(w http.ResponseWriter, r *http.Request) {
	settings, err := h.settings.All(r.Context())
	if err != nil {
		api.Error(w, r, err)
		return
	}
	if settings == nil {
		settings = map[string]string{}
	}

	writeSuccess(w, http.StatusOK, settings, msgSettingsRetrieved)
}

type updateSettingsRequest struct {
	Currency               optionalString        `json:"currency"`
	UnregisteredSalesLimit optionalNumericString `json:"unregistered_sales_limit"`
}

// Update handles PUT /api/admin/settings.
func (h *SettingHandler) Update(w http.ResponseWriter, r *http.Request) {
	var in updateSettingsRequest
	if err := api.DecodeAndValidate(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	values, errs := in.validate()
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	settings, err := h.settings.SetValues(r.Context(), values)
	if err != nil {
		api.Error(w, r, err)
		return
	}
	if settings == nil {
		settings = map[string]string{}
	}

	writeSuccess(w, http.StatusOK, settings, msgSettingsUpdated)
}

func (req *updateSettingsRequest) validate() (map[string]string, api.ValidationErrors) {
	errs := api.ValidationErrors{}
	values := map[string]string{}

	if !req.Currency.set || req.Currency.null {
		errs.Add(setting.KeyCurrency, msgCurrencyRequired)
	} else if req.Currency.invalid {
		errs.Add(setting.KeyCurrency, "The currency field must be a string.")
	} else {
		currency := strings.TrimSpace(req.Currency.value)
		if currency == "" {
			errs.Add(setting.KeyCurrency, msgCurrencyRequired)
		} else if !setting.IsValidCurrency(currency) {
			errs.Add(setting.KeyCurrency, msgCurrencyInvalid)
		} else {
			values[setting.KeyCurrency] = currency
		}
	}

	if req.UnregisteredSalesLimit.set {
		if req.UnregisteredSalesLimit.null || req.UnregisteredSalesLimit.invalid {
			errs.Add(setting.KeyUnregisteredSalesLimit, msgSalesLimitInvalid)
		} else {
			normalized, ok := setting.NormalizeSalesLimit(req.UnregisteredSalesLimit.value)
			if !ok {
				errs.Add(setting.KeyUnregisteredSalesLimit, msgSalesLimitInvalid)
			} else {
				values[setting.KeyUnregisteredSalesLimit] = normalized
			}
		}
	}

	return values, errs
}

type optionalNumericString struct {
	set     bool
	null    bool
	invalid bool
	value   string
}

func (o *optionalNumericString) UnmarshalJSON(data []byte) error {
	o.set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		o.null = true
		return nil
	}

	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		o.value = s
		return nil
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var num json.Number
	if err := dec.Decode(&num); err == nil {
		o.value = num.String()
		return nil
	}

	o.invalid = true
	return nil
}
