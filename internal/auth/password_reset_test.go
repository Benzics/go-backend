package auth

import (
	"testing"
)

func TestGenerateNumericOTP(t *testing.T) {
	for range 100 {
		otp, err := generateNumericOTP()
		if err != nil {
			t.Fatalf("generateNumericOTP: %v", err)
		}
		if len(otp) != 4 {
			t.Fatalf("otp length = %d (%q), want 4", len(otp), otp)
		}
		for _, ch := range otp {
			if ch < '0' || ch > '9' {
				t.Fatalf("otp %q contains non-digit %q", otp, ch)
			}
		}
	}
}

func TestGenerateRememberToken(t *testing.T) {
	tok := GenerateRememberToken()
	if len(tok) != rememberTokenLength {
		t.Fatalf("length = %d, want %d", len(tok), rememberTokenLength)
	}
	tok2 := GenerateRememberToken()
	if tok == tok2 {
		t.Fatal("expected distinct remember tokens")
	}
}
