package common

import (
	"context"
	"errors"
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

// SentReply is the receipt shown after a message or attachment reaches a
// session. Every channel renders the same shape so the user recognises it:
// one title, then the project and session, then any attachment notes.
type SentReply struct {
	Title string
	Body  string
}

// SentTitle is the receipt's title. It deliberately does not distinguish an
// attachment from a plain message: the user's question is "did it go through
// and to where", and a differently worded title only forces them to re-read.
const SentTitleKey = "PushMessageSent"

// BuildSentReply renders the receipt for a delivered message or attachment.
//
// projectPath is shown as the project's short name (see projectShortNames) so a
// session is identified the way the user named it in "/ls"; notes carries the
// attachment-specific extras ("2 files", "one failed", "truncated").
func BuildSentReply(sessionID, sessionTitle, projectPath string, notes []string, markdown bool) SentReply {
	proj := ProjectShortName(projectPath)
	if proj == "" {
		proj = T("PushNoProjectName")
	}
	label := FormatSessionLabel(sessionID, sessionTitle)

	// The project and the session are the two facts the user checks, so they are
	// emphasised where the channel renders Markdown. WeChat sends plain text and
	// would print the asterisks literally, so it takes the same sentence without
	// them instead of a differently worded one.
	textKey := "PushSentToSessionPlain"
	if markdown {
		textKey = "PushSentToSessionBold"
	}

	sb := strings.Builder{}
	sb.WriteString(T(textKey, map[string]any{
		"Project":     proj,
		TemplateLabel: label,
	}))
	for _, n := range notes {
		if n == "" {
			continue
		}
		sb.WriteString("\n\n")
		sb.WriteString(n)
	}
	return SentReply{Title: T(SentTitleKey), Body: sb.String()}
}
