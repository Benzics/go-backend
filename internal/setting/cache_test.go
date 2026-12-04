package setting

import (
	"context"
	"errors"
	"maps"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeStore struct {
	allFn       func(ctx context.Context) (map[string]string, error)
	setValuesFn func(ctx context.Context, values map[string]string) (map[string]string, error)
}

func (f *fakeStore) All(ctx context.Context) (map[string]string, error) {
	return f.allFn(ctx)
}

func (f *fakeStore) SetValues(ctx context.Context, values map[string]string) (map[string]string, error) {
	return f.setValuesFn(ctx, values)
}

func TestCachedStoreAppConfig(t *testing.T) {
	t.Run("caches app config until TTL expires and returns defensive copies", func(t *testing.T) {
		var calls atomic.Int32
		store := &fakeStore{
			allFn: func(_ context.Context) (map[string]string, error) {
				calls.Add(1)
				return map[string]string{"currency": "NGN"}, nil
			},
		}

		now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
		cached := NewCachedStore(store, AppConfigCacheTTL)
		cached.now = func() time.Time { return now }

		first, err := cached.AppConfig(context.Background())
		if err != nil {
			t.Fatalf("first AppConfig: %v", err)
		}
		if first["currency"] != "NGN" || calls.Load() != 1 {
			t.Fatalf("first = %v, calls = %d", first, calls.Load())
		}

		// Mutating the returned map must not corrupt cached data.
		first["currency"] = "TAMPERED"

		now = now.Add(AppConfigCacheTTL - time.Second)
		second, err := cached.AppConfig(context.Background())
		if err != nil {
			t.Fatalf("second AppConfig: %v", err)
		}
		if second["currency"] != "NGN" || calls.Load() != 1 {
			t.Fatalf("expected cache hit with NGN, got %v (calls=%d)", second, calls.Load())
		}

		// Once TTL elapses, the store is queried again.
		now = now.Add(time.Second)
		third, err := cached.AppConfig(context.Background())
		if err != nil {
			t.Fatalf("third AppConfig: %v", err)
		}
		if third["currency"] != "NGN" || calls.Load() != 2 {
			t.Fatalf("expected cache refresh after TTL, got %v (calls=%d)", third, calls.Load())
		}
	})

	t.Run("normalizes nil store map to empty map", func(t *testing.T) {
		store := &fakeStore{
			allFn: func(_ context.Context) (map[string]string, error) {
				return nil, nil
			},
		}

		cached := NewCachedStore(store, AppConfigCacheTTL)
		got, err := cached.AppConfig(context.Background())
		if err != nil {
			t.Fatalf("AppConfig: %v", err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("expected non-nil empty map, got %#v", got)
		}
	})

	t.Run("invalidates cache when SetValues succeeds and keeps cache when SetValues fails", func(t *testing.T) {
		var mu sync.Mutex
		data := map[string]string{"currency": "NGN"}
		var allCalls atomic.Int32
		failNextSet := false

		store := &fakeStore{
			allFn: func(_ context.Context) (map[string]string, error) {
				allCalls.Add(1)
				mu.Lock()
				defer mu.Unlock()
				return maps.Clone(data), nil
			},
			setValuesFn: func(_ context.Context, values map[string]string) (map[string]string, error) {
				mu.Lock()
				defer mu.Unlock()
				if failNextSet {
					return nil, errors.New("db write error")
				}
				maps.Copy(data, values)
				return maps.Clone(data), nil
			},
		}

		cached := NewCachedStore(store, AppConfigCacheTTL)

		got, err := cached.AppConfig(context.Background())
		if err != nil || got["currency"] != "NGN" {
			t.Fatalf("initial AppConfig = %v, %v", got, err)
		}

		failNextSet = true
		if _, err := cached.SetValues(context.Background(), map[string]string{"currency": "USD"}); err == nil {
			t.Fatal("expected SetValues error")
		}
		// Cache must remain populated after a failed write.
		got, err = cached.AppConfig(context.Background())
		if err != nil || got["currency"] != "NGN" || allCalls.Load() != 1 {
			t.Fatalf("after failed SetValues: got=%v err=%v calls=%d", got, err, allCalls.Load())
		}

		failNextSet = false
		if _, err := cached.SetValues(context.Background(), map[string]string{"currency": "USD"}); err != nil {
			t.Fatalf("SetValues: %v", err)
		}

		// Cache must have been invalidated, so AppConfig fetches the updated value.
		got, err = cached.AppConfig(context.Background())
		if err != nil || got["currency"] != "USD" || allCalls.Load() != 2 {
			t.Fatalf("after SetValues: got=%v err=%v calls=%d", got, err, allCalls.Load())
		}
	})

	t.Run("does not store stale read if invalidated while DB query is in flight", func(t *testing.T) {
		inFlight := make(chan struct{})
		release := make(chan struct{})
		var calls atomic.Int32

		store := &fakeStore{
			allFn: func(_ context.Context) (map[string]string, error) {
				if calls.Add(1) == 1 {
					close(inFlight)
					<-release
					return map[string]string{"currency": "NGN"}, nil
				}
				return map[string]string{"currency": "USD"}, nil
			},
			setValuesFn: func(_ context.Context, values map[string]string) (map[string]string, error) {
				return values, nil
			},
		}

		cached := NewCachedStore(store, AppConfigCacheTTL)

		errCh := make(chan error, 1)
		go func() {
			_, err := cached.AppConfig(context.Background())
			errCh <- err
		}()

		<-inFlight
		if _, err := cached.SetValues(context.Background(), map[string]string{"currency": "USD"}); err != nil {
			t.Fatalf("SetValues: %v", err)
		}
		close(release)

		if err := <-errCh; err != nil {
			t.Fatalf("concurrent AppConfig: %v", err)
		}

		// Subsequent read must not serve the stale NGN value.
		got, err := cached.AppConfig(context.Background())
		if err != nil {
			t.Fatalf("AppConfig after invalidation: %v", err)
		}
		if got["currency"] != "USD" {
			t.Fatalf("currency = %q, want USD", got["currency"])
		}
	})

	t.Run("propagates store error without caching", func(t *testing.T) {
		var calls atomic.Int32
		store := &fakeStore{
			allFn: func(_ context.Context) (map[string]string, error) {
				if calls.Add(1) == 1 {
					return nil, errors.New("db down")
				}
				return map[string]string{"currency": "NGN"}, nil
			},
		}

		cached := NewCachedStore(store, AppConfigCacheTTL)
		if _, err := cached.AppConfig(context.Background()); err == nil {
			t.Fatal("expected error from first call")
		}

		got, err := cached.AppConfig(context.Background())
		if err != nil || got["currency"] != "NGN" {
			t.Fatalf("second call = %v, %v", got, err)
		}
	})

	t.Run("All bypasses cache", func(t *testing.T) {
		var calls atomic.Int32
		store := &fakeStore{
			allFn: func(_ context.Context) (map[string]string, error) {
				calls.Add(1)
				return map[string]string{"currency": "NGN"}, nil
			},
		}

		cached := NewCachedStore(store, AppConfigCacheTTL)
		if _, err := cached.AppConfig(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := cached.All(context.Background()); err != nil {
			t.Fatal(err)
		}
		if calls.Load() != 2 {
			t.Fatalf("calls = %d, want 2", calls.Load())
		}
	})
}
