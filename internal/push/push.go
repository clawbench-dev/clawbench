// Package push routes a rendered notification to the IM channel that is
// currently running.
//
// Which channel is active is a single global fact — push_mode selects exactly
// one of DingTalk / Feishu / WeChat / Webhook — yet every notification producer used to
// re-implement the same "try each backend in turn" chain. That chain lives here
// now: producers render the wording and call one of the three entry points; they
// no longer import the backends or know which one is running.
//
// The channel packages keep what is genuinely channel-specific: the transport,
// the push-mode gate, the "a client is connected, don't push" suppression, and
// how the title and body are laid out (DingTalk repeats the title in the card
// text, Feishu puts it in the card header, WeChat prepends it to plain text).
//
// Each entry point returns true when the active channel accepted the message.
// Callers use that to drop the matching pending event, so an offline Android
// client does not raise the same notification a second time.
package push

import (
	"clawbench/internal/push/dingtalk"
	"clawbench/internal/push/feishu"
	"clawbench/internal/push/wechat"
	"clawbench/internal/push/webhook"
)

// channel is one IM backend's three notification shapes. All three have the
// same signature across backends, which is what lets a single table describe
// them and one dispatcher pick the running one.
type channel struct {
	name    string
	started func() bool
	message func(title, body string) bool
	session func(sessionID, status, sessionTitle, responsePreview, projectPath, toolName, toolInput string) bool
	task    func(taskID, status, taskName, responsePreview, projectPath string) bool
}

// channels is the selection order. Only one is running at a time (push_mode
// picks it), so the order matters only for a misconfigured process where two
// backends both report started. A test replaces this table to exercise the
// routing without starting a real backend.
var channels = []channel{
	{
		name:    "dingtalk",
		started: dingtalk.IsStarted,
		message: dingtalk.PushMessage,
		session: dingtalk.PushSessionEvent,
		task:    dingtalk.PushTaskEvent,
	},
	{
		name:    "feishu",
		started: feishu.IsStarted,
		message: feishu.PushMessage,
		session: feishu.PushSessionEvent,
		task:    feishu.PushTaskEvent,
	},
	{
		name:    "wechat",
		started: wechat.IsStarted,
		message: wechat.PushMessage,
		session: wechat.PushSessionEvent,
		task:    wechat.PushTaskEvent,
	},
	{
		name:    "webhook",
		started: webhook.IsStarted,
		message: webhook.PushMessage,
		session: webhook.PushSessionEvent,
		task:    webhook.PushTaskEvent,
	},
}

// active returns the running channel, or nil when none is started.
func active() *channel {
	for i := range channels {
		if channels[i].started() {
			return &channels[i]
		}
	}
	return nil
}

// Message forwards one notification whose title and body the caller rendered.
//
// body is Markdown and must not repeat the title as a heading; each channel
// places the title itself. An empty body is allowed — the title alone is then
// the message.
func Message(title, body string) bool {
	c := active()
	if c == nil {
		return false
	}
	return c.message(title, body)
}

// SessionEvent forwards a session terminal event. Its wording (status, reply
// hint, permission detail) is channel-specific, so each backend renders it.
func SessionEvent(sessionID, status, sessionTitle, responsePreview, projectPath, toolName, toolInput string) bool {
	c := active()
	if c == nil {
		return false
	}
	return c.session(sessionID, status, sessionTitle, responsePreview, projectPath, toolName, toolInput)
}

// TaskEvent forwards a scheduled-task run event. Like SessionEvent, the card is
// rendered per channel.
func TaskEvent(taskID, status, taskName, responsePreview, projectPath string) bool {
	c := active()
	if c == nil {
		return false
	}
	return c.task(taskID, status, taskName, responsePreview, projectPath)
}
