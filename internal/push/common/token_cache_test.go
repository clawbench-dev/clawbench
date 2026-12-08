package common

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A cached token that is comfortably inside its lifetime must not refetch: a
// refetch per call would hit the provider's rate limit.
func TestTokenCache_ReusesFreshToken(t *testing.T) {
	var c TokenCache
	var calls int32
	fetch := func(context.Context) (string, time.Duration, error) {
		atomic.AddInt32(&calls, 1)
		return "tok-1", time.Hour, nil
	}

	for range 3 {
		got, err := c.Get(context.Background(), fetch)
		if err != nil || got != "tok-1" {
			t.Fatalf("Get = %q, %v", got, err)
		}
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("fetched %d times, want 1", n)
	}
}

// A token closer to expiry than the refresh buffer must be replaced before use.
func TestTokenCache_RefreshesInsideBuffer(t *testing.T) {
	var c TokenCache
	var calls int32
	fetch := func(context.Context) (string, time.Duration, error) {
		n := atomic.AddInt32(&calls, 1)
		// First call hands back a token that is already inside the buffer.
		if n == 1 {
			return "stale", TokenRefreshBuffer / 2, nil
		}
		return "fresh", time.Hour, nil
	}

	// The first fetch hands back a token already inside the buffer, so the very
	// next call must refresh rather than trust it.
	if got, _ := c.Get(context.Background(), fetch); got != "stale" {
		t.Fatalf("first Get = %q, want what was fetched", got)
	}
	if got, _ := c.Get(context.Background(), fetch); got != "fresh" {
		t.Fatalf("Get inside the refresh buffer = %q, want a refresh", got)
	}
	c.Seed("almost-expired", TokenRefreshBuffer/2)
	if got, _ := c.Get(context.Background(), fetch); got != "fresh" {
		t.Fatalf("Get with a nearly expired token = %q, want a refresh", got)
	}
}

func TestTokenCache_DefaultsTTLWhenProviderSilent(t *testing.T) {
	var c TokenCache
	if _, err := c.Get(context.Background(), func(context.Context) (string, time.Duration, error) {
		return "tok", 0, nil
	}); err != nil {
		t.Fatalf("Get: %v", err)
	}
	remaining := time.Until(c.Expiry())
	if remaining < DefaultTokenTTL-time.Minute || remaining > DefaultTokenTTL+time.Minute {
		t.Fatalf("expiry in %v, want about %v", remaining, DefaultTokenTTL)
	}
}

func TestTokenCache_InvalidateForcesRefetch(t *testing.T) {
	var c TokenCache
	var calls int32
	fetch := func(context.Context) (string, time.Duration, error) {
		n := atomic.AddInt32(&calls, 1)
		return fmt.Sprintf("tok-%d", n), time.Hour, nil
	}

	if _, err := c.Get(context.Background(), fetch); err != nil {
		t.Fatal(err)
	}
	c.Invalidate()
	if got, _ := c.Peek(), c.Expiry(); got != "" || !c.Expiry().IsZero() {
		t.Fatalf("after Invalidate: token=%q expiry=%v, want both empty", got, c.Expiry())
	}
	if got, _ := c.Get(context.Background(), fetch); got != "tok-2" {
		t.Fatalf("Get after Invalidate = %q, want a new token", got)
	}
}

func TestTokenCache_FetchErrorIsReturned(t *testing.T) {
	var c TokenCache
	boom := errors.New("provider down")
	if _, err := c.Get(context.Background(), func(context.Context) (string, time.Duration, error) {
		return "", 0, boom
	}); !errors.Is(err, boom) {
		t.Fatalf("Get err = %v, want the fetch error", err)
	}
	if c.Peek() != "" {
		t.Fatal("a failed fetch must not cache anything")
	}
}

// Concurrent callers must produce ONE fetch: the provider rate-limits token
// issuance, and a burst of goroutines is exactly what a startup looks like.
func TestTokenCache_ConcurrentCallersFetchOnce(t *testing.T) {
	var c TokenCache
	var calls int32
	// The third result is part of the TokenFetch contract and deliberately nil
	// here: this test is about how many times the cache calls fetch.
	fetch := func(context.Context) (string, time.Duration, error) { //nolint:unparam // the error is part of TokenFetch's signature
		atomic.AddInt32(&calls, 1)
		time.Sleep(20 * time.Millisecond)
		return "tok", time.Hour, nil
	}

	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.Get(context.Background(), fetch); err != nil {
				t.Errorf("Get: %v", err)
			}
		}()
	}
	wg.Wait()
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("fetched %d times under concurrency, want 1", n)
	}
}
