package handler

import (
	"net/http"

	"clawbench/internal/service"
)

const errSessionNotFound = "session not found"

// ServeCardAct records what the user did to a card.
//
// The frame always offers "dismiss"; a card module may also record "complete"
// or "reopen" after it changes its own record. The decision is stored per
// session and reported to the model on its next request.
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
	if p, ok := service.GetSessionProjectPathAny(body.SessionID); !ok || p != projectPath {
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: errSessionNotFound})
		return
	}
	if !service.CardBelongsToSession(body.SessionID, body.CardID) {
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: "card not found"})
		return
	}
	if err := service.RecordCardDecision(
		body.SessionID, body.CardID, body.Action, body.Title, phase, body.Payload,
	); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{strReqError: "cannot record card decision"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, speechTypePhase: phase})
}

// ServeCardDecisions returns every recorded card decision of a session, so a
// reload can render dismissed cards as dismissed instead of live again.
func ServeCardDecisions(w http.ResponseWriter, r *http.Request) {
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
	decisions, err := service.GetCardDecisions(sessionID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{strReqError: "cannot read card decisions"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"decisions": decisions})
}
