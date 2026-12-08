package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"
)

var (
	// feishuTokenURL is the Feishu API for getting a tenant access token.
	//nolint:gosec // G101: this is a public API endpoint URL, not a credential
	feishuTokenURL = "https://open.feishu.cn/open-apis/auth/v3/tenant_access_token/internal"
)

// feishuTokenResponse is the Feishu tenant_access_token API response.
type feishuTokenResponse struct {
	Code              int    `json:"code"`
	Msg               string `json:"msg"`
	TenantAccessToken string `json:"tenant_access_token"`
	Expire            int    `json:"expire"` // seconds
}

// getAccessToken returns a valid Feishu tenant access token, refreshing if
// needed. The caching, the refresh window and the double-checked locking live in
// common.TokenCache; only the provider call is Feishu-specific.
func (m *Manager) getAccessToken(ctx context.Context) (string, error) {
	return m.tokens.Get(ctx, m.fetchAccessToken)
}

// fetchAccessToken calls the tenant_access_token API once.
func (m *Manager) fetchAccessToken(ctx context.Context) (string, time.Duration, error) {
	reqBody := map[string]string{
		"app_id":     m.cfg.AppID,
		"app_secret": m.cfg.AppSecret,
	}
	bodyJSON, err := json.Marshal(reqBody)
	if err != nil {
		return "", 0, fmt.Errorf("feishu: token marshal: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, feishuTokenURL, bytes.NewReader(bodyJSON))
	if err != nil {
		return "", 0, fmt.Errorf("feishu: token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("feishu: token fetch: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", 0, fmt.Errorf("feishu: token read: %w", err)
	}

	var tokenResp feishuTokenResponse
	if err := json.Unmarshal(body, &tokenResp); err != nil {
		return "", 0, fmt.Errorf("feishu: token parse: %w", err)
	}

	if tokenResp.Code != 0 {
		return "", 0, fmt.Errorf("feishu: token error: %s (code %d)", tokenResp.Msg, tokenResp.Code)
	}

	slog.Debug("feishu: token refreshed", "expire", tokenResp.Expire)
	return tokenResp.TenantAccessToken, time.Duration(tokenResp.Expire) * time.Second, nil
}

// invalidateToken clears the cached token (e.g., on 401 errors).
func (m *Manager) invalidateToken() {
	m.tokens.Invalidate()
}

// InvalidateToken clears the global token cache. Kept for backward compatibility
// with Manager.Stop() which calls it before the per-instance refactor.
//
// Deprecated: use m.invalidateToken() instead.
func InvalidateToken() {
	mgr := GetManager()
	if mgr != nil {
		mgr.invalidateToken()
	}
}
