package service

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"clawbench/internal/store"
)

// CardDecision is the latest user action recorded for one card.
type CardDecision struct {
	CardID string         `json:"cardId"`
	Action string         `json:"action"`
	Title  string         `json:"title,omitempty"`
	Phase  string         `json:"phase"`
	Data   map[string]any `json:"data,omitempty"`
}

// RecordCardDecision stores the latest action for a card and marks it
// undelivered, so the next model request can report it.
func RecordCardDecision(sessionID, cardID, action, title, phase string, data map[string]any) error {
	raw := ""
	if len(data) > 0 {
		b, err := json.Marshal(data)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	_, err := store.WriteDB().Exec(
		`INSERT INTO card_decisions (session_id, card_id, action, title, phase, data, notified_at)
		 VALUES (?, ?, ?, ?, ?, ?, NULL)
		 ON CONFLICT(session_id, card_id) DO UPDATE SET
		   action = excluded.action,
		   title = excluded.title,
		   phase = excluded.phase,
		   data = excluded.data,
		   notified_at = NULL`,
		sessionID, cardID, action, title, phase, raw,
	)
	return err
}

// GetCardDecisions returns every recorded decision of a session, keyed by card.
func GetCardDecisions(sessionID string) (map[string]CardDecision, error) {
	rows, err := store.ReadDB().Query(
		`SELECT card_id, action, title, phase, data FROM card_decisions WHERE session_id = ?`,
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]CardDecision)
	for rows.Next() {
		var d CardDecision
		var raw string
		if err := rows.Scan(&d.CardID, &d.Action, &d.Title, &d.Phase, &raw); err != nil {
			return nil, err
		}
		if raw != "" {
			_ = json.Unmarshal([]byte(raw), &d.Data)
		}
		out[d.CardID] = d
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

// TakeCardNotices returns one notice describing every undelivered decision of
// the session and marks those decisions delivered.
//
// The notice is appended to the next prompt as a receipt: the model must know
// what the user did to a card, or it keeps talking about a proposal that has
// already been answered.
func TakeCardNotices(sessionID string) string {
	ctx := context.Background()
	tx, err := store.WriteDBRaw().BeginTx(ctx, nil)
	if err != nil {
		return ""
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(
		ctx,
		`SELECT card_id, action, title, phase, data FROM card_decisions
		 WHERE session_id = ? AND notified_at IS NULL ORDER BY id`,
		sessionID,
	)
	if err != nil {
		return ""
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	var ids []string
	for rows.Next() {
		var cardID, action, title, phase, raw string
		if err := rows.Scan(&cardID, &action, &title, &phase, &raw); err != nil {
			_ = rows.Close()
			return ""
		}
		ids = append(ids, cardID)
		line := "- " + sanitizeNoticeField(action, 64)
		if title = sanitizeNoticeField(title, 120); title != "" {
			line += ` "` + title + `"`
		}
		line += ": " + sanitizeNoticeField(phase, 32)
		if raw != "" && raw != "{}" {
			line += " " + sanitizeNoticeField(raw, 200)
		}
		lines = append(lines, line)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil || len(lines) == 0 {
		return ""
	}

	for _, id := range ids {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE card_decisions SET notified_at = CURRENT_TIMESTAMP WHERE session_id = ? AND card_id = ?`,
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

// cardIDMessageRE matches the id format ConvertCardBlocks produces when a
// message id exists: card-<messageID>-<index>.
var cardIDMessageRE = regexp.MustCompile(`^card-(\d+)-\d+$`)

// CardBelongsToSession reports whether a card id names a message in sessionID.
// Ids with an untraceable prefix (a bare executor with no message id) are
// accepted: there is nothing to verify against, and the write is scoped to the
// caller's own session anyway.
func CardBelongsToSession(sessionID, cardID string) bool {
	m := cardIDMessageRE.FindStringSubmatch(cardID)
	if m == nil {
		return true
	}
	messageID, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return false
	}
	var n int
	err = store.ReadDB().QueryRow(
		`SELECT COUNT(*) FROM chat_history WHERE id = ? AND session_id = ?`,
		messageID, sessionID,
	).Scan(&n)
	return err == nil && n > 0
}
