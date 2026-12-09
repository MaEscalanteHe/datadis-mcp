package datadis

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRepeatedQueryComesFromCache(t *testing.T) {
	f, c := newFake(t, ok)
	first, err := c.Get(context.Background(), "get-max-power-v2", distinct(1))
	if err != nil {
		t.Fatal(err)
	}
	second, err := c.Get(context.Background(), "get-max-power-v2", distinct(1))
	if err != nil {
		t.Fatal(err)
	}
	if !first.CachedAt.IsZero() || second.CachedAt.IsZero() || string(second.Body) != string(first.Body) {
		t.Fatalf("first = %+v, second = %+v; want a fresh answer, then the same body from the cache", first, second)
	}
	if _, err := c.Get(context.Background(), "get-max-power-v2", distinct(2)); err != nil {
		t.Fatal(err)
	}
	if got := f.calls.Load(); got != 2 {
		t.Fatalf("API calls = %d, want 2 (the repeat must not reach Datadis, the new query must)", got)
	}
}

func TestCacheEntriesExpireAfter24Hours(t *testing.T) {
	f, c := newFake(t, ok)
	var clock atomic.Int64
	clock.Store(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC).UnixNano())
	c.cache.now = func() time.Time { return time.Unix(0, clock.Load()) }
	get := func() {
		t.Helper()
		if _, err := c.Get(context.Background(), "get-max-power-v2", distinct(1)); err != nil {
			t.Fatal(err)
		}
	}
	get()
	clock.Add(int64(cacheTTL - time.Second))
	get()
	if got := f.calls.Load(); got != 1 {
		t.Fatalf("API calls a second before expiry = %d, want 1", got)
	}
	clock.Add(int64(time.Second))
	get()
	if got := f.calls.Load(); got != 2 {
		t.Fatalf("API calls at expiry = %d, want 2", got)
	}
	if n := len(c.cache.entries); n != 1 {
		t.Fatalf("cache holds %d entries, want the expired one replaced", n)
	}
}

func TestErrorsAreNotCached(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	f, c := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "error temporal", http.StatusInternalServerError)
			return
		}
		ok(w, r)
	})
	var derr *Error
	if _, err := c.Get(context.Background(), "get-max-power-v2", distinct(1)); !errors.As(err, &derr) {
		t.Fatalf("err = %v, want a Datadis error", err)
	}
	fail.Store(false)
	if _, err := c.Get(context.Background(), "get-max-power-v2", distinct(1)); err != nil {
		t.Fatalf("retry after an error: %v", err)
	}
	if got := f.calls.Load(); got != 2 {
		t.Fatalf("API calls = %d, want 2", got)
	}
}

// gatedAPI answers ok once gate is closed.
func gatedAPI(gate <-chan struct{}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		<-gate
		ok(w, r)
	}
}

func TestIdenticalConcurrentQueriesShareOneRequest(t *testing.T) {
	gate := make(chan struct{})
	f, c := newFake(t, gatedAPI(gate))
	release := releaseOnCleanup(t, gate)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := c.Get(context.Background(), "get-max-power-v2", distinct(1)); err != nil {
				t.Error(err)
			}
		})
	}
	waitFor(t, func() bool { return f.calls.Load() >= 1 })
	time.Sleep(100 * time.Millisecond) // let the other calls join the request in flight
	release()
	wg.Wait()
	if got := f.calls.Load(); got != 1 {
		t.Fatalf("API calls = %d, want 1", got)
	}
}

func TestAbandonedQueryStillFillsTheCache(t *testing.T) {
	gate := make(chan struct{})
	f, c := newFake(t, gatedAPI(gate))
	release := releaseOnCleanup(t, gate)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.Get(ctx, "get-max-power-v2", distinct(1))
		done <- err
	}()
	waitFor(t, func() bool { return f.calls.Load() >= 1 })
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("the cancelled call kept waiting for Datadis")
	}
	release()
	waitFor(t, func() bool { _, ok := c.cache.get("get-max-power-v2?" + distinct(1).Encode()); return ok })
	resp, err := c.Get(context.Background(), "get-max-power-v2", distinct(1))
	if err != nil || resp.CachedAt.IsZero() {
		t.Fatalf("resp = %+v, err = %v; want the abandoned answer from the cache", resp, err)
	}
	if got := f.calls.Load(); got != 1 {
		t.Fatalf("API calls = %d, want 1", got)
	}
}

func TestQueriesRacingTheCacheReachDatadisOnce(t *testing.T) {
	// Callers that miss the cache just before a flight for their key ends
	// must not start a second request: Datadis would answer it with 429.
	var mu sync.Mutex
	seen := map[string]int{}
	_, c := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.RawQuery]++
		mu.Unlock()
		ok(w, r)
	})
	var wg sync.WaitGroup
	for key := range 600 {
		for range 4 {
			wg.Go(func() {
				if _, err := c.Get(context.Background(), "get-max-power-v2", distinct(key)); err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	for query, n := range seen {
		if n > 1 {
			t.Errorf("query %s reached Datadis %d times", query, n)
		}
	}
}

func TestPutDropsExpiredEntries(t *testing.T) {
	_, c := newFake(t, ok)
	var clock atomic.Int64
	clock.Store(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC).UnixNano())
	c.cache.now = func() time.Time { return time.Unix(0, clock.Load()) }
	for i, advance := range []time.Duration{0, cacheTTL} {
		clock.Add(int64(advance))
		if _, err := c.Get(context.Background(), "get-max-power-v2", distinct(i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, kept := c.cache.entries["get-max-power-v2?"+distinct(0).Encode()]; kept || len(c.cache.entries) != 1 {
		t.Fatalf("cache = %v, want only the new entry", c.cache.entries)
	}
}
