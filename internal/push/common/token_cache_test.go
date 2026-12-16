package common

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestFetchAccessToken_PostsBodyAndParses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("method=%s ct=%s", r.Method, r.Header.Get("Content-Type"))
		}
		b, _ := io.ReadAll(r.Body)
		if string(b) != `{"k":"v"}` {
			t.Errorf("body = %q", b)
		}
		_, _ = w.Write([]byte(`{"token":"abc","expires":120}`))
	}))
	defer srv.Close()

	got, ttl, err := FetchAccessToken(context.Background(), srv.Client(), TokenRequest{
		Channel: "test", Method: http.MethodPost, URL: srv.URL,
		Body:    []byte(`{"k":"v"}`),
		Headers: map[string]string{"Content-Type": "application/json"},
		Parse: func(body []byte) (string, int, error) {
			var r struct {
				Token   string `json:"token"`
				Expires int    `json:"expires"`
			}
			if err := json.Unmarshal(body, &r); err != nil {
				return "", 0, err
			}
			return r.Token, r.Expires, nil
		},
	})
	if err != nil || got != "abc" || ttl != 120*time.Second {
		t.Fatalf("got (%q, %v, %v)", got, ttl, err)
	}
}

func TestFetchAccessToken_ParseErrorAndBadJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`not json`))
	}))
	defer srv.Close()
	_, _, err := FetchAccessToken(context.Background(), srv.Client(), TokenRequest{
		Channel: "test", Method: http.MethodGet, URL: srv.URL,
		Parse: func(body []byte) (string, int, error) { return "x", 1, nil },
	})
	if err == nil || !strings.Contains(err.Error(), "test: token parse") {
		t.Fatalf("err = %v, want channel-prefixed parse error", err)
	}
}
