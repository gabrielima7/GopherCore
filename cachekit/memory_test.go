package cachekit_test

import (
	"context"
	"errors"
	"go.uber.org/goleak"
	"sync"
	"testing"
	"time"

	"github.com/gabrielima7/GopherCore/cachekit"
)

func TestInMemoryCache(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	tests := []struct {
		name string
		run  func(t *testing.T)
	}{
		{
			name: "SetAndGet",
			run: func(t *testing.T) {
				cache := cachekit.NewInMemoryCache(0)
				defer func() { _ = cache.Close() }()

				err := cache.Set(ctx, "key1", []byte("val1"), 0)
				if err != nil {
					t.Fatalf("Set failed: %v", err)
				}

				val, err := cache.Get(ctx, "key1")
				if err != nil {
					t.Fatalf("Get failed: %v", err)
				}

				if string(val) != "val1" {
					t.Errorf("expected 'val1', got '%s'", string(val))
				}
			},
		},
		{
			name: "GetMiss",
			run: func(t *testing.T) {
				cache := cachekit.NewInMemoryCache(0)
				defer func() { _ = cache.Close() }()

				_, err := cache.Get(ctx, "nonexistent")
				if !errors.Is(err, cachekit.ErrCacheMiss) {
					t.Errorf("expected ErrCacheMiss, got %v", err)
				}
			},
		},
		{
			name: "Delete",
			run: func(t *testing.T) {
				cache := cachekit.NewInMemoryCache(0)
				defer func() { _ = cache.Close() }()

				_ = cache.Set(ctx, "key_del", []byte("val"), 0)
				err := cache.Delete(ctx, "key_del")
				if err != nil {
					t.Fatalf("Delete failed: %v", err)
				}

				_, err = cache.Get(ctx, "key_del")
				if !errors.Is(err, cachekit.ErrCacheMiss) {
					t.Errorf("expected ErrCacheMiss after delete, got %v", err)
				}
			},
		},
		{
			name: "ExpirationLazy",
			run: func(t *testing.T) {
				cache := cachekit.NewInMemoryCache(0) // No active cleanup
				defer func() { _ = cache.Close() }()

				err := cache.Set(ctx, "key_exp", []byte("val"), 10*time.Millisecond)
				if err != nil {
					t.Fatalf("Set failed: %v", err)
				}

				time.Sleep(20 * time.Millisecond)

				_, err = cache.Get(ctx, "key_exp")
				if !errors.Is(err, cachekit.ErrCacheMiss) {
					t.Errorf("expected ErrCacheMiss after expiration, got %v", err)
				}
			},
		},
		{
			name: "ExpirationActive",
			run: func(t *testing.T) {
				cache := cachekit.NewInMemoryCache(10 * time.Millisecond)
				defer func() { _ = cache.Close() }()

				err := cache.Set(ctx, "key_exp_active", []byte("val"), 20*time.Millisecond)
				if err != nil {
					t.Fatalf("Set failed: %v", err)
				}

				// Wait for expiration and active cleanup
				time.Sleep(50 * time.Millisecond)

				// Should return ErrCacheMiss naturally without active cleanup kicking in if we fetched,
				// but active cleanup ensures the memory is actually freed. We just test it misses.
				_, err = cache.Get(ctx, "key_exp_active")
				if !errors.Is(err, cachekit.ErrCacheMiss) {
					t.Errorf("expected ErrCacheMiss after active expiration, got %v", err)
				}
			},
		},
		{
			name: "Concurrency",
			run: func(t *testing.T) {
				cache := cachekit.NewInMemoryCache(0)
				defer func() { _ = cache.Close() }()

				var wg sync.WaitGroup
				startCh := make(chan struct{})

				// Spawn readers and writers
				for i := 0; i < 50; i++ {
					wg.Add(2)

					// Writer
					go func(n int) {
						defer wg.Done()
						<-startCh
						_ = cache.Set(ctx, "shared_key", []byte("val"), 0)
					}(i)

					// Reader
					go func(n int) {
						defer wg.Done()
						<-startCh
						_, _ = cache.Get(ctx, "shared_key")
					}(i)
				}

				// Unblock all goroutines simultaneously
				close(startCh)
				wg.Wait()
			},
		},
		{
			name: "ContextCancellation",
			run: func(t *testing.T) {
				cache := cachekit.NewInMemoryCache(0)
				defer func() { _ = cache.Close() }()

				canceledCtx, cancel := context.WithCancel(context.Background())
				cancel() // Pre-cancel

				err := cache.Set(canceledCtx, "k", []byte("v"), 0)
				if !errors.Is(err, context.Canceled) {
					t.Errorf("expected context.Canceled on Set, got %v", err)
				}

				_, err = cache.Get(canceledCtx, "k")
				if !errors.Is(err, context.Canceled) {
					t.Errorf("expected context.Canceled on Get, got %v", err)
				}

				err = cache.Delete(canceledCtx, "k")
				if !errors.Is(err, context.Canceled) {
					t.Errorf("expected context.Canceled on Delete, got %v", err)
				}
			},
		},
		{
			name: "IsolationCopy",
			run: func(t *testing.T) {
				cache := cachekit.NewInMemoryCache(0)
				defer func() { _ = cache.Close() }()

				orig := []byte("orig")
				_ = cache.Set(ctx, "k", orig, 0)

				// Mutate original slice
				orig[0] = 'm'

				val, _ := cache.Get(ctx, "k")
				if string(val) != "orig" {
					t.Errorf("cache value mutated! expected 'orig', got '%s'", string(val))
				}

				// Mutate fetched slice
				val[0] = 'x'

				val2, _ := cache.Get(ctx, "k")
				if string(val2) != "orig" {
					t.Errorf("cache value mutated via get! expected 'orig', got '%s'", string(val2))
				}
			},
		},
		{
			name: "CloseConcurrent",
			run: func(t *testing.T) {
				cache := cachekit.NewInMemoryCache(10 * time.Millisecond)
				var wg sync.WaitGroup
				for i := 0; i < 10; i++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						_ = cache.Close()
					}()
				}
				wg.Wait()
			},
		},
		{
			name: "EdgeCases_ZeroValueAndNegativeDuration",
			run: func(t *testing.T) {
				cache := cachekit.NewInMemoryCache(0)
				defer func() { _ = cache.Close() }()

				// Negative duration is in the past, so it is treated as expired immediately (ErrCacheMiss)
				err := cache.Set(ctx, "neg_dur", []byte("val"), -1*time.Minute)
				if err != nil {
					t.Fatalf("Set failed for negative duration: %v", err)
				}

				_, err = cache.Get(ctx, "neg_dur")
				if !errors.Is(err, cachekit.ErrCacheMiss) {
					t.Errorf("Expected ErrCacheMiss for negative duration, got err: %v", err)
				}

				// Zero value payload (nil)
				err = cache.Set(ctx, "nil_val", nil, 0)
				if err != nil {
					t.Fatalf("Set failed for nil payload: %v", err)
				}

				val, err := cache.Get(ctx, "nil_val")
				if err != nil {
					t.Fatalf("Get failed for nil payload: %v", err)
				}
				if len(val) != 0 {
					t.Errorf("Expected empty or nil payload, got len %d", len(val))
				}

				// Empty payload
				err = cache.Set(ctx, "empty_val", []byte(""), 0)
				if err != nil {
					t.Fatalf("Set failed for empty payload: %v", err)
				}
				val, err = cache.Get(ctx, "empty_val")
				if err != nil {
					t.Fatalf("Get failed for empty payload: %v", err)
				}
				if len(val) != 0 {
					t.Errorf("Expected empty payload, got len %d", len(val))
				}
			},
		},
		{
			name: "ConcurrentDeletions",
			run: func(t *testing.T) {
				cache := cachekit.NewInMemoryCache(0)
				defer func() { _ = cache.Close() }()

				_ = cache.Set(ctx, "del_key", []byte("data"), 0)

				var wg sync.WaitGroup
				startCh := make(chan struct{})

				for i := 0; i < 50; i++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						<-startCh
						_ = cache.Delete(ctx, "del_key")
					}()
				}

				close(startCh)
				wg.Wait()

				_, err := cache.Get(ctx, "del_key")
				if !errors.Is(err, cachekit.ErrCacheMiss) {
					t.Errorf("expected ErrCacheMiss after concurrent deletes, got %v", err)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, tt.run)
	}
}

