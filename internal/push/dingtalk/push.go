package dingtalk

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"clawbench/internal/push/common"
)

// dingtalkPreviewMaxRunes is the size budget for single-message renderings
// that cannot be split (the /new project list). Long reply bodies no longer
// truncate here — sendLongMarkdown (format.go) splits them into sequential
// segments and degrades tables instead of dropping content.
const dingtalkPreviewMaxRunes = 4000

// PushSessionEvent sends a DingTalk push notification for a session event.
// Only processes completed/cancelled/permission_pending statuses.
// Returns true if the notification was sent to at least one subscriber.
func PushSessionEvent(sessionID, status, sessionTitle, responsePreview, projectPath, toolName, toolInput string) bool {
	if !IsStarted() || db == nil {
		return false
	}

	// An unanswered ask card is the last thing the user saw. The turn ending
	// is expected (the agent is waiting for the answer), so a "completed"
	// notification would contradict the card. Consume the flag so the next
	// turn notifies normally.
	if status == "completed" && GetPushMode() == "dingtalk" && consumeAskPushSuppression(sessionID) {
		slog.Debug("dingtalk: suppressing completion push while a question is pending", "session_id", sessionID)
		return false
	}

	mgr := GetManager()
	heading := sessionTitle
	if mgr != nil {
		heading = mgr.sessionDisplayLabel(sessionID, sessionTitle)
	}

	var markdown string
	// Qoder's DingTalk channel never appends a "reply with @shortID" hint: the
	// card IS the reply, and @短ID is already documented in /help. Keeping the
	// hint here produces a second bubble containing nothing else once the card
	// has carried the whole answer — the exact duplicate the delivery ledger
	// exists to avoid.
	replyHint := ""

	// A cancelled turn says so: the reply preview is whatever the model got out
	// before the stop, and without the closing line it reads as a complete answer.
	// (common.TurnCompleted is the zero value, so every other status stays as is.)
	outcome := common.TurnCompleted
	if status == "cancelled" {
		outcome = common.TurnInterrupted
		responsePreview = common.WithTurnOutcomeNote(responsePreview, outcome)
	}

	switch status {
	case "completed", "cancelled":
		// Qoder's reply card opens with the answer itself: no session title
		// line, no project path. The title stays in msgParam.title (the
		// conversation-list preview) and in logs, but must not head the body.
		markdown = responsePreview
		if strings.TrimSpace(markdown) == "" {
			markdown = heading
		}
	case "permission_pending":
		// An approval card delivered for this same request already notifies
		// (and acts on) it; skip the duplicate text. Best-effort against the
		// two racing notify paths — worst case both land. Gated on dingtalk
		// mode so a stale flag cannot swallow the Android replay event after
		// the channel switched away.
		if GetPushMode() == "dingtalk" && approvalCardRecentlySent(sessionID) {
			return true
		}
		detail := formatPermissionDetail(toolName, toolInput)
		markdown = fmt.Sprintf("### %s\n**%s**: %s\n\n%s%s",
			heading,
			common.T("PushLabelProject"), projectPath,
			detail,
			replyHint)
	default:
		return false
	}

	subs, groups, err := sessionPushTargets(sessionID)
	if err != nil {
		slog.Warn("dingtalk: session subscribers failed", "error", err, "session_id", sessionID)
		return false
	}
	if status == "completed" || status == "cancelled" {
		// A finalized streaming card already carries this turn's reply for
		// its requester: send only what the card could not hold.
		return sendTerminalToChats(sessionID, groups, subs, heading, markdown, outcome, replyHint)
	}
	sent := sendToSubscribers(sessionID, subs, heading, markdown)
	return sendToGroups(sessionID, groups, heading, markdown) || sent
}

// sendToGroups posts one message into each group that shares the session, the
// group-chat counterpart of sendToSubscribers. Returns true when at least one
// group received it.
func sendToGroups(sessionID string, groups []common.GroupTargetInfo, title, markdown string) bool {
	if len(groups) == 0 || GetPushMode() != "dingtalk" || clientOnline(sessionID) {
		return false
	}
	mgr := GetManager()
	if mgr == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	sent := 0
	for _, g := range groups {
		if err := mgr.sendLongMarkdown(ctx, chatTarget{conversationID: g.ConversationID}, title, markdown); err != nil {
			slog.Warn("dingtalk: group push failed", "error", err, "conversation_id", g.ConversationID)
			continue
		}
		sent++
	}
	return sent > 0
}

