package model

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// IsSHA256Password returns true if the password field contains a SHA-256
// hashed value (prefixed with "sha256:"). These passwords are stored as
// SHA-256(password + "clawbench-salt") and cannot be reversed to plaintext.
func IsSHA256Password(password string) bool {
	return strings.HasPrefix(password, "sha256:")
}

// ParseSHA256Hash extracts the hex hash from a "sha256:<hex>" formatted password.
// Returns empty string if the format is invalid or not a SHA-256 password.
func ParseSHA256Hash(password string) string {
	if !IsSHA256Password(password) {
		return ""
	}
	hash := strings.TrimPrefix(password, "sha256:")
	if len(hash) != 64 { // SHA-256 hex is 64 chars
		return ""
	}
	return hash
}

// DefaultForkContextBudget is the default character budget for the conversation
// history re-injected into a forked or rewound session (chat.fork_context_budget).
// It bounds the injected text, not the current prompt, and is deliberately a
// single global value rather than per-model metadata — the model registry
// carries no context-window sizes.
const DefaultForkContextBudget = 100000

// Upper bounds for the tasks / share / git-history settings. They exist so a
// hand-edited config.yaml cannot ask for an unbounded retention window or a
// page size that would make one git log call read the whole repository.
const (
	MaxTaskRetentionDays  = 3650
	MaxTodoRetentionDays  = 3650
	MaxShareLinkTTLDays   = 3650
	MaxGitHistoryPageSize = 200
)

// PushModeDisabled is the push_mode value that turns every outbound
// notification channel off. The notification-center row is unaffected: it is
// an in-app log, not a push.
const PushModeDisabled = "disabled"

// DefaultLanguage is the UI language used before the frontend reports one.
// It matches the frontend's fallbackLocale so a fresh server localizes
// background strings the same way the UI would.
const DefaultLanguage = "zh"

// DefaultAutoContinueMaxRetries is how many times an abnormally terminated
// turn is auto-resumed by default (chat.auto_continue_max_retries).
const DefaultAutoContinueMaxRetries = 3

// DefaultRestartResumeWindowMinutes bounds how old an interrupted turn may be
// and still be auto-resumed after a restart (chat.restart_resume_window_minutes).
// One hour: long enough to cover any real restart, short enough that a session
// the user walked away from days ago is not resurrected.
const DefaultRestartResumeWindowMinutes = 60

// AutoContinueUnlimited is the sentinel meaning "no user-configured retry
// limit". The service layer still applies an internal ceiling so a
// deterministic failure cannot spin forever.
const AutoContinueUnlimited = -1

// User-identity limits. They are exported because the settings PATCH handler
// validates against the same numbers the frontend and the prompt builder use.
const (
	// DefaultUserNickname is the fallback display name applied where the
	// nickname is USED (group routing, the settings/meeting UI) when the user
	// never configured one. It is deliberately NOT written into the config: an
	// empty stored value means "not configured", which is distinguishable from
	// a user who explicitly chose this word. It is also the name the
	// group-chat routing parser reserves for the human user, so an agent named
	// "User" is rejected.
	DefaultUserNickname = "User"
	// MaxUserNicknameRunes bounds the nickname. It is written verbatim into the
	// group-routing tag's targets attribute and shown in routing chips, so it
	// must stay short; 32 leaves generous room for CJK names. It also matches
	// the live-share viewer-name cap, so a nickname that is valid here is valid
	// when joining a meeting.
	MaxUserNicknameRunes = 32
	// MaxUserProfileRunes bounds the free-form self-description. It is injected
	// into EVERY agent system prompt, so an unbounded value would be a
	// per-turn cost the user cannot see. 4000 runes is a few paragraphs.
	MaxUserProfileRunes = 4000
	// MaxMemoryContentRunes bounds one self-improvement memory sentence. A
	// memory is injected into every prompt, so one entry stays one short
	// statement. Shared by the learning agent's memory_write tool, the MCP
	// memory_write tool and the HTTP endpoint so the three cannot drift.
	MaxMemoryContentRunes = 80
	// MaxMemorySubjectRunes bounds the memory's topic phrase.
	MaxMemorySubjectRunes = 40
	// MaxMeetingAttendeeRunes bounds 参会称呼, the meeting display name. Same
	// length as the account nickname so nothing a user already typed becomes
	// invalid, but the two values are validated separately: this one is only
	// ever READ on screen, so the group-routing reserved characters are allowed
	// and only control characters (which could forge a transcript line) are
	// refused.
	MaxMeetingAttendeeRunes = 32
)

// SanitizeMeetingAttendeeName turns 参会称呼 into the string that may be written
// into the member list, a transcript speaker label and the archived chat.md.
//
// Control characters become spaces rather than being deleted so a byte that
// was meant as a separator does not glue two words together; the runs are then
// collapsed. Everything else is kept verbatim, including quotes, commas and
// angle brackets: a meeting name never enters the group-routing protocol, so
// mangling a legitimate name ("张, 李") would be worse than the risk.
func SanitizeMeetingAttendeeName(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			b.WriteRune(' ')
			continue
		}
		b.WriteRune(r)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// UserConfig is the human user's identity (config.yaml `user` section).
type UserConfig struct {
	// Nickname is how agents address the user. It must not collide with any
	// agent name and must not contain the group-routing protocol's reserved
	// characters (", <, >, comma). It is NOT the meeting display name — that is
	// MeetingConfig.AttendeeName (参会称呼), which carries none of those
	// constraints.
	Nickname string `yaml:"nickname"`
	// Profile is a free-form self-description ("I am a backend engineer, prefer
	// concise answers…"). Injected into every agent's system prompt so the
	// agent understands the user's role, expertise and preferences.
	Profile string `yaml:"profile"`
}