func TestInMemoryCache_WithMaxItems(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	t.Run("EnforcesCapOnNewKeys", func(t *testing.T) {
		cache := cachekit.NewInMemoryCache(0, cachekit.WithMaxItems(2))
		defer func() { _ = cache.Close() }()

		for _, k := range []string{"k1", "k2", "k3"} {
			if err := cache.Set(ctx, k, []byte(k), 0); err != nil {
				t.Fatalf("Set(%s) failed: %v", k, err)
			}
		}

		present := 0
		for _, k := range []string{"k1", "k2", "k3"} {
			if _, err := cache.Get(ctx, k); err == nil {
				present++
			}
		}
		if present != 2 {
			t.Fatalf("expected 2 items retained under cap, got %d", present)
		}
		if _, err := cache.Get(ctx, "k3"); err != nil {
			t.Fatalf("expected newest key k3 to be present, got %v", err)
		}
	})

	t.Run("EvictsExpiredItemFirst", func(t *testing.T) {
		cache := cachekit.NewInMemoryCache(0, cachekit.WithMaxItems(2))
		defer func() { _ = cache.Close() }()

		if err := cache.Set(ctx, "exp", []byte("v1"), 10*time.Millisecond); err != nil {
			t.Fatalf("Set(exp) failed: %v", err)
		}
		if err := cache.Set(ctx, "keep", []byte("v2"), 0); err != nil {
			t.Fatalf("Set(keep) failed: %v", err)
		}

		time.Sleep(20 * time.Millisecond)

		if err := cache.Set(ctx, "fresh", []byte("v3"), 0); err != nil {
			t.Fatalf("Set(fresh) failed: %v", err)
		}

		if _, err := cache.Get(ctx, "exp"); !errors.Is(err, cachekit.ErrCacheMiss) {
			t.Fatalf("expected exp to be evicted, got %v", err)
		}
		if _, err := cache.Get(ctx, "keep"); err != nil {
			t.Fatalf("expected keep to remain cached, got %v", err)
		}
		if _, err := cache.Get(ctx, "fresh"); err != nil {
			t.Fatalf("expected fresh to be cached, got %v", err)
		}
	})
}

