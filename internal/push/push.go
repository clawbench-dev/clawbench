// Package push routes a rendered notification to the IM channel that is
// currently running.
//
// Which channel is active is a single global fact — push_mode selects exactly
// one of DingTalk / Feishu / WeChat — yet every notification producer used to
// re-implement the same "try each backend in turn" chain. That chain lives here
// now: producers render the wording and call one of the three entry points; they
// no longer import the backends or know which one is running.
//
// The channel packages keep what is genuinely channel-specific: the transport,
// the push-mode gate, the "client is already viewing this reply, don't push"
// suppression (DingTalk narrows it to one session; Feishu/WeChat stay global),
// and how the title and body are laid out (Feishu puts the title in the card
// header, WeChat prepends it to plain text; DingTalk keeps it as the list
// preview while the body opens with the answer itself).
//
// Each entry point returns true when the active channel accepted the message.
// Callers use that to drop the matching pending event, so an offline Android
// client does not raise the same notification a second time.
package push

import (
	"log/slog"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
	"clawbench/internal/push/dingtalk"
	"clawbench/internal/push/feishu"
	"clawbench/internal/push/wechat"
)

// channel is one IM backend's notification shapes. All have the same signature
// across backends, which is what lets a single table describe them and one
// dispatcher pick the running one.
//
// ask and files are nil for backends that do not implement them; the dispatcher
// treats a nil entry as "not supported" instead of forcing no-op methods on
// every backend.
type channel struct {
	name    string
	started func() bool
	message func(title, body string) bool
	session func(sessionID, status, sessionTitle, responsePreview, projectPath, toolName, toolInput string) bool
	task    func(taskID, status, taskName, responsePreview, projectPath string) bool
	ask     func(sessionID, sessionTitle string, questions []model.AskQuestionCard) bool
	files   func(sessionID, sessionTitle string, paths []string) bool

	// Streaming and approval entry points for IM-originated turns. Channels
	// without the capability leave them nil. The Im* stream calls are
	// best-effort (no return value).
	streamDelta func(sessionID, delta string)
	streamReset func(sessionID string)
	streamFinal func(sessionID string, outcome common.TurnOutcome)
	permission  func(sessionID, sessionTitle string, req common.PermissionRequest) bool
	permDone    func(sessionID, permissionBlockID string)
	// mirror sends a desktop-origin user message into the IM chat bound to
	// the session. Channels without a bound-chat concept leave it nil.
	mirror func(sessionID, text string, origin common.MirrorOrigin) bool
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
		ask:     dingtalk.PushAskQuestion,
		files:   dingtalk.PushSessionFiles,

		streamDelta: dingtalk.StreamDelta,
		streamReset: dingtalk.StreamReset,
		streamFinal: dingtalk.StreamFinal,
		permission:  dingtalk.PushPermissionRequest,
		permDone:    dingtalk.PushPermissionResolved,
		mirror:      dingtalk.MirrorUserInput,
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

// noteIfNoChannel records "no channel started" once per entry point. The nil
// return is correct (a push with no channel must be a no-op), but without this
// line a whole category of "the phone got nothing" has no trace anywhere: the
// per-channel gates log their own refusals, and this one is upstream of them.
func noteIfNoChannel(kind string) {
	if active() == nil {
		slog.Info("push: no channel started, event skipped", "kind", kind)
	}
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
	noteIfNoChannel("session")
	c := active()
	if c == nil {
		return false
	}
	return c.session(sessionID, status, sessionTitle, responsePreview, projectPath, toolName, toolInput)
}

// TaskEvent forwards a scheduled-task run event. Like SessionEvent, the card is
// rendered per channel.
func TaskEvent(taskID, status, taskName, responsePreview, projectPath string) bool {
	noteIfNoChannel("task")
	c := active()
	if c == nil {
		return false
	}
	return c.task(taskID, status, taskName, responsePreview, projectPath)
}

// AskQuestion forwards an AskUserQuestion card. Only channels that support
// interactive cards implement it; the others return false so the caller keeps
// its normal completion notification path.
func AskQuestion(sessionID, sessionTitle string, questions []model.AskQuestionCard) bool {
	noteIfNoChannel("ask")
	c := active()
	if c == nil || c.ask == nil {
		return false
	}
	return c.ask(sessionID, sessionTitle, questions)
}

// SessionFiles forwards files generated by a turn. Opt-in per channel.
func SessionFiles(sessionID, sessionTitle string, paths []string) bool {
	noteIfNoChannel("files")
	c := active()
	if c == nil || c.files == nil {
		return false
	}
	return c.files(sessionID, sessionTitle, paths)
}

// ImStreamDelta forwards one assistant-text delta of a running turn to the
// active channel's streaming affordance (DingTalk AI card). A no-op when no
// channel runs or the channel has no streaming support.
func ImStreamDelta(sessionID, delta string) {
	c := active()
	if c == nil || c.streamDelta == nil {
		return
	}
	c.streamDelta(sessionID, delta)
}

// ImStreamReset discards the delta buffer of a turn whose backend rewound its
// output (content_reset).
func ImStreamReset(sessionID string) {
	c := active()
	if c == nil || c.streamReset == nil {
		return
	}
	c.streamReset(sessionID)
}

// ImStreamFinal closes the turn's streaming card. Called on every terminal
// path so a state never leaks, whether or not a card was created. outcome tells
// the card how the turn ended: a stopped or failed turn states so in its closing
// line instead of leaving the box looking like a finished answer.
func ImStreamFinal(sessionID string, outcome common.TurnOutcome) {
	c := active()
	if c == nil || c.streamFinal == nil {
		return
	}
	c.streamFinal(sessionID, outcome)
}

// PermissionRequest forwards a pending ACP permission to the active channel so
// it can offer an interactive approve/reject card. Returns true when the
// channel took over the notification.
func PermissionRequest(sessionID, sessionTitle string, req common.PermissionRequest) bool {
	c := active()
	if c == nil || c.permission == nil {
		return false
	}
	return c.permission(sessionID, sessionTitle, req)
}

// PermissionResolved announces that a permission request ended by any path
// (web UI answer, cancel, timeout) so the channel can lock its card.
func PermissionResolved(sessionID, permissionBlockID string) {
	c := active()
	if c == nil || c.permDone == nil {
		return
	}
	c.permDone(sessionID, permissionBlockID)
}

// PermissionSupported reports whether the active channel can take over
// permission notifications with an interactive card. Callers use it to skip
// per-event work (title lookups, parsing) when no channel would act on it.
func PermissionSupported() bool {
	c := active()
	return c != nil && c.permission != nil
}

// MirrorUserInput mirrors a user message typed on the desktop/Web UI into the
// IM chat bound to this session. Producers must call this instead of importing
// a backend: the dispatcher keeps "which channel is running" a single fact.
// Best-effort — an unbound session or an inactive channel is a no-op.
func MirrorUserInput(sessionID, text string, origin common.MirrorOrigin) bool {
	c := active()
	return c != nil && c.mirror != nil && c.mirror(sessionID, text, origin)
}
