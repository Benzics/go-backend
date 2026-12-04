package setting

import "testing"

func TestIsValidCurrency(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{"NGN", true},
		{"USD", true},
		{"ngn", false},
		{"usd", false},
		{"EUR", false},
		{"GBP", false},
		{"", false},
		{" NGN ", false},
	}

	for _, tt := range tests {
		if got := IsValidCurrency(tt.input); got != tt.want {
			t.Errorf("IsValidCurrency(%q) = %v, want %v", tt.input, got, tt.want)
		}
	}
}
