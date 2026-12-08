package dingtalk

import (
	"context"
	"encoding/json"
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

	var title, markdown string

	switch status {
	case "completed":
		title = common.T("PushSessionCompleted")
		replyHint := "\n\n---\n" + common.T("PushReplyHintSend")
		markdown = fmt.Sprintf("### %s\n**%s**: %s\n\n**%s**: %s\n\n%s%s",
			title,
			common.T("PushLabelSession"), sessionTitle,
			common.T("PushLabelProject"), projectPath,
			truncateForDingTalk(responsePreview),
			replyHint)
	case "cancelled":
		title = common.T("PushSessionCancelled")
		replyHint := "\n\n---\n" + common.T("PushReplyHintSend")
		markdown = fmt.Sprintf("### %s\n**%s**: %s\n\n**%s**: %s\n\n%s%s",
			title,
			common.T("PushLabelSession"), sessionTitle,
			common.T("PushLabelProject"), projectPath,
			truncateForDingTalk(responsePreview),
			replyHint)
	case "permission_pending":
		title = common.T("PushActionRequired")
		replyHint := "\n\n---\n" + common.T("PushReplyHintQueue")
		detail := formatPermissionDetail(toolName, toolInput)
		markdown = fmt.Sprintf("### %s\n**%s**: %s\n\n**%s**: %s\n\n%s%s",
			title,
			common.T("PushLabelSession"), sessionTitle,
			common.T("PushLabelProject"), projectPath,
			detail,
			replyHint)
	default:
		return false
	}

	return sendToAllSubscribers(title, markdown)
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
			truncateForDingTalk(responsePreview))
	case "failed":
		title = common.T("PushTaskFailed")
		markdown = fmt.Sprintf("### %s\n**%s**: %s\n\n**%s**: %s\n\n%s",
			title,
			common.T("PushLabelTask"), taskName,
			common.T("PushLabelProject"), projectPath,
			truncateForDingTalk(responsePreview))
	case "cancelled":
		title = common.T("PushTaskCancelled")
		markdown = fmt.Sprintf("### %s\n**%s**: %s\n\n**%s**: %s\n\n%s",
			title,
			common.T("PushLabelTask"), taskName,
			common.T("PushLabelProject"), projectPath,
			truncateForDingTalk(responsePreview))
	default:
		return false
	}

	return sendToAllSubscribers(title, markdown)
}

// sendToAllSubscribers sends a notification to all subscribed users directly.
// Fire-and-forget: success or failure is logged, no retry or DB persistence.
// Suppresses push when a WebSocket client is connected (user is viewing the UI).
// Returns true if at least one subscriber received the notification.
func sendToAllSubscribers(title, markdown string) bool {
	mgr := GetManager()
	if mgr == nil {
		return false
	}
	// Suppression, the subscriber list and the per-recipient loop live in
	// common.FanOut so all three channels behave identically (see the note
	// there about deliberate over-suppression on desktop).
	return common.FanOut(context.Background(), common.FanOutArgs{
		Channel:     "dingtalk",
		Mode:        "dingtalk",
		Title:       title,
		Clients:     clientChecker,
		Subscribers: db,
		Send: func(ctx context.Context, sub common.SubscriberInfo) error {
			return mgr.SendMarkdownMessage(ctx, sub.UserID, title, markdown)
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
	return sendToAllSubscribers(title, card)
}
