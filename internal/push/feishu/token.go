package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"clawbench/internal/push/common"
)

// feishuTokenURL is the Feishu API for getting a tenant access token.
//
//nolint:gosec // G101: this is a public API endpoint URL, not a credential
var feishuTokenURL = "https://open.feishu.cn/open-apis/auth/v3/tenant_access_token/internal"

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
	bodyJSON, err := json.Marshal(map[string]string{
		"app_id":     m.cfg.AppID,
		"app_secret": m.cfg.AppSecret,
	})
	if err != nil {
		return "", 0, fmt.Errorf("feishu: token marshal: %w", err)
	}
	token, ttl, err := common.FetchAccessToken(ctx, m.httpClient, common.TokenRequest{
		Channel: channelName,
		Method:  http.MethodPost,
		URL:     feishuTokenURL,
		Body:    bodyJSON,
		Headers: map[string]string{"Content-Type": "application/json; charset=utf-8"},
		Parse: func(body []byte) (string, int, error) {
			var tokenResp feishuTokenResponse
			if parseErr := json.Unmarshal(body, &tokenResp); parseErr != nil {
				return "", 0, fmt.Errorf("feishu: token parse: %w", parseErr)
			}
			if tokenResp.Code != 0 {
				return "", 0, fmt.Errorf("feishu: token error: %s (code %d)", tokenResp.Msg, tokenResp.Code)
			}
			return tokenResp.TenantAccessToken, tokenResp.Expire, nil
		},
		Result: &feishuTokenResponse{},
	})
	if err != nil {
		return "", 0, err
	}
	slog.Debug("feishu: token refreshed", "expire", ttl/time.Second)
	return token, ttl, nil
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
