package wechat

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"

	"clawbench/internal/model"
	"clawbench/internal/push/common"

	ilink "github.com/openilink/openilink-sdk-go"
)

// handleIncomingWithMedia downloads the message's attachments and sends them,
// together with any accompanying text, to the resolved target session.
//
// Runs in its own goroutine (see onInbound). The manager context is used as-is,
// not detached: Stop must abort an in-flight download.
func (m *Manager) handleIncomingWithMedia(ctx context.Context, userID, token, text string, media []mediaRef) {
	sticky := m.lastSessionID(userID)
	pick := common.ResolveAtPick(text, userID, sessionMessenger)
	if pick.Kind == common.AtMiss {
		_ = m.SendText(ctx, userID, pick.Notice, token)
		return
	}
	route := common.ClassifyIncoming(text, sticky)
	if pick.Kind == common.AtHit {
		route = pick.Route
	}

	// A command never routes to a session (Route.Message is empty), so sending
	// the attachments on would deliver them with no text — and silently drop the
	// command word. Tell the user to split the request instead.
	//
	// This must come BEFORE the "/ls" branch: /ls is a command too, and answering
	// it while discarding the attachment loses the user's file with no warning.
	if route.Kind.IsCommand() {
		slog.Info("wechat: command cannot carry attachments",
			"user_id", userID, "command", route.Kind.CommandWord(), "media", len(media))
		_ = m.SendText(ctx, userID, common.CommandWithAttachmentText(route.Kind.CommandWord()), token)
		return
	}
	if route.Kind == common.RouteNoTarget {
		m.commandRunner(userID, token).NoTarget(ctx)
		return
	}

	if sessionMessenger == nil {
		slog.Warn("wechat: no session messenger for attachment")
		_ = m.SendText(ctx, userID, common.T("PushSessionServiceUnavailable"), token)
		return
	}

	sessionID, sessionTitle, err := common.ResolveTarget(sessionMessenger, route, sticky)
	if err != nil {
		slog.Warn("wechat: session command resolve failed", "error", err, "session_id", route.SessionID)
		_ = m.SendText(ctx, userID, err.Error(), token)
		return
	}

	// ProjectPath decides where the downloads land, so it must come from the
	// resolved session — not the sticky one, which may differ when the user
	// named a target explicitly.
	info, err := sessionMessenger.GetSessionInfo(sessionID)
	if err != nil {
		slog.Warn("wechat: session unavailable", "error", err, "session_id", sessionID)
		_ = m.SendText(ctx, userID, common.T("PushSessionUnavailable"), token)
		return
	}

	entries, out := m.downloadAll(ctx, media, info.ProjectPath)
	if len(entries) == 0 {
		slog.Warn("wechat: all media downloads failed",
			"session_id", sessionID, "requested", len(media), "failed", out.Failed)
		_ = m.SendText(ctx, userID, m.downloadFailureText(out), token)
		return
	}

	// One send carrying the text and every successfully downloaded file, so the
	// AI sees the question and its attachments as a single turn.
	if err := sessionMessenger.SendMessageToSession(sessionID, route.Message, entries); err != nil {
		slog.Warn("wechat: send attachment to session failed", "error", err, "session_id", sessionID)
		_ = m.SendText(ctx, userID, common.T("PushSendFileFailed")+err.Error(), token)
		return
	}

	// Only a successful send moves the sticky target (mirrors deliverToSession).
	m.rememberSession(userID, sessionID)

	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		paths = append(paths, e.Path)
	}
	slog.Info("wechat: attachment sent to session",
		"session_id", sessionID, "count", len(entries), "paths", paths, "user_id", userID)
	reply := m.attachmentSentText(sessionID, sessionTitle, info.ProjectPath, len(entries), out)
	_ = m.SendText(ctx, userID, reply.Body, token)
}