// Config holds the application configuration.
type Config struct {
	// ConfigVersion is the config.yaml format version. internal/cfgmigrate
	// bumps it when a one-time cleanup of old key names has been applied to
	// the file; a file without it is cleaned on startup and rewritten.
	ConfigVersion int    `yaml:"config_version"`
	Port          int    `yaml:"port"`
	Host          string `yaml:"host"`      // Bind address (empty = 0.0.0.0, "localhost" = 127.0.0.1 only)
	LogLevel      string `yaml:"log_level"` // Log level: "debug", "info", "warn", "error" (default: "info")
	Password      string `yaml:"password"`
	DefaultAgent  string `yaml:"default_agent"`
	// Language is the UI language ("zh" / "en"). It exists so background
	// goroutines with no HTTP request in scope (scheduled tasks, push
	// notifications, auto-continue) can localize the strings they persist.
	// The frontend keeps it in sync on every locale change — see
	// web/src/composables/useSettingsConfig.ts.
	Language string `yaml:"language"`
	// WelcomeDismissed 记录首次访问的欢迎面板（WelcomeOverlay）是否已被关闭过。
	// 放在服务端而不是浏览器 localStorage，是为了让同一台服务器的所有客户端
	// 共享这一状态：一个客户端关掉之后，别的设备不该再弹一遍。
	WelcomeDismissed bool   `yaml:"welcome_dismissed"`
	LogDir           string // always <DataDir>/logs; not configurable via yaml
	LogMaxDays       int    `yaml:"log_max_days"`
	TLS              struct {
		CertDir string `yaml:"cert_dir"` // Directory containing HTTPS cert/key files; presence of valid files enables HTTPS
	} `yaml:"tls"`
	Fonts struct {
		Dir string `yaml:"dir"` // Directory containing user-supplied font files (default: <DataDir>/fonts)
	} `yaml:"fonts"`
	Appearance AppearanceConfig `yaml:"appearance"`
	Upload     struct {
		MaxSizeMB int `yaml:"max_size_mb"` // Maximum file upload size in MB (default: 1024)
		MaxFiles  int `yaml:"max_files"`   // Maximum number of files per upload (default: 20)
		// RetentionEnabled enables periodic deletion of upload files that no
		// message references any more (default: false). Attachments are
		// temporary by nature but nothing used to remove them, so the directory
		// grew without bound.
		RetentionEnabled bool `yaml:"retention_enabled"`
		// RetentionDays is how long an UNREFERENCED upload is kept before
		// deletion (default: 30). Files still named by a message are never
		// deleted regardless of age. Values below 1 are rejected by the API and
		// clamped to the default on load; "keep forever" is expressed by
		// RetentionEnabled=false, not by 0.
		RetentionDays int `yaml:"retention_days"`
	} `yaml:"upload"`
	// User is the human user's identity. It is a first-class section rather
	// than a field under chat because it is not chat behavior: the nickname is
	// how agents address the user (single chat, group chat and meetings), and
	// the profile is injected into every agent's system prompt so an agent can
	// understand who it is working with.
	User UserConfig `yaml:"user"`
	// Auth holds the login configuration. The local password above stays the
	// emergency way in; Auth.Enterprise adds the company directory on top.
	Auth AuthConfig `yaml:"auth"`
	Chat struct {
		InitialMessages          int  `yaml:"initial_messages"`           // Number of messages to load initially (default: 20)
		PageSize                 int  `yaml:"page_size"`                  // Number of messages per lazy-load batch (default: 20)
		SystemPromptInterval     int  `yaml:"system_prompt_interval"`     // Re-inject system prompt every N assistant turns (0=never, default: 0)
		RecommendEnabled         bool `yaml:"recommend_enabled"`          // 推荐回复: generate a next-step recommendation after each assistant reply (default: false)
		RecommendContextMessages int  `yaml:"recommend_context_messages"` // 推荐回复参考的最近消息条数（用户+助手） (default: 10)
		ForkContextBudget        int  `yaml:"fork_context_budget"`        // Max characters of history re-injected on fork/rewind; older messages are omitted beyond this (default: 100000)
		// AutoContinueEnabled resumes a session whose turn ended abnormally
		// (agent crash, empty reply, backend error) by auto-sending a localized
		// "continue" message. Manual cancels are never resumed. (default: false)
		AutoContinueEnabled bool `yaml:"auto_continue_enabled"`
		// AutoContinueMaxRetries bounds those auto-continue attempts per user
		// turn. -1 means unlimited (still capped internally), 0 disables the
		// retries without turning the feature off. (default: 3)
		AutoContinueMaxRetries int `yaml:"auto_continue_max_retries"`
		// RestartResumeWindowMinutes bounds how old an interrupted turn may be
		// and still be auto-resumed after a restart (default: 60).
		//
		// A restart warning stays in the database forever, so without a bound
		// every abandoned session would look like "interrupted a moment ago" and
		// be resumed on the next boot. The window expresses the actual intent —
		// "pick up what the restart just interrupted" — rather than a cleanup
		// policy. 0 disables the age check (resume regardless of age).
		RestartResumeWindowMinutes int `yaml:"restart_resume_window_minutes"`
		// AutoRenameEnabled replaces a session's local title with an AI summary
		// of its user messages, at the same moment the local title is written
		// (first message, or first message after a fork/continue). Falls back to
		// the local title when the shared helper_model model is unconfigured or
		// the call fails — which is why it can default ON: without the model it
		// is simply inert. (default: true)
		AutoRenameEnabled bool `yaml:"auto_rename_enabled"`
		// GroupMaxSpeeches caps how many times the AGENTS may speak to each
		// other in a group before the discussion is forced to stop and the
		// floor returns to the human. It counts MEMBER speeches only — the
		// host's routing/summary turns are not counted (the host is the
		// moderator, not a participant). The cap is mode-agnostic: host and
		// free mode share the same meaning. Reaching it stops the AI
		// discussion no matter whose turn it is. (default: 100)
		GroupMaxSpeeches int `yaml:"group_max_speeches"`
		// RecentProjectCardsMaxCount caps how many "other projects" cards the
		// session list shows below the current project's rows. The cards cover
		// two kinds of project: those with an active session (running / pending
		// approval / unread) and those merely active inside
		// RecentProjectCardsWindowHours. (default: 10, minimum 1)
		RecentProjectCardsMaxCount int `yaml:"recent_project_cards_max_count"`
		// RecentProjectCardsWindowHours is how far back a project counts as
		// "recently active" for a collapsed card: a project with no active
		// session still gets one if it was used inside this window. (default:
		// 24, minimum 1)
		RecentProjectCardsWindowHours int `yaml:"recent_project_cards_window_hours"`
		// SessionSortRecent breaks ties among sessions that share the same
		// (pinned, sort_order) — i.e. any list the user has never dragged — by
		// last activity (updated_at DESC) instead of creation time
		// (created_at DESC). Off by default: ordering by activity reorders the
		// sidebar under the user's eyes while they read it, which is disruptive
		// for the common case. Manual drag order always wins regardless.
		SessionSortRecent bool `yaml:"session_sort_recent"`
		// Compaction tunes the built-in agent's context compaction.
		Compaction CompactionConfig `yaml:"compaction"`
	} `yaml:"chat"`
	Session struct {
		MaxCount int `yaml:"max_count"` // Maximum number of chat sessions per project (default: 15)
		// DeletedRetentionEnabled enables the periodic hard-delete of sessions
		// the user deleted. Delete is a soft delete; without this worker the
		// rows would stay in the database forever. (default: true)
		DeletedRetentionEnabled bool `yaml:"deleted_retention_enabled"`
		// DeletedRetentionDays is how long a deleted session is kept before the
		// worker purges it. 0 = keep forever. (default: 7)
		DeletedRetentionDays int `yaml:"deleted_retention_days"`
		// DeleteACPOnDestroy makes a permanent delete also remove the agent's
		// own session (ACP session/delete), so no ghost transcript is left in
		// the CLI's data directory. Archiving never deletes. Best-effort: an
		// agent without the method, or a failed call, is silently ignored.
		// (default: true)
		DeleteACPOnDestroy bool `yaml:"delete_acp_on_destroy"`
	} `yaml:"session"`
	RecentProjects struct {
		MaxCount int `yaml:"max_count"` // Maximum number of recent projects to keep (default: 10)
	} `yaml:"recent_projects"`
	TTS struct {
		Engine string `yaml:"engine"` // TTS engine: "edge" (default), "openai", "alibaba", "tencent" or "volcano"
		// Voice is the Edge engine's voice. It used to be shared by both
		// engines, and the settings page actively reset it on every engine
		// switch — so picking a voice for Edge and then trying the OpenAI
		// engine silently overwrote it with that engine's first voice. The
		// OpenAI engine has its own tts.openai.voice.
		Voice             string           `yaml:"voice"`               // Edge voice (default: "zh-CN-XiaoxiaoNeural")
		Speed             float64          `yaml:"speed"`               // Speech speed multiplier (default: 1.0) — shared: "how fast I want to hear it" is one preference
		InlineCodeMaxLen  int              `yaml:"inline_code_max_len"` // Max inline code content length (runes) to preserve for TTS; longer code is removed (default: 100)
		MaxSummarizeRunes int              `yaml:"max_summarize_runes"` // Max runes for summarization input; longer text is truncated (default: 10000, simple mode: 1000)
		MaxCacheFiles     int              `yaml:"max_cache_files"`     // Max cached TTS audio files to keep; oldest are auto-deleted (0=unlimited, default: 100)
		OpenAI            OpenAITTSConfig  `yaml:"openai"`              // OpenAI-compatible /v1/audio/speech configuration (only used when engine: "openai")
		Alibaba           TTSAlibabaConfig `yaml:"alibaba"`             // Alibaba Cloud Model Studio (DashScope) configuration (only used when engine: "alibaba")
		Tencent           TTSTencentConfig `yaml:"tencent"`             // Tencent Cloud speech synthesis configuration (only used when engine: "tencent")
		Volcano           TTSVolcanoConfig `yaml:"volcano"`             // Volcano Engine (Doubao) speech synthesis configuration (only used when engine: "volcano")
		Minimax           TTSMinimaxConfig `yaml:"minimax"`             // MiniMax speech synthesis configuration (only used when engine: "minimax")
	} `yaml:"tts"`
	STT         STTConfig         `yaml:"stt"`          // Speech-to-text (voice input) configuration
	HelperModel HelperModelConfig `yaml:"helper_model"` // 通用辅助模型：所有"小模型干的活"的兜底（每个场景可单独配，见 tasks）
	Summarize   SummarizeConfig   `yaml:"summarize"`    // Voice reading summary: only the summary-type selection (uses HelperModel for "api")
	Meeting     MeetingConfig     `yaml:"meeting"`      // AI 听记 / meeting minutes defaults and output limits
	Live        LiveConfig        `yaml:"live"`         // Meeting TCP relay (embedded TURN) settings
	PortForward PortForwardConfig `yaml:"port_forward"` // SSH tunnel server + port forwarding configuration
	// AppIdleStopMinutes 是托管应用"没人用多久就停掉"的分钟数。0 = 永不回收
	// （应用会一直跑到主服务退出）。
	//
	// 用分钟而不是秒：这是给人调的旋钮，秒级的精度没有意义，反而让人以为
	// 需要精细设置。想验证回收是否生效请直接跑测试，不要靠调这个值。
	AppIdleStopMinutes int              `yaml:"app_idle_stop_minutes"`
	RAG                RAGConfig        `yaml:"rag"`         // RAG history memory configuration
	KB                 KBConfig         `yaml:"kb"`          // Knowledge base (collections, file indexing)
	Terminal           TerminalConfig   `yaml:"terminal"`    // Interactive web terminal configuration
	DingTalk           DingTalkConfig   `yaml:"dingtalk"`    // DingTalk enterprise bot push notifications
	Feishu             FeishuConfig     `yaml:"feishu"`      // Feishu (飞书) enterprise bot push notifications
	WeChat             WeChatConfig     `yaml:"wechat"`      // Personal WeChat (iLink Bot) push credentials, obtained by QR scan
	Webhook            WebhookConfig    `yaml:"webhook"`     // Generic Webhook push (self-hosted ntfy/Bark/relay endpoints)
	PushMode           string           `yaml:"push_mode"`   // Push notification mode: "native" (default), "dingtalk", "feishu", "wechat", "webhook", "disabled"
	PushAlways         bool             `yaml:"push_always"` // Push to dingtalk/feishu/wechat/webhook even while a UI client is connected (default: false)
	FileSearch         FileSearchConfig `yaml:"file_search"` // File search configuration
	GitHistory         GitHistoryConfig `yaml:"git_history"` // Git history page tuning
	Forge              ForgeConfig      `yaml:"forge"`       // GitHub / GitLab integration (read-only issue & PR browsing)
	Mail               MailConfig       `yaml:"mail"`        // Built-in mail client master switch
	Tasks              TasksConfig      `yaml:"tasks"`       // Scheduled-task master switch
	Share              ShareConfig      `yaml:"share"`       // Share-link master switch
	Skills             SkillsConfig     `yaml:"skills"`      // Cross-agent skill discovery (native dirs + custom dirs + git repos)
	// SelfImprove controls the nightly "turn notes -> skill suggestions" loop.
	// It is a top-level block rather than part of SkillsConfig because it
	// governs BEHAVIOR (when to run, what may be written), not skill discovery.
	SelfImprove SelfImproveConfig `yaml:"self_improve"`
	UsageMeter  UsageMeterConfig  `yaml:"usage_meter"` // Periodic usage budget + over-plan notification
	Drawio      DrawioConfig      `yaml:"drawio"`      // On-demand draw.io editor (downloaded, not embedded)
	WebDAV      WebDAVConfig      `yaml:"webdav"`      // WebDAV share of one server-side directory
	// PdfTrans controls the PDF reading view's translation rail: per-page
	// Chinese blocks beside the original page, selectable for 引用/讨论.
	// Defaults to ON (see plugin/config/pdftrans.go) — unlike most features,
	// its absence from an old config.yaml must mean "on", not "off".
	PdfTrans PdfTransConfig `yaml:"pdftrans"`
	// Browser 是客户端内嵌浏览器页签的总开关（AI 通过内置 MCP 的
	// browser_* 工具驱动它）。默认开，见 internal/plugin/config/browser.go。
	Browser BrowserConfig `yaml:"browser"`
	// Todo 是待办模块的总开关（独立插件 internal/plugin/todo）。默认开。
	Todo     TodoConfig     `yaml:"todo"`
	Workflow WorkflowConfig `yaml:"workflow"` // Workflow engine limits (concurrency, run timeout, cron wait timeout)
	// MCP is the global MCP server list shared by every ACP agent. Agents only
	// store a policy (all / none / selected), never the definitions — see
	// internal/model/mcp.go. CLI backends ignore it: they have no mcpServers
	// parameter and read their own config files.
	MCP MCPConfig `yaml:"mcp"`
	// Markets holds the market source list (MCP / skills / apps). Built-in
	// sources are code constants; only user-added sources live here.
	Markets MarketsConfig `yaml:"markets"`
	// ShellEnv controls what environment a spawned agent process starts from.
	ShellEnv ShellEnvConfig `yaml:"shell_env"`
}

// compactionSnapshot holds the current compaction settings for lock-free reads.
//
// Same reason as mcpSnapshot: applyConfigPatch rewrites ConfigInstance in place
// under the handler's configMutex, which internal/ai cannot take. The built-in
// backend reads the settings on every turn, so it reads this snapshot instead.
var compactionSnapshot atomic.Pointer[CompactionConfig]

// PublishCompactionSnapshot installs a copy of cfg as the value readers see.
// Called at startup and after every config patch.
func PublishCompactionSnapshot(cfg CompactionConfig) {
	c := cfg
	compactionSnapshot.Store(&c)
}

// CompactionSettingsSnapshot returns the current compaction settings. The zero
// value means "nothing has been published" (a test, an embedded run) and the
// caller treats it as compaction enabled with defaults.
func CompactionSettingsSnapshot() CompactionConfig {
	if snap := compactionSnapshot.Load(); snap != nil {
		return *snap
	}
	return CompactionConfig{}
}

