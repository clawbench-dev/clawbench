package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
)

var (
	// dingtalkCardCreateURL creates and delivers an interactive card to one
	// DingTalk user. Callbacks use Stream (callbackType=STREAM), so no public
	// endpoint is involved.
	dingtalkCardCreateURL = "https://api.dingtalk.com/v1.0/card/instances/createAndDeliver"
)

type cardAPIResponse struct {
	Success   bool   `json:"success"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"requestId"`
}

// doAuthedJSON performs one token-authenticated JSON request and retries once
// with a fresh token on 401. It returns the response body and status code.
func (m *Manager) doAuthedJSON(ctx context.Context, method, endpoint string, payload any) ([]byte, int, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, fmt.Errorf("dingtalk: marshal request: %w", err)
	}
	var lastStatus int
	var lastBody []byte
	for attempt := 0; attempt < 2; attempt++ {
		token, err := m.getAccessToken(ctx)
		if err != nil {
			return nil, 0, fmt.Errorf("dingtalk: get token: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, 0, fmt.Errorf("dingtalk: build request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-acs-dingtalk-access-token", token)

		resp, err := m.httpClient.Do(req)
		if err != nil {
			return nil, 0, fmt.Errorf("dingtalk: request failed: %w", err)
		}
		respBody, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, 0, fmt.Errorf("dingtalk: read response: %w", readErr)
		}
		lastStatus, lastBody = resp.StatusCode, respBody
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			m.invalidateToken()
			continue
		}
		break
	}

	if lastStatus < 200 || lastStatus >= 300 {
		return lastBody, lastStatus, fmt.Errorf("dingtalk: card API HTTP %d: %s", lastStatus, truncateBody(lastBody))
	}
	var parsed cardAPIResponse
	if err := json.Unmarshal(lastBody, &parsed); err == nil {
		if !parsed.Success && parsed.Code != "" && parsed.Code != "0" {
			return lastBody, lastStatus, fmt.Errorf("dingtalk: card API error: %s (code %s)", parsed.Message, parsed.Code)
		}
	}
	return lastBody, lastStatus, nil
}

func truncateBody(body []byte) string {
	const max = 300
	if len(body) <= max {
		return string(body)
	}
	return string(body[:max]) + "…"
}

// createAndDeliverCard posts one interactive card to a user's IM robot space.
func (m *Manager) createAndDeliverCard(ctx context.Context, userID, outTrackID string, params map[string]string) error {
	lastMessage := params["lastMessage"]
	payload := map[string]any{
		"cardTemplateId": m.cfg.CardTemplateID,
		"outTrackId":     outTrackID,
		"cardData": map[string]any{
			"cardParamMap": params,
		},
		"callbackType": "STREAM",
		"openSpaceId":  "dtv1.card//IM_ROBOT." + userID,
		"imRobotOpenSpaceModel": map[string]any{
			"lastMessage":    lastMessage,
			"supportForward": true,
		},
		"imRobotOpenDeliverModel": map[string]any{
			"robotCode": m.cfg.AppKey,
			"spaceType": "IM_ROBOT",
			"extension": map[string]any{},
		},
	}
	if _, _, err := m.doAuthedJSON(ctx, http.MethodPost, dingtalkCardCreateURL, payload); err != nil {
		return err
	}
	slog.Debug("dingtalk: card delivered", "user_id", userID, "out_track_id", outTrackID)
	return nil
}
