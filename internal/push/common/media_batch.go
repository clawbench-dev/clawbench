package common

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"clawbench/internal/model"
)

// BatchOutcome summarizes a batch attachment download for the user-facing reply.
type BatchOutcome struct {
	Sent      int  // files that downloaded and were handed to the session
	Failed    int  // files that could not be downloaded
	Truncated bool // the request exceeded the per-message count cap
	TooLarge  bool // at least one failure was the size limit
}

// DownloadBatch downloads every item into projectPath, capping the count and
// counting what succeeded.
//
// A partial failure is not fatal: the caller still sends what did download, so
// one bad image cannot discard a message that also carried a valid one.
//
// downloadOne is the only channel-specific part — DingTalk resolves a code to a
// URL, Feishu walks its resource API, WeChat buffers the payload — so it stays
// in the channel while the cap, the accounting and the failure classification
// live here, once.
func DownloadBatch[T any](ctx context.Context, channel string, items []T, projectPath string,
	downloadOne func(ctx context.Context, item T, projectPath string) (model.FileEntry, error),
) (entries []model.FileEntry, out BatchOutcome) {
	maxFiles := AttachmentMaxFiles()
	if len(items) > maxFiles {
		slog.Warn(channel+": truncating attachments to the configured cap",
			"requested", len(items), "max", maxFiles)
		items = items[:maxFiles]
		out.Truncated = true
	}

	for _, item := range items {
		entry, err := downloadOne(ctx, item, projectPath)
		if err != nil {
			slog.Warn(channel+": media download failed", "error", err)
			out.Failed++
			if errors.Is(err, ErrAttachmentTooLarge) {
				out.TooLarge = true
			}
			continue
		}
		entries = append(entries, entry)
	}
	out.Sent = len(entries)
	return entries, out
}

// DownloadFailureText explains why nothing could be sent. The size-limit case
// names the configured cap, which is the actionable part for the user.
func DownloadFailureText(out BatchOutcome) string {
	if out.TooLarge {
		return T("PushFileTooLarge", map[string]any{
			"MaxMB": AttachmentMaxBytes() / (1024 * 1024),
		})
	}
	if out.Failed > 1 {
		return T("PushFilesDownloadFailed", map[string]any{TemplateCount: out.Failed})
	}
	return T("PushFileDownloadFailed")
}

// AttachmentSentText builds the plain success reply, noting any partial failure
// or truncation so the user knows the message was not delivered in full.
func AttachmentSentText(sessionID, sessionTitle string, sent int, out BatchOutcome) string {
	var sb strings.Builder
	sb.WriteString(T("PushSentToSessionPlain",
		map[string]any{"Label": FormatSessionLabel(sessionID, sessionTitle)}))
	if sent > 1 {
		sb.WriteString(T("PushFilesCount", map[string]any{TemplateCount: sent}))
	}
	if out.Failed > 0 {
		fmt.Fprintf(&sb, "\n\n%s",
			T("PushPartialDownloadFailed", map[string]any{TemplateCount: out.Failed}))
	}
	if out.Truncated {
		fmt.Fprintf(&sb, "\n\n%s", T("PushAttachmentsTruncated", map[string]any{
			"Max": AttachmentMaxFiles(), "Sent": sent,
		}))
	}
	return sb.String()
}
