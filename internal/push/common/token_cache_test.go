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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// Every failure in FetchAccessToken must name the CHANNEL and the step, because
// the caller logs one line per channel and "token fetch failed" with no channel
// is unactionable when three channels are configured.
func TestFetchAccessToken_ErrorsNameChannelAndStep(t *testing.T) {
	t.Run("bad request url", func(t *testing.T) {
		_, _, err := FetchAccessToken(context.Background(), nil, TokenRequest{
			Channel: "feishu", Method: http.MethodPost, URL: "://bad",
			Parse: func([]byte) (string, int, error) { return "", 0, nil },
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "feishu: token request")
	})

	t.Run("nil client falls back to the default one", func(t *testing.T) {
		// A nil client must not panic: the provider path may not have one yet.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"token":"t","expires":60}`))
		}))
		defer srv.Close()
		token, ttl, err := FetchAccessToken(context.Background(), nil, TokenRequest{
			Channel: "test", Method: http.MethodGet, URL: srv.URL,
			Parse: func([]byte) (string, int, error) { return "t", 60, nil },
		})
		require.NoError(t, err)
		assert.Equal(t, "t", token)
		assert.Equal(t, 60*time.Second, ttl)
	})

	t.Run("transport failure", func(t *testing.T) {
		// Port 1 on loopback refuses connections immediately.
		_, _, err := FetchAccessToken(context.Background(), &http.Client{}, TokenRequest{
			Channel: "dingtalk", Method: http.MethodGet, URL: "http://127.0.0.1:1/token",
			Parse: func([]byte) (string, int, error) { return "", 0, nil },
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "dingtalk: token fetch")
	})

	t.Run("body read failure", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			// Claim more bytes than are sent so the client's read fails.
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte(`{"token":"t"`))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}))
		defer srv.Close()
		_, _, err := FetchAccessToken(context.Background(), srv.Client(), TokenRequest{
			Channel: "wechat", Method: http.MethodGet, URL: srv.URL,
			Parse: func([]byte) (string, int, error) { return "", 0, nil },
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "wechat: token")
	})

	t.Run("provider parse failure is passed through verbatim", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"code":1,"msg":"bad app"}`))
		}))
		defer srv.Close()
		_, _, err := FetchAccessToken(context.Background(), srv.Client(), TokenRequest{
			Channel: "feishu", Method: http.MethodGet, URL: srv.URL,
			Parse: func([]byte) (string, int, error) { return "", 0, errors.New("bad app") },
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "bad app")
	})

	t.Run("no body means an empty request body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			if len(b) != 0 {
				t.Errorf("no Body configured must send an empty body, got %q", b)
			}
			_, _ = w.Write([]byte(`{"token":"t","expires":1}`))
		}))
		defer srv.Close()
		_, _, err := FetchAccessToken(context.Background(), srv.Client(), TokenRequest{
			Channel: "test", Method: http.MethodGet, URL: srv.URL,
			Parse: func([]byte) (string, int, error) { return "t", 1, nil },
		})
		require.NoError(t, err)
	})
}
