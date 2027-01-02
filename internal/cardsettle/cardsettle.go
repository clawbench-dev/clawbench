package cardsettle

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"clawbench/internal/cardreq"
	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/ws"
)

// Card settlement: the outcome of a user's interaction with a card, stored in
// card_settlements.
//
// Two kinds share the table, split by `kind`:
//
//   - kind='action' — a content card's latest action (dismiss / complete /
//     reopen). Later actions replace the row and re-arm the notice.
//   - kind='answer' — the structured answer of an answerable card (ask /
//     confirm). FIRST WRITE WINS: a second submit changes nothing.
//
// The next model request carries every undelivered row as a status notice
// (TakeCardNotices) and marks it delivered.

// CardSettlement is one stored card outcome.
type CardSettlement struct {
	CardID  string             `json:"cardId"`
	Tag     string             `json:"tag,omitempty"`
	Kind    string             `json:"kind"`
	State   string             `json:"state"`
	Verb    string             `json:"verb,omitempty"`
	Answers []model.CardAnswer `json:"answers,omitempty"`
	Title   string             `json:"title,omitempty"`
	Data    map[string]any     `json:"data,omitempty"`
}

// RecordCardAction stores the latest action on a content card and marks it
// undelivered, so the next model request can report it.
func RecordCardAction(sessionID, cardID, tag, title, verb string, data map[string]any) error {
	raw := ""
	if len(data) > 0 {
		b, err := json.Marshal(data)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	_, err := store.WriteDB().Exec(
		`INSERT INTO card_settlements (session_id, card_id, tag, kind, state, verb, answers, title, data, notified_at)
		 VALUES (?, ?, ?, 'action', 'settled', ?, '', ?, ?, NULL)
		 ON CONFLICT(session_id, card_id) DO UPDATE SET
		   tag = excluded.tag,
		   kind = excluded.kind,
		   state = excluded.state,
		   verb = excluded.verb,
		   title = excluded.title,
		   data = excluded.data,
		   notified_at = NULL`,
		sessionID, cardID, tag, verb, title, raw,
	)
	return err
}

// SettleCardAnswer records the outcome of an answerable card. The first write
// wins: a second call returns (false, nil) and changes nothing. state is
// "settled" (an answer was given), "expired" or "cancelled"; an empty state
// means "settled".
func SettleCardAnswer(sessionID, cardID, tag, title string, answers []model.CardAnswer, state string) (bool, error) {
	if state == "" {
		state = "settled"
	}
	raw := ""
	if len(answers) > 0 {
		b, err := json.Marshal(answers)
		if err != nil {
			return false, err
		}
		raw = string(b)
	}
	res, err := store.WriteDB().Exec(
		`INSERT OR IGNORE INTO card_settlements
		   (session_id, card_id, tag, kind, state, verb, answers, title, data, notified_at)
		 VALUES (?, ?, ?, 'answer', ?, 'answer', ?, ?, '', NULL)`,
		sessionID, cardID, tag, state, raw, title,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// GetCardSettlement returns one card's settlement, if it exists.
func GetCardSettlement(sessionID, cardID string) (CardSettlement, bool) {
	if sessionID == "" || cardID == "" {
		return CardSettlement{}, false
	}
	var s CardSettlement
	var answersRaw, dataRaw string
	err := store.ReadDB().QueryRow(
		`SELECT card_id, tag, kind, state, verb, answers, title, data
		 FROM card_settlements WHERE session_id = ? AND card_id = ?`,
		sessionID, cardID,
	).Scan(&s.CardID, &s.Tag, &s.Kind, &s.State, &s.Verb, &answersRaw, &s.Title, &dataRaw)
	if err != nil {
		return CardSettlement{}, false
	}
	if answersRaw != "" {
		_ = json.Unmarshal([]byte(answersRaw), &s.Answers)
	}
	if dataRaw != "" {
		_ = json.Unmarshal([]byte(dataRaw), &s.Data)
	}
	return s, true
}

// GetCardSettlements returns every settlement of a session, keyed by card id.
func GetCardSettlements(sessionID string) (map[string]CardSettlement, error) {
	rows, err := store.ReadDB().Query(
		`SELECT card_id, tag, kind, state, verb, answers, title, data
		 FROM card_settlements WHERE session_id = ?`, sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]CardSettlement)
	for rows.Next() {
		var s CardSettlement
		var answersRaw, dataRaw string
		if err := rows.Scan(&s.CardID, &s.Tag, &s.Kind, &s.State, &s.Verb, &answersRaw, &s.Title, &dataRaw); err != nil {
			return nil, err
		}
		if answersRaw != "" {
			_ = json.Unmarshal([]byte(answersRaw), &s.Answers)
		}
		if dataRaw != "" {
			_ = json.Unmarshal([]byte(dataRaw), &s.Data)
		}
		out[s.CardID] = s
	}
	return out, rows.Err()
}

// sanitizeNoticeField keeps one user- or model-supplied value on one line and
// bounded, so a task name cannot inject extra notice lines into the prompt.
func sanitizeNoticeField(s string, limit int) string {
	s = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(s)
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return s
}

// cardActionPhase maps an action verb to the phase word the notice has always
// carried ("dismissed" / "completed" / "reopened"); unknown verbs pass through.
func cardActionPhase(verb string) string {
	switch verb {
	case "dismiss":
		return "dismissed"
	case "complete":
		return "completed"
	case "reopen":
		return "reopened"
	}
	return verb
}

// TakeCardNotices returns one notice describing every undelivered settlement of
// the session and marks those rows delivered.
//
// The notice is appended to the next prompt as a receipt: the model must know
// what the user did to a card (and what they answered), or it keeps talking
// about a proposal that has already been answered.
func TakeCardNotices(sessionID string) string {
	ctx := context.Background()
	tx, err := store.WriteDBRaw().BeginTx(ctx, nil)
	if err != nil {
		return ""
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(
		ctx,
		`SELECT card_id, tag, kind, state, verb, answers, title, data
		 FROM card_settlements WHERE session_id = ? AND notified_at IS NULL ORDER BY id`,
		sessionID,
	)
	if err != nil {
		return ""
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	var ids []string
	for rows.Next() {
		var cardID, tag, kind, state, verb, answersRaw, title, dataRaw string
		if err := rows.Scan(&cardID, &tag, &kind, &state, &verb, &answersRaw, &title, &dataRaw); err != nil {
			return ""
		}
		ids = append(ids, cardID)
		action := tag
		if action == "" {
			action = "card"
		}
		phase := state
		payload := dataRaw
		if kind == "action" {
			phase = cardActionPhase(verb)
		} else {
			payload = answersRaw
		}
		line := "- " + sanitizeNoticeField(action, 64)
		if title = sanitizeNoticeField(title, 120); title != "" {
			line += ` "` + title + `"`
		}
		line += ": " + sanitizeNoticeField(phase, 32)
		if payload != "" && payload != "{}" {
			line += " " + sanitizeNoticeField(payload, 200)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil || len(lines) == 0 {
		return ""
	}

	for _, id := range ids {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE card_settlements SET notified_at = CURRENT_TIMESTAMP WHERE session_id = ? AND card_id = ?`,
			sessionID, id,
		); err != nil {
			return ""
		}
	}
	if err := tx.Commit(); err != nil {
		return ""
	}

	return "[Card status updates from the user's actions]\n" +
		strings.Join(lines, "\n") +
		"\nUse these receipts instead of the earlier card when describing progress."
}

// FindCardBlock returns the card block with the given id inside one message of
// sessionID. It is the authority for "this card belongs to this session".
func FindCardBlock(sessionID, cardID string) (model.ContentBlock, bool) {
	if sessionID == "" || cardID == "" || !store.ReadDBReady() {
		return model.ContentBlock{}, false
	}
	rows, err := store.ReadDB().Query( //nolint:rowserrcheck // an iteration error falls through to the same not-found return
		`SELECT content FROM chat_history WHERE session_id = ? AND instr(content, ?) > 0`,
		sessionID, cardID,
	)
	if err != nil {
		return model.ContentBlock{}, false
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			continue
		}
		var parsed struct {
			Blocks []model.ContentBlock `json:"blocks"`
		}
		if err := json.Unmarshal([]byte(content), &parsed); err != nil {
			continue
		}
		for _, b := range parsed.Blocks {
			if b.Type == "card" && b.ID == cardID {
				return b, true
			}
		}
	}
	return model.ContentBlock{}, false
}

// CardBelongsToSession reports whether the card block with cardID really lives
// in one of the session's messages.
func CardBelongsToSession(sessionID, cardID string) bool {
	_, ok := FindCardBlock(sessionID, cardID)
	return ok
}

// BroadcastCardUpdate tells every connected client that a card changed state.
func BroadcastCardUpdate(sessionID, cardID, tag, title, state string, answers []model.CardAnswer) {
	mgr := ws.GetManager()
	if mgr == nil {
		return
	}
	mgr.BroadcastEvent(ws.ServerMessage{
		ID:    ws.GenerateEventID(),
		Type:  ws.MessageTypeEvent,
		Event: "card_update",
		Data: ws.CardUpdateData{
			SessionID: sessionID,
			CardID:    cardID,
			Tag:       tag,
			Title:     title,
			State:     state,
			Answers:   answers,
		},
	})
}

// OnCardEvent persists a pending card's state transition and tells clients.
// It is the cardreq registry's event handler for the process-wide registry.
func OnCardEvent(ev cardreq.Event) {
	if ev.SessionID == "" || ev.CardID == "" {
		return
	}
	if _, err := SettleCardAnswer(ev.SessionID, ev.CardID, ev.Tag, ev.Title, ev.Answers, ev.State); err != nil {
		slog.Warn("card settlement: persist failed",
			slog.String("session_id", ev.SessionID),
			slog.String("card_id", ev.CardID),
			slog.String("err", err.Error()))
	}
	BroadcastCardUpdate(ev.SessionID, ev.CardID, ev.Tag, ev.Title, ev.State, ev.Answers)
}

func init() {
	cardreq.Default().AddEventHandler(OnCardEvent)
}

// AnnotateCardStates fills each answerable card block's state and recorded
// answer from card_settlements, for a history response.
//
// The stored block never carries the outcome: the settlement table is the
// authority (an answer is recorded once and the block is not rewritten). This
// patches the JSON the API returns, touching ONLY card blocks that carry an id
// with a settlement row, and leaves every other byte of the other blocks as
// stored (a full ContentBlock round-trip would re-emit keys the stored slim
// shape omits).
func AnnotateCardStates(sessionID string, messages []model.ChatMessage) []model.ChatMessage {
	if sessionID == "" || len(messages) == 0 || !store.ReadDBReady() {
		return messages
	}
	settlements, err := GetCardSettlements(sessionID)
	if err != nil || len(settlements) == 0 {
		return messages
	}
	for i := range messages {
		if !strings.Contains(messages[i].Content, `"type":"card"`) {
			continue
		}
		if patched, changed := annotateCardContent(messages[i].Content, settlements); changed {
			messages[i].Content = patched
		}
	}
	return messages
}

// AnnotateCardStatesBySession is AnnotateCardStates for a message list that
// spans SEVERAL sessions (a workflow run's aggregated timeline): each message
// is settled against the session it came from (model.ChatMessage.SessionID),
// and each session's settlements are loaded once — not once per session over
// the whole list, which is quadratic on long runs.
//
// Messages without a SessionID fall back to fallbackSessionID.
func AnnotateCardStatesBySession(fallbackSessionID string, messages []model.ChatMessage) []model.ChatMessage {
	if len(messages) == 0 || !store.ReadDBReady() {
		return messages
	}
	settlementsBySession := map[string]map[string]CardSettlement{}
	for i := range messages {
		sid := messages[i].SessionID
		if sid == "" {
			sid = fallbackSessionID
		}
		if sid == "" || !strings.Contains(messages[i].Content, `"type":"card"`) {
			continue
		}
		settlements, seen := settlementsBySession[sid]
		if !seen {
			var err error
			settlements, err = GetCardSettlements(sid)
			if err != nil {
				settlements = nil
			}
			settlementsBySession[sid] = settlements
		}
		if len(settlements) == 0 {
			continue
		}
		if patched, changed := annotateCardContent(messages[i].Content, settlements); changed {
			messages[i].Content = patched
		}
	}
	return messages
}

// annotateCardContent returns the content with the card blocks' state/answers
// filled in past.
func annotateCardContent(content string, settlements map[string]CardSettlement) (string, bool) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content), &doc); err != nil {
		return content, false
	}
	rawBlocks, ok := doc["blocks"]
	if !ok {
		return content, false
	}
	var blocks []map[string]json.RawMessage
	if err := json.Unmarshal(rawBlocks, &blocks); err != nil {
		return content, false
	}
	changed := false
	for _, b := range blocks {
		var typ, id string
		_ = json.Unmarshal(b["type"], &typ)
		if typ != "card" {
			continue
		}
		_ = json.Unmarshal(b["id"], &id)
		s, ok := settlements[id]
		if id == "" || !ok {
			continue
		}
		state, _ := json.Marshal(s.State)
		b["state"] = state
		if len(s.Answers) > 0 {
			answers, err := json.Marshal(s.Answers)
			if err == nil {
				b["answers"] = answers
			}
		}
		changed = true
	}
	if !changed {
		return content, false
	}
	newBlocks, err := json.Marshal(blocks)
	if err != nil {
		return content, false
	}
	doc["blocks"] = newBlocks
	out, err := json.Marshal(doc)
	if err != nil {
		return content, false
	}
	return string(out), true
}
