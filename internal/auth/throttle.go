package auth

import (
	"sync"
	"time"
)

// LoginThrottle counts failed login attempts per key, like Laravel's RateLimiter in LoginRequest.
// State is in-memory, so limits apply per process.
type LoginThrottle struct {
	mu          sync.Mutex
	maxAttempts int
	decay       time.Duration
	now         func() time.Time
	attempts    map[string]*attemptWindow
}

type attemptWindow struct {
	count   int
	resetAt time.Time
}

func NewLoginThrottle(maxAttempts int, decay time.Duration) *LoginThrottle {
	return &LoginThrottle{
		maxAttempts: maxAttempts,
		decay:       decay,
		now:         time.Now,
		attempts:    make(map[string]*attemptWindow),
	}
}

// TooManyAttempts reports whether key is locked out and, if so, for how long.
func (t *LoginThrottle) TooManyAttempts(key string) (bool, time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()

	window := t.window(key)
	if window == nil || window.count < t.maxAttempts {
		return false, 0
	}

	return true, window.resetAt.Sub(t.now())
}

func (t *LoginThrottle) Hit(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	window := t.window(key)
	if window == nil {
		window = &attemptWindow{resetAt: t.now().Add(t.decay)}
		t.attempts[key] = window
	}
	window.count++
}

func (t *LoginThrottle) Clear(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	delete(t.attempts, key)
}

// window returns the live window for key, dropping it if expired. Caller must hold mu.
func (t *LoginThrottle) window(key string) *attemptWindow {
	window, ok := t.attempts[key]
	if !ok {
		return nil
	}
	if !t.now().Before(window.resetAt) {
		delete(t.attempts, key)
		return nil
	}

	return window
}
