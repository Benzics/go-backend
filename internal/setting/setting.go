package setting

import (
	"strings"
	"time"
)

// ModelType matches Laravel's model class name for settings.
const ModelType = `App\Models\Setting`

const (
	KeyCurrency               = "currency"
	KeyUnregisteredSalesLimit = "unregistered_sales_limit"

	CurrencyNGN = "NGN"
	CurrencyUSD = "USD"

	DefaultCurrency               = CurrencyNGN
	DefaultUnregisteredSalesLimit = "500000"

	maxSalesLimitIntegerDigits = 12
)

type Setting struct {
	ID        int64      `json:"id"`
	Key       string     `json:"key"`
	Value     string     `json:"value"`
	CreatedAt *time.Time `json:"created_at"`
	UpdatedAt *time.Time `json:"updated_at"`
}

// IsValidCurrency reports whether currency is one of the supported application currencies.
func IsValidCurrency(currency string) bool {
	return currency == CurrencyNGN || currency == CurrencyUSD
}

// NormalizeSalesLimit validates and normalizes a non-negative monetary sales limit
// without using floating-point arithmetic. Accepts up to 12 integer digits and up to 2 decimal places.
func NormalizeSalesLimit(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}

	intPart, fracPart, hasDot := strings.Cut(trimmed, ".")
	if intPart == "" {
		return "", false
	}
	if hasDot && (fracPart == "" || len(fracPart) > 2 || strings.Contains(fracPart, ".")) {
		return "", false
	}
	if !allASCIIInts(intPart) || (hasDot && !allASCIIInts(fracPart)) {
		return "", false
	}

	intPart = strings.TrimLeft(intPart, "0")
	if intPart == "" {
		intPart = "0"
	}
	if len(intPart) > maxSalesLimitIntegerDigits {
		return "", false
	}

	if hasDot {
		fracPart = strings.TrimRight(fracPart, "0")
		if fracPart != "" {
			return intPart + "." + fracPart, true
		}
	}

	return intPart, true
}

func allASCIIInts(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
