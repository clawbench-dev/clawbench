package dingtalk

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"clawbench/internal/push/common"
)

// dingtalkTokenURL is the DingTalk API for getting an access token.
//
//nolint:gosec // G101: this is a public API endpoint URL, not a credential
var dingtalkTokenURL = "https://oapi.dingtalk.com/gettoken"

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
	token, ttl, err := common.FetchAccessToken(ctx, m.httpClient, common.TokenRequest{
		Channel: channelName,
		Method:  http.MethodGet,
		URL:     url,
		Parse: func(body []byte) (string, int, error) {
			var tokenResp tokenResponse
			if err := json.Unmarshal(body, &tokenResp); err != nil {
				return "", 0, fmt.Errorf("dingtalk: token parse: %w", err)
			}
			if tokenResp.ErrCode != 0 {
				return "", 0, fmt.Errorf("dingtalk: token error: %s (code %d)", tokenResp.ErrMsg, tokenResp.ErrCode)
			}
			return tokenResp.AccessToken, tokenResp.ExpiresIn, nil
		},
	})
	if err != nil {
		return "", 0, err
	}
	slog.Debug("dingtalk: token refreshed", "expires_in", ttl/time.Second)
	return token, ttl, nil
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