func TestInMemoryCache_NegativeTTL(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	cache := cachekit.NewInMemoryCache(0, cachekit.WithMaxItems(1))
	defer func() { _ = cache.Close() }()

	if err := cache.Set(ctx, "existing", []byte("v1"), 0); err != nil {
		t.Fatalf("Set(existing) failed: %v", err)
	}
	if err := cache.Set(ctx, "existing", []byte("v2"), -time.Second); err != nil {
		t.Fatalf("Set(existing, negative TTL) failed: %v", err)
	}
	if _, err := cache.Get(ctx, "existing"); !errors.Is(err, cachekit.ErrCacheMiss) {
		t.Fatalf("expected existing key to be deleted by negative TTL, got %v", err)
	}

	if err := cache.Set(ctx, "keep", []byte("v1"), 0); err != nil {
		t.Fatalf("Set(keep) failed: %v", err)
	}
	if err := cache.Set(ctx, "transient", []byte("v2"), -time.Second); err != nil {
		t.Fatalf("Set(transient, negative TTL) failed: %v", err)
	}
	if _, err := cache.Get(ctx, "transient"); !errors.Is(err, cachekit.ErrCacheMiss) {
		t.Fatalf("expected transient key not to be stored, got %v", err)
	}
	if _, err := cache.Get(ctx, "keep"); err != nil {
		t.Fatalf("expected keep not to be evicted by negative TTL set, got %v", err)
	}
}
