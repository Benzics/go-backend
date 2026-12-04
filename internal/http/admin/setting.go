package admin

import (
	"context"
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
	Currency optionalString `json:"currency"`
}

// Update handles PUT /api/admin/settings.
func (h *SettingHandler) Update(w http.ResponseWriter, r *http.Request) {
	var in updateSettingsRequest
	if err := api.DecodeAndValidate(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	currency, errs := in.validate()
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	settings, err := h.settings.SetValues(r.Context(), map[string]string{
		setting.KeyCurrency: currency,
	})
	if err != nil {
		api.Error(w, r, err)
		return
	}
	if settings == nil {
		settings = map[string]string{}
	}

	writeSuccess(w, http.StatusOK, settings, msgSettingsUpdated)
}

func (req *updateSettingsRequest) validate() (string, api.ValidationErrors) {
	errs := api.ValidationErrors{}

	if !req.Currency.set || req.Currency.null {
		errs.Add(setting.KeyCurrency, msgCurrencyRequired)
		return "", errs
	}
	if req.Currency.invalid {
		errs.Add(setting.KeyCurrency, "The currency field must be a string.")
		return "", errs
	}

	currency := strings.TrimSpace(req.Currency.value)
	if currency == "" {
		errs.Add(setting.KeyCurrency, msgCurrencyRequired)
		return "", errs
	}
	if !setting.IsValidCurrency(currency) {
		errs.Add(setting.KeyCurrency, msgCurrencyInvalid)
		return "", errs
	}

	return currency, errs
}
