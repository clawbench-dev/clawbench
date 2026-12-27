//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"log/slog"
	"net/http"

	"clawbench/internal/cardkit"
	"clawbench/internal/cardreq"
	"clawbench/internal/cardsettle"
	"clawbench/internal/cardtext"
	"clawbench/internal/model"
	"clawbench/internal/service"
)

const errSessionNotFound = "session not found"

// ServeCardAct records what the user did to a content card.
//
// The frame always offers "dismiss"; a card module may also record "complete"
// or "reopen" after it changes its own record. The action is stored per session
// and reported to the model on its next request.
func ServeCardAct(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		SessionID string         `json:"sessionId"`
		CardID    string         `json:"cardId"`
		Action    string         `json:"action"`
		Title     string         `json:"title"`
		Verb      string         `json:"verb"`
		Payload   map[string]any `json:"payload"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.SessionID == "" || body.CardID == "" || body.Action == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: "sessionId, cardId and action are required"})
		return
	}
	verb := body.Verb
	if verb == "" {
		// The frame's dismiss button posts no verb. Reading that as "unknown
		// verb" would make the universal action fail while logging a wrong
		// reason; an omitted verb has always meant dismiss.
		verb = "dismiss"
	}
	phase, ok := map[string]string{
		"dismiss":  "dismissed",
		"complete": "completed",
		"reopen":   "reopened",
	}[verb]
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: "unsupported card verb"})
		return
	}
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	// A card belongs to a session, and a session belongs to a project. Without
	// this check any page could write decisions into another project's session.
	if p, projOK := service.GetSessionProjectPathAny(body.SessionID); !projOK || p != projectPath {
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: errSessionNotFound})
		return
	}
	if !cardsettle.CardBelongsToSession(body.SessionID, body.CardID) {
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: "card not found"})
		return
	}
	if err := cardsettle.RecordCardAction(
		body.SessionID, body.CardID, body.Action, body.Title, verb, body.Payload,
	); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{strReqError: "cannot record card action"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, speechTypePhase: phase})
}

// ServeCardPending lists the answerable cards of one session that are still
// waiting for the user (a confirm card from an MCP tool call or an ACP
// permission request, a blocking question). The chat panel's dialog overlay
// reads it: an event tells the client a card appeared, this is what it renders
// — so a page reload or a session switch mid-wait still shows the card.
//
// Only the in-flight request is listed; a card that was settled, expired or
// cancelled is gone from the registry and lives in card_settlements instead.
func ServeCardPending(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: "session_id is required"})
		return
	}
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	if p, ok := service.GetSessionProjectPathAny(sessionID); !ok || p != projectPath {
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: errSessionNotFound})
		return
	}
	cards := cardreq.Default().PendingBySession(sessionID)
	out := make([]map[string]any, 0, len(cards))
	for _, c := range cards {
		item := map[string]any{
			"cardId":  c.CardID,
			"tag":     c.Tag,
			"title":   c.Title,
			"detail":  c.Detail,
			"data":    c.Data,
			"channel": c.Channel,
		}
		if !c.ExpiresAt.IsZero() {
			item["expiresAt"] = c.ExpiresAt.UnixMilli()
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"cards": out})
}

// ServeCardAnswer answers an answerable card (ask / confirm).
//
// One endpoint for every answerable card: the answer batch is validated against
// the card's declaration, settled exactly once (first write wins), and the
// state change is broadcast as a card_update event. A card that is still
// waiting on a caller (a blocking tool confirmation, an ACP permission or
// elicitation) lives in the cardreq registry — its block may not be persisted
// yet — and a settled answer wakes that waiter. A non-blocking card (the model's
// ask card) is located in the session's persisted blocks and its settlement row
// is written directly.
//
// Returns 404 when the card does not belong to the session, 400 when the batch
// does not fit the card, 409 when the card was already settled / expired /
// cancelled.
func ServeCardAnswer(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo,gocognit // many independent branches; splitting would obscure the flow
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		SessionID string             `json:"sessionId"`
		CardID    string             `json:"cardId"`
		Answers   []model.CardAnswer `json:"answers"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.SessionID == "" || body.CardID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: "sessionId and cardId are required"})
		return
	}
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	if p, projOK := service.GetSessionProjectPathAny(body.SessionID); !projOK || p != projectPath {
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: errSessionNotFound})
		return
	}

	var (
		tag, title string
		data       map[string]any
		// channel is where the settled answer goes. It comes from the instance,
		// not from the declaration: the platform plants an `ask` card with the
		// waiter channel (a blocking ACP form) while a model-written ask card is
		// answered by a user message — same declaration, different channel.
		channel string
		pending bool
	)
	if card, hasPending := cardreq.Default().Pending(body.SessionID, body.CardID); hasPending {
		tag, title, data, pending = card.Tag, card.Title, card.Data, true
		channel = card.Channel
	} else if state, hasClosed := cardreq.Default().ClosedState(body.SessionID, body.CardID); hasClosed {
		// The registry has already claimed the card and its settlement
		// handlers are still writing the row: this answer lost the race, and
		// the card is closed. A conflict, not "card not found".
		writeCardConflict(w, state, closedCardMessage(state))
		return
	} else if block, hasBlock := cardsettle.FindCardBlock(body.SessionID, body.CardID); hasBlock {
		// A card block can carry a terminal state with no settlement row: the
		// startup migration rewrites the old AskUserQuestion / PermissionApproval
		// tool blocks into ask / confirm cards with state "settled" (or
		// "cancelled") and writes no card_settlements row. Only a block that is
		// still open (no state, or "open") may be answered — anything else
		// already ended, and answering it would send a second user message and
		// record a settlement the history never had.
		if state := block.CardState; state != "" && state != cardStateOpen {
			writeCardConflict(w, state, closedCardMessage(state))
			return
		}
		// The stored block carries no state (card_settlements is the authority),
		// so an already-answered model-written card is found here by its block.
		// Report the conflict BEFORE validating the batch: a partial or
		// differently shaped batch against an answered card must read as "card
		// is already settled", not as an answer-validation error (400).
		if s, hasSettlement := cardsettle.GetCardSettlement(body.SessionID, body.CardID); hasSettlement {
			writeCardConflict(w, s.State, closedCardMessage(s.State))
			return
		}
		tag, data = block.Name, block.Input
		title = block.Summary
		if title == "" {
			title = block.Text
		}
		channel = block.CardChannel
	} else if _, hasSettlement := cardsettle.GetCardSettlement(body.SessionID, body.CardID); hasSettlement {
		// The card is gone from the pending registry and has a settlement on
		// file: it was already answered, expired or cancelled.
		writeCardConflict(w, "", "card is no longer open")
		return
	} else {
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: "card not found"})
		return
	}

	spec, specOK := cardkit.Get(tag)
	if !specOK || !spec.Answerable {
		if tag == cardkit.TagSecret {
			// A credential card is answered by POST /api/secrets/request/respond.
			// Settling it here would record "saved" while the value never
			// reached the vault — say which road it takes instead.
			writeJSON(w, http.StatusBadRequest, map[string]string{
				strReqError: "secret card is answered through /api/secrets/request/respond",
			})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: "card is not answerable"})
		return
	}
	answers, err := cardkit.ValidateAnswers(spec, data, kitAnswers(body.Answers))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: err.Error()})
		return
	}
	settled := modelAnswers(answers)
	if channel == "" {
		channel = spec.Channel
	}

	// 交接卡（handoff 通道）：答案交给工作流引擎——它才知道这一步是「运行正停在
	// 这里」还是「从这一步重跑」，以及能不能提交。引擎先抢运行、再自己写结算行并
	// 广播（settleSubmittedCard）；拒绝时回非空原因，这里回 409（code=refused）
	// 且不落结算行，卡片保持可点。
	if channel == cardkit.ChannelHandoff {
		reason := T(r, "HandoffCardNotSubmittable")
		if service.WorkflowHandoffHook != nil {
			if r := service.WorkflowHandoffHook(body.SessionID, body.CardID); r != "" {
				reason = r
			} else {
				writeJSON(w, http.StatusOK, map[string]any{"ok": true, jsonKeyState: "settled"})
				return
			}
		}
		// code=refused：这张卡本身还能点，只是这一次被拒了（运行还在跑 / 停在
		// 别的节点 / 走向判不出来）。客户端据此显示原因、保持可点；而 settled /
		// expired / cancelled 才是「这张卡已经结束了」。
		writeJSON(w, http.StatusConflict, map[string]string{strReqError: reason, jsonKeyCode: "refused"})
		return
	}

	if pending {
		if err = cardreq.Default().Settle(body.SessionID, body.CardID, settled); err != nil {
			// The registry removed it: someone answered first, it expired, or
			// its session was cancelled.
			slog.Info("card answer: card is no longer open",
				"session_id", body.SessionID, "card_id", body.CardID, "err", err.Error())
			writeCardConflict(w, "", "card is no longer open")
			return
		}
		deliverCardAnswerMessage(body.SessionID, channel, data, settled)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, jsonKeyState: cardreq.StateSettled})
		return
	}

	okInserted, err := cardsettle.SettleCardAnswer(body.SessionID, body.CardID, tag, title, settled, "settled")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{strReqError: "cannot record card answer"})
		return
	}
	if !okInserted {
		writeCardConflict(w, "settled", "card already settled")
		return
	}
	cardsettle.BroadcastCardUpdate(body.SessionID, body.CardID, tag, title, "settled", settled)
	deliverCardAnswerMessage(body.SessionID, channel, data, settled)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, jsonKeyState: "settled"})
}