// CompactionConfig tunes the built-in agent's context compaction
// (chat.compaction.*). It mirrors pi's compaction settings: an on/off switch,
// a reserve at the top of the window, and a keep-recent budget.
//
// Enabled defaults to TRUE even though the bool zero is false: ApplyDefaults
// sets it when the block is absent, so a config that never wrote the block
// keeps compacting.
type CompactionConfig struct {
	// Enabled turns automatic compaction on/off. Manual /compact still works
	// when off.
	Enabled bool `yaml:"enabled"`
	// EnabledSet records that the config actually carried a
	// `chat.compaction.enabled` key (or was patched with one). Without it, an
	// explicit `enabled: false` with both knobs left at 0 is indistinguishable
	// from the zero value, and Configured() would read it as "never
	// configured" (compaction stays on). Not persisted: presence is only known
	// while defaults are applied.
	EnabledSet bool `yaml:"-" json:"-"`
	// ReserveTokens is the headroom kept free at the top of the window (default
	// 16384). 0 = default; -1 = no reserve (trigger at the ratio only).
	ReserveTokens int `yaml:"reserve_tokens"`
	// KeepRecentTokens is the budget kept verbatim after a compaction (default:
	// 40% of the window). 0 = default; -1 = no budget (fold everything except
	// the newest exchange).
	KeepRecentTokens int `yaml:"keep_recent_tokens"`
}

// Configured reports whether the block was actually configured: an explicit
// `enabled` key was present (EnabledSet), or any field is non-zero.
//
// It exists for callers that read the config WITHOUT having gone through
// ApplyDefaults (a test, an embedded run): the zero CompactionConfig has
// Enabled=false, and treating that as "the user turned compaction off" would
// silently disable it. Zero = "never configured" = keep the default (on).
func (c CompactionConfig) Configured() bool {
	return c.EnabledSet || c.Enabled || c.ReserveTokens != 0 || c.KeepRecentTokens != 0
}

// PdfTransConfig is the configuration of the PDF reading view's translation
// rail — per-page Chinese blocks beside the original page.
//
// It has one field on purpose: unlike self-improve this feature writes
// nothing and costs nothing until the user asks for a translation, so the
// only question is "is the entry point there at all".
//
// Zero value is "off", but a config that never wrote this block must read as
// ON — see internal/plugin/config/pdftrans.go, which is the single place that
// default is applied.
type PdfTransConfig struct {
	// Enabled is the master switch. Defaults to TRUE (via the config
	// defaults, not the zero value).
	Enabled bool `yaml:"enabled"`
}

// BrowserConfig is the client-embedded browser tab (AI drives it through the
// built-in MCP server's browser_* tools).
//
// It has one field on purpose: the browser itself runs in the desktop client,
// so the server has nothing to tune — the only question is whether the feature
// exists at all. Zero value is "off"; a config that never wrote this block
// reads as ON via internal/plugin/config/browser.go.
type BrowserConfig struct {
	// Enabled is the master switch. Defaults to TRUE (via the config defaults,
	// not the zero value).
	Enabled bool `yaml:"enabled"`
}

// SelfImproveConfig is the configuration of the skill self-improvement loop.
//
// Zero value = everything off, following the project-wide rule that a missing
// block must never silently start writing files. Defaults for the tuning fields
// live in internal/plugin/config/selfimprove.go (the single place a feature's
// defaults are applied), not here.
type SelfImproveConfig struct {
	// Enabled is the master switch. Off by default: this feature edits skills,
	// so it must be an explicit opt-in.
	Enabled bool `yaml:"enabled"`

	// Interval is how often the nightly pass runs ("24h"). Kept as a duration
	// string so "every 12 hours" needs no new field.
	Interval string `yaml:"interval"`
	// At is the local wall-clock start time ("03:00"). Night runs may be
	// cheaper (off-peak pricing / self-hosted electricity) and avoid disturbing
	// the user; it is not required to be at night.
	At string `yaml:"at"`
	// MaxDuration bounds one pass ("30m"); the pass stops where it is.
	MaxDuration string `yaml:"max_duration"`
	// CatchUp runs a missed pass (e.g. the machine was off) at the next start.
	CatchUp bool `yaml:"catch_up"`

	// No model fields here on purpose: the pass runs on the 自我提升模型, which is
	// a scene of the helper model (`helper_model.tasks.self_improve`, see
	// internal/model/summary_task.go) and falls back to the 通用辅助模型. It
	// used to be two fields here (provider_id + model) that both said "empty =
	// the shared summary model" — the same choice stated twice.

	// MaxInputTokens sets the context window (in tokens) one learning pass
	// compacts against. 0 derives it from the model's context window (75%,
	// capped at 600k).
	MaxInputTokens int `yaml:"max_input_tokens"`
	// MaxSkillWrites caps how many skill_write calls one pass may land.
	MaxSkillWrites int `yaml:"max_skill_writes"`
	// Permission switches. All default false (fail closed).
	AllowCreateSkill  bool `yaml:"allow_create_skill"`
	AllowCrossProject bool `yaml:"allow_cross_project"`
	// AllowPromoteGlobal lets the pass PROPOSE promoting a project rule to
	// global; the user still confirms. PromoteMinProjects is the number of
	// distinct projects that must independently produce the rule first.
	AllowPromoteGlobal bool `yaml:"allow_promote_global"`
	PromoteMinProjects int  `yaml:"promote_min_projects"`

	// Injection switches for the session system prompt.
	InjectManagedOnly bool `yaml:"inject_managed_only"`
	InjectPinned      bool `yaml:"inject_pinned"`
	LogReads          bool `yaml:"log_reads"`

	// RejectedKeep is a COUNT, not a duration: the problem is a list too long
	// to scan, not records that are too old.
	RejectedKeep int `yaml:"rejected_keep"`

	// MaxSessionsPerRun caps how many archived/deleted sessions one nightly
	// pass reads. A month of sessions is too much to send in one night; the
	// rest wait for the next pass.
	MaxSessionsPerRun int `yaml:"max_sessions_per_run"`
	// ProjectContext includes the project's own description file (AGENTS.md
	// and siblings, falling back to README.md) in the context handed to the
	// model, so the review knows what this project IS and does not mistake a
	// codebase convention for a personal preference.
	//
	// Defaults to TRUE — the review is much less accurate without it (a rule
	// like "产物输出到 .clawbench-web/" reads as a global preference otherwise).
	// The switch exists because that file is project content being sent to the
	// model provider on every review, and a user may not want to ship it.
	ProjectContext bool `yaml:"project_context"`

	// Memory injection. Enabled defaults to true (memory is the point of the
	// feature), but the master switch still gates everything.
	//
	// There is no injection length cap: every live entry is injected, and
	// MemoryMaxEntries bounds how many can be stored.
	MemoryInjectEnabled bool `yaml:"memory_inject_enabled"`
	// MemoryMaxEntries caps stored entries per scope. Beyond it new writes are
	// refused, so the store stays small and exact.
	MemoryMaxEntries int `yaml:"memory_max_entries"`
	// DeleteRetentionDays is how long a deleted memory or skill stays listed
	// as "已删除" before it is really thrown away. One window for both: a
	// deletion is a deletion, whoever made it.
	DeleteRetentionDays int `yaml:"delete_retention_days"`
}

// ShellEnvConfig controls whether agent processes inherit the variables the
// user exports from their shell startup files (.bashrc / .zshrc / .profile).
//
// Off by default, and deliberately so: capturing that environment runs the
// user's startup files and hands the agent everything they export (proxy
// settings, unrelated credentials, LD_PRELOAD). Users who keep their agent
// credentials there have to opt in.
type ShellEnvConfig struct {
	// Inherit adds the shell's exports to the agent process environment when
	// the variable is missing from ClawBench's own environment. Existing
	// entries always win, and the shell is queried at most once every few
	// minutes (see platform.LoginShellEnv).
	Inherit bool `yaml:"inherit"`
}

// UsageMeterConfig is the single global usage budget rule.
//
// Deliberately ONE rule, not a list: the header shows exactly one capsule, and
// the notification has to name which rule fired. A user who wants both a
// short-horizon and a long-horizon budget has to pick one. Widening this to a
// list later is a backward-compatible YAML change (an old single object reads
// as a one-element list).
//
// The rule is opt-in via Enabled. Every field below it is optional: the meter
// reports whatever it can, and only a rule with nothing at all is silent.
// (Quota used to double as the on/off switch, which made "I want to see my
// spend since this date" impossible without inventing a budget.)
type UsageMeterConfig struct {
	// Enabled turns the meter on. It is the ONLY switch: a rule with an anchor
	// but no quota is meaningful ("how much have I used since then"), so the
	// absence of a quota can no longer stand for "off".
	//
	// Existing installs have no such key. ApplyDefaults treats a missing key
	// with a configured rule as enabled, so upgrading does not silently turn
	// anyone's meter off.
	Enabled bool `yaml:"enabled"`
	// AnchorDate is the cycle start, in the SERVER's local timezone (same
	// convention as cron expressions). Two shapes are accepted:
	//
	//   "YYYY-MM-DD"           → 00:00:00 on that day
	//   "YYYY-MM-DDTHH:MM[:SS]" → that exact wall-clock instant
	//
	// The date-only form is what every pre-existing install holds and keeps its
	// original meaning, so no migration is needed. Use
	// ParseUsageMeterAnchor/FormatUsageMeterAnchor rather than parsing this
	// string directly — they are the single definition of the accepted shapes.
	//
	// Empty means "since the beginning of the ledger": the meter then reports a
	// single running total with no cycle boundary and no rollover.
	AnchorDate string `yaml:"anchor_date"`
	// CycleMode selects how cycles roll: a fixed number of days, or the
	// calendar month. Empty means "fixed" (every install written before this
	// field existed), so no migration is needed.
	//
	// The two modes answer different questions. "Fixed" keeps every cycle the
	// same length, which is what a rolling 30-day budget means. "Monthly" makes
	// the cycle end at the same wall-clock instant each month, so the budget
	// lines up with a calendar month (and with monthly billing), at the price
	// of cycles that are 28-31 days long.
	CycleMode string `yaml:"cycle_mode"`
	// PeriodDays is the cycle length in days, used by CycleMode "fixed" only.
	// Cycle boundaries are computed as fixed 24h spans from the anchor rather
	// than calendar-date differences, so the cycle length stays constant across
	// DST transitions.
	//
	// 0 means "no cycle": the window runs from the anchor to now and never
	// rolls over. That is the honest reading of "the user never configured a
	// period" — inventing 30 days would silently reset their total every month.
	PeriodDays int `yaml:"period_days"`
	// Metric selects what is counted: "tokens" | "credit" | "cost".
	Metric string `yaml:"metric"`
	// AgentIDs limits what the meter counts. Empty means every agent (the
	// historical behavior).
	//
	// A quota is ONE shared budget, so this narrows the monitored set rather
	// than giving each agent its own budget: the capsule, the popover and the
	// over-plan notifications all report these agents against the same quota.
	AgentIDs []string `yaml:"agent_ids,omitempty"`
	// Quota is the budget for one full cycle, in the metric's own unit
	// (tokens / credit / USD). 0 means "no budget": the meter still reports the
	// running total, it just has no baseline, no remaining amount and no
	// exhaustion projection.
	Quota float64 `yaml:"quota"`

	// NotifiedCycleStart is the cycle start (RFC3339) the last notification
	// belonged to. A new cycle start means the cycle rolled over, which
	// re-arms notification without any cleanup task.
	NotifiedCycleStart string `yaml:"notified_cycle_start"`
	// NotifiedStage records how far notification has progressed within the
	// current cycle: "" → "over" → "full". Monotonic; never goes backwards.
	//
	// Both fields are internal state, not user settings: they are hidden from
	// the settings page and never accepted from PATCH /api/config (see
	// PatchableConfigPaths). They are written by the service layer under
	// configMutex.
	NotifiedStage string `yaml:"notified_stage"`
}

