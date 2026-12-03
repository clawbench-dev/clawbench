package common

import "clawbench/internal/model"

// SuppressWhenClientOnline reports whether the "a web/desktop client is
// connected ⇒ skip the IM push" gate is active. The zero value of the config
// keeps it active (the deliberate trade-off documented in
// internal/push/dingtalk/push.go). push_when_client_online=true no longer
// silences anything on Feishu/WeChat, and on DingTalk it only exempts the
// session explicitly @-addressed from DingTalk — every other session stays
// silent. Read at push time so a PATCH takes effect without restart.
func SuppressWhenClientOnline() bool {
	return !model.ConfigInstance.PushWhenClientOnline
}

// SubscriberInfo is the subscriber data transferred across the interface boundary.
// Shared by all push backends (DingTalk, Feishu, WeChat).
type SubscriberInfo struct {
	UserID         string
	ConversationID string // DingTalk: conversation_id; Feishu: chat_id
	UserName       string
	Source         string // "stream" (auto) or "manual" (config/panel)
	// ContextToken is WeChat's per-user reply token. Always empty for
	// DingTalk/Feishu. WeChat cannot send proactively without one — the
	// platform mints it on an inbound message — so a subscriber with an empty
	// token is unreachable and the WeChat backend skips it.
	ContextToken string
}

// PushDB is the DB operations interface shared by all push backends.
// Injected from cmd/server to avoid import cycles.
type PushDB interface {
	MergeConfigSubscribers(users []string)
	GetSubscribers() ([]SubscriberInfo, error)
	UpsertSubscriber(userID, conversationID, userName, source string) error
	DeleteSubscriber(userID string) error

	// GetLastSessionID / SetLastSessionID implement the per-user sticky target:
	// a message carrying no "@{shortID}" prefix goes to the session this user
	// last addressed. GetLastSessionID returns "" when nothing was recorded
	// (never addressed a session, or a pre-migration row) — the caller must
	// then ask the user to pick via "/ls" rather than choose for them.
	GetLastSessionID(userID string) (string, error)
	SetLastSessionID(userID, sessionID string) error
}

// GroupTargetInfo is one DingTalk group whose shared session is a given
// ClawBench session (the reverse lookup push backends need to route a turn's
// result back to the chat it came from).
//
// A DingTalk group is addressed by its openConversationId: it is both the
// conversation id of an inbound @mention and the target of
// POST /v1.0/robot/groupMessages/send. GroupName is the group title as last
// seen on an inbound message, used for display only.
type GroupTargetInfo struct {
	ConversationID string
	GroupName      string
}

// SessionInfo carries session metadata across the interface boundary.
type SessionInfo struct {
	ID          string
	Title       string
	ProjectPath string
	Backend     string
	AgentID     string
	Model       string
	// UpdatedAt is SQLite's textual UTC timestamp ("2006-01-02 15:04:05") of
	// the session's last activity. It backs the "/bind" list's relative-time
	// column (Qoder shows 刚刚 / N分钟前 / N小时前 / 日期 next to each entry);
	// empty when the adapter does not supply it, and the entry renders
	// without a time.
	UpdatedAt string
}

// ProjectRef is one row of the /new project list. Index is 1-based and is what
// the user types back; Path is the canonical registered path.
//
// The list order is stable across a create (see service.ListProjectsForPush), so
// an index a user read stays valid for their next command.
type ProjectRef struct {
	Index  int
	Path   string
	Exists bool // directory still present on disk
}

