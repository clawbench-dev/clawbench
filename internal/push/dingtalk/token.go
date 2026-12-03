package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

var (
	// dingtalkTokenURL is DingTalk's v1.0 token endpoint. Qoder's plugin uses
	// this one rather than the legacy oapi `gettoken` because the credentials go
	// in the POST body — the legacy GET puts the app secret into a URL, which
	// lands in every proxy and server access log along the way.
	//nolint:gosec // G101: this is a public API endpoint URL, not a credential
	dingtalkTokenURL = "https://api.dingtalk.com/v1.0/oauth2/accessToken"
	// tokenRefreshMax bounds how early a token is renewed; the actual margin is
	// min(tokenRefreshMax, lifetime/tokenRefreshFraction), Qoder's rule, so a
	// short-lived token still gets a proportionate lead time.
	tokenRefreshMax      = 30 * time.Second
	tokenRefreshFraction = 10
)

// tokenResponse is the v1.0 accessToken reply: {accessToken, expireIn} on 200,
// {code, message} on a rejected credential.
type tokenResponse struct {
	AccessToken string `json:"accessToken"`
	ExpiresIn   int64  `json:"expireIn"` // seconds
	Code        string `json:"code"`
	Message     string `json:"message"`
}

// tokenMargin is how early the cached token counts as expired.
func tokenMargin(lifetime time.Duration) time.Duration {
	if lifetime <= 0 {
		return tokenRefreshMax
	}
	if share := lifetime / time.Duration(tokenRefreshFraction); share < tokenRefreshMax {
		return share
	}
	return tokenRefreshMax
}

// getAccessToken returns a valid DingTalk access token, refreshing if needed.
func (m *Manager) getAccessToken(ctx context.Context) (string, error) {
	if token, ok := m.cachedAccessToken(); ok {
		return token, nil
	}

	// Single-flight: one refresh at a time, with a second check inside the lock
	// so concurrent callers reuse the token the winner just fetched.
	m.tokenMu.Lock()
	defer m.tokenMu.Unlock()
	if m.cachedToken != "" && time.Now().Add(tokenMargin(m.cachedExp.Sub(m.cachedSince))).Before(m.cachedExp) {
		return m.cachedToken, nil
	}

	cfg := m.config()
	body, err := json.Marshal(map[string]string{"appKey": cfg.AppKey, "appSecret": cfg.AppSecret})
	if err != nil {
		return "", fmt.Errorf("dingtalk: token request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, dingtalkTokenURL, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("dingtalk: token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("dingtalk: token fetch: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// A token reply is a few hundred bytes; the cap is Qoder's 64KB response
	// limit, so a broken endpoint cannot make this allocate freely.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return "", fmt.Errorf("dingtalk: token read: %w", err)
	}

	var tokenResp tokenResponse
	if err := json.Unmarshal(raw, &tokenResp); err != nil {
		return "", fmt.Errorf("dingtalk: token parse: %w", err)
	}
	// v1.0 signals failure with the HTTP status plus {code, message}; a 200
	// without a token is a failure too, never a usable cache entry.
	if resp.StatusCode != http.StatusOK || tokenResp.AccessToken == "" {
		code := tokenResp.Code
		if code == "" {
			code = strconv.Itoa(resp.StatusCode)
		}
		msg := tokenResp.Message
		if msg == "" {
			msg = truncateBody(raw)
		}
		return "", fmt.Errorf("dingtalk: token error: %s (code %s)", msg, code)
	}

	m.cachedToken = tokenResp.AccessToken
	m.cachedSince = time.Now()
	if tokenResp.ExpiresIn > 0 {
		m.cachedExp = m.cachedSince.Add(time.Duration(tokenResp.ExpiresIn) * time.Second)
	} else {
		m.cachedExp = m.cachedSince.Add(2 * time.Hour) // documented two-hour lifetime
	}

	slog.Debug("dingtalk: token refreshed", "expire_in", tokenResp.ExpiresIn)
	return m.cachedToken, nil
}

// cachedAccessToken serves the token cache without taking the write lock.
func (m *Manager) cachedAccessToken() (string, bool) {
	m.tokenMu.RLock()
	defer m.tokenMu.RUnlock()
	if m.cachedToken == "" {
		return "", false
	}
	if time.Now().Add(tokenMargin(m.cachedExp.Sub(m.cachedSince))).Before(m.cachedExp) {
		return m.cachedToken, true
	}
	return "", false
}

// invalidateToken clears the cached token (e.g., on 401 errors).
func (m *Manager) invalidateToken() {
	m.tokenMu.Lock()
	defer m.tokenMu.Unlock()
	m.cachedToken = ""
	m.cachedExp = time.Time{}
	m.cachedSince = time.Time{}
}

// InvalidateToken clears the global token cache. Kept for backward compatibility.
//
// Deprecated: use m.invalidateToken() instead.
func InvalidateToken() {
	mgr := GetManager()
	if mgr != nil {
		mgr.invalidateToken()
	}
}
