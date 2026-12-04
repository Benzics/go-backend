package setting

import (
	"context"
	"maps"
	"sync"
	"time"
)

// AppConfigCacheTTL matches Laravel's 24-hour (86400s) cache TTL for app_config.
const AppConfigCacheTTL = 24 * time.Hour

// Store defines the persistence operations wrapped by CachedStore.
type Store interface {
	All(ctx context.Context) (map[string]string, error)
	SetValues(ctx context.Context, values map[string]string) (map[string]string, error)
}

// CachedStore caches the app-config key-value map in memory with a TTL and invalidates it
// whenever settings are updated, mirroring Laravel's Cache::remember('app_config', 86400, ...)
// and Setting::booted() cache invalidation. State is in-memory per process.
type CachedStore struct {
	store Store
	ttl   time.Duration
	now   func() time.Time

	mu         sync.RWMutex
	cached     map[string]string
	expiresAt  time.Time
	hasCache   bool
	generation uint64
}

func NewCachedStore(store Store, ttl time.Duration) *CachedStore {
	return &CachedStore{
		store: store,
		ttl:   ttl,
		now:   time.Now,
	}
}

// All returns all settings directly from the underlying store (uncached),
// matching Laravel's Admin\SettingController::index.
func (s *CachedStore) All(ctx context.Context) (map[string]string, error) {
	return s.store.All(ctx)
}

// AppConfig returns all settings as a key-value map, serving from the in-memory cache
// while valid and populating from the underlying store on a miss.
func (s *CachedStore) AppConfig(ctx context.Context) (map[string]string, error) {
	s.mu.RLock()
	if s.hasCache && s.now().Before(s.expiresAt) {
		result := cloneOrEmpty(s.cached)
		s.mu.RUnlock()
		return result, nil
	}
	gen := s.generation
	s.mu.RUnlock()

	values, err := s.store.All(ctx)
	if err != nil {
		return nil, err
	}

	normalized := cloneOrEmpty(values)

	if s.ttl > 0 {
		s.mu.Lock()
		if s.generation == gen {
			s.cached = cloneOrEmpty(normalized)
			s.expiresAt = s.now().Add(s.ttl)
			s.hasCache = true
		}
		s.mu.Unlock()
	}

	return normalized, nil
}

// SetValues persists the given settings and invalidates the cached app config on success.
func (s *CachedStore) SetValues(ctx context.Context, values map[string]string) (map[string]string, error) {
	updated, err := s.store.SetValues(ctx, values)
	if err != nil {
		return nil, err
	}

	s.Invalidate()
	return updated, nil
}

// Invalidate clears any cached app config.
func (s *CachedStore) Invalidate() {
	s.mu.Lock()
	s.cached = nil
	s.hasCache = false
	s.expiresAt = time.Time{}
	s.generation++
	s.mu.Unlock()
}

func cloneOrEmpty(src map[string]string) map[string]string {
	if len(src) == 0 {
		return map[string]string{}
	}
	return maps.Clone(src)
}
