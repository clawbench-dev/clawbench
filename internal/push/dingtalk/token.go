package dingtalk

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"
)

var (
	// dingtalkTokenURL is the DingTalk API for getting an access token.
	//nolint:gosec // G101: this is a public API endpoint URL, not a credential
	dingtalkTokenURL = "https://oapi.dingtalk.com/gettoken"
)

// tokenResponse is the DingTalk gettoken API response.
type tokenResponse struct {
	ErrCode     int    `json:"errcode"`
	ErrMsg      string `json:"errmsg"`
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"` // seconds
}

// getAccessToken returns a valid DingTalk access token, refreshing if needed.
// The caching, the refresh window and the double-checked locking live in
// common.TokenCache; only the provider call is DingTalk-specific.
func (m *Manager) getAccessToken(ctx context.Context) (string, error) {
	return m.tokens.Get(ctx, m.fetchAccessToken)
}

// fetchAccessToken calls the gettoken API once.
func (m *Manager) fetchAccessToken(ctx context.Context) (string, time.Duration, error) {
	url := fmt.Sprintf("%s?appkey=%s&appsecret=%s", dingtalkTokenURL, m.cfg.AppKey, m.cfg.AppSecret)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return "", 0, fmt.Errorf("dingtalk: token request: %w", err)
	}

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("dingtalk: token fetch: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", 0, fmt.Errorf("dingtalk: token read: %w", err)
	}

	var tokenResp tokenResponse
	if err := json.Unmarshal(body, &tokenResp); err != nil {
		return "", 0, fmt.Errorf("dingtalk: token parse: %w", err)
	}

	if tokenResp.ErrCode != 0 {
		return "", 0, fmt.Errorf("dingtalk: token error: %s (code %d)", tokenResp.ErrMsg, tokenResp.ErrCode)
	}

	slog.Debug("dingtalk: token refreshed", "expires_in", tokenResp.ExpiresIn)
	return tokenResp.AccessToken, time.Duration(tokenResp.ExpiresIn) * time.Second, nil
}

// invalidateToken clears the cached token (e.g., on 401 errors).
func (m *Manager) invalidateToken() {
	m.tokens.Invalidate()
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
