package auth

import (
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestParsePlainTextToken(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		wantID     int64
		wantSecret string
		wantOK     bool
	}{
		{"id and secret", "12|abc123", 12, "abc123", true},
		{"bare secret", "abc123", 0, "abc123", true},
		{"secret containing pipe", "3|ab|c", 3, "ab|c", true},
		{"empty", "", 0, "", false},
		{"non numeric id", "x|abc", 0, "", false},
		{"zero id", "0|abc", 0, "", false},
		{"negative id", "-1|abc", 0, "", false},
		{"missing secret", "5|", 0, "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, secret, ok := ParsePlainTextToken(tt.input)
			if id != tt.wantID || secret != tt.wantSecret || ok != tt.wantOK {
				t.Fatalf("ParsePlainTextToken(%q) = (%d, %q, %t), want (%d, %q, %t)",
					tt.input, id, secret, ok, tt.wantID, tt.wantSecret, tt.wantOK)
			}
		})
	}
}

func TestHashSecretMatchesSanctum(t *testing.T) {
	// hash('sha256', 'secret') in PHP.
	const want = "2bb80d537b1da3e38bd30361aa855686bde0eacd7162fef6a25fe97bf527a25b"

	if got := HashSecret("secret"); got != want {
		t.Fatalf("HashSecret = %s, want %s", got, want)
	}
}

func TestGenerateSecret(t *testing.T) {
	seen := map[string]bool{}

	for range 100 {
		secret := generateSecret()
		if len(secret) != secretLength {
			t.Fatalf("secret length = %d, want %d", len(secret), secretLength)
		}
		if strings.Trim(secret, secretAlphabet) != "" {
			t.Fatalf("secret %q contains characters outside the alphabet", secret)
		}
		if seen[secret] {
			t.Fatalf("duplicate secret generated: %q", secret)
		}
		seen[secret] = true
	}
}

func TestBcryptAcceptsLaravelHashes(t *testing.T) {
	// Produced by PHP password_hash (what Laravel's Hash::make uses) for "munchdash-secret".
	const laravelHash = "$2y$12$VBDF62twKQJ/BoFjIp0Z0upsA3HrYMv4dN3cSFF4OgEknHOCEIUxu"

	if err := bcrypt.CompareHashAndPassword([]byte(laravelHash), []byte("munchdash-secret")); err != nil {
		t.Fatalf("expected Laravel hash to verify: %v", err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(laravelHash), []byte("wrong")); err == nil {
		t.Fatal("expected wrong password to fail")
	}
}
