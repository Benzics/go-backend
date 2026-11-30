package auth

import (
	"testing"
	"time"
)

func TestLoginThrottle(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	throttle := NewLoginThrottle(2, time.Minute)
	throttle.now = func() time.Time { return now }

	const key = "admin@munchdash.com|127.0.0.1"

	throttle.Hit(key)
	if locked, _ := throttle.TooManyAttempts(key); locked {
		t.Fatal("locked after 1 of 2 attempts")
	}

	throttle.Hit(key)
	locked, retryAfter := throttle.TooManyAttempts(key)
	if !locked || retryAfter != time.Minute {
		t.Fatalf("got locked=%t retryAfter=%s, want locked for 1m", locked, retryAfter)
	}

	if locked, _ := throttle.TooManyAttempts("other|127.0.0.1"); locked {
		t.Fatal("unrelated key should not be locked")
	}

	now = now.Add(time.Minute)
	if locked, _ := throttle.TooManyAttempts(key); locked {
		t.Fatal("lock should expire after the decay window")
	}

	throttle.Hit(key)
	throttle.Hit(key)
	throttle.Clear(key)
	if locked, _ := throttle.TooManyAttempts(key); locked {
		t.Fatal("Clear should reset attempts")
	}
}
