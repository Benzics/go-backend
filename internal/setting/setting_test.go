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

func TestNormalizeSalesLimit(t *testing.T) {
	tests := []struct {
		input string
		want  string
		ok    bool
	}{
		{"0", "0", true},
		{"500000", "500000", true},
		{" 500000.00 ", "500000", true},
		{"500000.50", "500000.5", true},
		{"500000.25", "500000.25", true},
		{"000123.40", "123.4", true},
		{"", "", false},
		{"-1", "", false},
		{"100.123", "", false},
		{"100.", "", false},
		{".50", "", false},
		{"abc", "", false},
		{"1000000000000", "", false}, // 13 digits > 12 max
	}

	for _, tt := range tests {
		got, ok := NormalizeSalesLimit(tt.input)
		if ok != tt.ok || got != tt.want {
			t.Errorf("NormalizeSalesLimit(%q) = (%q, %v), want (%q, %v)", tt.input, got, ok, tt.want, tt.ok)
		}
	}
}
