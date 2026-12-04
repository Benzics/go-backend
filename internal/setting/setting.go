package setting

import "time"

// ModelType matches Laravel's model class name for settings.
const ModelType = `App\Models\Setting`

const (
	KeyCurrency = "currency"

	CurrencyNGN = "NGN"
	CurrencyUSD = "USD"

	DefaultCurrency = CurrencyNGN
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