// ForgeConfig holds the GitHub/GitLab integration settings.
//
// Credentials are scoped per (platform, host): a single global GitLab token
// would be sent to every self-hosted instance a user binds, so each host gets
// its own token. Notification toggles are global and default to enabled (set in
// ApplyDefaults — Go's bool zero value would otherwise disable everything).
type ForgeConfig struct {
	// Enabled is the master switch for the whole integration. Off means: no
	// polling, no event notifications, no dock entry, and every project's
	// repository binding has been cleared (turning it off deletes them — see
	// service.ClearAllProjectForges). Defaults to TRUE via ApplyDefaults'
	// presence check, so an install that has never written the key keeps the
	// integration it already had.
	//
	// This is a SERVER-side switch, unlike most UI preferences: "stop talking to
	// GitHub" is about the credentials and the outbound traffic, which live on
	// the server, so every client of one server must agree. A per-device flag
	// would leave one client polling after another had "disabled" it.
	Enabled bool `yaml:"enabled"`
	// Credentials maps a host (e.g. "github.com", "git.acme.internal:8443") to
	// its token. Hosts are stored lowercased.
	Credentials map[string]string `yaml:"credentials"`
	// Schemes maps a host to the API scheme ("http" or "https") it is served
	// over, as observed when the user configured that host's credential.
	//
	// It exists because a host alone cannot answer the question for a self-hosted
	// instance: a git remote of "git@gitlab.internal:team/repo.git" carries no
	// scheme, so an http-only instance would otherwise be probed over https and
	// fail with an opaque TLS error. The credential form is where the user names
	// the instance explicitly, so it is where the scheme is learned.
	//
	// A host with no entry is unknown, not https — the resolver decides the
	// fallback, so that a later https hint is not silently masked by a default
	// written here.
	Schemes map[string]string `yaml:"schemes"`
	// Platforms maps a host to the platform it runs ("github", "gitlab",
	// "gitea"), as named by the user when they configured that host.
	//
	// It exists because a host cannot always answer the question: a Gitea or
	// Forgejo instance is self-hosted and looks exactly like a self-hosted
	// GitLab, and a GitHub Enterprise host looks like one too. The fallback
	// (forge.PlatformForHost) treats everything but github.com as GitLab, which
	// is right for the common case and wrong for those two.
	//
	// A host with no entry is unknown, not GitLab — the resolver decides the
	// fallback, mirroring Schemes above.
	Platforms map[string]string `yaml:"platforms"`
	// InsecureTLS allows skipping TLS verification for self-hosted instances
	// with self-signed certificates. Off by default; enabling it logs a warning.
	InsecureTLS bool `yaml:"insecure_tls"`
	// Notify controls which event kinds push a notification. All default true.
	Notify ForgeNotifyConfig `yaml:"notify"`
	// PauseEventTasks is the global kill-switch for event-triggered AI tasks.
	// When true, forge events still notify and count as unread, but no task is
	// fired. Off by default.
	PauseEventTasks bool `yaml:"pause_event_tasks"`
	// AllowSelfAuthoredEvents lets an event authored by the credential's own
	// account fire a task, instead of being suppressed as self-authored.
	//
	// Off by default, and deliberately hostile to being turned on: the
	// suppression exists to stop a write the AI itself performed from
	// re-triggering the same AI, indefinitely. Turning it on is legitimate when
	// the user is the one creating issues under that same account and wants
	// their own actions to drive automation — the loop risk is real but it is
	// theirs to accept. See ForgeTaskTrigger.isSelfAuthored.
	AllowSelfAuthoredEvents bool `yaml:"allow_self_authored_events"`
}

// ForgeNotifyConfig selects which forge events push a notification. Each flag
// is independent; the unread badge is NOT gated by these (it tracks changes,
// not notifications).
type ForgeNotifyConfig struct {
	Opened    bool `yaml:"opened"`
	Closed    bool `yaml:"closed"`
	Merged    bool `yaml:"merged"`
	Reopened  bool `yaml:"reopened"`
	Commented bool `yaml:"commented"`
	Pipeline  bool `yaml:"pipeline"`
}

// TasksConfig is the scheduled-task master switch.
//
// Server-side like Forge.Enabled and Mail.Enabled, for the same reason: what is
// being turned off is the cron scheduler and the running executions, which live
// on the server. A per-device flag would leave one client's tasks firing after
// another device had "disabled" them.
//
// Off means: no cron firing, no event/mail-triggered run, no manual run, and
// every running execution is cancelled. Existing tasks, their configuration and
// their execution history are kept — turning the switch back on resumes the
// schedules from that moment and deliberately does NOT replay runs missed while
// it was off.
type TasksConfig struct {
	// Enabled defaults to TRUE via ApplyDefaults' presence check: scheduled
	// tasks are an existing feature, so an install that never wrote the key must
	// keep them.
	Enabled bool `yaml:"enabled"`

	// RetentionEnabled turns the automatic purge of old execution rows on.
	// Default OFF: deleting history is irreversible, so it is an explicit
	// opt-in (the same reasoning as upload.retention_enabled).
	RetentionEnabled bool `yaml:"retention_enabled"`
	// RetentionDays is how old an execution row must be to be purged. Defaults
	// to 30 even while disabled so flipping the switch has an immediate effect.
	RetentionDays int `yaml:"retention_days"`

	// NotifyOnSuccess / NotifyOnFailure gate the notification-center row and
	// the push/IM delivery for finished runs. Both default ON; the in-app task
	// history (task_executions) is never affected.
	NotifyOnSuccess bool `yaml:"notify_on_success"`
	NotifyOnFailure bool `yaml:"notify_on_failure"`

	// Timezone is the IANA zone cron expressions are interpreted in. Empty
	// means the server's local zone. Invalid values are rejected by PATCH and
	// ignored (with a warning) on load.
	Timezone string `yaml:"timezone"`
}

// ShareConfig is the share-link master switch.
//
// Server-side because the links themselves are server-issued capability URLs:
// turning sharing off has to revoke them everywhere, which one browser cannot
// do for another.
//
// Off means: every file/session share row is deleted and every meeting record's
// public flag is cleared (old links 404 immediately), and creating a new share
// is refused. Turning the switch back on does NOT restore revoked links — they
// must be created again, which is the only honest reading of "revoke".
type ShareConfig struct {
	// Enabled defaults to TRUE via ApplyDefaults' presence check: sharing is an
	// existing feature, so an install that never wrote the key must keep it.
	Enabled bool `yaml:"enabled"`

	// AllowFiles / AllowSessions / AllowMeetings are per-kind creation rules.
	// They default ON and only gate NEW links; existing links are governed by
	// Enabled and the expiry below.
	AllowFiles    bool `yaml:"allow_files"`
	AllowSessions bool `yaml:"allow_sessions"`
	AllowMeetings bool `yaml:"allow_meetings"`

	// AllowDownload gates the raw download endpoint of a file/folder share.
	// Preview (the JSON content endpoint) is unaffected.
	AllowDownload bool `yaml:"allow_download"`

	// LinkTTLDays is how long a newly created link stays valid. 0 means
	// permanent. Stored per link at creation time, so changing it never
	// retroactively expires (or extends) links that already exist.
	LinkTTLDays int `yaml:"link_ttl_days"`

	// ShowProjectName includes the source project's name in the public share
	// page (link previews and the injected discovery block).
	ShowProjectName bool `yaml:"show_project_name"`
}

// WebDAVConfig is the WebDAV share: one server-side directory, mounted by an
// external file manager (Finder, Explorer, a phone app) as a network drive.
//
// The one thing that stays CLOSED is what gets served: an install that never
// wrote this section must serve nothing at all. Empty Root means "not
// configured", not "the filesystem root", so enabling the feature cannot by
// itself publish the filesystem.
type WebDAVConfig struct {
	// Enabled is the feature switch. Defaults to FALSE — see the note above.
	Enabled bool `yaml:"enabled"`

	// Root is the absolute path of the directory being shared. Empty = nothing
	// is served even when Enabled is true, so enabling the feature cannot by
	// itself publish the filesystem.
	Root string `yaml:"root"`

	// Password authenticates the WebDAV client. This is deliberately NOT the
	// app's login password: the app has no username at all, and its credential
	// lives only in memory (see model.PasswordHash), so a restarted server
	// would silently start rejecting a mount that had been working.
	//
	// Stored in cleartext in config.yaml (mode 0600) because WebDAV
	// Digest-free Basic auth needs the value itself — a hash cannot be sent to
	// the client. An empty password means every request is refused.
	//
	// There is no Username field: the username is always
	// DefaultWebDAVUsername (see internal/plugin/webdav).
	Password string `yaml:"password"`

	// PasswordAuto records that Password was generated by the server rather than
	// typed by the user. It exists so the settings page can show the value
	// instead of hiding it behind a "password" input: a generated secret nobody
	// can read is a secret nobody can use, and the mount dialog needs the exact
	// string. Cleared the moment the user sets their own password.
	PasswordAuto bool `yaml:"password_auto"`

	// ReadOnly refuses every mutating verb (PUT, DELETE, MKCOL, MOVE, COPY,
	// PROPPATCH). Defaults to FALSE: a mounted drive that silently refuses to
	// create or rename files reads as broken, not as a safety default. An
	// install that wants a read-only share opts in explicitly.
	ReadOnly bool `yaml:"read_only"`

	// Hide is a list of path-component names never listed and never served at
	// any depth: secrets and dependency dumps that sit inside a shared project
	// but must not travel with it.
	Hide []string `yaml:"hide"`
}

// DefaultWebDAVHide is the built-in hide list. It matches by path component at
// any depth, so sharing a project does not publish its .env, its keys, or a
// node_modules dump.
var DefaultWebDAVHide = []string{".git", "node_modules", ".env", ".ssh", "config"}

// DefaultWebDAVUsername is the WebDAV username. It is the application's own
// name, not the OS user: the mount dialog is filled in by a human, and
// "clawbench" is the one string that is the same on every install. It is fixed
// — config.yaml cannot override it.
const DefaultWebDAVUsername = "clawbench"

// FeaturePolicyConfig mirrors the sub-switches of the tasks and share features
// that default to true. See FeaturePolicy.
type FeaturePolicyConfig struct {
	TasksNotifyOnSuccess bool
	TasksNotifyOnFailure bool
	ShareAllowFiles      bool
	ShareAllowSessions   bool
	ShareAllowMeetings   bool
	ShareAllowDownload   bool
	ShareShowProjectName bool
}

// GitHistoryConfig holds the Git history page's server-side tuning.
type GitHistoryConfig struct {
	// PageSize is how many commits one history request returns. Defaults to 30
	// (the value that used to be hard-coded in the handler).
	PageSize int `yaml:"page_size"`
}

