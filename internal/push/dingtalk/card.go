package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
)

var (
	// dingtalkCardCreateURL creates and delivers an interactive card to one
	// DingTalk user. Callbacks use Stream (callbackType=STREAM), so no public
	// endpoint is involved.
	dingtalkCardCreateURL = "https://api.dingtalk.com/v1.0/card/instances/createAndDeliver"

	// dingtalkCardUpdateURL updates an existing card instance's variables
	// (used to flip an approval card to its handled state from the server).
	dingtalkCardUpdateURL = "https://api.dingtalk.com/v1.0/card/instances"

	// dingtalkCardStreamURL is the AI-card streaming update endpoint
	// (Card.Streaming.Write). isFull frames overwrite the variable, so the
	// final frame carries the complete streamed text.
	dingtalkCardStreamURL = "https://api.dingtalk.com/v1.0/card/streaming"
)

type cardAPIResponse struct {
	Success   bool   `json:"success"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"requestId"`
}

// ErrCardRejected means the platform answered HTTP 200 but the card did not
// land in the requested space.
var ErrCardRejected = errors.New("dingtalk: card delivery rejected by platform")

// cardUpdateResponse is the envelope shared by PUT /v1.0/card/streaming and
// PUT /v1.0/card/instances.
type cardUpdateResponse struct {
	Success bool   `json:"success"`
	Result  *bool  `json:"result"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// checkUpdateReceipt is the mainline rule for a stream/update reply: the
// envelope must carry BOTH success and result === true. success:true with
// result:false is the platform refusing the frame; a missing or unreadable
// result is a shape nobody can certify as landed. Treating either as success
// is how a card half-fails (frozen on 处理中…) while the caller believes the
// frame arrived.
func checkUpdateReceipt(op string, res cardUpdateResponse) error {
	if !res.Success {
		return fmt.Errorf("dingtalk: %s card: %s %s", op, res.Code, res.Message)
	}
	if res.Result == nil {
		return fmt.Errorf("dingtalk: %s card: success without a result flag", op)
	}
	if !*res.Result {
		return fmt.Errorf("%w: %s card result=false", ErrCardRejected, op)
	}
	return nil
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

// askTemplateID is the interactive-card template for AskUserQuestion: the
// configured self-built template, or the shared public interaction template
// (the official Qoder plugin's one) when none is configured.
func (m *Manager) askTemplateID() string {
	cfg := m.config()
	if cfg.CardTemplateID != "" {
		return cfg.CardTemplateID
	}
	return publicInteractionTemplateID
}

// approvalTemplateID mirrors askTemplateID for approval cards.
func (m *Manager) approvalTemplateID() string {
	cfg := m.config()
	if cfg.ApprovalCardTemplateID != "" {
		return cfg.ApprovalCardTemplateID
	}
	return publicInteractionTemplateID
}

// createAndDeliverTemplate posts one interactive card of the given template to
// a user's IM robot space, or to a group's IM space when the target carries a
// conversation id (see chatTarget.openSpaceID). The "lastMessage" param
// overrides the conversation list preview when set.
func (m *Manager) createAndDeliverTemplate(ctx context.Context, templateID string, target chatTarget, outTrackID string, params map[string]string) error {
	lastMessage := params["lastMessage"]
	payload := map[string]any{
		"cardTemplateId": templateID,
		"outTrackId":     outTrackID,
		"cardData": map[string]any{
			"cardParamMap": params,
		},
		"callbackType": "STREAM",
		// userIdType 1 means the ids below are staffIds — the value DingTalk
		// assumes for a robot card, and what Qoder sends explicitly rather than
		// relying on the default.
		"userIdType":  1,
		"openSpaceId": target.openSpaceID(),
		// Both space models go out on every card, Qoder's shape, and forwarding
		// stays off: a forwarded card keeps the outTrackId but lands in a chat
		// whose callbacks no longer match the pending request we keyed to it, so
		// the copy the user is answering belongs to someone else's turn.
		"imRobotOpenSpaceModel": map[string]any{
			"lastMessage":    lastMessage,
			"supportForward": false,
		},
		"imGroupOpenSpaceModel": map[string]any{
			"lastMessage":    lastMessage,
			"supportForward": false,
		},
	}
	cfg := m.config()
	if target.isGroup() {
		payload["imGroupOpenDeliverModel"] = map[string]any{
			"robotCode": cfg.AppKey,
		}
	} else {
		payload["imRobotOpenDeliverModel"] = map[string]any{
			"robotCode": cfg.AppKey,
			"spaceType": "IM_ROBOT",
			"extension": map[string]any{},
		}
	}
	body, _, err := m.doAuthedJSON(ctx, http.MethodPost, dingtalkCardCreateURL, payload)
	if err != nil {
		return err
	}
	if err := checkCreateReceipt(target, outTrackID, body); err != nil {
		slog.Warn("dingtalk: card not delivered", "error", err,
			"user_id", target.userID, "conversation_id", target.conversationID, "out_track_id", outTrackID)
		return err
	}
	slog.Debug("dingtalk: card delivered",
		"user_id", target.userID, "conversation_id", target.conversationID, "out_track_id", outTrackID)
	return nil
}

// checkCreateReceipt is the mainline delivery rule for a create answer:
// exactly one deliver result that SUCCEEDED, into the space we asked for,
// with a carrier id we could later trace. DingTalk returns HTTP 200 even
// when every space refused the card, so without this a failed delivery is
// booked as one: the streaming ledger would claim the reply, and a question
// or approval card would wait for an answer on a card nobody can see.
func checkCreateReceipt(target chatTarget, outTrackID string, body []byte) error {
	var parsed struct {
		Success bool   `json:"success"`
		Code    string `json:"code"`
		Message string `json:"message"`
		Result  struct {
			OutTrackID     string `json:"outTrackId"`
			DeliverResults []struct {
				SpaceType string `json:"spaceType"`
				SpaceID   string `json:"spaceId"`
				Success   bool   `json:"success"`
				CarrierID string `json:"carrierId"`
				ErrorMsg  string `json:"errorMsg"`
				Detail    struct {
					Msg string `json:"msg"`
				} `json:"detail"`
			} `json:"deliverResults"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return fmt.Errorf("dingtalk: create card: unreadable response: %s", truncateBody(body))
	}
	if !parsed.Success {
		return fmt.Errorf("dingtalk: create card: %s %s", parsed.Code, parsed.Message)
	}
	if parsed.Result.OutTrackID != outTrackID {
		return fmt.Errorf("dingtalk: create card echoed outTrackId %q, want %q", parsed.Result.OutTrackID, outTrackID)
	}
	wantType, wantID := "IM_ROBOT", target.userID
	if target.isGroup() {
		wantType, wantID = "IM_GROUP", target.conversationID
	}
	if len(parsed.Result.DeliverResults) != 1 {
		return fmt.Errorf("%w: space=%s, %d deliver results", ErrCardRejected, wantType, len(parsed.Result.DeliverResults))
	}
	d := parsed.Result.DeliverResults[0]
	if !d.Success {
		reason := d.ErrorMsg
		if reason == "" {
			reason = d.Detail.Msg
		}
		return fmt.Errorf("%w: space=%s %s", ErrCardRejected, wantType, reason)
	}
	if d.SpaceType != wantType || d.SpaceID != wantID {
		return fmt.Errorf("%w: echoed %s/%s, requested %s/%s", ErrCardRejected,
			d.SpaceType, d.SpaceID, wantType, wantID)
	}
	if d.CarrierID == "" {
		return fmt.Errorf("%w: space=%s without a carrierId", ErrCardRejected, wantType)
	}
	return nil
}

