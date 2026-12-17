package dingtalk

import (
	"context"
	"fmt"
	"unicode/utf8"

	"clawbench/internal/push/common"
)

// dingtalkPreviewMaxRunes is the maximum number of runes for the response
// preview in DingTalk Markdown messages. DingTalk sampleMarkdown supports
// ~20000 bytes; 4000 runes (~12000 bytes for CJK) leaves room for the
// message template and reply hint.
const dingtalkPreviewMaxRunes = 4000

// truncateForDingTalk truncates text to dingtalkPreviewMaxRunes with
// ellipsis if needed. Truncates by rune boundary to avoid corrupted characters.
func truncateForDingTalk(text string) string {
	if text == "" {
		return ""
	}
	if utf8.RuneCountInString(text) <= dingtalkPreviewMaxRunes {
		return text
	}
	return string([]rune(text)[:dingtalkPreviewMaxRunes]) + "…"
}

// PushSessionEvent sends a DingTalk push notification for a session event.
// Only processes completed/cancelled/permission_pending statuses.
// Returns true if the notification was sent to at least one subscriber.
func PushSessionEvent(sessionID, status, sessionTitle, responsePreview, projectPath, toolName, toolInput string) bool {
	if !IsStarted() || db == nil {
		return false
	}

	var title string

	switch status {
	case "completed", "cancelled":
		if status == "completed" {
			title = common.T("PushSessionCompleted")
		} else {
			title = common.T("PushSessionCancelled")
		}
		preview := truncateForDingTalk(responsePreview)
		return sendToAllSubscribers(title, func(userID string) string {
			return fmt.Sprintf("### %s\n%s\n\n%s\n\n%s%s",
				title,
				common.LabelValue(common.T("PushLabelSession"), sessionTitle),
				common.LabelValue(common.T("PushLabelProject"), projectPath),
				preview,
				"\n\n---\n"+common.ReplyHint(userID, sessionID, "PushReplyHintSend"))
		})
	case "permission_pending":
		title = common.T("PushActionRequired")
		detail := common.PermissionDetailMarkdown(toolName, toolInput)
		return sendToAllSubscribers(title, func(userID string) string {
			return fmt.Sprintf("### %s\n%s\n\n%s\n\n%s%s",
				title,
				common.LabelValue(common.T("PushLabelSession"), sessionTitle),
				common.LabelValue(common.T("PushLabelProject"), projectPath),
				detail,
				"\n\n---\n"+common.ReplyHint(userID, sessionID, "PushReplyHintQueue"))
		})
	default:
		return false
	}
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
		markdown = fmt.Sprintf("### %s\n%s\n\n%s",
			title,
			common.LabelValue(common.T("PushLabelTask"), taskName),
			common.LabelValue(common.T("PushLabelProject"), projectPath))
	case "completed":
		title = common.T("PushTaskCompleted")
		markdown = fmt.Sprintf("### %s\n%s\n\n%s\n\n%s",
			title,
			common.LabelValue(common.T("PushLabelTask"), taskName),
			common.LabelValue(common.T("PushLabelProject"), projectPath),
			truncateForDingTalk(responsePreview))
	case "failed":
		title = common.T("PushTaskFailed")
		markdown = fmt.Sprintf("### %s\n%s\n\n%s\n\n%s",
			title,
			common.LabelValue(common.T("PushLabelTask"), taskName),
			common.LabelValue(common.T("PushLabelProject"), projectPath),
			truncateForDingTalk(responsePreview))
	case "cancelled":
		title = common.T("PushTaskCancelled")
		markdown = fmt.Sprintf("### %s\n%s\n\n%s\n\n%s",
			title,
			common.LabelValue(common.T("PushLabelTask"), taskName),
			common.LabelValue(common.T("PushLabelProject"), projectPath),
			truncateForDingTalk(responsePreview))
	default:
		return false
	}

	// A task notification names no session, so there is no row to reply to.
	return sendToAllSubscribers(title, func(string) string { return markdown })
}

// sendToAllSubscribers sends a notification to all subscribed users directly.
// Fire-and-forget: success or failure is logged, no retry or DB persistence.
// Suppresses push when a WebSocket client is connected (user is viewing the UI).
// Returns true if at least one subscriber received the notification.
func sendToAllSubscribers(title string, render func(userID string) string) bool {
	mgr := GetManager()
	if mgr == nil {
		return false
	}
	// Suppression, the subscriber list and the per-recipient loop live in
	// common.FanOut so all three channels behave identically (see the note
	// there about deliberate over-suppression on desktop).
	return common.FanOut(context.Background(), common.FanOutArgs{
		Channel:     channelName,
		Mode:        channelName,
		Title:       title,
		Clients:     clientChecker,
		Subscribers: db,
		Send: func(ctx context.Context, sub common.SubscriberInfo) error {
			// Rendered per recipient: the "reply N" hint names the row THAT user
			// holds, and two users who ran /ls at different moments hold
			// different numbering for the same session.
			return mgr.SendMarkdownMessage(ctx, sub.UserID, title, render(sub.UserID))
		},
	})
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
	return sendToAllSubscribers(title, func(string) string { return card })
}