// MailConfig holds the built-in mail client's server-side settings: the master
// switch plus the sync tuning the background worker obeys.
//
// Everything here is SERVER-side, like Forge.Enabled: the thing being turned off
// or slowed down is the background IMAP polling and the email-triggered tasks
// that ride on it, and those live on the server. A per-device flag would leave
// one client's server syncing after another device had "disabled" mail.
//
// Off means: no background sync, no email-triggered task firing, no dock entry
// and no unread polling. It does NOT delete the configured accounts — turning
// the switch back on resumes exactly where it left off.
type MailConfig struct {
	// Enabled defaults to TRUE via ApplyDefaults' presence check: mail is an
	// existing feature, so an install that never wrote the key must keep it.
	Enabled bool `yaml:"enabled"`

	// Notify controls the "new mail" notification (notification center + OS/IM
	// push). Defaults to TRUE for the same bool zero-value reason as Enabled,
	// and it is deliberately separate from Enabled: turning the mailbox off
	// stops syncing entirely, while this only silences the alert — new mail is
	// still fetched and the unread badge still counts it.
	Notify bool `yaml:"notify"`

	// SyncIntervalMinutes is how often the background worker polls every
	// enabled account. Server-side because the polling is: a per-device value
	// would mean one client's server hammering IMAP on another device's behalf.
	//
	// 3 by default. There is deliberately no "0 = never sync" value — that is
	// what Enabled is for, and two ways to stop syncing would leave users
	// guessing which one is in effect.
	SyncIntervalMinutes int `yaml:"sync_interval_minutes"`

	// SyncWindow is how many of the newest messages each folder keeps cached.
	// This is the number the user actually feels: it decides how far back the
	// list can be read without another IMAP round trip, and how much mail the
	// local database holds per folder.
	//
	// 100 by default; older pages are still fetched on demand when the user
	// scrolls past the window.
	SyncWindow int `yaml:"sync_window"`

	// BodyPrefetch is how many of the newest messages have their body decoded
	// during a sync. It is what gives the list its preview lines and makes the
	// first click instant, at the cost of downloading those bodies before they
	// are opened.
	//
	// 0 means "do not prefetch at all" — bodies are then fetched only when the
	// message is opened, which is the traffic-saving choice for a metered
	// connection.
	BodyPrefetch int `yaml:"body_prefetch"`
}

// AppearanceConfig holds the custom-wallpaper *resources* the server owns.
//
// Which wallpaper a device displays is NOT here: the source, the on/off switch
// and the selected gallery image are per-device choices kept in the browser
// (localStorage), alongside panel translucency / blur / edge-fade / wave speed.
// Two devices on one server can therefore show different wallpapers.
//
// What remains server-side is what a browser cannot own: the uploaded gallery
// files on disk and the fetched Bing daily image, both of which are shared.
type AppearanceConfig struct {
	Local LocalWallpaperConfig `yaml:"local"`
	Bing  BingWallpaperConfig  `yaml:"bing"`
}

// LocalWallpaperConfig holds the user-uploaded wallpaper gallery.
type LocalWallpaperConfig struct {
	Items []LocalWallpaperItem `yaml:"items"` // Gallery contents, in upload order
}

// LocalWallpaperItem describes one uploaded gallery image. File is a bare name
// resolved inside <DataDir>/theme/local; Name preserves the original upload
// file name for display only.
type LocalWallpaperItem struct {
	File       string `yaml:"file"`
	Name       string `yaml:"name"`
	UploadedAt int64  `yaml:"uploaded_at"` // Unix seconds
	Size       int64  `yaml:"size"`        // Bytes on disk
}

// BingWallpaperConfig holds the Bing daily wallpaper cache. Every field is
// server-owned (written by the fetch worker), because File is joined onto
// <DataDir>/theme/bing when served. The worker fetches once a day
// unconditionally — there is no enable switch — and a failed fetch keeps the
// previous File so the last good image keeps serving.
type BingWallpaperConfig struct {
	LastSuccessDate string `yaml:"last_success_date"` // yyyymmdd of the last successful fetch; prevents refetching the same day
	File            string `yaml:"file"`              // Bare cached file name, e.g. "bing-20260910.jpg"
	Copyright       string `yaml:"copyright"`         // Photographer credit, shown in the settings panel only
	Title           string `yaml:"title"`
	LastError       string `yaml:"last_error"`      // "" when healthy; a failed fetch keeps File so the last good image still serves
	LastAttemptAt   int64  `yaml:"last_attempt_at"` // Unix seconds of the last fetch attempt
}

// STTConfig holds configuration for speech-to-text (voice input).
//
// Credentials and engine-specific knobs live in PER-ENGINE sub-sections, not in
// shared top-level fields. Sharing them means switching the engine overwrites
// the previous engine's key, endpoint and options: point the recogniser at
// Doubao once and the self-hosted Whisper endpoint you had configured is gone
// when you switch back. Only the things that are genuinely one choice for the
// user — which engine, the recording shortcut, microphone processing, the voice
// gate and free-dialog behavior — stay at this level.
type STTConfig struct {
	Provider    string           `yaml:"provider"` // "vllm" (default), "doubao" (Volcano Engine Seed-ASR), "alibaba" (Model Studio / DashScope) or "tencent" (Tencent Cloud ASR)
	VLLM        STTEngineConfig  `yaml:"vllm"`
	Doubao      STTDoubaoConfig  `yaml:"doubao"`
	Alibaba     STTAlibabaConfig `yaml:"alibaba"`
	Tencent     STTTencentConfig `yaml:"tencent"`
	ShortcutKey string           `yaml:"shortcut_key"` // Recording shortcut (default: "F9")

	// Microphone preprocessing. Applied where the microphone is opened, so the
	// echo/noise/gain trio also reaches a meeting audience; the band filter is
	// applied on the recogniser side only (see web/src/utils/audioTuning.ts).
	MicEchoCancel    bool `yaml:"mic_echo_cancel"`    // Browser echo cancellation (default: true)
	MicNoiseSuppress bool `yaml:"mic_noise_suppress"` // Browser noise suppression (default: true)
	MicAutoGain      bool `yaml:"mic_auto_gain"`      // Browser automatic gain control (default: true)
	MicBandFilter    bool `yaml:"mic_band_filter"`    // Cut sub-100Hz rumble and above-8kHz hiss before recognition (default: true)

	// Voice gate. Audio that carries no speech is not sent to the engine at all,
	// which saves recognition cost and stops the model from inventing words out
	// of room tone.
	VoiceGate            bool   `yaml:"voice_gate"`             // Skip silent audio (default: true)
	VoiceGateSensitivity string `yaml:"voice_gate_sensitivity"` // conservative | standard | aggressive (default: standard)

	// Free-dialog mode: keep the microphone open, send on a trigger word or a
	// long pause, and resume listening once the reply has been read out.
	TriggerWords       string `yaml:"trigger_words"`        // Comma-separated send words (default: 发送,好了,就这样)
	SilenceSendSeconds int    `yaml:"silence_send_seconds"` // Pause that also sends, 0 = never (default: 3)
	IdleExitSeconds    int    `yaml:"idle_exit_seconds"`    // Leave the mode after this long with no recognized words, 0 = never (default: 60)
	BargeIn            string `yaml:"barge_in"`             // off | any | keyword (default: any)
	BargeInWords       string `yaml:"barge_in_words"`       // Comma-separated interrupt words (default: 等等,停一下)

	// Recognition enhancement, shared by every engine that supports it. The
	// engine decides how to deliver it (inline words, a pre-built table, a
	// prompt); the user only picks where the content comes from.
	HotwordMode string `yaml:"hotword_mode"` // off | auto | manual (default: off)
	Hotwords    string `yaml:"hotwords"`     // manual list, comma/newline separated
	ContextMode string `yaml:"context_mode"` // off | auto | manual (default: off)
	ContextText string `yaml:"context_text"` // manual context
}

// STTEngineConfig is the OpenAI-compatible (vLLM Whisper, or any server that
// speaks /v1/audio/transcriptions) engine's own configuration.
type STTEngineConfig struct {
	BaseURL string `yaml:"base_url"` // OpenAI-compatible base URL (default: "http://localhost:8000/v1")
	APIKey  string `yaml:"api_key"`  // Bearer token (may be empty for a local server)
	Model   string `yaml:"model"`    // Recognition model (default: "openai/whisper-large-v3")
	// Language is passed to the engine per request. Empty means "let the server
	// decide", which is what a multilingual Whisper deployment usually wants.
	Language string `yaml:"language"` // default "zh"
	// This engine cannot decode live PCM, so it has no streaming switch: the
	// dictation path always uploads one finished recording. Chunking below is
	// only for the server-side chunker that continuous-conversation mode uses.
	ChunkMs int `yaml:"chunk_ms"` // Streaming slice interval in ms (default: 1000)
	// FinalRecheck re-transcribes the whole recording once the client sends
	// "end", replacing the text it accumulated from the chunks. It is the only
	// way a buffered engine's final answer can span chunk boundaries, but it
	// costs a second pass over the entire clip, so it is off by default and the
	// client keeps what the chunks produced.
	FinalRecheck bool `yaml:"final_recheck"` // Re-transcribe everything at the end (default: false)
}

// STTDoubaoConfig is the Volcano Engine (豆包 Seed-ASR) engine's own config.
//
// Auth is not a bearer token: the key goes in X-Api-Key together with the
// purchased resource id. Language is auto-detected, so there is no language
// field here.
type STTDoubaoConfig struct {
	APIKey     string `yaml:"api_key"`     // Console-issued key
	ResourceID string `yaml:"resource_id"` // Purchased resource (default: "volc.seedasr.sauc.duration")
	// Recognition options.
	EnableITN       bool   `yaml:"enable_itn"`        // Normalize numbers/dates to written form (default: true)
	EnablePunc      bool   `yaml:"enable_punc"`       // Add punctuation (default: true)
	EnableDDC       bool   `yaml:"enable_ddc"`        // Semantic smoothing: drop filler words and repeats (default: false)
	OutputZHVariant string `yaml:"output_zh_variant"` // "" | traditional | tw | hk (default: "")
	EndWindowSize   int    `yaml:"end_window_size"`   // Streaming VAD silence threshold in ms (default: 800)
	// Streaming is the client-facing switch; this engine streams natively.
	Streaming bool `yaml:"streaming"` // true=streaming incremental, false=non-streaming full (default: false)
}

// STTAlibabaConfig is the Alibaba Cloud Model Studio engine's own config.
//
// Two APIs sit behind one key: whole-file transcription uses the file model
// (a Qwen-ASR model), while live streaming uses a Paraformer real-time model
// that the user picks here.
type STTAlibabaConfig struct {
	APIKey  string `yaml:"api_key"`  // DashScope key
	BaseURL string `yaml:"base_url"` // default "https://dashscope.aliyuncs.com" (intl: dashscope-intl.aliyuncs.com)
	Model   string `yaml:"model"`    // real-time model (default: "paraformer-realtime-v2")
	// FileModel transcribes a whole upload (default: "qwen-audio-3.1-asr-flash").
	// It is separate from Model because the real-time and file families are not
	// interchangeable, and because free quota is granted per model id: the
	// default is the one the console gives free seconds to, while
	// qwen3-asr-flash is metered on a fresh account.
	FileModel string `yaml:"file_model"`
	// Language is a hint; empty means "detect it".
	Language string `yaml:"language"` // default "zh"
	// Recognition options.
	EnableITN     bool `yaml:"enable_itn"`      // Normalize numbers/dates to written form (default: true)
	EnablePunc    bool `yaml:"enable_punc"`     // Add punctuation (default: true)
	EnableDDC     bool `yaml:"enable_ddc"`      // Semantic smoothing (default: false)
	EndWindowSize int  `yaml:"end_window_size"` // Streaming VAD silence threshold in ms (default: 800)
	// Streaming is the client-facing switch; this engine streams natively.
	Streaming bool `yaml:"streaming"` // true=streaming incremental, false=non-streaming full (default: false)
	// HotwordTableID is a hotword vocabulary id from the console. This engine
	// takes hotwords only by table id.
	HotwordTableID string `yaml:"hotword_table_id"`
}

