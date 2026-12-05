package vendors

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/kitchen"
)

const bankAccountNumberDigits = 10

type kitchenPayoutRequest struct {
	BankName          optionalProfileString `json:"bank_name"`
	BankAccountName   optionalProfileString `json:"bank_account_name"`
	BankAccountNumber optionalProfileString `json:"bank_account_number"`
}

// UpdatePayout handles POST/PUT /api/vendor/kitchen/payout.
func (h *KitchenProfileHandler) UpdatePayout(w http.ResponseWriter, r *http.Request) {
	u, ok := h.currentUser(r.Context())
	if !ok {
		api.Unauthenticated(w)
		return
	}

	var req kitchenPayoutRequest
	if err := api.DecodeAndValidate(w, r, &req); err != nil {
		api.Error(w, r, err)
		return
	}

	params, errs := req.toUpdateParams()
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	audit := auditMetadata(r)
	uid := u.ID
	audit.UserID = &uid

	updated, _, err := h.kitchens.UpdateByUserID(r.Context(), u.ID, params, audit)
	if err != nil {
		if errors.Is(err, kitchen.ErrNotFound) {
			api.Message(w, http.StatusNotFound, msgVendorKitchenNotFound)
			return
		}
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, newKitchenProfileResponse("Payout details saved successfully.", updated))
}

func (req *kitchenPayoutRequest) toUpdateParams() (kitchen.UpdateParams, api.ValidationErrors) {
	errs := api.ValidationErrors{}

	bankName := validateProfileRequiredString(errs, "bank_name", req.BankName, 2, 255)
	bankAccountName := validateProfileRequiredString(errs, "bank_account_name", req.BankAccountName, 2, 255)
	bankAccountNumber := validateBankAccountNumber(
		errs,
		"bank_account_number",
		req.BankAccountNumber,
		bankAccountNumberDigits,
	)

	return kitchen.UpdateParams{
		BankName:            kitchen.NullableField[string]{Set: true, Value: &bankName},
		BankAccountName:     kitchen.NullableField[string]{Set: true, Value: &bankAccountName},
		BankAccountNumber:   kitchen.NullableField[string]{Set: true, Value: &bankAccountNumber},
		MarkPayoutCompleted: true,
	}, errs
}

func validateBankAccountNumber(errs api.ValidationErrors, field string, opt optionalProfileString, exactDigits int) string {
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
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			errs.Add(field, fmt.Sprintf("The %s field must contain only digits.", attr))
			return ""
		}
	}
	if len(trimmed) != exactDigits {
		errs.Add(field, fmt.Sprintf("The %s field must be exactly %d digits.", attr, exactDigits))
		return ""
	}
	return trimmed
}