// updateCardParams pushes new variable values to an existing card instance.
// Best-effort: the card keeps its last state when the API fails.
func (m *Manager) updateCardParams(ctx context.Context, outTrackID string, params map[string]string) error {
	payload := map[string]any{
		"outTrackId": outTrackID,
		"userIdType": 1,
		"cardData": map[string]any{
			"cardParamMap": params,
		},
		"cardUpdateOptions": map[string]any{
			"updateCardDataByKey": true,
		},
	}
	body, _, err := m.doAuthedJSON(ctx, http.MethodPut, dingtalkCardUpdateURL, payload)
	if err != nil {
		return err
	}
	return decodeUpdateReceipt("update", body)
}

// streamUpdate sends one AI-card streaming frame. DingTalk requires isFull for
// markdown variables (each frame overwrites the whole variable); isFinalize
// moves the card to its finished state, isError to its failed state.
func (m *Manager) streamUpdate(ctx context.Context, outTrackID, key, content string, isFinalize, isError bool) error {
	payload := map[string]any{
		"outTrackId": outTrackID,
		"guid":       uuid.NewString(),
		"key":        key,
		"content":    content,
		"isFull":     true,
		"isFinalize": isFinalize,
		"isError":    isError,
	}
	body, _, err := m.doAuthedJSON(ctx, http.MethodPut, dingtalkCardStreamURL, payload)
	if err != nil {
		return err
	}
	return decodeUpdateReceipt("stream", body)
}

// decodeUpdateReceipt applies checkUpdateReceipt to a raw update answer. An
// unparseable body is a frame nobody can certify either: a gateway in front of
// DingTalk answering 200 with HTML would otherwise book the frame as landed.
func decodeUpdateReceipt(op string, body []byte) error {
	var res cardUpdateResponse
	if err := json.Unmarshal(body, &res); err != nil {
		return fmt.Errorf("dingtalk: %s card: unreadable response: %s", op, truncateBody(body))
	}
	return checkUpdateReceipt(op, res)
}