// STTTencentConfig is the Tencent Cloud (腾讯云语音识别) engine's own config.
//
// Auth is a SecretId/SecretKey pair, and the realtime API additionally needs
// the numeric account AppID in its URL path. The engine model name carries the
// language (16k_zh, 16k_en, 16k_zh_dialect, …), so there is no language field.
type STTTencentConfig struct {
	SecretID  string `yaml:"secret_id"`  // API key SecretId
	SecretKey string `yaml:"secret_key"` // API key SecretKey
	AppID     string `yaml:"app_id"`     // Numeric account AppID (realtime only)
	Model     string `yaml:"model"`      // engine model type (default: "16k_zh")
	// Recognition options.
	EnableITN     bool `yaml:"enable_itn"`      // convert_num_mode: Arabic numerals (default: true)
	EnableDDC     bool `yaml:"enable_ddc"`      // filter_modal: drop filler words (default: false)
	EndWindowSize int  `yaml:"end_window_size"` // vad_silence_time in ms, 500–2000 (default: 1000)
	// Streaming defaults to ON: realtime has no 60-second ceiling and shows
	// text while the user is still speaking. Turning it off works too — the
	// browser converts its recording to WAV for the whole-file API, which
	// rejects the WebM container the recorder would otherwise produce.
	// HotwordTableID is a hotword vocabulary id from the console; this engine
	// takes hotwords only by table id.
	Streaming      bool   `yaml:"streaming"` // true=streaming incremental (default: true)
	HotwordTableID string `yaml:"hotword_table_id"`
}

// FileSearchConfig holds configuration for the file search feature.
type FileSearchConfig struct {
	DisplayLimit int `yaml:"display_limit"` // Max search results to display (default: 100); request limit is display_limit+1 to detect truncation
}

// TerminalConfig holds configuration for the interactive web terminal.
type TerminalConfig struct {
	Enabled      bool   `yaml:"enabled"`        // Enable interactive terminal (default: true)
	IdleTimeout  string `yaml:"idle_timeout"`   // Close PTY after no WS connections for this duration (default: "0" = never timeout)
	BufferLines  int    `yaml:"buffer_lines"`   // Replay buffer line count (default: 2000)
	MaxLineBytes int    `yaml:"max_line_bytes"` // Per-line byte cap to prevent memory bloat (default: 65536 = 64KB)
	MaxBufferMB  int    `yaml:"max_buffer_mb"`  // Total buffer memory cap in MB (default: 4)
	MaxSessions  int    `yaml:"max_sessions"`   // Max concurrent terminal sessions (default: 10)
}

// DingTalkConfig holds configuration for DingTalk enterprise bot push notifications.
//
// There is no Enabled field: the channel is on when push_mode == "dingtalk".
// It used to be a bool synced from push_mode on every load, which meant a
// hand-written or PATCHed value was silently reverted at the next start.
type DingTalkConfig struct {
	AppKey    string   `yaml:"app_key"`    // Enterprise app AppKey (ClientID)
	AppSecret string   `yaml:"app_secret"` // Enterprise app AppSecret (ClientSecret)
	AgentID   int64    `yaml:"agent_id"`   // Enterprise application agent_id (numeric, from DingTalk developer console)
	Users     []string `yaml:"users"`      // Static DingTalk userId list for single-chat push
}

// FeishuConfig holds configuration for Feishu (飞书) enterprise bot push notifications.
//
// No Enabled field, for the same reason as DingTalkConfig.
type FeishuConfig struct {
	AppID     string   `yaml:"app_id"`     // Enterprise app App ID (from Feishu developer console)
	AppSecret string   `yaml:"app_secret"` // Enterprise app App Secret, masked after save
	Users     []string `yaml:"users"`      // Static Feishu open_id list for single-chat push
}

// WeChatConfig holds the personal-WeChat (iLink Bot) push credentials. The
// values are produced by the QR login flow, not typed by the user.
//
// Deliberately has NO Enabled field: WeChat's gate is PushMode == "wechat" &&
// BotToken != "", so a stale token left behind by a failed re-login cannot
// silently re-enable the channel.
//
// Deliberately has NO Users list: a push needs a context_token, which the
// platform only mints when the user messages the bot, so a static subscriber
// list would be a dead field. Subscribers are discovered from inbound traffic
// (source = "stream") only.
type WeChatConfig struct {
	BotToken string `yaml:"bot_token"` // Bot token from the QR login; write-only, never returned by GET /api/config
	BotID    string `yaml:"bot_id"`    // ilink_bot_id of the logged-in bot
	BaseURL  string `yaml:"base_url"`  // Server-assigned API base URL; empty = SDK default
	UserID   string `yaml:"user_id"`   // ilink_user_id of the account that scanned
}

// WebhookConfig is the generic Webhook push channel: one HTTP request per
// notification to a user-supplied URL, for self-hosted services (ntfy, Bark,
// ServerChan, a relay, Alertmanager) that the three IM channels cannot reach.
//
// The request is a TEMPLATE, not a fixed shape: Body is the raw request body
// with {{title}} / {{body}} placeholders, so the receiver's field names, nesting
// and content type are the user's business — a JSON API, a form endpoint and a
// plain-text topic all fit without a per-service adapter.
//
// Headers are "Key: Value" lines rather than a map: the settings panel edits
// them through a single textarea. They are parsed at send time; a malformed
// line is reported in the log and skipped, never silently folded into another.
type WebhookConfig struct {
	URL            string `yaml:"url"`             // Target URL (required); supports {{title}} / {{body}}
	Method         string `yaml:"method"`          // "POST" (default), "GET", "PUT"
	Format         string `yaml:"format"`          // "json" (default), "form", "text" — decides placeholder escaping and Content-Type
	Body           string `yaml:"body"`            // Request body template; empty = a format-appropriate default
	Headers        string `yaml:"headers"`         // Extra request headers, one "Key: Value" per line; values support placeholders
	TimeoutSeconds int    `yaml:"timeout_seconds"` // Per-attempt timeout; 0 = 10s
	RetryCount     int    `yaml:"retry_count"`     // Retries after a network error or 5xx; 0 = none
}

// HelperModelConfig is 通用辅助模型 — the model every "little job" falls back to.
//
// It used to be called ai_summary (「摘要模型」) and was read by the TTS
// summarizer and next-step recommendation only. It now backs every scene (titles,
// suggestions, translations, meeting minutes, voice enhancement…), each of which
// may name its own model; whatever a scene does not name, this one answers.
type HelperModelConfig struct {
	// ProviderID binds the summary model to a providers row. This is the only
	// supported way to configure it: the endpoint, key and wire format all come
	// from that row, so rotating a key happens once for every feature that uses
	// the shared model. Nil = not configured.
	ProviderID *int64 `yaml:"provider_id,omitempty"`
	Model      string `yaml:"model"` // Model name (empty = backend default)

	// Tasks is 每个场景各自用哪个模型, keyed by task id (see summary_task.go).
	//
	// 放在这里而不是另起一个顶层的块：这些是「通用辅助模型的例外」，读配置的
	// 时候一眼能看出它们在谁下面。没写的场景就用上面那两行（通用辅助模型）。
	Tasks map[SummaryTask]SummaryTaskConfig `yaml:"tasks,omitempty"`
}

// SummarizeConfig holds configuration for voice/TTS reading summaries.
// It only selects the summary type; the detailed model/API configuration
// lives in HelperModelConfig (shared with next-step recommendation).
type SummarizeConfig struct {
	TTSBackend string `yaml:"tts_backend"` // Voice/TTS summarization type: "" (disabled), "simple" (extract conclusion), "api" (LLM via HelperModelConfig), "auto" (route by content)
	// AutoJunkRatio is the stripped-rune ratio at/above which the "auto"
	// backend routes a message to the LLM instead of speaking the cleaned text.
	// See internal/summarize.AutoJunkRatio. Default 0.5.
	AutoJunkRatio float64 `yaml:"auto_junk_ratio"`
}

// Meeting minutes output limits. Exported so the settings PATCH validator and
// the frontend's number field agree on the same range.
const (
	// DefaultMeetingMinutesMaxTokens is the "auto" sentinel: 0 means the budget
	// follows the summary model's published output limit (see
	// summarize.OutputBudgetForModel) instead of a fixed number. A fixed default
	// starved reasoning models — they spend the budget thinking and answer with
	// an empty response, which fails minutes generation outright.
	DefaultMeetingMinutesMaxTokens = 0
	// MinMeetingMinutesMaxTokens is the smallest MANUAL value. 0 itself is the
	// auto sentinel and is always allowed.
	MinMeetingMinutesMaxTokens = 1000
	MaxMeetingMinutesMaxTokens = 8000
)

// MeetingConfig holds the defaults and output limits for AI meeting notes.
//
// It deliberately has NO model or endpoint fields: meeting minutes reuse the
// shared HelperModelConfig, so rotating a provider key happens once for every
// feature that summarizes text. Adding a meeting-specific model here would
// create a second source of truth for the same credential.
type MeetingConfig struct {
	// AutoMinutes asks the publisher's client to generate minutes when the
	// meeting ends. The trigger is client-side (the server only archives the
	// meeting); this switch is read by the client, not by a server job.
	AutoMinutes bool `yaml:"auto_minutes"`
	// Proofread produces a corrected transcript before the minutes. Turning it
	// off saves one model pass per meeting; the minutes then use the raw
	// transcript. Existing proofread artifacts are still preferred when present.
	Proofread bool `yaml:"proofread"`
	// Language is the minutes output language: "" follows the transcript,
	// "zh" forces Simplified Chinese, "en" forces English. It does not affect
	// the transcript itself (that is each engine's own language setting).
	Language string `yaml:"language"`
	// FileExcerpts sends short excerpts of the files opened during the meeting
	// to the minutes model. This is the only setting that sends project file
	// CONTENT off the machine; the file timeline itself is still included when
	// it is off.
	FileExcerpts bool `yaml:"file_excerpts"`
	// MinutesMaxTokens caps the final minutes output. 0 means auto: the budget
	// follows the summary model's published output limit. A positive value is a
	// manual cap (still clamped to that limit, since asking for more than a
	// model supports is an API error). It is a cap rather than a target.
	MinutesMaxTokens int `yaml:"minutes_max_tokens"`
	// AgentMinutes runs the minutes and the proofreading on the built-in agent
	// instead of the shared summary model.
	//
	// The difference is not the model — it is the TOOLS. The summary path can
	// only see the text it is handed; the built-in agent can open files in the
	// project, read the previous meeting's minutes, and look up how a term is
	// actually spelled in the code. That is what makes a meeting about
	// "the config loader" produce minutes that name the real file.
	//
	// Off by default: it needs the built-in agent to have a provider bound, and
	// it costs tool calls on top of the model calls.
	AgentMinutes bool `yaml:"agent_minutes"`
	// AgentMinutesMaxRounds bounds the agent's model round-trips per artifact.
	// 0 means unlimited (the run is still bounded by its own timeout).
	AgentMinutesMaxRounds int `yaml:"agent_minutes_max_rounds"`
	// AttendeeName is 参会称呼: how a MEETING shows the user — the host row in
	// the audience's member list, the speaker labels in the transcript and the
	// archived chat. Deliberately separate from User.Nickname, which is an
	// addressable routing target inside a group chat (it must not collide with
	// an agent name, it cannot carry commas or angle brackets); none of those
	// constraints make sense for a name someone only reads on screen.
	// Empty means "not configured"; the fallback is applied where it is USED,
	// never stored.
	AttendeeName string `yaml:"attendee_name"`
}

