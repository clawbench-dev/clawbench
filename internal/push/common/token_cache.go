package common

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// TokenRefreshBuffer is how long before expiry a cached token is treated as
// stale. Refreshing early costs one extra request per period and avoids the
// race where a token expires mid-flight.
const TokenRefreshBuffer = 5 * time.Minute

// DefaultTokenTTL is used when the provider omits expires_in. Both DingTalk and
// Feishu always send it; this is the safety net so an omission cannot produce a
// token that is cached forever.
const DefaultTokenTTL = 2 * time.Hour

// TokenFetch returns a fresh token and the TTL the provider reported (0 means
// "not reported", which falls back to DefaultTokenTTL).
type TokenFetch func(ctx context.Context) (token string, ttl time.Duration, err error)

// TokenCache is the read-heal-refresh cache every IM backend needs for its
// platform token.
//
// It exists because the double-checked locking is easy to get subtly wrong
// (release the read lock before the refresh, re-check after taking the write
// lock, never hold the lock across the network call's error path) and should be
// written correctly once rather than three times. The channel supplies only how
// to fetch; when to fetch, when to reuse and how to invalidate live here.
type TokenCache struct {
	mu    sync.RWMutex
	token string
	exp   time.Time
}

// Get returns a valid token, fetching one when the cache is empty or the token
// is closer to expiry than TokenRefreshBuffer.
//
// The network call runs under the write lock on purpose: without it two
// concurrent callers would each fetch, and the provider rate-limits token
// issuance.
func (c *TokenCache) Get(ctx context.Context, fetch TokenFetch) (string, error) {
	c.mu.RLock()
	if c.token != "" && time.Now().Add(TokenRefreshBuffer).Before(c.exp) {
		token := c.token
		c.mu.RUnlock()
		return token, nil
	}
	c.mu.RUnlock()

	c.mu.Lock()
	defer c.mu.Unlock()

	// Double-check after acquiring the write lock: another goroutine may have
	// refreshed while we waited.
	if c.token != "" && time.Now().Add(TokenRefreshBuffer).Before(c.exp) {
		return c.token, nil
	}

	token, ttl, err := fetch(ctx)
	if err != nil {
		return "", err
	}
	if ttl <= 0 {
		ttl = DefaultTokenTTL
	}
	c.token = token
	c.exp = time.Now().Add(ttl)
	return c.token, nil
}

// Invalidate drops the cached token, so the next Get fetches a new one. Called
// when the provider answers 401.
func (c *TokenCache) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = ""
	c.exp = time.Time{}
}

// Seed installs a token with the given remaining lifetime.
//
// Exported for tests: the channels' own tests need a cached token without
// standing up a fake token endpoint, and mocking the provider call instead
// would test the mock rather than the retry logic those cases cover.
func (c *TokenCache) Seed(token string, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = token
	c.exp = time.Now().Add(ttl)
}

// Peek returns the cached token without refreshing ("" when empty).
func (c *TokenCache) Peek() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.token
}

// Expiry returns the cached token's expiry (zero when nothing is cached).
// Exported for the channels' tests, which assert the refresh window.
func (c *TokenCache) Expiry() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.exp
}

// TokenRequest describes one provider token endpoint call.
//
// The request shape (method, URL, body, headers) and the response parsing
// differ per channel; the HTTP plumbing around them — context, body read,
// parse error wrapping — is the same everywhere.
type TokenRequest struct {
	Channel string
	Method  string
	URL     string
	Body    []byte
	Headers map[string]string
	// Result, when set, is decoded from the raw response before Parse runs so
	// a malformed body is reported as "<channel>: token parse: …".
	Result any
	// Parse reads the decoded response into the token and its TTL in seconds.
	// Non-zero business codes are returned as errors here.
	Parse func(body []byte) (token string, ttlSeconds int, err error)
}

// FetchAccessToken performs one token request and returns the token and its
// TTL. Callers wrap the result in TokenCache (via TokenFetch), which owns the
// caching and refresh window.
func FetchAccessToken(ctx context.Context, client *http.Client, req TokenRequest) (string, time.Duration, error) {
	var body io.Reader = http.NoBody
	if req.Body != nil {
		body = bytes.NewReader(req.Body)
	}
	httpReq, err := http.NewRequestWithContext(ctx, req.Method, req.URL, body)
	if err != nil {
		return "", 0, fmt.Errorf("%s: token request: %w", req.Channel, err)
	}
	for k, v := range req.Headers {
		httpReq.Header.Set(k, v)
	}
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", 0, fmt.Errorf("%s: token fetch: %w", req.Channel, err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", 0, fmt.Errorf("%s: token read: %w", req.Channel, err)
	}
	decoded := req.Result
	if decoded == nil {
		decoded = new(json.RawMessage)
	}
	if err := json.Unmarshal(raw, decoded); err != nil {
		return "", 0, fmt.Errorf("%s: token parse: %w", req.Channel, err)
	}
	token, ttlSeconds, err := req.Parse(raw)
	if err != nil {
		return "", 0, err
	}
	return token, time.Duration(ttlSeconds) * time.Second, nil
}