// downloadAll downloads every reference into projectPath.
//
// A partial failure is not fatal: see common.DownloadBatch, which owns the cap
// and the accounting. WeChat adds one step no other channel has — the declared
// size is known BEFORE downloading, so an oversize item is rejected up front.
func (m *Manager) downloadAll(ctx context.Context, media []mediaRef, projectPath string) ([]model.FileEntry, common.BatchOutcome) {
	maxBytes := common.AttachmentMaxBytes()
	// Reject on the declared size before buffering: DownloadMedia returns the
	// whole payload as []byte, so the disk cap alone does not bound memory.
	//
	// The declared size comes from the message payload and is a HINT, not a
	// guarantee — it is absent (0) on some items and a sender could understate
	// it. The SDK exposes no streaming download, so a lie is only caught after
	// the allocation (the len(data) check in downloadOne).
	kept := make([]mediaRef, 0, len(media))
	declaredTooLarge := 0
	for _, ref := range media {
		if ref.declaredSize > maxBytes {
			slog.Warn("wechat: attachment rejected on declared size",
				"kind", ref.kind, "declared", ref.declaredSize, "max", maxBytes)
			declaredTooLarge++
			continue
		}
		kept = append(kept, ref)
	}

	entries, out := common.DownloadBatch(ctx, "wechat", kept, projectPath,
		func(ctx context.Context, ref mediaRef, projectPath string) (model.FileEntry, error) {
			return m.downloadOne(ctx, ref, projectPath, maxBytes)
		})
	if declaredTooLarge > 0 {
		out.Failed += declaredTooLarge
		out.TooLarge = true
	}
	return entries, out
}

// downloadOne fetches one attachment and writes it into the project's uploads
// directory.
func (m *Manager) downloadOne(ctx context.Context, ref mediaRef, projectPath string, maxBytes int64) (model.FileEntry, error) {
	m.startMu.Lock()
	client := m.client
	m.startMu.Unlock()
	if client == nil {
		return model.FileEntry{}, ErrNotStarted
	}

	data, err := client.DownloadMedia(ctx, mediaOf(ref.item))
	if err != nil {
		return model.FileEntry{}, fmt.Errorf("download media: %w", err)
	}
	// The declared size was only a hint; enforce the real one too.
	if int64(len(data)) > maxBytes {
		return model.FileEntry{}, common.ErrAttachmentTooLarge
	}

	return common.SaveAttachment(projectPath, ref.filename, bytes.NewReader(data), maxBytes)
}

// mediaOf returns the CDN descriptor of a media item.
func mediaOf(item ilink.MessageItem) *ilink.CDNMedia {
	switch item.Type {
	case ilink.ItemImage:
		if item.ImageItem != nil {
			return item.ImageItem.Media
		}
	case ilink.ItemFile:
		if item.FileItem != nil {
			return item.FileItem.Media
		}
	case ilink.ItemVideo:
		if item.VideoItem != nil {
			return item.VideoItem.Media
		}
	}
	return nil
}

// downloadFailureText explains why nothing could be sent.
func (m *Manager) downloadFailureText(out common.BatchOutcome) string {
	return common.DownloadFailureText(out)
}

// attachmentSentText builds the success reply, noting any partial failure or
// truncation so the user knows the message was not delivered in full.
//
// The title and the "sent to" line come from common.BuildSentReply, so an
// attachment receipt reads exactly like a plain-message receipt; only the
// attachment notes are added here.
func (m *Manager) attachmentSentText(sessionID, sessionTitle, projectPath string, sent int, out common.BatchOutcome) common.SentReply {
	var notes []string
	if sent > 1 {
		notes = append(notes, common.T("PushFilesCount", map[string]any{common.TemplateCount: sent}))
	}
	if out.Failed > 0 {
		notes = append(notes, common.T("PushPartialDownloadFailed", map[string]any{common.TemplateCount: out.Failed}))
	}
	if out.Truncated {
		notes = append(notes, common.T("PushAttachmentsTruncated", map[string]any{
			"Max": common.AttachmentMaxFiles(), "Sent": sent,
		}))
	}
	return common.BuildSentReply(sessionID, sessionTitle, projectPath, notes, false)
}