// RAGConfig holds configuration for the RAG history memory system.
// FTS (full-text search) is always enabled. VectorEnabled controls vector embedding only.
type RAGConfig struct {
	VectorEnabled  bool   `yaml:"vector_enabled"`   // Enable vector embedding (default: true). FTS is always on.
	BaseURL        string `yaml:"base_url"`         // OpenAI-compatible API base URL (default: "http://localhost:11434")
	Model          string `yaml:"model"`            // Embedding model name (default: "bge-m3")
	APIKey         string `yaml:"api_key"`          // API key for the embedding service (optional, for cloud providers)
	ChunkSize      int    `yaml:"chunk_size"`       // Chunk size in tokens (default: 512)
	ChunkOverlap   int    `yaml:"chunk_overlap"`    // Overlap between chunks in tokens (default: 64)
	PollInterval   string `yaml:"poll_interval"`    // Indexer poll interval (default: "5s")
	BatchSize      int    `yaml:"batch_size"`       // Messages per indexer batch (default: 50)
	SearchLimit    int    `yaml:"search_limit"`     // Default search result limit (default: 100)
	SearchPoolSize int    `yaml:"search_pool_size"` // Candidates per search source before RRF fusion (default: 20)
}

// TodoConfig is the todo-module master switch.
//
// Off means: the dock tab is hidden, every /api/todos request is refused with
// 409 TodoDisabled, and the due-date reminder worker stops. Existing todos are
// kept — turning the switch back on shows them again.
type TodoConfig struct {
	Enabled bool `yaml:"enabled"` // Master switch (default: true)

	// RetentionEnabled turns the periodic purge of completed todos on.
	// Default OFF: deleting todos is irreversible, so it is an explicit
	// opt-in (the same reasoning as tasks.retention_enabled).
	RetentionEnabled bool `yaml:"retention_enabled"`
	// RetentionDays is how long a completed todo is kept before it is purged.
	// Defaults to 30 even while disabled so flipping the switch has an
	// immediate effect.
	RetentionDays int `yaml:"retention_days"`
}

// KBConfig holds configuration for the knowledge base.
//
// Embedding is not configured here: the knowledge base reuses rag.{base_url,
// model, api_key}, so there is exactly one embedding endpoint to maintain and
// one place to change the model. Chunk size/overlap are also shared with RAG.
type KBConfig struct {
	Enabled bool `yaml:"enabled"` // Master switch (default: true)
	// MaxFileMB caps the size of a file added to a collection.
	MaxFileMB int `yaml:"max_file_mb"` // default: 50
	// MaxTextMB caps the extracted text kept per document (longer text is
	// truncated and the document carries a warning).
	MaxTextMB int `yaml:"max_text_mb"` // default: 20
	// PollInterval is the indexer's fallback tick; adds and rebuilds also wake
	// it immediately.
	PollInterval string `yaml:"poll_interval"` // default: "2s"
	// EmbedBatchSize is how many chunks are sent to the embedding API per call.
	EmbedBatchSize int `yaml:"embed_batch_size"` // default: 16
}

// OpenAITTSConfig holds configuration for the OpenAI-compatible TTS engine.
//
// This engine carries its own endpoint and credential — reusing helper_model.api
// would force the speech endpoint and the summarization endpoint to be the
// same service, which they need not be.
//
// Voice is a free-text field rather than a fixed list: the built-in voices
// (alloy, ash, ballad, coral, echo, fable, onyx, nova, sage, shimmer, verse,
// marin, cedar) are a subset of what a compatible server may accept, and the
// API also supports custom voice objects referenced by id.
type OpenAITTSConfig struct {
	BaseURL    string `yaml:"base_url"`    // OpenAI-compatible base URL, e.g. "https://api.openai.com/v1" (completed to …/audio/speech)
	APIKey     string `yaml:"api_key"`     // Bearer token (may be empty for a local server)
	Model      string `yaml:"model"`       // TTS model, e.g. "gpt-4o-mini-tts"; user-supplied (no default)
	Voice      string `yaml:"voice"`       // Voice name or custom voice id, e.g. "alloy" / "voice_1234"
	StreamMode string `yaml:"stream_mode"` // "auto" (default, per-model), "sse" (force SSE), "audio" (force raw body)
}

// TTSAlibabaConfig holds configuration for Alibaba Cloud Model Studio (百炼 /
// DashScope) speech synthesis.
//
// It carries its own key and endpoint: a DashScope key is scoped to one region
// (Beijing / Singapore are different keys and hosts), and enterprise accounts
// reach the service through a workspace-specific host.
type TTSAlibabaConfig struct {
	APIKey  string `yaml:"api_key"`  // DashScope API key (sk-…)
	BaseURL string `yaml:"base_url"` // default https://dashscope.aliyuncs.com; workspace hosts go here
	Model   string `yaml:"model"`    // default cosyvoice-v3-flash
	Voice   string `yaml:"voice"`    // default longanyang; any system / cloned / designed voice
}

// TTSTencentConfig holds configuration for Tencent Cloud speech synthesis
// (TextToVoice, API 2019-08-23).
//
// The cloud API authenticates with a SecretId/SecretKey pair signed per
// request (TC3-HMAC-SHA256); there is no bearer token. VoiceType is a numeric
// catalog id — 101001 is the classic "智瑜" premium voice.
type TTSTencentConfig struct {
	SecretID  string `yaml:"secret_id"`  // Tencent Cloud SecretId
	SecretKey string `yaml:"secret_key"` // Tencent Cloud SecretKey
	VoiceType int    `yaml:"voice_type"` // voice catalog id (default 101001)
}

// TTSVolcanoConfig holds configuration for Volcano Engine (火山引擎 / 豆包)
// large-model speech synthesis over the v3 unidirectional HTTP API.
//
// Auth is a single API key from the speech console, plus the resource id that
// matches the voice type (seed-tts-2.0 for official 2.0 voices, seed-icl-2.0
// for cloned ones).
type TTSVolcanoConfig struct {
	APIKey     string `yaml:"api_key"`     // speech console API key
	ResourceID string `yaml:"resource_id"` // default seed-tts-2.0
	Voice      string `yaml:"voice"`       // speaker id, e.g. zh_female_vv_uranus_bigtts
}

// TTSMinimaxConfig holds configuration for MiniMax speech synthesis (T2A v2).
//
// GroupId is optional: older accounts (notably on the China site) require it as
// a query parameter, newer ones accept the API key alone. The China and
// international sites use different hosts and different keys.
type TTSMinimaxConfig struct {
	APIKey  string `yaml:"api_key"`  // MiniMax API key
	GroupID string `yaml:"group_id"` // optional GroupId query parameter
	BaseURL string `yaml:"base_url"` // default https://api.minimax.chat
	Model   string `yaml:"model"`    // default speech-02-hd
	Voice   string `yaml:"voice"`    // voice id, e.g. female-shaonv
}

// ConfigInstance holds the resolved configuration after ApplyDefaults.
// Set once during startup, read-only afterwards.
var ConfigInstance Config

// Global application state
var (
	BinDir           string   // Directory of the running binary
	DataDir          string   // Runtime data directory (default: ~/.clawbench; override with --data-dir)
	RootPaths        []string // Filesystem root paths (Linux/macOS: ["/"], Windows: drive list)
	SessionToken     string   // Legacy: stores the password-derived token for "has password" check; NOT used for cookie validation when CookieToken is set
	CookieToken      string   // Cryptographically random session token for cookie validation (ISS-117, ISS-131, ISS-183)
	PasswordHash     []byte   // bcrypt hash for password verification (ISS-003a)
	PasswordIsSHA256 bool     // true when config.yaml stores password as sha256:<hex>
	// PasswordIsAutoGenerated is true when Password came from the auto-password
	// file rather than from user configuration. Such a password is a runtime
	// fallback and must never be written to config.yaml: doing so would
	// "promote" it to an explicit password, and the next startup would then
	// delete the auto-password file and stop printing the password in the banner.
	PasswordIsAutoGenerated bool
	ServerPort              int // Server listen port — set once at startup before HTTP listeners start, read-only afterwards. Do NOT modify after server starts; cookie names must be stable.
	// ManagedByEmbedder is true when another program owns this process: the
	// desktop shell starts the server as a child, holds its stdin and quits it
	// by closing that pipe. Self-upgrade and restart are refused in this mode,
	// because either one replaces or relaunches the binary that ships inside
	// the shell's own install directory — the shell would then be talking to a
	// server it can no longer stop. Auth is unaffected: the random password on
	// disk stays the credential, and LAN clients keep logging in with it.
	ManagedByEmbedder bool
	SessionCookie     = "clawbench_session"
	DefaultAgentID    string // Default agent for new sessions, set from config or first agent
	// TasksEnabled / ShareEnabled mirror the two server-side master switches
	// (tasks.enabled / share.enabled). They are package globals rather than
	// direct ConfigInstance reads for the same reason as ChatAutoRenameEnabled:
	// hot-reload handlers and tests can reset ConfigInstance without silently
	// turning a feature off, and the zero value of ConfigInstance is not a
	// meaningful "off" for either switch.
	//
	// Default true so a process that never ran ApplyDefaults (tests) behaves
	// like a default install.
	TasksEnabled = true
	ShareEnabled = true
	// FeaturePolicy holds the default-ON sub-switches of the two features
	// above (task notifications, per-kind share creation, download, project
	// name). They are mirrored here for the same reason as the master
	// switches: handlers and background workers must not read a zero-valued
	// ConfigInstance and silently conclude "everything is off".
	FeaturePolicy = FeaturePolicyConfig{
		TasksNotifyOnSuccess: true,
		TasksNotifyOnFailure: true,
		ShareAllowFiles:      true,
		ShareAllowSessions:   true,
		ShareAllowMeetings:   true,
		ShareAllowDownload:   true,
		ShareShowProjectName: true,
	}
	// Language is the resolved UI language ("zh" / "en"), read by background
	// goroutines that must localize without an HTTP request in scope.
	Language string

	// Upload limits (set from config, with defaults)
	UploadMaxSizeMB int // Default: 1024
	UploadMaxFiles  int // Default: 20

	// Chat UI config (set from config, with defaults)
	ChatInitialMessages      int  // Default: 20
	ChatPageSize             int  // Default: 20
	ChatSystemPromptInterval int  // Re-inject system prompt every N assistant turns (0=never, default: 0)
	ChatRecommendEnabled     bool // 推荐回复: generate next-step recommendation after each assistant reply (default: false)
	// ChatForkContextBudget bounds the history text re-injected on fork/rewind
	// (default: DefaultForkContextBudget). Read by service.BuildForkContext.
	ChatForkContextBudget int
	// ChatAutoContinueEnabled / ChatAutoContinueMaxRetries drive the
	// abnormal-termination auto-resume. Read by internal/service at turn end.
	ChatAutoContinueEnabled    bool
	ChatAutoContinueMaxRetries int
	// ChatRestartResumeWindowMinutes bounds the age of an interrupted turn that
	// the restart-resume worker will pick up (0 = no age bound). Read by
	// internal/service at startup.
	ChatRestartResumeWindowMinutes int
	// ChatAutoRenameEnabled switches on the AI summary rename of a session at
	// the moment its local title is written. Read by internal/service.
	ChatAutoRenameEnabled bool
	// UserNickname is the human user's display name (default "User"). Read by
	// internal/service at request time so a rename takes effect without a
	// restart. Group chat uses it as the routing target; single chat uses it
	// only to address the user.
	UserNickname string
	// UserProfile is the user's free-form self-description, injected into every
	// agent system prompt (see service.BuildUserIdentitySection). Read at
	// request time for the same reason.
	UserProfile string
	// ChatGroupMaxSpeeches caps member-to-member speeches in a group before
	// the discussion is forced to stop (default 100). Read by internal/service
	// at turn time so a change takes effect without a restart.
	ChatGroupMaxSpeeches int
	// ChatRecentProjectCardsMaxCount caps the "other projects" cards in the
	// session list (default 10). Read by the overview handler at request time,
	// so a change takes effect without a restart.
	ChatRecentProjectCardsMaxCount int
	// ChatRecentProjectCardsWindowHours is how far back a project counts as
	// recently active for a collapsed card (default 24). Same hot-reload rule.
	ChatRecentProjectCardsWindowHours int
	// ChatSessionSortRecent orders never-dragged session rows by last activity
	// instead of creation time (default false). Read by internal/service at
	// query time so a change takes effect without a restart.
	ChatSessionSortRecent bool

	// Session limits (set from config, with defaults)
	SessionMaxCount int // Default: 15

	// Recent projects limits (set from config, with defaults)
	RecentProjectsMaxCount int // Default: 10

	// TTS cache limits (set from config, with defaults)
	TTSMaxCacheFiles int // Default: 100; 0 = unlimited
)