// sendTerminalToChats delivers a completed/cancelled turn to every chat that
// shares the session. A group gets ONE reply in its own space (the members read
// the same answer, they do not each get a private copy); each per-user
// subscriber gets theirs. Subscribers whose finalized AI card claimed the turn
// receive only the remainder of the text, and a fully covered reply is not
// re-sent — but still counts as notified so the offline-replay pending event is
// cleared.
//
// outcome closes the continuation bodies: a card that could not hold the whole
// reply never wrote the turn's closing line, so the message carrying the leftover
// text states it. A body sent with no ledger claim already carries it in markdown.
func sendTerminalToChats(sessionID string, groups []common.GroupTargetInfo, subs []common.SubscriberInfo, heading, markdown string, outcome common.TurnOutcome, replyHint string) bool {
	if GetPushMode() != "dingtalk" || clientOnline(sessionID) {
		return false
	}
	mgr := GetManager()
	if mgr == nil || (len(subs) == 0 && len(groups) == 0) {
		return false
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	sent := 0
	for _, g := range groups {
		target := chatTarget{conversationID: g.ConversationID}
		body := markdown
		// The group's card was booked under the member who asked, so only that
		// group consults the ledger. Every group bound to the session still
		// receives the answer: a second group, or a turn whose origin is gone
		// (restart, a card answer), must not go silent.
		if origin := turnOriginFor(sessionID); origin != nil && origin.conversationID == g.ConversationID {
			if d, ok := takeCardDelivery(sessionID, origin.staffID); ok {
				remaining, covered := cardRemainder(d)
				if covered {
					sent++
					slog.Info("dingtalk: group terminal push covered by AI card",
						"session_id", sessionID, "conversation_id", g.ConversationID)
					continue
				}
				body = cardContinuationBody(heading, remaining, outcome, replyHint)
			}
		}
		if err := mgr.sendLongMarkdown(ctx, target, heading, body); err != nil {
			// Without a group send the answer would vanish: fall back to the
			// members we have actually seen speak in that group, one private
			// message each.
			slog.Warn("dingtalk: group terminal push failed, falling back to member private sends",
				"error", err, "session_id", sessionID, "conversation_id", g.ConversationID,
				"reason", "group send unavailable or rejected")
			sent += fallbackToMembers(ctx, mgr, g.ConversationID, heading, body)
			continue
		}
		sent++
	}

	for _, sub := range subs {
		body := markdown
		if d, ok := takeCardDelivery(sessionID, sub.UserID); ok {
			remaining, covered := cardRemainder(d)
			if covered {
				sent++
				// Info: this is the answer to "why did the phone get no bubble",
				// and at Debug the answer never existed anywhere.
				slog.Info("dingtalk: terminal push covered by AI card",
					"session_id", sessionID, "user_id", sub.UserID)
				continue
			}
			body = cardContinuationBody(heading, remaining, outcome, replyHint)
		}
		if err := mgr.sendLongMarkdown(ctx, userTarget(sub.UserID), heading, body); err != nil {
			slog.Warn("dingtalk: send failed", "error", err, "user_id", sub.UserID)
		} else {
			sent++
		}
	}
	slog.Info("dingtalk: sent terminal notifications", "sent", sent,
		"users", len(subs), "groups", len(groups), "heading", heading)
	return sent > 0
}

// fallbackToMembers is the group send's degradation path: private messages to
// the members recorded for that group. Returns how many landed.
func fallbackToMembers(ctx context.Context, mgr *Manager, conversationID, heading, body string) int {
	members := groupMembers(conversationID)
	if len(members) == 0 {
		slog.Warn("dingtalk: no known group members to fall back to", "conversation_id", conversationID)
		return 0
	}
	sent := 0
	for _, mb := range members {
		if err := mgr.sendLongMarkdown(ctx, userTarget(mb.UserID), heading, body); err != nil {
			slog.Warn("dingtalk: member fallback send failed", "error", err,
				"user_id", mb.UserID, "conversation_id", conversationID)
			continue
		}
		sent++
	}
	return sent
}

// cardContinuationBody renders the message carrying what a streaming card could
// not hold: the leftover answer plus the turn's closing line.
func cardContinuationBody(_ string, remaining string, outcome common.TurnOutcome, replyHint string) string {
	// Same Qoder-style body as the main reply: the continuation marker leads,
	// the session title does not. heading is kept only for the preview title.
	return fmt.Sprintf("%s\n\n%s%s",
		common.T("PushCardContinues"),
		common.WithTurnOutcomeNote(remaining, outcome), replyHint)
}

// cardRemainder reduces one delivery-ledger claim to what still has to be sent:
// covered=true means the card already carried the whole reply.
func cardRemainder(d *cardDelivery) (remaining string, covered bool) {
	runes := []rune(d.fullText)
	if d.deliveredRunes >= len(runes) {
		return "", true
	}
	return string(runes[d.deliveredRunes:]), false
}

// formatPermissionDetail formats toolName and toolInput into DingTalk Markdown
// for permission approval notifications. Parses toolInput JSON to extract
// command and file_path, matching the frontend PermissionApproval card logic.
func formatPermissionDetail(toolName, toolInput string) string {
	var detail string
	if toolName != "" {
		detail += fmt.Sprintf("**%s**: %s\n\n", common.T("PushLabelAction"), toolName)
	}
	if toolInput != "" {
		var parsed map[string]any
		if err := json.Unmarshal([]byte(toolInput), &parsed); err == nil {
			if command, _ := parsed["command"].(string); command != "" {
				detail += fmt.Sprintf("**%s**: `%s`\n\n", common.T("PushLabelCommand"), command)
			}
			filePath, _ := parsed["file_path"].(string)
			if filePath == "" {
				filePath, _ = parsed["path"].(string)
			}
			if filePath != "" {
				detail += fmt.Sprintf("**%s**: `%s`\n\n", common.T("PushLabelFile"), filePath)
			}
		}
	}
	return detail
}

// PushTaskEvent sends a DingTalk push notification for a task event.
// Only processes started/completed/failed/cancelled statuses.
// Returns true if the notification was sent to at least one subscriber.
func PushTaskEvent(taskID, status, taskName, responsePreview, projectPath string) bool {
	if !IsStarted() || db == nil {
		return false
	}

	var title, markdown string

	switch status {
	case "running":
		title = common.T("PushTaskStarted")
		markdown = fmt.Sprintf("### %s\n**%s**: %s\n\n**%s**: %s",
			title,
			common.T("PushLabelTask"), taskName,
			common.T("PushLabelProject"), projectPath)
	case "completed":
		title = common.T("PushTaskCompleted")
		markdown = fmt.Sprintf("### %s\n**%s**: %s\n\n**%s**: %s\n\n%s",
			title,
			common.T("PushLabelTask"), taskName,
			common.T("PushLabelProject"), projectPath,
			responsePreview)
	case "failed":
		title = common.T("PushTaskFailed")
		markdown = fmt.Sprintf("### %s\n**%s**: %s\n\n**%s**: %s\n\n%s",
			title,
			common.T("PushLabelTask"), taskName,
			common.T("PushLabelProject"), projectPath,
			responsePreview)
	case "cancelled":
		title = common.T("PushTaskCancelled")
		markdown = fmt.Sprintf("### %s\n**%s**: %s\n\n**%s**: %s\n\n%s",
			title,
			common.T("PushLabelTask"), taskName,
			common.T("PushLabelProject"), projectPath,
			responsePreview)
	default:
		return false
	}

	return sendToAllSubscribers(title, markdown)
}

// sendToAllSubscribers sends a notification to all subscribed users directly.
// Fire-and-forget: success or failure is logged, no retry or DB persistence.
// Suppresses push when a WebSocket client is connected (user is viewing the
// UI); unlike session-scoped pushes it has no session to narrow the gate to.
// Returns true if at least one subscriber received the notification.
func sendToAllSubscribers(title, markdown string) bool {
	if db == nil {
		return false
	}
	subscribers, err := db.GetSubscribers()
	if err != nil {
		slog.Warn("dingtalk: get subscribers failed", "error", err)
		return false
	}
	return sendToSubscribers("", subscribers, title, markdown)
}

// clientOnline gates the socket-based "a Web/Desktop client is connected"
// suppression. With the switch OFF (default) the gate is GLOBAL: a connected
// workbench tab silences DingTalk for every session — the original "one open
// workbench means the phone stays quiet" trade-off and what the OFF position
// promises.
//
// The switch push_when_client_online narrows that silence instead of removing
// it: ON (true) keeps every session silent EXCEPT the one explicitly
// @-addressed from DingTalk (the chat↔session sync marker), so the
// conversation the user is holding on the phone keeps answering while
// unrelated desktop sessions stay quiet. Context-free pushes (task events,
// generic messages) have no session to exempt and stay silent either way.
// Read at push time so a PATCH takes effect without a restart.
func clientOnline(sessionID string) bool {
	if clientChecker == nil || !clientChecker.HasConnectedClients() {
		return false
	}
	if !common.SuppressWhenClientOnline() {
		return !explicitlyAddressedSession(sessionID)
	}
	return true
}

// explicitlyAddressedSession reports whether some DingTalk chat currently
// syncs sessionID, i.e. its last explicit "@{shortID}" named this session.
// The sync marker is written only by an explicit @ (rememberSyncSession);
// /bind and sticky targets address messages but do not count. Both lookups are
// the sync-only ones on purpose — the wide push lookups would also count a
// /bind or sticky relationship the user never @-addressed.
func explicitlyAddressedSession(sessionID string) bool {
	if sessionID == "" || db == nil {
		return false
	}
	if targeted, ok := db.(interface {
		GetSubscribersForSession(string) ([]common.SubscriberInfo, error)
	}); ok {
		if subs, err := targeted.GetSubscribersForSession(sessionID); err == nil && len(subs) > 0 {
			return true
		}
	}
	return len(groupTargetsForSession(sessionID)) > 0
}

// pushBlocked records, at the default log level, why an outbound push did not
// leave. The gates are silent by design (a suppressed push must not spam), but
// "suppressed" and "broken" look identical from the phone, and the log used to
// hold neither — a card that never arrived left no trace at all. One line per
// skipped push, naming the gate, keeps that answerable without debug logging.
func pushBlocked(kind, sessionID, reason string) {
	slog.Info("dingtalk: push skipped", "kind", kind, "session_id", sessionID, "reason", reason)
}

// MirrorOrigin identifies the surface a user typed a message on. Only
// desktop-origin input is mirrored: an IM-origin message is already in the
// DingTalk chat, so echoing it back would loop. The origin is passed in by the
// entry point (the web/desktop chat handler) rather than guessed from state —
// a lingering turn origin from a previous IM turn is not the origin of a new
// desktop message.
type MirrorOrigin = common.MirrorOrigin

const (
	// MirrorDesktop is input typed into the Web/desktop session UI.
	MirrorDesktop = common.MirrorDesktop
	// MirrorIM is input that arrived from DingTalk itself (never mirrored).
	MirrorIM = common.MirrorIM
)

// MirrorUserInput mirrors one user message into the DingTalk chats associated
// with the session: a person's robot single-chat, or a whole group conversation.
// It is a no-op for IM-origin input, for an unbound session, and outside dingtalk
// push mode. A failed send is logged and reported as false, never retried here.
//
// The assistant reply is deliberately NOT sent from here — it already travels
// through PushSessionEvent -> sendTerminalToChats, which resolves the same
// targets. A desktop turn therefore produces exactly one input message and one
// reply per bound chat.
func MirrorUserInput(sessionID, text string, origin MirrorOrigin) bool {
	if origin != MirrorDesktop || !IsStarted() || db == nil || strings.TrimSpace(text) == "" {
		return false
	}
	if mode := GetPushMode(); mode != "dingtalk" {
		pushBlocked("mirror", sessionID, "push_mode="+mode)
		return false
	}

	subs, groups, err := mirrorTargetsForSession(sessionID)
	if err != nil {
		slog.Warn("dingtalk: mirror target lookup failed", "error", err, "session_id", sessionID)
		return false
	}
	if len(subs) == 0 && len(groups) == 0 {
		// The normal case for most sessions: no DingTalk chat is associated, so
		// there is nothing to mirror. Debug, not the pushBlocked Info line — a
		// desktop message in an unbound session is not a skipped notification.
		slog.Debug("dingtalk: no bound chat to mirror into", "session_id", sessionID)
		return false
	}
	mgr := GetManager()
	if mgr == nil {
		return false
	}

	// Qoder mirrors desktop input as one compact line — `📝[Qoder] <text>` —
	// not a Markdown heading plus body. ClawBench keeps that shape but uses the
	// same label as the reply card title (`display_name | 会话名`) so the chat
	// also shows which session the input belongs to. An unresolved title (no
	// messenger, unknown session) falls back to the display name alone.
	label := mgr.displayName()
	if sessionMessenger != nil {
		if info, err := sessionMessenger.GetSessionInfo(sessionID); err == nil && strings.TrimSpace(info.Title) != "" {
			label = mgr.sessionDisplayLabel(sessionID, info.Title)
		}
	}
	body := "📝[" + label + "] " + text
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	sent := 0
	// A group association is one shared conversation: mirror one copy into the
	// group itself, never one private message per member.
	for _, g := range groups {
		if err := mgr.sendLongMarkdown(ctx, chatTarget{conversationID: g.ConversationID}, "", body); err != nil {
			slog.Warn("dingtalk: mirror group send failed", "error", err,
				"session_id", sessionID, "conversation_id", g.ConversationID)
			continue
		}
		sent++
	}
	for _, sub := range subs {
		if err := mgr.sendLongMarkdown(ctx, userTarget(sub.UserID), "", body); err != nil {
			slog.Warn("dingtalk: mirror send failed", "error", err,
				"session_id", sessionID, "user_id", sub.UserID)
			continue
		}
		sent++
	}
	slog.Info("dingtalk: mirrored desktop input", "session_id", sessionID,
		"sent", sent, "users", len(subs), "groups", len(groups))
	return sent > 0
}

// mirrorTargetsForSession resolves the DingTalk chats associated with a session
// for the desktop-input mirror. It stays sync-only: a session nobody
// explicitly @-addressed must mirror nowhere, even when other people bound or
// last used it (those are push targets, not mirror targets).
func mirrorTargetsForSession(sessionID string) ([]common.SubscriberInfo, []common.GroupTargetInfo, error) {
	groups := groupTargetsForSession(sessionID)
	if db == nil || sessionID == "" {
		return nil, groups, nil
	}
	targeted, ok := db.(interface {
		GetSubscribersForSession(string) ([]common.SubscriberInfo, error)
	})
	if !ok {
		return nil, groups, nil
	}
	subs, err := targeted.GetSubscribersForSession(sessionID)
	return subs, groups, err
}

func sendToSubscribers(sessionID string, subscribers []common.SubscriberInfo, title, markdown string) bool {
	// Only push in dingtalk mode
	mode := GetPushMode()
	if mode != "dingtalk" {
		pushBlocked("message", sessionID, "push_mode="+mode)
		return false
	}

	// Suppress while the user is watching THIS session in the UI
	// (see clientOnline). A tab on another session does not mute it.
	if clientOnline(sessionID) {
		pushBlocked("message", sessionID, "ui_client_online")
		return false
	}

	if len(subscribers) == 0 {
		pushBlocked("message", "", "no_subscribers")
		return false
	}

	mgr := GetManager()
	if mgr == nil {
		return false
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	sent := 0
	for _, sub := range subscribers {
		if err := mgr.sendLongMarkdown(ctx, userTarget(sub.UserID), title, markdown); err != nil {
			slog.Warn("dingtalk: send failed", "error", err, "user_id", sub.UserID)
		} else {
			sent++
		}
	}

	slog.Debug("dingtalk: sent notifications", "sent", sent, "total", len(subscribers), "title", title)
	return sent > 0
}

// PushMessage sends a DingTalk notification whose wording the caller rendered.
//
// title/body come from the service layer (or from a hosted app, passed through
// verbatim); this function owns only the transport, the push-mode gate and the
// one channel-specific rule: DingTalk's msgParam.title only reaches the
// conversation-list preview, while the card renders msgParam.text alone, so the
// title must also head the body. body is therefore expected NOT to repeat the
// title as a heading; an empty body is allowed (the heading is the message).
func PushMessage(title, body string) bool {
	if !IsStarted() || db == nil {
		return false
	}
	if title == "" {
		return false
	}
	card := "### " + title
	if body != "" {
		card += "\n\n" + body
	}
	return sendToAllSubscribers(title, card)
}
