package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
)

var (
	// dingtalkRobotSendURL is the DingTalk API for sending robot single-chat messages.
	// POST /v1.0/robot/oToMessages/batchSend
	// Uses msgKey + msgParam (JSON string) format, not the work notification "msg" format.
	dingtalkRobotSendURL = "https://api.dingtalk.com/v1.0/robot/oToMessages/batchSend"

	// dingtalkGroupSendURL is the DingTalk API for sending a robot message to a
	// group chat. POST /v1.0/robot/groupMessages/send with
	// {robotCode, openConversationId, msgKey, msgParam} — the same msgKey/
	// msgParam contract as the single-chat API, so one message renderer serves
	// both. Endpoint and fields: DingTalk "机器人发送群聊消息", and the official
	// Qoder plugin's sendGroup operation (im/channel.mjs:85966, body built at
	// im/channel.mjs:86190-86199).
	dingtalkGroupSendURL = "https://api.dingtalk.com/v1.0/robot/groupMessages/send"

	// msgKeyMarkdown is the message key for Markdown messages.
	msgKeyMarkdown = "sampleMarkdown"
)

// robotSendResult is the DingTalk robot send API response. batchSend answers
// 200 with per-recipient lists when it refused somebody, so the code alone is
// not proof the message went out.
type robotSendResult struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"requestid,omitempty"`
	//nolint:tagliatelle // DingTalk's own field names on this endpoint
	InvalidStaffIDs []string `json:"invalidStaffIdList"`
	//nolint:tagliatelle // DingTalk's own field names on this endpoint
	FlowControlledStaffIDs []string `json:"flowControlledStaffIdList"`
}

// SendMarkdownMessage sends a Markdown message to a DingTalk user via robot single-chat.
// It uses the /v1.0/robot/oToMessages/batchSend API.
// userID must be a real staffId, NOT the encrypted $:LWCP_v1:$ format.
// On 401 (token expired), it invalidates the cached token and retries once.
func (m *Manager) SendMarkdownMessage(ctx context.Context, userID, title, markdown string) error {
	err := m.sendRobotMessageOnce(ctx, dingtalkRobotSendURL, map[string]any{
		"userIds": []string{userID},
	}, msgKeyMarkdown, markdownMsgParam(title, markdown), true)
	if err == nil {
		return nil
	}

	// If the error is due to a 401 or InvalidAuthentication, invalidate token and retry once
	if isDingTalkTokenError(err) {
		slog.Info("dingtalk: token expired, retrying with fresh token")
		m.invalidateToken()
		return m.sendRobotMessageOnce(ctx, dingtalkRobotSendURL, map[string]any{
			"userIds": []string{userID},
		}, msgKeyMarkdown, markdownMsgParam(title, markdown), true)
	}

	return err
}

// SendGroupMarkdownMessage posts one Markdown message into a group chat through
// /v1.0/robot/groupMessages/send. conversationID is the inbound callback's
// conversationId (DingTalk's openConversationId for that group); the robot must
// be a member of the group, which is exactly the case for a turn that started
// from an @mention there.
func (m *Manager) SendGroupMarkdownMessage(ctx context.Context, conversationID, title, markdown string) error {
	param := markdownMsgParam(title, markdown)
	target := map[string]any{"openConversationId": conversationID}
	err := m.sendRobotMessageOnce(ctx, dingtalkGroupSendURL, target, msgKeyMarkdown, param, false)
	if err == nil {
		return nil
	}
	if isDingTalkTokenError(err) {
		slog.Info("dingtalk: token expired on group send, retrying with fresh token")
		m.invalidateToken()
		return m.sendRobotMessageOnce(ctx, dingtalkGroupSendURL, target, msgKeyMarkdown, param, false)
	}
	return err
}

// markdownMsgParam renders the sampleMarkdown template parameters. msgParam is
// a JSON STRING on the wire, not a nested object (both robot send APIs).
func markdownMsgParam(title, markdown string) map[string]string {
	return map[string]string{"title": title, "text": markdown}
}

// sendRobotMessageOnce posts one msgKey/msgParam message to one robot endpoint.
// target carries the endpoint-specific recipient ("userIds" for the single-chat
// batchSend, "openConversationId" for the group send). direct selects which
// response sanity checks apply: the per-recipient lists are a batchSend concept
// and Qoder only reads them there (im/channel.mjs:86202) — a group send that
// echoed them would otherwise be booked as failed and trigger the private-member
// fallback, sending duplicates. Returns a sentinel error on 401 so the caller can
// refresh the token and retry once.
func (m *Manager) sendRobotMessageOnce(ctx context.Context, endpoint string, target map[string]any, msgKey string, msgParam any, direct bool) error {
	token, err := m.getAccessToken(ctx)
	if err != nil {
		return fmt.Errorf("dingtalk: get token: %w", err)
	}

	encoded, err := json.Marshal(msgParam)
	if err != nil {
		return fmt.Errorf("dingtalk: marshal msg_param: %w", err)
	}
	cfg := m.config()
	reqBody := map[string]any{
		"robotCode": cfg.AppKey,
		"msgKey":    msgKey,
		"msgParam":  string(encoded),
	}
	for k, v := range target {
		reqBody[k] = v
	}

	bodyJSON, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("dingtalk: marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyJSON))
	if err != nil {
		return fmt.Errorf("dingtalk: send request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-acs-dingtalk-access-token", token)

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("dingtalk: send fetch: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("dingtalk: send read: %w", err)
	}

	// Handle token expiration — return sentinel for retry
	if resp.StatusCode == 401 {
		return fmt.Errorf("dingtalk: token expired (401)")
	}

	var result robotSendResult
	if err := json.Unmarshal(respBody, &result); err != nil {
		return fmt.Errorf("dingtalk: send parse: %w", err)
	}

	if result.Code != "" && result.Code != "0" {
		// Token invalid — return sentinel for retry
		if result.Code == "InvalidAuthentication" {
			return fmt.Errorf("dingtalk: invalid authentication")
		}
		return fmt.Errorf("dingtalk: send error: %s (code %s)", result.Message, result.Code)
	}

	// A 200 that refused every recipient is still a failed send. Qoder reads the
	// same two lists, and only on the direct send (im/channel.mjs:86202);
	// without this the caller counts a notification nobody received as delivered
	// — and the streaming ledger would then suppress the retry.
	if direct {
		if len(result.InvalidStaffIDs) > 0 {
			return fmt.Errorf("dingtalk: rejected recipients: %s", strings.Join(result.InvalidStaffIDs, ","))
		}
		if len(result.FlowControlledStaffIDs) > 0 {
			return fmt.Errorf("dingtalk: rate limited for recipients: %s", strings.Join(result.FlowControlledStaffIDs, ","))
		}
	}

	slog.Debug("dingtalk: message sent", "endpoint", endpoint, "target", target)
	return nil
}

// isDingTalkTokenError checks if the error was caused by a 401 response.
func isDingTalkTokenError(err error) bool {
	return err != nil && (err.Error() == "dingtalk: token expired (401)" ||
		err.Error() == "dingtalk: invalid authentication")
}
