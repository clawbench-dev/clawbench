package common

import (
	"context"
	"errors"
	"log/slog"

	"clawbench/internal/model"
)

// Delivery is what a channel's reply callback needs to answer after a route
// was resolved to a session.
//
// ErrorTitle is non-empty when Body is an error notice shown under that
// title; it is empty for plain notices and for the success receipt.
type Delivery struct {
	SessionID  string
	Title      string
	Body       string
	ErrorTitle string
}

// DeliverToSession resolves route's target, sends the message and replies with
// the receipt — or with the reason it could not be delivered.
//
// sendReply carries the channel-specific part: how a text lands on the user's
// chat (Feishu post, DingTalk markdown/plain, WeChat plain text). Everything
// else — the @N / list / sticky resolution, the deleted-session refusal and
// the "only a successful send moves the sticky target" rule — is identical
// across channels and lives here once.
//
// scope is the channel's user key (the sticky target's owner) and sticky is
// that user's currently remembered session; store is where the successful
// send is recorded. messenger is nil when no session messenger is wired. gone is invoked
// instead of sendReply when the stored session no longer exists, because the
// numbers the user holds have shifted and a fresh list is the only useful
// answer.
func DeliverToSession(
	ctx context.Context,
	channel string,
	messenger SessionMessenger,
	store TargetStore,
	scope, sticky string,
	route Route,
	gone func(ctx context.Context, note string),
	sendReply func(ctx context.Context, d Delivery),
) {
	sessionID, sessionTitle, err := ResolveTarget(messenger, route, sticky)
	if err != nil {
		slog.Warn(channel+": session command resolve failed", "error", err, "session_id", route.SessionID)
		if errors.Is(err, ErrSessionGone) {
			// The stored session was deleted: report it AND hand back a fresh
			// list, because every number past the deleted one has shifted.
			gone(ctx, T("PushPickSessionGone"))
			return
		}
		sendReply(ctx, Delivery{Body: err.Error(), ErrorTitle: T("PushErrorTitle")})
		return
	}

	// SendMessageToSession routes through the unified enqueue path: running
	// sessions get the message queued for the drain loop, idle sessions start
	// an execution. Its B2 self-heal covers the drain-loop exit race.
	if err := messenger.SendMessageToSession(sessionID, route.Message, nil); err != nil {
		slog.Warn(channel+": send message to session failed", "error", err, "session_id", sessionID)
		// A session deleted after it was picked fails here. Tell the user, and
		// hand back a fresh list: the numbers they hold no longer line up.
		if _, infoErr := messenger.GetSessionInfo(sessionID); infoErr != nil {
			gone(ctx, T("PushPickSessionGone"))
			return
		}
		sendReply(ctx, Delivery{Body: T("PushSendMessageFailed") + err.Error(), ErrorTitle: T("PushErrorTitle")})
		return
	}

	// Only a successful send moves the sticky target.
	WriteStickyTarget(channel, store, scope, sessionID)

	slog.Info(channel+": message sent to session", "session_id", sessionID, "msg", route.Message)
	// The receipt names the project, so read it back: the reply is how the user
	// confirms the message went to the session they meant.
	projectPath := ""
	if info, infoErr := messenger.GetSessionInfo(sessionID); infoErr == nil {
		projectPath = info.ProjectPath
	}
	reply := BuildSentReply(sessionID, sessionTitle, projectPath, nil)
	sendReply(ctx, Delivery{SessionID: sessionID, Title: reply.Title, Body: reply.Body})
}

// AttachmentSentReply builds the success receipt for an attachment message,
// noting any partial failure or truncation so the user knows the message was
// not delivered in full.
//
// The title and the "sent to" line come from BuildSentReply, so an attachment
// receipt reads exactly like a plain-message receipt; only the attachment notes
// are added here.
func AttachmentSentReply(sessionID, sessionTitle, projectPath string, sent int, out BatchOutcome) SentReply {
	var notes []string
	if sent > 1 {
		notes = append(notes, T("PushFilesCount", map[string]any{TemplateCount: sent}))
	}
	if out.Failed > 0 {
		notes = append(notes, T("PushPartialDownloadFailed", map[string]any{TemplateCount: out.Failed}))
	}
	if out.Truncated {
		notes = append(notes, T("PushAttachmentsTruncated", map[string]any{
			"Max": AttachmentMaxFiles(), "Sent": sent,
		}))
	}
	return BuildSentReply(sessionID, sessionTitle, projectPath, notes)
}

// FilePaths returns the on-disk paths of a successfully downloaded batch, for
// the "attachment sent to session" log line.
func FilePaths(entries []model.FileEntry) []string {
	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		paths = append(paths, e.Path)
	}
	return paths
}