// ScopedCookieName returns a port-prefixed cookie name when running on a
// non-default port, so multiple ClawBench instances on the same hostname
// don't collide. Default port 20000 uses unprefixed names for backward
// compatibility; other ports get a "cb{port}_" prefix (e.g. "cb20300_").
func ScopedCookieName(name string) string {
	if ServerPort != 0 && ServerPort != 20000 {
		return fmt.Sprintf("cb%d_%s", ServerPort, name)
	}
	return name
}

// GenerateRandomToken creates a cryptographically random hex token of the
// specified byte length. Used for session cookie tokens to decouple them
// from password hashes. (ISS-117, ISS-131, ISS-183)
func GenerateRandomToken(byteLen int) string {
	b := make([]byte, byteLen)
	// crypto/rand.Read always fills b or returns an error; panic is appropriate
	// for a failure this fundamental (system entropy source unavailable).
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand: failed to generate random token: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// PersistCookieToken writes the cookie token to the data directory so it
// survives server restarts. The token is not secret (it's validated via
// constant-time compare), but it should not be readable by other users.
func PersistCookieToken(token string) {
	if DataDir == "" {
		return
	}
	_ = os.MkdirAll(DataDir, 0o700) // best-effort: if this fails, WriteFile will also fail
	path := filepath.Join(DataDir, "cookie-token")
	if err := os.WriteFile(path, []byte(token), 0o600); err != nil {
		// Non-fatal: cookie will simply not survive restart; user re-logs in.
		_ = err
	}
}

// LoadCookieToken reads the persisted cookie token from the data directory.
// Returns empty string if the file does not exist or cannot be read.
func LoadCookieToken() string {
	if DataDir == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(DataDir, "cookie-token"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// SplitForgeHostScheme parses a user-supplied forge host into the scheme it
// named and the normalized host key.
//
// The returned scheme is "" when the input did not name one, which callers must
// distinguish from an explicit "https": a bare host must not overwrite a scheme
// the user set earlier by typing a URL. The scheme is returned as written
// (lowercased) rather than validated here, because the resolver is the place
// that knows which schemes are usable and what to do with an unknown one.
//
// The host half is the same key NormalizeForgeHost produces, since both go
// through this function — a scheme and its host can therefore never be read from
// two different spellings of the same input.
func SplitForgeHostScheme(raw string) (scheme, host string) {
	h := strings.ToLower(strings.TrimSpace(raw))
	if h == "" {
		return "", ""
	}
	// The scheme is whatever precedes "://". Split rather than TrimPrefix so an
	// unknown scheme ("ftp://") is surfaced to the resolver instead of being
	// silently treated as absent.
	if i := strings.Index(h, "://"); i >= 0 {
		scheme = h[:i]
		h = h[i+len("://"):]
	}
	// A userinfo prefix ("git@gitlab.com") carries no scope information.
	if i := strings.LastIndex(h, "@"); i >= 0 {
		h = h[i+1:]
	}
	// Anything from the first "/" on is a path, not the host. This also drops a
	// trailing slash ("gitlab.com/" -> "gitlab.com").
	if i := strings.Index(h, "/"); i >= 0 {
		h = h[:i]
	}
	// A bracketed IPv6 literal must be handled before the port split: its own
	// colons are not a port separator, and treating them as one would truncate
	// "[::1]:8080" to "[". Everything up to "]" is the address; a numeric
	// ":port" after it is kept, anything else is a path tail and is dropped.
	if strings.HasPrefix(h, "[") {
		end := strings.Index(h, "]")
		if end < 0 {
			// Unterminated bracket: not a usable host, so fall through to the
			// generic handling rather than inventing one.
			return scheme, ""
		}
		rest := h[end+1:]
		if strings.HasPrefix(rest, ":") && isAllDigits(rest[1:]) {
			return scheme, h[:end+1] + rest
		}
		return scheme, h[:end+1]
	}
	// Keep "host:port" but drop "host:path" (an scp-like remote's tail).
	if i := strings.Index(h, ":"); i >= 0 && !isAllDigits(h[i+1:]) {
		h = h[:i]
	}
	return scheme, strings.TrimSpace(h)
}

// NormalizeForgeHost canonicalizes a forge host into the credential scope key.
//
// The key must be derived from the HOST alone, because that is what the
// binding stores and what ForgeToken looks up. A user typing "https://gitlab.com"
// or "gitlab.com/" means the same instance as "gitlab.com"; storing those as
// distinct keys would leave the real lookup empty, and an unauthenticated
// request to a private repository comes back as 404 Project Not Found — an
// error that names the wrong problem. So the scheme, credentials, any path and
// a trailing slash are all stripped here, and the result is lowercased.
//
// A port is preserved ("git.acme.internal:8443"): it is part of the instance
// identity, not decoration. The scheme is dropped rather than folded in for the
// same reason it is tracked separately: "http://h" and "https://h" are one
// repository reached two ways, not two repositories.
func NormalizeForgeHost(host string) string {
	_, h := SplitForgeHostScheme(host)
	return h
}

// isAllDigits reports whether s is a non-empty run of ASCII digits (a port).
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ForgeToken returns the token configured for a host, or "" when none is set.
// The host is normalized so any spelling of the same instance resolves.
func (c *Config) ForgeToken(host string) string {
	if c.Forge.Credentials == nil {
		return ""
	}
	return c.Forge.Credentials[NormalizeForgeHost(host)]
}

// SetForgeToken stores (or clears, when token is empty) the token for a host.
// The host is normalized to the credential scope key; an empty host is rejected
// as a no-op.
func (c *Config) SetForgeToken(host, token string) {
	host = NormalizeForgeHost(host)
	if host == "" {
		return
	}
	if c.Forge.Credentials == nil {
		c.Forge.Credentials = make(map[string]string)
	}
	if token == "" {
		delete(c.Forge.Credentials, host)
		return
	}
	c.Forge.Credentials[host] = token
}

// ForgeHasToken reports whether a token is configured for a host, without
// revealing the token itself. This is what GET /api/config exposes.
func (c *Config) ForgeHasToken(host string) bool {
	return c.ForgeToken(host) != ""
}

// ForgeScheme returns the recorded API scheme for a host, or "" when the host
// has no hint. The empty result means "unknown", not https — the resolver owns
// the fallback, so a default written here could never be distinguished from a
// user's explicit choice.
func (c *Config) ForgeScheme(host string) string {
	if c.Forge.Schemes == nil {
		return ""
	}
	return c.Forge.Schemes[NormalizeForgeHost(host)]
}

// SetForgeScheme records (or clears, when scheme is empty) the API scheme a host
// is served over.
//
// Clearing is the default outcome for an empty scheme rather than storing "": a
// bare host must not overwrite a hint the user set earlier by typing a URL. The
// value is stored as given — validation belongs to the resolver, which is the
// only place that knows which schemes are usable.
func (c *Config) SetForgeScheme(host, scheme string) {
	host = NormalizeForgeHost(host)
	if host == "" {
		return
	}
	if scheme == "" {
		// Nothing to record, and possibly something to forget: a delete here is
		// what makes "clear the token" able to drop the hint with it.
		delete(c.Forge.Schemes, host)
		return
	}
	if c.Forge.Schemes == nil {
		c.Forge.Schemes = make(map[string]string)
	}
	c.Forge.Schemes[host] = scheme
}

// ForgePlatform returns the platform recorded for a host, or "" when the host
// has no hint. The empty result means "unknown", not GitLab: the caller owns the
// fallback, so a default written here could never be told apart from a real
// choice.
func (c *Config) ForgePlatform(host string) string {
	if c.Forge.Platforms == nil {
		return ""
	}
	return c.Forge.Platforms[NormalizeForgeHost(host)]
}

// SetForgePlatform records (or clears, when platform is empty) the platform a
// host runs.
//
// The value is stored as given — validation belongs to the caller, which knows
// the platform vocabulary (model does not import the forge adapters). Clearing
// is a delete rather than an empty value, so a host can return to the inferred
// default.
func (c *Config) SetForgePlatform(host, platform string) {
	host = NormalizeForgeHost(host)
	if host == "" {
		return
	}
	if platform == "" {
		delete(c.Forge.Platforms, host)
		return
	}
	if c.Forge.Platforms == nil {
		c.Forge.Platforms = make(map[string]string)
	}
	c.Forge.Platforms[host] = platform
}

// WorkflowConfig 是工作流引擎的运行上限（workflow.concurrency 等）。
//
// 这些值决定引擎怎么跑，不是某个设备的显示偏好，所以只放服务端配置。
type WorkflowConfig struct {
	// Concurrency 是同时执行的节点数上限。
	Concurrency int `yaml:"concurrency"`
	// RunTimeoutMin 是单次运行的总时长上限（分钟）；只统计非等待时间。
	RunTimeoutMin int `yaml:"run_timeout_min"`
	// CronWaitTimeoutMin 是定时触发时停在提问/确认上的最长时间（分钟）。
	CronWaitTimeoutMin int `yaml:"cron_wait_timeout_min"`
}