// writeCardConflict 回一张卡「已经结束」的 409：{error, code}。code 是卡片的状态
// （settled / expired / cancelled；空串 = 已不在注册表里，按 closed 处理），客户端
// 靠它区分「这张卡已经结束（收起按钮）」和「这一次被拒（显示原因、还能再点）」。
func writeCardConflict(w http.ResponseWriter, state, message string) {
	writeJSON(w, http.StatusConflict, map[string]string{strReqError: message, jsonKeyCode: state})
}

// cardStateOpen is the one non-terminal state a card block may carry. A stored
// block normally carries no state at all (card_settlements is the authority);
// "open" is the explicit spelling of the same thing.
const cardStateOpen = "open"

// closedCardMessage says why a card block that already carries a terminal state
// cannot be answered: the block's own state is the only record such a card has
// (a migrated block has no settlement row), so the wording follows it.
func closedCardMessage(state string) string {
	switch state {
	case cardreq.StateSettled:
		return "card is already settled"
	case cardreq.StateExpired:
		return "card has expired"
	case cardreq.StateCancelled:
		return "card has been cancelled"
	}
	return "card is no longer open"
}

// deliverCardAnswerMessage hands a settled answer to the card's channel when
// that channel is "message": the answer becomes a user message the model
// answers next turn (the wording is assembled server-side so every client —
// browser, IM, mobile — behaves identically). Other channels (waiter, record)
// deliver nothing here: a waiter card wakes the caller that is blocked on it
// (an ACP form request, a tool confirmation), and a record card is only logged.
func deliverCardAnswerMessage(sessionID, channel string, data map[string]any, answers []model.CardAnswer) {
	if channel != cardkit.ChannelMessage || len(answers) == 0 {
		return
	}
	msg := cardtext.AnswerMessage(cardtext.QuestionsFromData(data), answers)
	if msg == "" {
		return
	}
	if err := service.EnqueueCardAnswerMessage(sessionID, msg); err != nil {
		slog.Warn("card answer: failed to send the answer message",
			slog.String("session_id", sessionID),
			slog.String("err", err.Error()))
	}
}

// kitAnswers converts the wire answers to cardkit's answer type.
func kitAnswers(in []model.CardAnswer) []cardkit.Answer {
	out := make([]cardkit.Answer, 0, len(in))
	for _, a := range in {
		out = append(out, cardkit.Answer{ID: a.ID, Selected: a.Selected, Custom: a.Custom})
	}
	return out
}

// modelAnswers converts validated answers back to the stored model type.
func modelAnswers(in []cardkit.Answer) []model.CardAnswer {
	out := make([]model.CardAnswer, 0, len(in))
	for _, a := range in {
		out = append(out, model.CardAnswer{ID: a.ID, Selected: a.Selected, Custom: a.Custom})
	}
	return out
}
