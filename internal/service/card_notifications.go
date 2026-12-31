package service

import (
	"encoding/json"

	"clawbench/internal/cardreq"
	"clawbench/internal/store"
	"clawbench/internal/ws"
)

// A card that starts waiting for the user (or stops waiting) is announced as a
// session_update: the session list's shield, the in-app popover, the system
// notification, the notification log and the IM hint all hang off that one
// event. The card registry is the single source of these transitions, so every
// producer (an MCP tool confirmation, an ACP permission request) announces
// itself the same way.

// EmitCardPending announces a card that started waiting for the user.
func EmitCardPending(card cardreq.PendingCard) {
	if card.SessionID == "" || card.CardID == "" {
		return
	}
	// card.SessionID is already the timeline session (cardreq.Open maps a
	// hidden connection-binding row through TimelineSession). The source row
	// rides along as the 4th value so the event can name the workflow node the
	// card waits on — a click then lands on that node's view. Empty for an
	// ordinary chat (no hidden row to resolve).
	source := ""
	if card.SourceSessionID != card.SessionID {
		source = card.SourceSessionID
	}
	EmitSessionEvent(ResolveGroupTimelineID(card.SessionID), ws.StatusCardPending, false,
		card.CardID, card.Title, card.Detail, source)
}

// EmitCardResolved announces that a card is no longer waiting (answered,
// expired or cancelled). It clears the shield and drops the stored card_pending
// event, so an offline client cannot be told about a wait that is over.
func EmitCardResolved(ev cardreq.Event) {
	if ev.SessionID == "" || ev.CardID == "" {
		return
	}
	sessionID := ResolveGroupTimelineID(ev.SessionID)
	EmitSessionEventWSOnly(sessionID, ws.StatusCardResolved, false, ev.CardID)
	DeletePendingCardEvents(sessionID, ev.CardID)
}

func init() {
	cardreq.Default().AddOpenHandler(EmitCardPending)
	cardreq.Default().AddEventHandler(EmitCardResolved)
}

// DeletePendingCardEvents drops the stored card_pending rows of one card. A
// replayed card status for a card that is gone would light the shield and pop
// a toast for a wait that already ended.
func DeletePendingCardEvents(sessionID, cardID string) {
	if !store.DBReady() || sessionID == "" || cardID == "" {
		return
	}
	rows, err := store.ReadDB().Query(
		`SELECT event_id, payload FROM pending_events WHERE event_type = ?`, eventTypeSessionUpdate)
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var eventID, payload string
		if err := rows.Scan(&eventID, &payload); err != nil {
			continue
		}
		if pendingCardMatches(payload, sessionID, cardID) {
			ids = append(ids, eventID)
		}
	}
	if err := rows.Err(); err != nil {
		return
	}
	for _, id := range ids {
		_ = DeletePendingEvent(id)
	}
}

// pendingCardMatches reports whether one stored pending_events payload is the
// card_pending event of this card.
func pendingCardMatches(payload, sessionID, cardID string) bool {
	var msg struct {
		Data struct {
			SessionID string `json:"session_id"`
			CardID    string `json:"card_id"`
			Status    string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(payload), &msg); err != nil {
		return false
	}
	return msg.Data.Status == ws.StatusCardPending &&
		msg.Data.SessionID == sessionID && msg.Data.CardID == cardID
}