// SessionMessenger abstracts session operations needed by push backends.
// Implemented in main.go to avoid import cycles (service → push → service).
type SessionMessenger interface {
	FindSessionsByPrefix(prefix string, runningOnly bool) ([]SessionInfo, error)
	ListRecentSessions(limit int) ([]SessionInfo, error)
	IsSessionRunning(sessionID string) bool
	// GetSessionInfo returns metadata for one session, or an error when it does
	// not exist. Push backends need ProjectPath to place a downloaded IM
	// attachment in the session's own .clawbench/uploads/ directory.
	GetSessionInfo(sessionID string) (SessionInfo, error)
	// SendMessageToSession sends a message to a session. It routes through the
	// unified enqueue path: running sessions get the message queued for the
	// drain loop, non-running sessions start an execution. The B2 self-heal
	// inside handles the drain-loop exit race.
	//
	// files are the message's attachments (already written to disk by the
	// caller) and are injected into the prompt by the execution engine. An
	// empty message with files is valid — a bare file sent from IM carries no
	// text.
	SendMessageToSession(sessionID, message string, files []model.FileEntry) error
	// LastAssistantReply returns the target session's most recent FINALIZED
	// assistant reply as plain text (group-chat protocol tags already
	// stripped). ok is false when the session has no finished reply yet — the
	// caller must say so rather than send an empty message. A reply that is
	// still streaming is not returned.
	LastAssistantReply(sessionID string) (text string, ok bool, err error)
	// StopAndClearSession stops the session's in-flight turn (idempotent) and
	// drops its queued messages. wasRunning reports whether a turn was actually
	// cancelled; cleared is the number of queued messages removed.
	StopAndClearSession(sessionID string) (wasRunning bool, cleared int, err error)
	// ListProjects returns every registered project, index starting at 1, in
	// the order /new renders them.
	ListProjects() ([]ProjectRef, error)
	// CreateSessionInProject creates an empty chat session in projectPath using
	// the default agent visible in that project. The path must already be a
	// registered project; an unknown path is an error rather than an implicit
	// registration.
	CreateSessionInProject(projectPath string) (sessionID, title string, err error)
}

// ModelOption is one selectable model of a session. Label is the display name;
// an agent that reports only an id leaves it empty and the id is shown.
type ModelOption struct {
	ID    string
	Label string
}

// ModelSwitcher is the OPTIONAL SessionMessenger capability behind the IM
// "/model" command — the same pattern as the DingTalk approval bridge. A channel
// whose messenger does not implement it reports the command as unsupported
// instead of pretending the list exists.
type ModelSwitcher interface {
	// ListSessionModels returns the models the session's agent offers, in picker
	// order, plus the model currently in effect. An agent that reports no model
	// list yields an empty slice — the channel then says the session has nothing
	// to choose from instead of inventing a list.
	ListSessionModels(sessionID string) (models []ModelOption, current string, err error)
	// SetSessionModel switches the session's model. A live agent is told to
	// apply it now; an agent that is busy or has not started yet keeps the
	// choice for the next prompt, which is still a success for the user.
	SetSessionModel(sessionID, modelID string) error
}

// ConnectedClientChecker checks whether any client is currently connected.
// Injected from cmd/server to avoid import cycles with the ws package.
//
// The IM online gate is deliberately GLOBAL: one connected web/desktop client
// silences IM pushes for every session when push_when_client_online is off
// (the documented trade-off). There is no per-session narrowing here; the
// switch's ON position exempts only the session explicitly @-addressed from
// DingTalk, and that lookup lives in the DingTalk backend.
type ConnectedClientChecker interface {
	HasConnectedClients() bool
}

// MirrorOrigin identifies the surface a user typed a message on. Only
// desktop-origin input is mirrored into an IM chat: an IM-origin message is
// already there, so echoing it back would loop.
type MirrorOrigin string

const (
	MirrorDesktop MirrorOrigin = "desktop"
	MirrorIM      MirrorOrigin = "im"
)

// PermissionOption is one actionable choice of a pending ACP permission
// request (allow_once / allow_always / reject_* / backend-specific ids).
// Mirrors acp.PermissionOption across the interface boundary so the push
// backends never import the ACP SDK.
type PermissionOption struct {
	OptionID string
	Name     string
	Kind     string
}

// PermissionRequest carries the fields an IM approval card needs: the
// frontend-visible permission block id ("perm_"+toolCallId, the form
// RespondPermission accepts), the requesting tool, and the agent's options.
type PermissionRequest struct {
	PermissionID string
	ToolName     string
	ToolInput    string
	Options      []PermissionOption
}
