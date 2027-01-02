//nolint:goconst,govet // JSON response field names are domain strings; shadowed ok/err is standard Go type-assertion idiom
package handler

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"clawbench/internal/agentstore"
	"clawbench/internal/cfgwrite"
	"clawbench/internal/forge"
	"clawbench/internal/model"
	"clawbench/internal/platform"
	"clawbench/internal/plugin/config"
	"clawbench/internal/plugins"
	"clawbench/internal/service"
	"clawbench/internal/skill"
	"clawbench/internal/speech"
	"clawbench/internal/version"
	"clawbench/internal/wallpaper"

	"golang.org/x/crypto/bcrypt"
)

// configMutex protects ConfigInstance from concurrent access.
// PATCH acquires a full lock; GET acquires a read lock to allow concurrent reads.
//
// It also serializes access to the agent globals (model.Agents / model.AgentList)
// for the agent handlers that use it (see agent.go). NOTE: this is NOT complete
// coverage — several readers in this package (handler.go resolveAgentConfig,
// chat.go, chat_session.go, validatePatchValues) and all readers in
// internal/service and internal/ai access the globals WITHOUT this lock, so a
// write racing them is still possible. See StartModelDiscoveryAsync in
// internal/model/refresh.go.
var configMutex = &cfgwrite.Mu

// WithConfigLock runs fn while holding the config write lock. Code outside this
// package that mutates the agent globals (model.Agents / model.AgentList) should
// go through this so it serializes with the HTTP handlers that use configMutex.
// It is not a complete barrier: many readers access those globals without the
// lock (see the note on configMutex).
func WithConfigLock(fn func()) {
	configMutex.Lock()
	defer configMutex.Unlock()
	fn()
}

// hotReloadFields is the set of config dot-paths that take effect immediately
// via applyHotReloadGlobals() and do NOT require a server restart.
var hotReloadFields = map[string]bool{
	"chat.initial_messages":                  true,
	"chat.page_size":                         true,
	"chat.system_prompt_interval":            true,
	"chat.recommend_enabled":                 true,
	"chat.recommend_context_messages":        true,
	"chat.fork_context_budget":               true,
	"chat.auto_continue_enabled":             true,
	"chat.auto_continue_max_retries":         true,
	"chat.restart_resume_window_minutes":     true,
	"chat.auto_rename_enabled":               true,
	"user.nickname":                          true,
	"user.profile":                           true,
	"chat.group_max_speeches":                true,
	"chat.recent_project_cards_max_count":    true,
	"chat.recent_project_cards_window_hours": true,
	"chat.session_sort_recent":               true,
	"chat.compaction.enabled":                true,
	"chat.compaction.reserve_tokens":         true,
	"chat.compaction.keep_recent_tokens":     true,
	"language":                               true,
	"welcome_dismissed":                      true,
	"session.max_count":                      true,
	"session.deleted_retention_enabled":      true,
	"session.deleted_retention_days":         true,
	"session.delete_acp_on_destroy":          true,
	"recent_projects.max_count":              true,
	"upload.max_size_mb":                     true,
	"upload.max_files":                       true,
	"upload.retention_enabled":               true,
	"upload.retention_days":                  true,
	"tts.max_cache_files":                    true,
	"tts.voice":                              true,
	"tts.speed":                              true,
	"default_agent":                          true,
	// Terminal — reconfigure Manager or toggle enabled
	"terminal.enabled":      true,
	"terminal.idle_timeout": true,
	"terminal.max_sessions": true,
	"terminal.buffer_lines": true,
	// TTS engine + sub-configs — recreate provider
	"tts.engine":              true,
	"tts.openai.base_url":     true,
	"tts.openai.api_key":      true,
	"tts.openai.model":        true,
	"tts.openai.voice":        true,
	"tts.openai.stream_mode":  true,
	"tts.alibaba.api_key":     true,
	"tts.alibaba.base_url":    true,
	"tts.alibaba.model":       true,
	"tts.alibaba.voice":       true,
	"tts.tencent.secret_id":   true,
	"tts.tencent.secret_key":  true,
	"tts.tencent.voice_type":  true,
	"tts.volcano.api_key":     true,
	"tts.volcano.resource_id": true,
	"tts.volcano.voice":       true,
	"tts.minimax.api_key":     true,
	"tts.minimax.group_id":    true,
	"tts.minimax.base_url":    true,
	"tts.minimax.model":       true,
	"tts.minimax.voice":       true,
	// STT — speech-to-text config, hot-reloadable. Credentials and engine
	// options live under the engine's own section so editing one engine cannot
	// overwrite another's.
	"stt.provider":                 true,
	"stt.shortcut_key":             true,
	"stt.vllm.base_url":            true,
	"stt.vllm.api_key":             true,
	"stt.vllm.model":               true,
	"stt.vllm.language":            true,
	"stt.vllm.chunk_ms":            true,
	"stt.vllm.final_recheck":       true,
	"stt.hotword_mode":             true,
	"stt.hotwords":                 true,
	"stt.context_mode":             true,
	"stt.context_text":             true,
	"stt.alibaba.hotword_table_id": true,
	"stt.tencent.hotword_table_id": true,
	"stt.doubao.api_key":           true,
	"stt.doubao.resource_id":       true,
	"stt.doubao.enable_itn":        true,
	"stt.doubao.enable_punc":       true,
	"stt.doubao.enable_ddc":        true,
	"stt.doubao.output_zh_variant": true,
	"stt.doubao.end_window_size":   true,
	"stt.doubao.streaming":         true,
	"stt.alibaba.api_key":          true,
	"stt.alibaba.base_url":         true,
	"stt.alibaba.model":            true,
	"stt.alibaba.file_model":       true,
	"stt.alibaba.language":         true,
	"stt.alibaba.enable_itn":       true,
	"stt.alibaba.enable_punc":      true,
	"stt.alibaba.enable_ddc":       true,
	"stt.alibaba.end_window_size":  true,
	"stt.alibaba.streaming":        true,
	"stt.tencent.secret_id":        true,
	"stt.tencent.secret_key":       true,
	"stt.tencent.app_id":           true,
	"stt.tencent.model":            true,
	"stt.tencent.enable_itn":       true,
	"stt.tencent.enable_ddc":       true,
	"stt.tencent.end_window_size":  true,
	"stt.tencent.streaming":        true,
	"stt.mic_echo_cancel":          true,
	"stt.mic_noise_suppress":       true,
	"stt.mic_auto_gain":            true,
	"stt.mic_band_filter":          true,
	"stt.voice_gate":               true,
	"stt.voice_gate_sensitivity":   true,
	"stt.trigger_words":            true,
	"stt.silence_send_seconds":     true,
	"stt.idle_exit_seconds":        true,
	"stt.barge_in":                 true,
	"stt.barge_in_words":           true,
	// Summarize — reconstruct TTS summarizer from shared helper_model
	"summarize.tts_backend":     true,
	"summarize.auto_junk_ratio": true,
	"helper_model.model":        true,
	"helper_model.provider_id":  true,
	// Meeting minutes — read at generation time from ConfigInstance, so a
	// changed default takes effect on the next meeting without a restart.
	// attendee_name is 参会称呼: read when a meeting starts and when the minutes
	// name their initiator.
	"meeting.attendee_name":            true,
	"meeting.auto_minutes":             true,
	"meeting.proofread":                true,
	"meeting.language":                 true,
	"meeting.file_excerpts":            true,
	"meeting.minutes_max_tokens":       true,
	"meeting.agent_minutes":            true,
	"meeting.agent_minutes_max_rounds": true,
	// Meeting TCP relay port — read from ConfigInstance when a meeting starts,
	// so a changed port applies to the next meeting without a restart.
	"live.tcp_port": true,
	// Port Forward — transport decides which listener exists; switching it
	// starts or stops the SSH listener (see hotReloadSSH in cmd/server).
	"port_forward.port":          true,
	"port_forward.allowed_ports": true,
	"port_forward.transport":     true,
	// RAG — reconfigure embedder, indexer, cleanup worker
	"rag.vector_enabled":   true,
	"rag.base_url":         true,
	"rag.model":            true,
	"rag.api_key":          true,
	"rag.chunk_size":       true,
	"rag.chunk_overlap":    true,
	"rag.batch_size":       true,
	"rag.search_limit":     true,
	"rag.search_pool_size": true,
	// Knowledge base — its own indexer, sharing the RAG embedder settings
	"kb.enabled":          true,
	"kb.max_file_mb":      true,
	"kb.max_text_mb":      true,
	"kb.poll_interval":    true,
	"kb.embed_batch_size": true,
	"dingtalk.app_key":    true,
	"dingtalk.app_secret": true,
	"dingtalk.agent_id":   true,
	"dingtalk.users":      true,
	"feishu.app_id":       true,
	"feishu.app_secret":   true,
	"feishu.users":        true,
	// Webhook is stateless: every send reads the live config, so a saved change
	// takes effect on the next notification without a restart.
	"webhook.url":             true,
	"webhook.method":          true,
	"webhook.format":          true,
	"webhook.body":            true,
	"webhook.headers":         true,
	"webhook.timeout_seconds": true,
	"webhook.retry_count":     true,
	"push_mode":               true,
	"push_always":             true,
	"forge.enabled":           true,
	"forge.insecure_tls":      true,
	"forge.notify.opened":     true,
	"forge.notify.closed":     true,
	"forge.notify.merged":     true,
	"forge.notify.reopened":   true,
	"forge.notify.commented":  true,
	"forge.notify.pipeline":   true,
	"forge.pause_event_tasks": true,
	// Mail — the worker re-reads these on every poll/pass, so a change
	// applies without a restart.
	"mail.enabled":               true,
	"mail.notify":                true,
	"mail.sync_interval_minutes": true,
	"mail.sync_window":           true,
	"mail.body_prefetch":         true,
	// Tasks / Share — the PATCH path stops or restarts the scheduler and
	// revokes links immediately, so neither needs a restart. The sub-switches
	// are read at use time (worker tick, request, cron registration).
	"tasks.enabled":           true,
	"tasks.retention_enabled": true,
	"tasks.retention_days":    true,
	"tasks.notify_on_success": true,
	"tasks.notify_on_failure": true,
	"tasks.timezone":          true,
	// 待办：自动清理已完成待办是 worker 每轮重读配置，改完立即生效。
	"todo.retention_enabled":  true,
	"todo.retention_days":     true,
	"share.enabled":           true,
	"share.allow_files":       true,
	"share.allow_sessions":    true,
	"share.allow_meetings":    true,
	"share.allow_download":    true,
	"share.link_ttl_days":     true,
	"share.show_project_name": true,
	// WebDAV — every field is read per request (handler.go's `current()`), never
	// from a startup snapshot: the endpoint re-reads the switch, the root, the
	// credentials, the read-only flag and the hide list on each call. Reporting
	// them as cold would tell the user to restart a share that has already
	// switched over.
	//
	// `webdav.enabled` is absent on purpose: a registered feature's
	// `<section>.enabled` is already hot by construction (see the derivation in
	// serveConfigPatch), and listing it here would read as "the others need a
	// restart".
	"webdav.root":               true,
	"webdav.password":           true,
	"webdav.read_only":          true,
	"webdav.hide":               true,
	"git_history.page_size":     true,
	"file_search.display_limit": true,
	// Fonts — custom font directory, read at request time by the fonts handlers
	"fonts.dir": true,
	// draw.io editor download source — read when an install starts, so a change
	// applies to the next attempt without a restart.
	"drawio.download_url": true,
	// Skills — hot: the registry is invalidated and rescanned on PATCH
	"skills.dirs":          true,
	"skills.refresh_hours": true,
	"skills.repos":         true,
	// MCP — hot: ACPConn compares a policy hash before each turn and
	// reconnects with the new list. Reporting it as cold would tell the user to
	// restart for a feature whose whole point is not needing one.
	"mcp.servers": true,
	// Usage meter — the worker re-reads the rule every tick, so a changed rule
	// takes effect without a restart. The handler also recreates the worker so
	// the new rule is checked immediately instead of up to one interval later.
	"usage_meter.enabled":     true,
	"usage_meter.anchor_date": true,
	"usage_meter.cycle_mode":  true,
	"usage_meter.period_days": true,
	"usage_meter.metric":      true,
	"usage_meter.agent_ids":   true,
	"usage_meter.quota":       true,
	// Agent process environment. Read from ConfigInstance at spawn time, so a
	// change applies to the next process without a restart.
	"shell_env.inherit": true,
}

// restartFunc is the function called to trigger a server restart.
// Set by main.go via SetRestartFunc(). Defaults to a no-op for tests.
//
// It returns an error when the restart could not be set in motion at all (e.g.
// no usable path to the running binary), in which case the process keeps
// running and the caller must report the failure. A nil error means the
// shutdown has been triggered (or a supervisor will bring the process back).
var restartFunc func() error

// SetRestartFunc sets the function called to trigger a server restart.
// main.go calls this to wire up the actual shutdown+sentinel logic.
func SetRestartFunc(f func() error) {
	restartFunc = f
}

// TriggerRestart invokes the configured restart function, discarding the error.
//
// Exported for callers that only need "make it restart" and have no channel to
// report a failure on. Note the upgrade path does NOT use it: it calls its own
// upgradeRestartFunc (see internal/service/upgrade.go) because it must also
// replace the binary first.
func TriggerRestart() {
	if restartFunc != nil {
		_ = restartFunc()
	}
}

// reconfigureOnHotReload is called by applyHotReloadGlobals() to apply
// hot-reload changes that require subsystem reconfiguration (TTS engine swap,
// summarize reconstruction, terminal reconfigure).
// Set by main.go via SetReconfigureFunc(). Defaults to a no-op for tests.
var reconfigureOnHotReload func()

// SetReconfigureFunc sets the function called after a hot-reload patch
// to reconfigure subsystems. main.go calls this to wire up the actual logic.
func SetReconfigureFunc(f func()) {
	reconfigureOnHotReload = f
}

// TriggerReconfigure applies the current ConfigInstance to the hot-reloadable
// subsystems.
//
// Exported for flows that mutate config outside a PATCH — the WeChat QR login
// writes credentials and must make them take effect immediately.
//
// It takes configMutex itself. The login flow calls this AFTER its own persist
// returned, i.e. with the lock released, so unlike the PATCH path (which already
// holds it across applyHotReloadGlobals → reconfigureOnHotReload) this is a
// fresh acquisition. Without it, hotReloadReconfigure would copy
// model.ConfigInstance by value while a concurrent PATCH mutates it — a torn
// snapshot that it then acts on — and two concurrent callers could both see the
// same manager, both Stop it, and both install a new one, leaving one monitor
// goroutine orphaned and polling (every inbound message delivered twice).
func TriggerReconfigure() {
	configMutex.Lock()
	defer configMutex.Unlock()
	if reconfigureOnHotReload != nil {
		reconfigureOnHotReload()
	}
}

// hotReloadWarnings stores warnings produced during hot-reload (e.g. DingTalk
// connection failure). Collected by applyHotReloadWarnings() after patch.
var (
	hotReloadWarnings []string
	hotReloadWarnMu   sync.Mutex
)

// AddHotReloadWarning appends a warning message produced during hot-reload.
func AddHotReloadWarning(msg string) {
	hotReloadWarnMu.Lock()
	hotReloadWarnings = append(hotReloadWarnings, msg)
	hotReloadWarnMu.Unlock()
}

// applyHotReloadWarnings returns and clears accumulated hot-reload warnings.
func applyHotReloadWarnings() []string {
	hotReloadWarnMu.Lock()
	w := hotReloadWarnings
	hotReloadWarnings = nil
	hotReloadWarnMu.Unlock()
	return w
}

// configResponse is the config returned to clients via GET /api/config.
// Secret fields (API keys, tokens) are returned in full — the API is
// protected by auth middleware (password, or a short-lived AI token from
// localhost). Frontend renders secrets using <input type="password">.
type configResponse struct {
	Version     string `json:"version"`
	HasPassword bool   `json:"has_password"` // true when a password is configured
	// PasswordAutoGenerated reports that the live password is the one this
	// install generated on first start (auto-password file / startup banner),
	// not a password the user chose. The change-password dialog reads it to
	// drop the "current password" field, which matches POST
	// /api/config/password accepting an empty current_password in that state.
	PasswordAutoGenerated bool                 `json:"password_auto_generated"`
	DefaultAgent          string               `json:"default_agent"`
	User                  configUser           `json:"user"`
	Chat                  configChat           `json:"chat"`
	Session               configSession        `json:"session"`
	RecentProjects        configRecentProjects `json:"recent_projects"`
	Upload                configUpload         `json:"upload"`
	Terminal              configTerminal       `json:"terminal"`
	TTS                   configTTS            `json:"tts"`
	STT                   configSTT            `json:"stt"`
	RAG                   configRAG            `json:"rag"`
	Live                  configLive           `json:"live"`
	PortForward           configPortForward    `json:"port_forward"`
	Summarize             configSummarize      `json:"summarize"`
	HelperModel           configHelperModel    `json:"helper_model"`
	Meeting               configMeeting        `json:"meeting"`
	DingTalk              configDingTalk       `json:"dingtalk"`
	Feishu                configFeishu         `json:"feishu"`
	WeChat                configWeChat         `json:"wechat"`
	Webhook               configWebhook        `json:"webhook"`
	PushMode              string               `json:"push_mode"`
	PushAlways            bool                 `json:"push_always"`
	FileSearch            configFileSearch     `json:"file_search"`
	TLS                   configTLS            `json:"tls"`
	Fonts                 configFonts          `json:"fonts"`
	Skills                configSkills         `json:"skills"`
	Appearance            configAppearance     `json:"appearance"`
	Forge                 configForge          `json:"forge"`
	Mail                  configMail           `json:"mail"`
	Tasks                 configTasks          `json:"tasks"`
	Todo                  configTodo           `json:"todo"`
	Share                 configShare          `json:"share"`
	KB                    configKB             `json:"kb"`
	WebDAV                configWebDAV         `json:"webdav"`
	GitHistory            configGitHistory     `json:"git_history"`
	UsageMeter            configUsageMeter     `json:"usage_meter"`
	SelfImprove           configSelfImprove    `json:"self_improve"`
	MCP                   configMCP            `json:"mcp"`
	ShellEnv              configShellEnv       `json:"shell_env"`
	Drawio                configDrawio         `json:"drawio"`
	// WelcomeDismissed reports whether the first-run welcome panel has been
	// dismissed on this server. It is a server field (not per-device) so every
	// client of the same server stops seeing the panel once one of them closes it.
	WelcomeDismissed bool           `json:"welcome_dismissed"`
	Workflow         configWorkflow `json:"workflow"`
}

// configWorkflow exposes the workflow engine's limits. The settings page reads
// these back to show what the engine is actually using; without this section a
// saved value would look empty on the next open (the PATCH still applied).
type configWorkflow struct {
	Concurrency        int `json:"concurrency"`
	RunTimeoutMin      int `json:"run_timeout_min"`
	CronWaitTimeoutMin int `json:"cron_wait_timeout_min"`
}

// configDrawio is where the on-demand draw.io editor is downloaded from.
// An empty download_url means "built-in mirrors, then github.com".
type configDrawio struct {
	DownloadURL string `json:"download_url"`
}

// configMCP is the global MCP server list as sent to the client.
//
// env / headers are returned IN PLAINTEXT, matching the STT / RAG / TTS
// api_key fields. An MCP server usually carries several env vars, so returning
// only key names would make "is this the value I typed?" unanswerable and turn a
// one-character typo into a long hunt. The endpoint is authenticated and
// config.yaml is written 0600, so the trust boundary is the same as those
// existing fields.
type configMCP struct {
	Servers []configMCPServer `json:"servers"`
}

// configMCPServer mirrors model.MCPServer on the wire.
type configMCPServer struct {
	Name      string            `json:"name"`
	Transport string            `json:"transport"`
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

// buildConfigMCP renders the global list for GET /api/config.
func buildConfigMCP(cfg model.Config) configMCP {
	out := configMCP{Servers: make([]configMCPServer, 0, len(cfg.MCP.Servers))}
	for _, s := range cfg.MCP.Servers {
		out.Servers = append(out.Servers, configMCPServer{
			Name:      s.Name,
			Transport: s.Transport,
			Command:   s.Command,
			Args:      s.Args,
			Env:       s.Env,
			URL:       s.URL,
			Headers:   s.Headers,
		})
	}
	return out
}

// parseMCPServers converts the PATCH payload's mcp.servers array into typed
// values. Mirrors parseSkillRepos.
func parseMCPServers(raw []any) ([]model.MCPServer, error) {
	out := make([]model.MCPServer, 0, len(raw))
	for i, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("mcp.servers[%d] must be an object", i)
		}
		srv := model.MCPServer{}
		srv.Name, _ = m["name"].(string)
		srv.Transport, _ = m[jsonTransport].(string)
		srv.Command, _ = m["command"].(string)
		srv.URL, _ = m["url"].(string)
		if args, ok := m["args"].([]any); ok {
			for _, a := range args {
				if s, ok := a.(string); ok {
					srv.Args = append(srv.Args, s)
				}
			}
		}
		if env, ok := m["env"].(map[string]any); ok {
			srv.Env = make(map[string]string, len(env))
			for k, v := range env {
				if s, ok := v.(string); ok {
					srv.Env[k] = s
				}
			}
		}
		if h, ok := m["headers"].(map[string]any); ok {
			srv.Headers = make(map[string]string, len(h))
			for k, v := range h {
				if s, ok := v.(string); ok {
					srv.Headers[k] = s
				}
			}
		}
		out = append(out, srv)
	}
	return out, nil
}

// configUsageMeter exposes the usage-meter rule.
//
// The two internal bookkeeping fields (notified_cycle_start / notified_stage)
// are deliberately absent: they describe the server's notification progress,
// not user configuration, and the UI has nothing to do with them.
type configUsageMeter struct {
	Enabled    bool     `json:"enabled"`
	AnchorDate string   `json:"anchor_date"`
	CycleMode  string   `json:"cycle_mode"`
	PeriodDays int      `json:"period_days"`
	Metric     string   `json:"metric"`
	AgentIDs   []string `json:"agent_ids"`
	Quota      float64  `json:"quota"`
}

// configShellEnv exposes the agent process environment switch.
// configSelfImprove is the self-improvement loop's configuration as sent to
// the client. It mirrors model.SelfImproveConfig field for field: the settings
// page edits a whole block, so a missing key reads as "off/zero" there and a
// missing row here would silently disable a feature the user turned on.
type configSelfImprove struct {
	Enabled             bool   `json:"enabled"`
	Interval            string `json:"interval"`
	At                  string `json:"at"`
	MaxDuration         string `json:"max_duration"`
	CatchUp             bool   `json:"catch_up"`
	MaxInputTokens      int    `json:"max_input_tokens"`
	MaxSkillWrites      int    `json:"max_skill_writes"`
	AllowCreateSkill    bool   `json:"allow_create_skill"`
	AllowCrossProject   bool   `json:"allow_cross_project"`
	AllowPromoteGlobal  bool   `json:"allow_promote_global"`
	PromoteMinProjects  int    `json:"promote_min_projects"`
	InjectManagedOnly   bool   `json:"inject_managed_only"`
	InjectPinned        bool   `json:"inject_pinned"`
	LogReads            bool   `json:"log_reads"`
	RejectedKeep        int    `json:"rejected_keep"`
	MaxSessionsPerRun   int    `json:"max_sessions_per_run"`
	ProjectContext      bool   `json:"project_context"`
	MemoryInjectEnabled bool   `json:"memory_inject_enabled"`
	MemoryMaxEntries    int    `json:"memory_max_entries"`
	DeleteRetentionDays int    `json:"delete_retention_days"`
}

type configShellEnv struct {
	Inherit bool `json:"inherit"`
}

type configChat struct {
	InitialMessages          int              `json:"initial_messages"`
	PageSize                 int              `json:"page_size"`
	SystemPromptInterval     int              `json:"system_prompt_interval"`
	RecommendEnabled         bool             `json:"recommend_enabled"`
	RecommendContextMessages int              `json:"recommend_context_messages"`
	ForkContextBudget        int              `json:"fork_context_budget"`
	AutoContinueEnabled      bool             `json:"auto_continue_enabled"`
	AutoContinueMaxRetries   int              `json:"auto_continue_max_retries"`
	RestartResumeWindowMin   int              `json:"restart_resume_window_minutes"`
	AutoRenameEnabled        bool             `json:"auto_rename_enabled"`
	GroupMaxSpeeches         int              `json:"group_max_speeches"`
	RecentProjectCardsMax    int              `json:"recent_project_cards_max_count"`
	RecentProjectCardsWindow int              `json:"recent_project_cards_window_hours"`
	SessionSortRecent        bool             `json:"session_sort_recent"`
	Compaction               configCompaction `json:"compaction"`
}

// configCompaction mirrors model.CompactionConfig for the settings page.
type configCompaction struct {
	Enabled          bool `json:"enabled"`
	ReserveTokens    int  `json:"reserve_tokens"`
	KeepRecentTokens int  `json:"keep_recent_tokens"`
}

// configUser is the human user's identity as sent to the client. It is a
// top-level section (not under chat): the nickname is also the meeting display
// name and the profile is injected into every agent prompt.
type configUser struct {
	Nickname string `json:"nickname"`
	Profile  string `json:"profile"`
}

type configSession struct {
	MaxCount                int  `json:"max_count"`
	DeletedRetentionEnabled bool `json:"deleted_retention_enabled"`
	DeletedRetentionDays    int  `json:"deleted_retention_days"`
	DeleteACPOnDestroy      bool `json:"delete_acp_on_destroy"`
}

type configRecentProjects struct {
	MaxCount int `json:"max_count"`
}

type configUpload struct {
	MaxSizeMB        int  `json:"max_size_mb"`
	MaxFiles         int  `json:"max_files"`
	RetentionEnabled bool `json:"retention_enabled"`
	RetentionDays    int  `json:"retention_days"`
}

type configTerminal struct {
	Enabled     bool   `json:"enabled"`
	IdleTimeout string `json:"idle_timeout"`
	MaxSessions int    `json:"max_sessions"`
	BufferLines int    `json:"buffer_lines"`
}

type configTTS struct {
	Engine        string            `json:"engine"`
	Speed         float64           `json:"speed"`
	Voice         string            `json:"voice"`
	MaxCacheFiles int               `json:"max_cache_files"`
	OpenAI        *configOpenAITTS  `json:"openai,omitempty"`
	Alibaba       *configAlibabaTTS `json:"alibaba,omitempty"`
	Tencent       *configTencentTTS `json:"tencent,omitempty"`
	Volcano       *configVolcanoTTS `json:"volcano,omitempty"`
	Minimax       *configMinimaxTTS `json:"minimax,omitempty"`
}

type configOpenAITTS struct {
	BaseURL    string `json:"base_url"`
	APIKey     string `json:"api_key"`
	Model      string `json:"model"`
	Voice      string `json:"voice"`
	StreamMode string `json:"stream_mode"`
}

type configAlibabaTTS struct {
	APIKey  string `json:"api_key"`
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	Voice   string `json:"voice"`
}

type configTencentTTS struct {
	SecretID  string `json:"secret_id"`
	SecretKey string `json:"secret_key"`
	VoiceType int    `json:"voice_type"`
}

type configVolcanoTTS struct {
	APIKey     string `json:"api_key"`
	ResourceID string `json:"resource_id"`
	Voice      string `json:"voice"`
}

type configMinimaxTTS struct {
	APIKey  string `json:"api_key"`
	GroupID string `json:"group_id"`
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	Voice   string `json:"voice"`
}

type configSTT struct {
	Provider    string           `json:"provider"`
	VLLM        configSTTVLLM    `json:"vllm"`
	Doubao      configSTTDoubao  `json:"doubao"`
	Alibaba     configSTTAlibaba `json:"alibaba"`
	Tencent     configSTTTencent `json:"tencent"`
	ShortcutKey string           `json:"shortcut_key"`

	MicEchoCancel        bool   `json:"mic_echo_cancel"`
	MicNoiseSuppress     bool   `json:"mic_noise_suppress"`
	MicAutoGain          bool   `json:"mic_auto_gain"`
	MicBandFilter        bool   `json:"mic_band_filter"`
	VoiceGate            bool   `json:"voice_gate"`
	VoiceGateSensitivity string `json:"voice_gate_sensitivity"`
	TriggerWords         string `json:"trigger_words"`
	SilenceSendSeconds   int    `json:"silence_send_seconds"`
	IdleExitSeconds      int    `json:"idle_exit_seconds"`
	BargeIn              string `json:"barge_in"`
	BargeInWords         string `json:"barge_in_words"`

	HotwordMode string `json:"hotword_mode"`
	Hotwords    string `json:"hotwords"`
	ContextMode string `json:"context_mode"`
	ContextText string `json:"context_text"`
}

// The three engine sections of GET /api/config. Each carries only its own
// engine's credentials and options: they used to be flat stt.* fields, so
// switching engines overwrote the previous engine's configuration.
type configSTTVLLM struct {
	BaseURL      string `json:"base_url"`
	APIKey       string `json:"api_key"`
	Model        string `json:"model"`
	Language     string `json:"language"`
	ChunkMs      int    `json:"chunk_ms"`
	FinalRecheck bool   `json:"final_recheck"`
}

type configSTTDoubao struct {
	APIKey          string `json:"api_key"`
	ResourceID      string `json:"resource_id"`
	EnableITN       bool   `json:"enable_itn"`
	EnablePunc      bool   `json:"enable_punc"`
	EnableDDC       bool   `json:"enable_ddc"`
	OutputZHVariant string `json:"output_zh_variant"`
	EndWindowSize   int    `json:"end_window_size"`
	Streaming       bool   `json:"streaming"`
}

type configSTTAlibaba struct {
	HotwordTableID string `json:"hotword_table_id"`
	APIKey         string `json:"api_key"`
	BaseURL        string `json:"base_url"`
	Model          string `json:"model"`
	FileModel      string `json:"file_model"`
	Language       string `json:"language"`
	EnableITN      bool   `json:"enable_itn"`
	EnablePunc     bool   `json:"enable_punc"`
	EnableDDC      bool   `json:"enable_ddc"`
	EndWindowSize  int    `json:"end_window_size"`
	Streaming      bool   `json:"streaming"`
}

type configSTTTencent struct {
	HotwordTableID string `json:"hotword_table_id"`
	SecretID       string `json:"secret_id"`
	SecretKey      string `json:"secret_key"`
	AppID          string `json:"app_id"`
	Model          string `json:"model"`
	EnableITN      bool   `json:"enable_itn"`
	EnableDDC      bool   `json:"enable_ddc"`
	EndWindowSize  int    `json:"end_window_size"`
	Streaming      bool   `json:"streaming"`
}

type configRAG struct {
	VectorEnabled  bool   `json:"vector_enabled"`
	BaseURL        string `json:"base_url"`
	Model          string `json:"model"`
	APIKey         string `json:"api_key"`
	ChunkSize      int    `json:"chunk_size"`
	ChunkOverlap   int    `json:"chunk_overlap"`
	BatchSize      int    `json:"batch_size"`
	SearchLimit    int    `json:"search_limit"`
	SearchPoolSize int    `json:"search_pool_size"`
}

type configPortForward struct {
	Enabled   bool   `json:"enabled"`
	Port      int    `json:"port"`
	Transport string `json:"transport"`
}

// configLive is the meeting transport section. Only the TCP relay port is
// editable from the settings panel; host/public_host stay in config.yaml.
type configLive struct {
	TCPPort int `json:"tcp_port"`
}

type configSummarize struct {
	TTSBackend    string  `json:"tts_backend"`
	AutoJunkRatio float64 `json:"auto_junk_ratio"`
}

type configHelperModel struct {
	// ProviderID is the providers row that supplies the endpoint, key and wire
	// format. nil = the shared summary model is unconfigured.
	ProviderID *int64 `json:"provider_id,omitempty"`
	// Model is the model that will actually be requested, not the raw stored
	// value: with a provider bound and no explicit choice it resolves to the
	// provider's default. The settings row shows this, so an empty label would
	// claim the summarizer has no model when it does (issue #786).
	Model string `json:"model"`
	// Tasks is 每个场景各自用哪个模型。只有「自己配过」的场景会出现在这里：
	// 没配的场景不占一个 key，读它的人看到缺省就是「跟随通用辅助模型」。
	Tasks map[string]configHelperTask `json:"tasks,omitempty"`
}

// configHelperTask is one scene's own model choice, as the settings page sees
// it. Model is again the RESOLVED id (the provider's default when the user left
// it blank), so the row can show what will really be called.
type configHelperTask struct {
	ProviderID *int64 `json:"provider_id,omitempty"`
	Model      string `json:"model"`
}

// configMeeting exposes the meeting-minutes defaults and output limit. It has
// no model fields on purpose: minutes reuse the shared helper_model model — unless
// AgentMinutes is on, in which case they run on the built-in agent.
// buildConfigHelperTasks builds the per-scene table the settings page renders.
//
// Only scenes that have their OWN binding appear: a scene with no entry means
// "follows the general model", and listing every scene with nil provider_ids
// would make the payload one empty entry per scene.
func buildConfigHelperTasks(cfg model.HelperModelConfig) map[string]configHelperTask {
	if len(cfg.Tasks) == 0 {
		return nil
	}
	out := make(map[string]configHelperTask, len(cfg.Tasks))
	for _, meta := range model.SummaryTaskOrder() {
		tc := cfg.Tasks[meta.ID]
		if tc.ProviderID == nil {
			continue
		}
		// Resolve the model the same way the caller will: an empty model means
		// the provider's default, and the row must show what actually runs.
		asc := model.HelperModelConfig{ProviderID: tc.ProviderID, Model: tc.Model}
		out[string(meta.ID)] = configHelperTask{
			ProviderID: tc.ProviderID,
			Model:      asc.SummaryModel(),
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// configMeeting exposes the meeting-minutes defaults and output limit. It has
// no model fields on purpose: minutes reuse the shared helper_model model —
// unless AgentMinutes is on, in which case they run on the built-in agent.
// (每个场景自己的模型在 helper_model.tasks 里，不在这一页。)
type configMeeting struct {
	// AttendeeName is 参会称呼: the name a meeting shows for the user. It is
	// separate from user.nickname (how agents address the user) on purpose —
	// editing one never changes the other.
	AttendeeName     string `json:"attendee_name"`
	AutoMinutes      bool   `json:"auto_minutes"`
	Proofread        bool   `json:"proofread"`
	Language         string `json:"language"`
	FileExcerpts     bool   `json:"file_excerpts"`
	MinutesMaxTokens int    `json:"minutes_max_tokens"`
	// AgentMinutes runs the minutes and the proofreading on the built-in agent,
	// which can read project files to check how a term is actually spelled.
	AgentMinutes bool `json:"agent_minutes"`
	// AgentMinutesMaxRounds bounds the agent's round-trips per artifact.
	// 0 means unlimited.
	AgentMinutesMaxRounds int `json:"agent_minutes_max_rounds"`
}

type configDingTalk struct {
	AppKey    string   `json:"app_key"`
	AppSecret string   `json:"app_secret"`
	AgentID   int64    `json:"agent_id"`
	Users     []string `json:"users"`
}

type configFeishu struct {
	AppID     string   `json:"app_id"`
	AppSecret string   `json:"app_secret"`
	Users     []string `json:"users"`
}

// configWeChat reports only whether WeChat is logged in.
//
// bot_token is deliberately NOT returned, mirroring the forge credential
// handling: a credential produced by the QR login can be observed (has_token,
// bot_id) but never read back. The connection state lives at
// GET /api/push/wechat/status, because it changes without a config write.
type configWeChat struct {
	HasToken bool   `json:"has_token"`
	BotID    string `json:"bot_id"`
	UserID   string `json:"user_id"`
}

// configWebhook exposes the generic Webhook channel. Every field is editable
// text, so unlike the IM credentials nothing is masked — the URL itself often
// carries the only secret (a token in its path), and hiding it would leave the
// form unable to show what is currently configured.
type configWebhook struct {
	URL            string `json:"url"`
	Method         string `json:"method"`
	Format         string `json:"format"`
	Body           string `json:"body"`
	Headers        string `json:"headers"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	RetryCount     int    `json:"retry_count"`
}

// configForge exposes the GitHub/GitLab integration settings. Credentials are
// deliberately NOT returned: the response carries only the set of hosts that
// have a token (has_token), so a token can be written but never read back.
type configForge struct {
	// Enabled is the master switch. Off means polling is stopped, every
	// project's binding has been cleared, and the dock entry is hidden.
	Enabled bool `json:"enabled"`
	// CredentialHosts lists hosts with a configured token, sorted.
	CredentialHosts []string `json:"credential_hosts"`
	// CredentialSchemes maps each host with a token to the API scheme it is
	// reached with. Not secret — it is how the host is reached, not how it is
	// authenticated — and the settings UI displays it so an http-only instance
	// is distinguishable from an https one.
	CredentialSchemes map[string]string `json:"credential_schemes"`
	// CredentialPlatforms maps each host with a token to the platform requests
	// to it will speak. RESOLVED (recorded hint first, then the host-name
	// inference) rather than the raw hints, because the inferred value is what
	// the server will actually do and the UI needs it to explain why a
	// self-hosted Gitea host is being treated as GitLab until it is named.
	CredentialPlatforms map[string]string `json:"credential_platforms"`
	// InsecureTLS allows skipping TLS verification for self-hosted instances.
	InsecureTLS bool `json:"insecure_tls"`
	// PauseEventTasks is the global kill-switch for event-triggered AI tasks.
	PauseEventTasks bool `json:"pause_event_tasks"`
	// AllowSelfAuthoredEvents lets events authored by the credential's own
	// account fire a task instead of being suppressed. Off by default.
	AllowSelfAuthoredEvents bool `json:"allow_self_authored_events"`
	// Notify carries the per-event notification toggles.
	Notify configForgeNotify `json:"notify"`
}

type configForgeNotify struct {
	Opened    bool `json:"opened"`
	Closed    bool `json:"closed"`
	Merged    bool `json:"merged"`
	Reopened  bool `json:"reopened"`
	Commented bool `json:"commented"`
	Pipeline  bool `json:"pipeline"`
}

// configMail exposes the mail client's master switch and its sync tuning.
//
// The accounts themselves live in the database and are managed through
// /api/mail/accounts, and disabling mail deliberately does not touch them.
type configMail struct {
	Enabled             bool `json:"enabled"`
	Notify              bool `json:"notify"`
	SyncIntervalMinutes int  `json:"sync_interval_minutes"`
	SyncWindow          int  `json:"sync_window"`
	BodyPrefetch        int  `json:"body_prefetch"`
}

// configTasks exposes the scheduled-task settings. The tasks themselves live in
// the database and are served by /api/tasks.
type configTasks struct {
	Enabled          bool   `json:"enabled"`
	RetentionEnabled bool   `json:"retention_enabled"`
	RetentionDays    int    `json:"retention_days"`
	NotifyOnSuccess  bool   `json:"notify_on_success"`
	NotifyOnFailure  bool   `json:"notify_on_failure"`
	Timezone         string `json:"timezone"`
}

// configShare exposes the share-link settings. Existing links are not listed
// here — they belong to the share center endpoints.
type configShare struct {
	Enabled         bool `json:"enabled"`
	AllowFiles      bool `json:"allow_files"`
	AllowSessions   bool `json:"allow_sessions"`
	AllowMeetings   bool `json:"allow_meetings"`
	AllowDownload   bool `json:"allow_download"`
	LinkTTLDays     int  `json:"link_ttl_days"`
	ShowProjectName bool `json:"show_project_name"`
}

// configTodo exposes the todo module's retention rule.
type configTodo struct {
	Enabled          bool `json:"enabled"`
	RetentionEnabled bool `json:"retention_enabled"`
	RetentionDays    int  `json:"retention_days"`
}

// configKB exposes the knowledge-base tuning that the settings page edits.
// Runtime status (indexing progress, counts) lives on /api/kb/*, not here.
type configKB struct {
	Enabled        bool   `json:"enabled"`
	MaxFileMB      int    `json:"max_file_mb"`
	MaxTextMB      int    `json:"max_text_mb"`
	PollInterval   string `json:"poll_interval"`
	EmbedBatchSize int    `json:"embed_batch_size"`
}

// configWebDAV is the WebDAV share as sent to the client.
//
// Every field here is also the settings page's source of truth, including the
// feature switch: the module's status row reads `webdav.enabled` from this
// snapshot, so leaving the section out made an enabled share report 已停用
// while the dock manager (which reads the server registry) showed it on.
//
// The password is returned in plaintext for the same reason as the STT / RAG /
// MCP credentials: the endpoint is authenticated, config.yaml is 0600, and the
// settings row needs the current value to show and edit it. `password_auto`
// tells the page whether that value was generated (show it read-only, with a
// copy button) or typed by the user (plain password input).
type configWebDAV struct {
	Enabled      bool     `json:"enabled"`
	Root         string   `json:"root"`
	Username     string   `json:"username"`
	Password     string   `json:"password"`
	PasswordAuto bool     `json:"password_auto"`
	ReadOnly     bool     `json:"read_only"`
	Hide         []string `json:"hide"`
}

// configGitHistory exposes the Git history page tuning.
type configGitHistory struct {
	PageSize int `json:"page_size"`
}

type configFileSearch struct {
	DisplayLimit int `json:"display_limit"`
}

// configTLS exposes the HTTPS cert directory to the settings panel.
// It includes the resolved HTTPS active state for display, without exposing
// private key paths or contents.
type configTLS struct {
	CertDir string `json:"cert_dir"` // Configured cert directory
	Active  bool   `json:"active"`   // Whether HTTPS is currently active (valid cert found)
}

// configFonts exposes the custom font directory to the settings panel.
type configFonts struct {
	Dir string `json:"dir"` // Resolved custom font directory (defaults to <DataDir>/fonts)
}

// configSkills exposes the cross-agent skill discovery settings.
//
// Repo tokens are never included: the field is write-only, like the forge
// credential tokens. The UI shows whether a token is set by other means.
type configSkills struct {
	Dirs []string `json:"dirs"` // Resolved user skill directories
	// Automatic injection is configured per agent (Agent.SkillAllow /
	// SkillUnpicked); there is no global on/off switch, including for project
	// skills.
	RefreshHours int               `json:"refresh_hours"` // 0 = startup only
	Repos        []configSkillRepo `json:"repos"`
	LastError    string            `json:"last_error"`
	LastSyncAt   int64             `json:"last_sync_at"`
}

// configSkillRepo is one remote git skill source as sent to the client.
type configSkillRepo struct {
	URL       string `json:"url"`
	Slug      string `json:"slug"`
	HasToken  bool   `json:"has_token"` // whether a token is stored; the value itself is never sent
	LastError string `json:"last_error,omitempty"`
}

// buildConfigSkills renders the skills section of GET /api/config.
//
// Only GLOBAL repos are reported: /api/config is the project-independent
// settings view, and a project's own repos are scoped by cookie through
// GET /api/skills. Sending every project's repos here would show other
// projects' configuration in the settings page.
func buildConfigSkills(cfg model.Config) configSkills {
	return configSkills{
		Dirs:         cfg.ResolveSkillsDirs(),
		RefreshHours: cfg.Skills.RefreshHours,
		Repos:        buildConfigSkillRepos(cfg.GlobalSkillRepos()),
		LastError:    cfg.Skills.LastError,
		LastSyncAt:   cfg.Skills.LastSyncAt,
	}
}

// buildConfigSkillRepos renders repos for the client. Tokens are never sent —
// only whether one is stored.
func buildConfigSkillRepos(repos []model.SkillRepo) []configSkillRepo {
	out := make([]configSkillRepo, 0, len(repos))
	for _, r := range repos {
		out = append(out, configSkillRepo{
			URL:       r.URL,
			Slug:      r.Slug,
			HasToken:  r.Token != "",
			LastError: r.LastError,
		})
	}
	return out
}

// configAppearance exposes the shared wallpaper resources to the settings panel.
//
// Which wallpaper a device displays is NOT here: the source, the on/off switch
// and the selected gallery image are per-device choices in the browser's
// localStorage, alongside panel translucency / blur / edge-fade / wave speed.
// The server only reports what it owns — the gallery contents and the Bing
// cache — so two devices on one server can show different wallpapers.
type configAppearance struct {
	Local configLocalWallpaper `json:"local"`
	Bing  configBingWallpaper  `json:"bing"`
}

// configLocalWallpaper exposes the uploaded wallpaper gallery.
type configLocalWallpaper struct {
	Items []configLocalWallpaperItem `json:"items"`
}

// configLocalWallpaperItem is one gallery entry as sent to the client.
type configLocalWallpaperItem struct {
	File       string `json:"file"`
	Name       string `json:"name"`
	UploadedAt int64  `json:"uploaded_at"`
	Size       int64  `json:"size"`
	// AbsPath is the file's absolute path, for callers that need to address the
	// file directly — notably GET /api/fs/thumb, which takes a path rather
	// than a bare name and returns a small JPEG instead of the full-size image.
	// Resolved server-side via wallpaper.FilePath so the client never assembles
	// a path from the theme directory layout itself. Empty when unresolvable.
	AbsPath string `json:"abs_path"`
}

// configBingWallpaper exposes the cached Bing daily image, including the
// photographer credit shown in the settings panel.
type configBingWallpaper struct {
	File            string `json:"file"`
	LastSuccessDate string `json:"last_success_date"`
	Copyright       string `json:"copyright"`
	Title           string `json:"title"`
	LastError       string `json:"last_error"`
	LastAttemptAt   int64  `json:"last_attempt_at"`
	// AbsPath mirrors configLocalWallpaperItem.AbsPath for the cached Bing image.
	AbsPath string `json:"abs_path"`
}

// buildConfigAppearance renders the appearance section for GET /api/config —
// the shared wallpaper resources only. The client combines these with its own
// per-device mode/enabled/selection to decide what to display.
func buildConfigAppearance(cfg model.Config) configAppearance {
	items := make([]configLocalWallpaperItem, 0, len(cfg.Appearance.Local.Items))
	for _, it := range cfg.Appearance.Local.Items {
		items = append(items, configLocalWallpaperItem{
			File:       it.File,
			Name:       it.Name,
			UploadedAt: it.UploadedAt,
			Size:       it.Size,
			AbsPath:    absWallpaperPath(it.File),
		})
	}

	return configAppearance{
		Local: configLocalWallpaper{
			Items: items,
		},
		Bing: configBingWallpaper{
			File:            cfg.Appearance.Bing.File,
			LastSuccessDate: cfg.Appearance.Bing.LastSuccessDate,
			Copyright:       cfg.Appearance.Bing.Copyright,
			Title:           cfg.Appearance.Bing.Title,
			LastError:       cfg.Appearance.Bing.LastError,
			LastAttemptAt:   cfg.Appearance.Bing.LastAttemptAt,
			AbsPath:         absWallpaperPath(cfg.Appearance.Bing.File),
		},
	}
}

// buildConfigForge builds the forge section of the config response. It exposes
// only which hosts have a token — never the token value.
//
// The schemes map is exposed alongside the hosts because it is not secret (it is
// just how a host is reached) and the settings UI shows it: an http-only
// internal instance looks identical to an https one otherwise, and a wrong
// scheme surfaces as an opaque connection error.
func buildConfigForge(cfg model.Config) configForge {
	hosts := make([]string, 0, len(cfg.Forge.Credentials))
	for host, token := range cfg.Forge.Credentials {
		if token != "" {
			hosts = append(hosts, host)
		}
	}
	sort.Strings(hosts)

	// Only report schemes for hosts that actually have a token: a stale hint for
	// a host with no credential is not something the UI can act on, and hiding
	// it keeps the response honest about what is configured.
	schemes := make(map[string]string, len(hosts))
	for _, host := range hosts {
		if s := cfg.Forge.Schemes[host]; s != "" {
			schemes[host] = s
		}
	}

	// Platforms are resolved rather than reported as hints: the UI shows what
	// each host will be treated as, and an unset hint resolves to the host-name
	// inference (github.com → GitHub, everything else → GitLab).
	platforms := make(map[string]string, len(hosts))
	for _, host := range hosts {
		p := forge.PlatformForHost(host)
		if hinted, ok := forge.ParsePlatform(cfg.Forge.Platforms[host]); ok {
			p = hinted
		}
		platforms[host] = string(p)
	}

	return configForge{
		Enabled:                 cfg.Forge.Enabled,
		CredentialHosts:         hosts,
		CredentialSchemes:       schemes,
		CredentialPlatforms:     platforms,
		InsecureTLS:             cfg.Forge.InsecureTLS,
		PauseEventTasks:         cfg.Forge.PauseEventTasks,
		AllowSelfAuthoredEvents: cfg.Forge.AllowSelfAuthoredEvents,
		Notify: configForgeNotify{
			Opened:    cfg.Forge.Notify.Opened,
			Closed:    cfg.Forge.Notify.Closed,
			Merged:    cfg.Forge.Notify.Merged,
			Reopened:  cfg.Forge.Notify.Reopened,
			Commented: cfg.Forge.Notify.Commented,
			Pipeline:  cfg.Forge.Notify.Pipeline,
		},
	}
}

// parseSkillDirs converts the PATCH payload's skills.dirs array into a typed
// list, dropping non-string and blank entries. A blank entry would otherwise
// resolve to the scan root itself and treat a whole tree as skills.
//
// Every entry is absolute by the time it gets here: validatePatchValues rejects
// a relative one before applyConfigPatch runs. Canonicalizing an absolute path
// is all that is left to do.
func parseSkillDirs(raw []any) []string {
	dirs := make([]string, 0, len(raw))
	for _, item := range raw {
		if d, ok := item.(string); ok && d != "" {
			dirs = append(dirs, model.NormalizeProjectPath(d))
		}
	}
	return dirs
}

// mergeSkillReposIntoPatch rewrites the patch's skills.repos to the merged
// in-memory list.
//
// writeConfigYAML writes only the keys present in the patch, so a global save
// would otherwise persist the client's global-only array and drop every
// project-scoped repo from config.yaml. The in-memory list is the truth after
// applyConfigPatch; the file must agree with it.
func mergeSkillReposIntoPatch(patch map[string]any) map[string]any {
	skillsMap, ok := patch["skills"].(map[string]any)
	if !ok {
		return patch
	}
	if _, ok := skillsMap["repos"]; !ok {
		return patch
	}
	out := make(map[string]any, len(patch))
	for k, v := range patch {
		out[k] = v
	}
	inner := make(map[string]any, len(skillsMap))
	for k, v := range skillsMap {
		inner[k] = v
	}
	inner["repos"] = skillReposPatch(model.ConfigInstance.Skills.Repos)
	out["skills"] = inner
	return out
}

// parseSkillRepos converts the PATCH payload's skills.repos array into typed
// entries.
//
// Repo tokens are write-only: the client never receives them (see
// buildConfigSkills), so an entry without a token inherits the one already
// stored for the same URL. Clearing a token therefore requires removing and
// re-adding the repository — the alternative, treating "absent" as "clear",
// would silently wipe a credential every time the user edits an unrelated
// field of that row.
func parseSkillRepos(raw []any) []model.SkillRepo {
	existing := make(map[string]model.SkillRepo, len(model.ConfigInstance.Skills.Repos))
	for _, r := range model.ConfigInstance.Skills.Repos {
		existing[r.URL] = r
	}

	repos := make([]model.SkillRepo, 0, len(raw))
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		u, _ := m["url"].(string)
		if strings.TrimSpace(u) == "" {
			continue
		}
		slug, _ := m["slug"].(string)
		if slug == "" {
			slug = model.SkillSlug(u)
		}
		token, _ := m["token"].(string)
		if token == "" {
			if prev, ok := existing[u]; ok {
				token = prev.Token
			}
		}
		repos = append(repos, model.SkillRepo{URL: u, Slug: slug, Token: token})
	}
	// This path owns the GLOBAL list only. Project-scoped repos are written
	// through PUT /api/skills/project-repos, which knows the requesting
	// project; dropping them here would silently turn every project repo into
	// a global one the next time the settings page saves.
	for _, r := range model.ConfigInstance.Skills.Repos {
		if r.ProjectID > 0 {
			repos = append(repos, r)
		}
	}
	return repos
}

// absWallpaperPath resolves a bare wallpaper file name to its absolute path,
// returning "" when the name is empty or cannot be resolved. Callers use it to
// hand a path to GET /api/fs/thumb (which returns a small JPEG rather than
// the full-size image).
//
// The resolution goes through wallpaper.FilePath so the containment and
// extension rules are applied in one place; a name that escapes its directory
// simply yields no path instead of leaking a filesystem location.
func absWallpaperPath(name string) string {
	if name == "" {
		return ""
	}
	abs, ok := wallpaper.FilePath(name)
	if !ok {
		return ""
	}
	return abs
}

// PatchableConfigPaths defines the whitelist of config paths that PATCH /api/config accepts.
// Any path not in this list will be rejected with 400 Bad Request.
//
// 这张表**只放不属于任何功能的字段**（user.nickname、chat.*、upload.*、
// usage_meter.* …）。属于某个功能的字段（mail.*、kb.*、forge.*、share.*、
// tasks.*、terminal.*）由功能自己在其 plugins.Plugin.ConfigFields 里声明，
// 见 IsPatchablePath。
//
// 为什么要分家：原来这是一张 200 行的大表，插件的配置段和宿主自己的字段
// 混在一起，加一个功能的代价是"记得去这张表补几行"，而漏补的表现是设置页
// 保存时被 400 拒绝（字段白写）。现在归属关系由插件声明，漏声明的表现变成
// 守卫测试直接报"这个插件的字段没人声明"。
//
// 白名单本身仍然是手写的，不反射派生——反射派生等于把安全边界交给反射。
var PatchableConfigPaths = map[string]bool{
	"default_agent":                          true,
	"chat.initial_messages":                  true,
	"chat.page_size":                         true,
	"chat.system_prompt_interval":            true,
	"chat.recommend_enabled":                 true,
	"chat.recommend_context_messages":        true,
	"chat.fork_context_budget":               true,
	"chat.auto_continue_enabled":             true,
	"chat.auto_continue_max_retries":         true,
	"chat.restart_resume_window_minutes":     true,
	"chat.auto_rename_enabled":               true,
	"user.nickname":                          true,
	"user.profile":                           true,
	"chat.group_max_speeches":                true,
	"chat.recent_project_cards_max_count":    true,
	"chat.recent_project_cards_window_hours": true,
	"chat.session_sort_recent":               true,
	"chat.compaction.enabled":                true,
	"chat.compaction.reserve_tokens":         true,
	"chat.compaction.keep_recent_tokens":     true,
	"language":                               true,
	"welcome_dismissed":                      true,
	"session.max_count":                      true,
	"session.deleted_retention_enabled":      true,
	"session.deleted_retention_days":         true,
	"session.delete_acp_on_destroy":          true,
	"recent_projects.max_count":              true,
	"upload.max_size_mb":                     true,
	"upload.max_files":                       true,
	"upload.retention_enabled":               true,
	"upload.retention_days":                  true,
	"tts.engine":                             true,
	"tts.speed":                              true,
	"tts.voice":                              true,
	"tts.max_cache_files":                    true,
	"tts.openai.base_url":                    true,
	"tts.openai.api_key":                     true,
	"tts.openai.model":                       true,
	"tts.openai.voice":                       true,
	"tts.openai.stream_mode":                 true,
	"tts.alibaba.api_key":                    true,
	"tts.alibaba.base_url":                   true,
	"tts.alibaba.model":                      true,
	"tts.alibaba.voice":                      true,
	"tts.tencent.secret_id":                  true,
	"tts.tencent.secret_key":                 true,
	"tts.tencent.voice_type":                 true,
	"tts.volcano.api_key":                    true,
	"tts.volcano.resource_id":                true,
	"tts.volcano.voice":                      true,
	"tts.minimax.api_key":                    true,
	"tts.minimax.group_id":                   true,
	"tts.minimax.base_url":                   true,
	"tts.minimax.model":                      true,
	"tts.minimax.voice":                      true,
	"stt.provider":                           true,
	"stt.shortcut_key":                       true,
	"stt.vllm.base_url":                      true,
	"stt.vllm.api_key":                       true,
	"stt.vllm.model":                         true,
	"stt.vllm.language":                      true,
	"stt.vllm.chunk_ms":                      true,
	"stt.vllm.final_recheck":                 true,
	"stt.hotword_mode":                       true,
	"stt.hotwords":                           true,
	"stt.context_mode":                       true,
	"stt.context_text":                       true,
	"stt.alibaba.hotword_table_id":           true,
	"stt.tencent.hotword_table_id":           true,
	"stt.doubao.api_key":                     true,
	"stt.doubao.resource_id":                 true,
	"stt.doubao.enable_itn":                  true,
	"stt.doubao.enable_punc":                 true,
	"stt.doubao.enable_ddc":                  true,
	"stt.doubao.output_zh_variant":           true,
	"stt.doubao.end_window_size":             true,
	"stt.doubao.streaming":                   true,
	"stt.alibaba.api_key":                    true,
	"stt.alibaba.base_url":                   true,
	"stt.alibaba.model":                      true,
	"stt.alibaba.file_model":                 true,
	"stt.alibaba.language":                   true,
	"stt.alibaba.enable_itn":                 true,
	"stt.alibaba.enable_punc":                true,
	"stt.alibaba.enable_ddc":                 true,
	"stt.alibaba.end_window_size":            true,
	"stt.alibaba.streaming":                  true,
	"stt.tencent.secret_id":                  true,
	"stt.tencent.secret_key":                 true,
	"stt.tencent.app_id":                     true,
	"stt.tencent.model":                      true,
	"stt.tencent.enable_itn":                 true,
	"stt.tencent.enable_ddc":                 true,
	"stt.tencent.end_window_size":            true,
	"stt.tencent.streaming":                  true,
	"stt.mic_echo_cancel":                    true,
	"stt.mic_noise_suppress":                 true,
	"stt.mic_auto_gain":                      true,
	"stt.mic_band_filter":                    true,
	"stt.voice_gate":                         true,
	"stt.voice_gate_sensitivity":             true,
	"stt.trigger_words":                      true,
	"stt.silence_send_seconds":               true,
	"stt.idle_exit_seconds":                  true,
	"stt.barge_in":                           true,
	"stt.barge_in_words":                     true,
	"rag.vector_enabled":                     true,
	"rag.base_url":                           true,
	"rag.model":                              true,
	"rag.api_key":                            true,
	"rag.chunk_size":                         true,
	"rag.chunk_overlap":                      true,
	"rag.batch_size":                         true,
	"rag.search_limit":                       true,
	"rag.search_pool_size":                   true,
	"port_forward.port":                      true,
	"port_forward.allowed_ports":             true,
	"port_forward.transport":                 true,
	"summarize.tts_backend":                  true,
	"summarize.auto_junk_ratio":              true,
	"helper_model.model":                     true,
	"helper_model.provider_id":               true,
	"meeting.attendee_name":                  true,
	"meeting.auto_minutes":                   true,
	"meeting.proofread":                      true,
	"meeting.language":                       true,
	"meeting.file_excerpts":                  true,
	"meeting.minutes_max_tokens":             true,
	"meeting.agent_minutes":                  true,
	"meeting.agent_minutes_max_rounds":       true,
	"live.tcp_port":                          true,
	"dingtalk.app_key":                       true,
	"dingtalk.app_secret":                    true,
	"dingtalk.agent_id":                      true,
	"dingtalk.users":                         true,
	"feishu.app_id":                          true,
	"feishu.app_secret":                      true,
	"feishu.users":                           true,
	"webhook.url":                            true,
	"webhook.method":                         true,
	"webhook.format":                         true,
	"webhook.body":                           true,
	"webhook.headers":                        true,
	"webhook.timeout_seconds":                true,
	"webhook.retry_count":                    true,
	"push_mode":                              true,
	"push_always":                            true,
	// Master switches for scheduled tasks and public share links. Both are
	// destructive when set to false (cancel runs / revoke links) — see the
	// PATCH description in the OpenAPI spec.
	"git_history.page_size":     true,
	"file_search.display_limit": true,
	"tls.cert_dir":              true,
	"fonts.dir":                 true,
	"skills.dirs":               true,
	"skills.refresh_hours":      true,
	"skills.repos":              true,
	// MCP server list — hot: connections compare a policy hash each turn, so a
	// change takes effect on the next turn without a restart.
	"mcp.servers": true,
	// Usage meter rule. The two internal state fields
	// (notified_cycle_start / notified_stage) are deliberately absent: they are
	// service-owned bookkeeping, and letting a client write them would let it
	// suppress or duplicate the notification.
	"usage_meter.enabled":     true,
	"usage_meter.anchor_date": true,
	"usage_meter.cycle_mode":  true,
	"usage_meter.period_days": true,
	"usage_meter.metric":      true,
	"usage_meter.agent_ids":   true,
	"usage_meter.quota":       true,
	// Agent process environment (opt-in, off by default).
	"shell_env.inherit": true,
	// draw.io editor download source. Validated and applied below; without this
	// entry the settings field is rejected with 400 and can never be saved.
	"drawio.download_url": true,
}

// IsPatchablePath 报告 path 能否被 PATCH /api/config 修改。
//
// 两个来源，按顺序：
//  1. PatchableConfigPaths —— 不属于任何功能的字段（user.nickname、chat.*…）；
//  2. plugin/config —— 每个功能自己声明的字段（mail.*、tasks.*…）。
//
// 第 2 条是一个普通的静态包，不是运行时注册表：handler 的单测从不调用
// registerPlugins，若白名单挂在注册表上，每个配置测试都会把功能字段判成
// 非法。plugin/config 因此不 import 任何插件实现，只放声明。
//
// 运行时注册表（plugins.ConfigPaths）不再是校验来源——它现在只用于
// "这个字段归谁"的归属查询（/api/features、守卫核对）。两条路径读的是
// 同一份 plugin/config 声明，所以不存在两份清单漂移的窗口。
func IsPatchablePath(path string) bool {
	if PatchableConfigPaths[path] {
		return true
	}
	// helper_model.tasks.<scene>.<field>：场景是动态的（10 个，且在增长），
	// 把每个场景 × 每个字段的路径写死进白名单会随场景表漂移。这里按前缀放行，场景名本身
	// 由 validateHelperModelTasks 校验。
	if isHelperModelTaskPath(path) {
		return true
	}
	return config.Owns(path)
}

// isHelperModelTaskPath reports whether path is a per-scene settings path:
// `helper_model.tasks.<scene>.provider_id` / `.model`, the scene object
// `helper_model.tasks.<scene>` itself, or the boolean
// `helper_model.tasks_cleared` that clears every scene at once.
//
// 场景对象本身也要放行，因为它可以收到 null（= 清掉这个场景自己的配置）。判 null
// 走的不是"对象递归"那条分支，而是叶子那条（IsPatchablePath），所以 <scene> 必须
// 在可 PATCH 的名单里 —— 不放行就是
// `field 'helper_model.tasks.next_step' is not allowed`，用户点「跟随通用辅助模型」
// 会收到 400。
//
// 但容器只能以 null 或对象的形式出现：对象要递归（走 hasPatchableDescendant 那
// 条），所以「叶子不能是对象」的守卫得知道 <scene> 不是叶子 —— 那是
// isHelperModelTaskContainer 回答的问题。
func isHelperModelTaskPath(path string) bool {
	const prefix = "helper_model.tasks"
	// 「全部用同一个」的标记：一个布尔叶子。
	if path == prefix+"_cleared" {
		return true
	}
	if !strings.HasPrefix(path, prefix+".") {
		return false
	}
	rest := strings.TrimPrefix(path, prefix+".")
	// <scene>（null 或对象都可以）
	if i := strings.LastIndex(rest, "."); i < 0 {
		_, known := model.SummaryTaskByID(model.SummaryTask(rest))
		return known
	}
	// <scene>.<field>
	field := rest[strings.LastIndex(rest, ".")+1:]
	if field != "provider_id" && field != "model" {
		return false
	}
	scene := rest[:strings.LastIndex(rest, ".")]
	_, known := model.SummaryTaskByID(model.SummaryTask(scene))
	return known
}

// isHelperModelTaskContainer reports whether path may receive an OBJECT — i.e.
// it is a container, not a scalar leaf. `helper_model.tasks.<scene>` is the one
// patchable path that is both: it takes null (clearing the scene) and an object
// (setting it), so the "a leaf must not receive a map" guard has to let it
// through.
//
// 除了它之外，`helper_model.tasks` / `helper_model.tasks_cleared` /
// `helper_model.tasks.<scene>.<field>` 都不是容器（前者是根节点、后两者是标量
// 叶子），收到对象仍然是错的。
func isHelperModelTaskContainer(path string) bool {
	const prefix = "helper_model.tasks."
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	rest := strings.TrimPrefix(path, prefix)
	// 只有 <scene> 一层是容器；带点的是字段叶子。
	if strings.Contains(rest, ".") {
		return false
	}
	_, known := model.SummaryTaskByID(model.SummaryTask(rest))
	return known
}

// AllPatchablePaths 返回全部可 PATCH 的配置路径（两个来源的并集）。
//
// 供守卫测试做"某个对象下面有没有可改字段"这类前缀判断——只查
// PatchableConfigPaths 会漏掉功能字段，把 forge.notify 这类中间层判成孤儿。
func AllPatchablePaths() map[string]bool {
	out := make(map[string]bool, len(PatchableConfigPaths))
	for p := range PatchableConfigPaths {
		out[p] = true
	}
	for p := range config.AllFields() {
		out[p] = true
	}
	for p := range plugins.ConfigPaths() {
		out[p] = true
	}
	return out
}

// Engine identifiers for the TTS vendor engines. Constants because the same
// name appears in the validation table, the PATCH applier, the GET payload and
// the connectivity probes — a typo in one of them would create a second,
// unrecognized engine that silently never matches.
const (
	engineAlibaba = "alibaba"
	engineTencent = "tencent"
	engineVolcano = "volcano"
	engineMinimax = "minimax"
)

// validTTSEngines is the set of valid TTS engine values.
var validTTSEngines = map[string]bool{
	"edge": true, strOpenAI: true, engineAlibaba: true, engineTencent: true, engineVolcano: true, engineMinimax: true,
}

// validSTTProviders is the set of valid STT engine values. An unknown value
// must be rejected rather than falling back to vLLM, otherwise a typo silently
// sends recordings to a service the user did not configure.
var validSTTProviders = map[string]bool{
	"vllm": true, "doubao": true, "alibaba": true, "tencent": true,
}

// validVoiceSensitivities is the set of voice-gate sensitivity values. The
// frontend maps each to an RMS threshold (web/src/utils/audioTuning.ts).
var validVoiceSensitivities = map[string]bool{
	"conservative": true, "standard": true, "aggressive": true,
}

// validBargeInModes is the set of "what stops AI read-aloud" values.
var validBargeInModes = map[string]bool{
	"off": true, "any": true, "keyword": true,
}

// validUILanguages is the set of UI languages the bundled i18n tables carry
// (internal/i18n/locales/active.{zh,en}.yaml). The frontend PATCHes this field
// whenever the user changes the interface language.
var validUILanguages = map[string]bool{
	"zh": true, "en": true,
}

// validSummarizeBackends is the set of valid summarization backend values.
var validSummarizeBackends = map[string]bool{
	"": true, "simple": true, "api": true, "auto": true,
}

// validOpenAIStreamModes is the set of valid OpenAI TTS stream modes.
var validOpenAIStreamModes = map[string]bool{
	"auto": true, "sse": true, "audio": true,
}

// effectiveTTSString returns a TTS sub-config string after applying the patch,
// falling back to the saved value when the patch omits the field. It exists so
// required-field validation sees what will actually be stored instead of
// duplicating the nested-map walk for every vendor engine.
func effectiveTTSString(patch map[string]any, section, field, current string) string {
	tts, ok := patch["tts"].(map[string]any)
	if !ok {
		return current
	}
	sub, ok := tts[section].(map[string]any)
	if !ok {
		return current
	}
	if v, ok := sub[field].(string); ok {
		return v
	}
	return current
}

// getBuildVersion returns a human-readable version string from build info.
// Delegates to version.Get() which handles ldflags injection and VCS fallback.
func getBuildVersion() string {
	return version.Get()
}

// ServeConfig handles GET and PATCH /api/config.
func ServeConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		serveConfigGet(w, r)
	case http.MethodPatch:
		serveConfigPatch(w, r)
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func serveConfigGet(w http.ResponseWriter, _ *http.Request) {
	configMutex.RLock()
	cfg := model.ConfigInstance
	configMutex.RUnlock()

	resp := configResponse{
		Version:               getBuildVersion(),
		HasPassword:           model.SessionToken != "",
		PasswordAutoGenerated: model.PasswordIsAutoGenerated,
		DefaultAgent:          cfg.DefaultAgent,
		WelcomeDismissed:      cfg.WelcomeDismissed,
		User: configUser{
			Nickname: cfg.User.Nickname,
			Profile:  cfg.User.Profile,
		},
		Chat: configChat{
			InitialMessages:          cfg.Chat.InitialMessages,
			PageSize:                 cfg.Chat.PageSize,
			SystemPromptInterval:     cfg.Chat.SystemPromptInterval,
			RecommendEnabled:         cfg.Chat.RecommendEnabled,
			RecommendContextMessages: cfg.Chat.RecommendContextMessages,
			ForkContextBudget:        cfg.Chat.ForkContextBudget,
			AutoContinueEnabled:      cfg.Chat.AutoContinueEnabled,
			AutoContinueMaxRetries:   cfg.Chat.AutoContinueMaxRetries,
			RestartResumeWindowMin:   cfg.Chat.RestartResumeWindowMinutes,
			AutoRenameEnabled:        cfg.Chat.AutoRenameEnabled,
			GroupMaxSpeeches:         cfg.Chat.GroupMaxSpeeches,
			RecentProjectCardsMax:    cfg.Chat.RecentProjectCardsMaxCount,
			RecentProjectCardsWindow: cfg.Chat.RecentProjectCardsWindowHours,
			SessionSortRecent:        cfg.Chat.SessionSortRecent,
			Compaction: configCompaction{
				Enabled:          cfg.Chat.Compaction.Enabled,
				ReserveTokens:    cfg.Chat.Compaction.ReserveTokens,
				KeepRecentTokens: cfg.Chat.Compaction.KeepRecentTokens,
			},
		},
		Session: configSession{
			MaxCount:                cfg.Session.MaxCount,
			DeletedRetentionEnabled: cfg.Session.DeletedRetentionEnabled,
			DeletedRetentionDays:    cfg.Session.DeletedRetentionDays,
			DeleteACPOnDestroy:      cfg.Session.DeleteACPOnDestroy,
		},
		RecentProjects: configRecentProjects{
			MaxCount: cfg.RecentProjects.MaxCount,
		},
		Upload: configUpload{
			MaxSizeMB:        cfg.Upload.MaxSizeMB,
			MaxFiles:         cfg.Upload.MaxFiles,
			RetentionEnabled: cfg.Upload.RetentionEnabled,
			RetentionDays:    cfg.Upload.RetentionDays,
		},
		Terminal: configTerminal{
			Enabled:     cfg.Terminal.Enabled,
			IdleTimeout: cfg.Terminal.IdleTimeout,
			MaxSessions: cfg.Terminal.MaxSessions,
			BufferLines: cfg.Terminal.BufferLines,
		},
		TTS: configTTS{
			Engine:        cfg.TTS.Engine,
			Speed:         cfg.TTS.Speed,
			Voice:         cfg.TTS.Voice,
			MaxCacheFiles: cfg.TTS.MaxCacheFiles,
		},
		STT: configSTT{
			Provider:    cfg.STT.Provider,
			ShortcutKey: cfg.STT.ShortcutKey,
			VLLM: configSTTVLLM{
				BaseURL:      cfg.STT.VLLM.BaseURL,
				APIKey:       cfg.STT.VLLM.APIKey,
				Model:        cfg.STT.VLLM.Model,
				Language:     cfg.STT.VLLM.Language,
				ChunkMs:      cfg.STT.VLLM.ChunkMs,
				FinalRecheck: cfg.STT.VLLM.FinalRecheck,
			},
			Doubao: configSTTDoubao{
				APIKey:          cfg.STT.Doubao.APIKey,
				ResourceID:      cfg.STT.Doubao.ResourceID,
				EnableITN:       cfg.STT.Doubao.EnableITN,
				EnablePunc:      cfg.STT.Doubao.EnablePunc,
				EnableDDC:       cfg.STT.Doubao.EnableDDC,
				OutputZHVariant: cfg.STT.Doubao.OutputZHVariant,
				EndWindowSize:   cfg.STT.Doubao.EndWindowSize,
				Streaming:       cfg.STT.Doubao.Streaming,
			},
			Alibaba: configSTTAlibaba{
				HotwordTableID: cfg.STT.Alibaba.HotwordTableID,
				APIKey:         cfg.STT.Alibaba.APIKey,
				BaseURL:        cfg.STT.Alibaba.BaseURL,
				Model:          cfg.STT.Alibaba.Model,
				FileModel:      cfg.STT.Alibaba.FileModel,
				Language:       cfg.STT.Alibaba.Language,
				EnableITN:      cfg.STT.Alibaba.EnableITN,
				EnablePunc:     cfg.STT.Alibaba.EnablePunc,
				EnableDDC:      cfg.STT.Alibaba.EnableDDC,
				EndWindowSize:  cfg.STT.Alibaba.EndWindowSize,
				Streaming:      cfg.STT.Alibaba.Streaming,
			},
			Tencent: configSTTTencent{
				HotwordTableID: cfg.STT.Tencent.HotwordTableID,
				SecretID:       cfg.STT.Tencent.SecretID,
				SecretKey:      cfg.STT.Tencent.SecretKey,
				AppID:          cfg.STT.Tencent.AppID,
				Model:          cfg.STT.Tencent.Model,
				EnableITN:      cfg.STT.Tencent.EnableITN,
				EnableDDC:      cfg.STT.Tencent.EnableDDC,
				EndWindowSize:  cfg.STT.Tencent.EndWindowSize,
				Streaming:      cfg.STT.Tencent.Streaming,
			},

			MicEchoCancel:        cfg.STT.MicEchoCancel,
			MicNoiseSuppress:     cfg.STT.MicNoiseSuppress,
			MicAutoGain:          cfg.STT.MicAutoGain,
			MicBandFilter:        cfg.STT.MicBandFilter,
			VoiceGate:            cfg.STT.VoiceGate,
			VoiceGateSensitivity: cfg.STT.VoiceGateSensitivity,
			TriggerWords:         cfg.STT.TriggerWords,
			SilenceSendSeconds:   cfg.STT.SilenceSendSeconds,
			IdleExitSeconds:      cfg.STT.IdleExitSeconds,
			BargeIn:              cfg.STT.BargeIn,
			BargeInWords:         cfg.STT.BargeInWords,
			HotwordMode:          cfg.STT.HotwordMode,
			Hotwords:             cfg.STT.Hotwords,
			ContextMode:          cfg.STT.ContextMode,
			ContextText:          cfg.STT.ContextText,
		},
		RAG: configRAG{
			VectorEnabled:  cfg.RAG.VectorEnabled,
			BaseURL:        cfg.RAG.BaseURL,
			Model:          cfg.RAG.Model,
			APIKey:         cfg.RAG.APIKey,
			ChunkSize:      cfg.RAG.ChunkSize,
			ChunkOverlap:   cfg.RAG.ChunkOverlap,
			BatchSize:      cfg.RAG.BatchSize,
			SearchLimit:    cfg.RAG.SearchLimit,
			SearchPoolSize: cfg.RAG.SearchPoolSize,
		},
		Live: configLive{TCPPort: cfg.Live.TCPPort},
		PortForward: configPortForward{
			// Pinned rather than echoed: the feature itself is always available
			// (see ApplyDefaults). Which wire carries it is Transport below.
			Enabled: true,
			Port:    cfg.PortForward.Port,
			// The server-side switch the clients follow. ApplyDefaults has
			// already normalized it, so this is always "ssh" or "h2".
			Transport: cfg.PortForward.Transport,
		},
		Summarize: configSummarize{
			TTSBackend:    cfg.Summarize.TTSBackend,
			AutoJunkRatio: cfg.Summarize.AutoJunkRatio,
		},
		HelperModel: configHelperModel{
			ProviderID: cfg.HelperModel.ProviderID,
			Model:      cfg.HelperModel.SummaryModel(),
			Tasks:      buildConfigHelperTasks(cfg.HelperModel),
		},
		Meeting: configMeeting{
			AttendeeName:     cfg.Meeting.AttendeeName,
			AutoMinutes:      cfg.Meeting.AutoMinutes,
			Proofread:        cfg.Meeting.Proofread,
			Language:         cfg.Meeting.Language,
			FileExcerpts:     cfg.Meeting.FileExcerpts,
			MinutesMaxTokens: cfg.Meeting.MinutesMaxTokens,
			AgentMinutes:     cfg.Meeting.AgentMinutes,

			AgentMinutesMaxRounds: cfg.Meeting.AgentMinutesMaxRounds,
		},
		DingTalk: configDingTalk{
			AppKey:    cfg.DingTalk.AppKey,
			AppSecret: cfg.DingTalk.AppSecret,
			AgentID:   cfg.DingTalk.AgentID,
			Users:     cfg.DingTalk.Users,
		},
		Feishu: configFeishu{
			AppID:     cfg.Feishu.AppID,
			AppSecret: cfg.Feishu.AppSecret,
			Users:     cfg.Feishu.Users,
		},
		WeChat: configWeChat{
			HasToken: cfg.WeChat.BotToken != "",
			BotID:    cfg.WeChat.BotID,
			UserID:   cfg.WeChat.UserID,
		},
		Webhook: configWebhook{
			URL:            cfg.Webhook.URL,
			Method:         cfg.Webhook.Method,
			Format:         cfg.Webhook.Format,
			Body:           cfg.Webhook.Body,
			Headers:        cfg.Webhook.Headers,
			TimeoutSeconds: cfg.Webhook.TimeoutSeconds,
			RetryCount:     cfg.Webhook.RetryCount,
		},
		PushMode:   cfg.PushMode,
		PushAlways: cfg.PushAlways,
		FileSearch: configFileSearch{
			DisplayLimit: cfg.FileSearch.DisplayLimit,
		},
		TLS: configTLS{
			CertDir: cfg.TLS.CertDir,
			Active:  cfg.ResolveTLSActive(),
		},
		Fonts: configFonts{
			Dir: cfg.ResolveFontsDir(),
		},
		Skills:   buildConfigSkills(cfg),
		MCP:      buildConfigMCP(cfg),
		ShellEnv: configShellEnv{Inherit: cfg.ShellEnv.Inherit},
		Drawio:   configDrawio{DownloadURL: cfg.Drawio.DownloadURL},
		Workflow: configWorkflow{
			Concurrency:        cfg.Workflow.Concurrency,
			RunTimeoutMin:      cfg.Workflow.RunTimeoutMin,
			CronWaitTimeoutMin: cfg.Workflow.CronWaitTimeoutMin,
		},
		Appearance: buildConfigAppearance(cfg),
		Forge:      buildConfigForge(cfg),
		Mail: configMail{
			Enabled:             cfg.Mail.Enabled,
			Notify:              cfg.Mail.Notify,
			SyncIntervalMinutes: cfg.Mail.SyncIntervalMinutes,
			SyncWindow:          cfg.Mail.SyncWindow,
			BodyPrefetch:        cfg.Mail.BodyPrefetch,
		},
		Tasks: configTasks{
			Enabled:          cfg.Tasks.Enabled,
			RetentionEnabled: cfg.Tasks.RetentionEnabled,
			RetentionDays:    cfg.Tasks.RetentionDays,
			NotifyOnSuccess:  cfg.Tasks.NotifyOnSuccess,
			NotifyOnFailure:  cfg.Tasks.NotifyOnFailure,
			Timezone:         cfg.Tasks.Timezone,
		},
		Todo: configTodo{
			Enabled:          cfg.Todo.Enabled,
			RetentionEnabled: cfg.Todo.RetentionEnabled,
			RetentionDays:    cfg.Todo.RetentionDays,
		},
		Share: configShare{
			Enabled:         cfg.Share.Enabled,
			AllowFiles:      cfg.Share.AllowFiles,
			AllowSessions:   cfg.Share.AllowSessions,
			AllowMeetings:   cfg.Share.AllowMeetings,
			AllowDownload:   cfg.Share.AllowDownload,
			LinkTTLDays:     cfg.Share.LinkTTLDays,
			ShowProjectName: cfg.Share.ShowProjectName,
		},
		KB: configKB{
			Enabled:        cfg.KB.Enabled,
			MaxFileMB:      cfg.KB.MaxFileMB,
			MaxTextMB:      cfg.KB.MaxTextMB,
			PollInterval:   cfg.KB.PollInterval,
			EmbedBatchSize: cfg.KB.EmbedBatchSize,
		},
		WebDAV: configWebDAV{
			Enabled:      cfg.WebDAV.Enabled,
			Root:         cfg.WebDAV.Root,
			Username:     model.DefaultWebDAVUsername,
			Password:     cfg.WebDAV.Password,
			PasswordAuto: cfg.WebDAV.PasswordAuto,
			ReadOnly:     cfg.WebDAV.ReadOnly,
			Hide:         cfg.WebDAV.Hide,
		},
		GitHistory: configGitHistory{PageSize: cfg.GitHistory.PageSize},
		UsageMeter: configUsageMeter{
			Enabled:    cfg.UsageMeter.Enabled,
			AnchorDate: cfg.UsageMeter.AnchorDate,
			// Normalized, never the raw stored value: an install from before
			// cycle_mode existed stores "" and the settings page has to show a
			// selected option, not a blank dropdown.
			CycleMode:  model.NormalizeUsageMeterCycleMode(cfg.UsageMeter.CycleMode),
			PeriodDays: cfg.UsageMeter.PeriodDays,
			Metric:     cfg.UsageMeter.Metric,
			AgentIDs:   cfg.UsageMeter.AgentIDs,
			Quota:      cfg.UsageMeter.Quota,
		},
		SelfImprove: configSelfImprove{
			Enabled:             cfg.SelfImprove.Enabled,
			Interval:            cfg.SelfImprove.Interval,
			At:                  cfg.SelfImprove.At,
			MaxDuration:         cfg.SelfImprove.MaxDuration,
			CatchUp:             cfg.SelfImprove.CatchUp,
			MaxInputTokens:      cfg.SelfImprove.MaxInputTokens,
			MaxSkillWrites:      cfg.SelfImprove.MaxSkillWrites,
			AllowCreateSkill:    cfg.SelfImprove.AllowCreateSkill,
			AllowCrossProject:   cfg.SelfImprove.AllowCrossProject,
			AllowPromoteGlobal:  cfg.SelfImprove.AllowPromoteGlobal,
			PromoteMinProjects:  cfg.SelfImprove.PromoteMinProjects,
			InjectManagedOnly:   cfg.SelfImprove.InjectManagedOnly,
			InjectPinned:        cfg.SelfImprove.InjectPinned,
			LogReads:            cfg.SelfImprove.LogReads,
			RejectedKeep:        cfg.SelfImprove.RejectedKeep,
			MaxSessionsPerRun:   cfg.SelfImprove.MaxSessionsPerRun,
			ProjectContext:      cfg.SelfImprove.ProjectContext,
			MemoryInjectEnabled: cfg.SelfImprove.MemoryInjectEnabled,
			MemoryMaxEntries:    cfg.SelfImprove.MemoryMaxEntries,
			DeleteRetentionDays: cfg.SelfImprove.DeleteRetentionDays,
		},
	}

	// Conditionally populate engine-specific sub-configs
	if cfg.TTS.Engine == strOpenAI {
		resp.TTS.OpenAI = &configOpenAITTS{
			BaseURL:    cfg.TTS.OpenAI.BaseURL,
			APIKey:     cfg.TTS.OpenAI.APIKey,
			Model:      cfg.TTS.OpenAI.Model,
			Voice:      cfg.TTS.OpenAI.Voice,
			StreamMode: cfg.TTS.OpenAI.StreamMode,
		}
	}
	// The vendor engines' blocks are returned unconditionally, like the STT
	// sections: switching engines must not hide (and then overwrite) the
	// credentials saved for the engine you are not currently using.
	resp.TTS.Alibaba = &configAlibabaTTS{
		APIKey:  cfg.TTS.Alibaba.APIKey,
		BaseURL: cfg.TTS.Alibaba.BaseURL,
		Model:   cfg.TTS.Alibaba.Model,
		Voice:   cfg.TTS.Alibaba.Voice,
	}
	resp.TTS.Tencent = &configTencentTTS{
		SecretID:  cfg.TTS.Tencent.SecretID,
		SecretKey: cfg.TTS.Tencent.SecretKey,
		VoiceType: cfg.TTS.Tencent.VoiceType,
	}
	resp.TTS.Volcano = &configVolcanoTTS{
		APIKey:     cfg.TTS.Volcano.APIKey,
		ResourceID: cfg.TTS.Volcano.ResourceID,
		Voice:      cfg.TTS.Volcano.Voice,
	}
	resp.TTS.Minimax = &configMinimaxTTS{
		APIKey:  cfg.TTS.Minimax.APIKey,
		GroupID: cfg.TTS.Minimax.GroupID,
		BaseURL: cfg.TTS.Minimax.BaseURL,
		Model:   cfg.TTS.Minimax.Model,
		Voice:   cfg.TTS.Minimax.Voice,
	}

	writeJSON(w, http.StatusOK, resp)
}

func serveConfigPatch(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20)) // 1MB max
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}

	var patch map[string]any
	if err := json.Unmarshal(body, &patch); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			strReqError: "invalid_json",
			"message":   "failed to parse request body as JSON",
		})
		return
	}

	changedFields, err := validatePatchFields(patch, "")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			strReqError: "forbidden_field",
			"message":   err.Error(),
		})
		return
	}

	// Normalize the identity strings BEFORE validation so the validated value,
	// the stored value and the YAML write all see the same (trimmed) string.
	// This is a mutation of the request patch, so it must happen before the
	// rollback snapshot/apply below.
	normalizeUserIdentityInPatch(patch)

	if err := validatePatchValues(patch); err != nil {
		writePatchValueError(w, r, err)
		return
	}

	configMutex.Lock()
	defer configMutex.Unlock()

	// Snapshot current config for rollback on write failure
	snapshot := model.ConfigInstance
	// The master-switch globals are separate from ConfigInstance (a test or a
	// partial config can leave ConfigInstance zero-valued), so snapshot them as
	// they are rather than re-deriving them from the config on rollback.
	snapshotTasksEnabled := model.TasksEnabled
	snapshotShareEnabled := model.ShareEnabled
	snapshotFeaturePolicy := model.FeaturePolicy

	applyConfigPatch(patch)
	// Republish the MCP snapshot: applyConfigPatch rewrites ConfigInstance in
	// place, but internal/ai reads through an atomic pointer (it cannot take
	// configMutex — wrong dependency direction). Without this, a PATCH would
	// update the file and leave the running process serving the old list.
	model.PublishMCPSnapshot(model.ConfigInstance.MCP)
	model.PublishCompactionSnapshot(model.ConfigInstance.Chat.Compaction)

	// The usage-meter rule change may have cleared the notification state in
	// memory. Those two fields are service-owned and absent from the patch, so
	// writeConfigYAML (which only merges keys present in the patch) would leave
	// the OLD values on disk — and a restart before the new rule notifies would
	// read them back, silently suppressing the notification for the rest of the
	// cycle. Merge them into the same atomic write.
	writePatch := patch
	if _, ok := patch["usage_meter"].(map[string]any); ok {
		writePatch = mergeUsageMeterStateIntoPatch(patch)
	}
	// The WebDAV password generated during applyConfigPatch has the same shape
	// of problem: it exists only in ConfigInstance (and in the patch that
	// triggered it, not at all). writeConfigYAML merges only the keys present in
	// the patch, so a generated password would live in memory until the next
	// restart and then silently change — breaking a mount the user had already
	// configured. Merge it into the same atomic write.
	writePatch = mergeGeneratedWebDAVPasswordIntoPatch(writePatch)
	writePatch = mergeWebDAVAutoFlagIntoPatch(writePatch)
	// Same shape again, for scope: applyConfigPatch keeps the project-scoped
	// skill repos the client never sent, but the raw patch would write the
	// client's global-only array to disk and erase them on the next restart.
	writePatch = mergeSkillReposIntoPatch(writePatch)

	if err := writeConfigYAML(writePatch); err != nil {
		// Rollback memory state — disk write failed
		model.ConfigInstance = snapshot
		// applyHotReloadGlobals does not touch these two (they are synced by
		// applyConfigPatch only when the key is present), so restore them
		// explicitly or a failed write would leave the feature switched off in
		// memory while config.yaml still says on.
		model.TasksEnabled = snapshotTasksEnabled
		model.ShareEnabled = snapshotShareEnabled
		model.FeaturePolicy = snapshotFeaturePolicy
		model.PublishMCPSnapshot(model.ConfigInstance.MCP)
		model.PublishCompactionSnapshot(model.ConfigInstance.Chat.Compaction)
		// Re-apply hot-reload globals from snapshot
		applyHotReloadGlobals()
		slog.Error("failed to write config.yaml after patch", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			strReqError: "write_failed",
			"message":   fmt.Sprintf("failed to write config.yaml: %v", err),
		})
		return
	}

	// Sort changed fields for deterministic response
	sort.Strings(changedFields)

	// MCP 服务列表可能刚被删掉了几条。删掉的服务名要从所有专家的清单里
	// 摘掉：否则它一直留着，以后新建一个同名的服务，旧勾选会套到新服务上。
	// 放在写盘成功之后：写失败时配置没变，清理就不该发生。
	if _, ok := patch["mcp"]; ok {
		if _, perr := agentstore.PruneMCPServers(model.MCPServerExists); perr != nil {
			slog.Warn("settings: prune agent MCP checklists failed", "err", perr)
		}
	}

	// Turning a feature off has irreversible side effects (clearing repository
	// bindings, revoking share links). They are deliberately AFTER the config
	// write succeeded: doing it first and then failing to persist would destroy
	// the user's data while the switch stayed on, i.e. the worst of both states.
	//
	// The effects themselves live on the plugins (Plugin.OnDisable) so adding a
	// feature does not mean editing this handler; what stays here is the timing
	// and the "did THIS patch turn it off" test.
	//
	// A failure is reported as a WARNING, not a 500. The config is already
	// persisted and in memory — that is the authoritative fact — so answering
	// 500 would make the client roll its cached value back to true and redraw
	// the switch as enabled, while the server is disabled. The user would then
	// be told "save failed" about a change that did take effect.
	disableWarnings := applyPluginDisableEffects(patch)
	disableWarnings = append(disableWarnings, applyUnclaimedConfigEffects(patch)...)

	// Classify fields into hot (no restart) and cold (needs restart).
	//
	// A registered feature's "<section>.enabled" is hot by construction: the
	// plugin lifecycle already started or stopped its workers above, so telling
	// the user to restart would be wrong. Deriving that from the registry means
	// a new feature switch does not have to be added to hotReloadFields — that
	// list stays the place for everything else (and is still hand-written, since
	// it is the documentation of what a restart is needed for).
	coldFields := make([]string, 0) // always non-nil so JSON serializes as [] not null
	for _, f := range changedFields {
		if !hotReloadFields[f] && !plugins.IsFeatureSwitchPath(f) && !isHelperModelTaskPath(f) {
			coldFields = append(coldFields, f)
		}
	}
	sort.Strings(coldFields)

	// Collect warnings from hot-reload (e.g. DingTalk connection failure)
	warnings := applyHotReloadWarnings()
	warnings = append(warnings, disableWarnings...)

	writeJSON(w, http.StatusOK, map[string]any{
		"needs_restart":       len(coldFields) > 0,
		"changed_cold_fields": coldFields,
		"warnings":            warnings,
	})
}

// writePatchValueError maps a validatePatchValues failure onto the response
// that names the problem. Split out of serveConfigPatch purely for complexity.
func writePatchValueError(w http.ResponseWriter, r *http.Request, err error) {
	// A nickname colliding with an existing agent is a conflict, not a
	// malformed value: answer 409 with the localized key so the UI can show
	// the same reason the agent-side guard does.
	if errors.Is(err, errUserNicknameTaken) {
		writeLocalizedErrorf(w, r, http.StatusConflict, "UserNicknameTaken")
		return
	}
	// A malformed nickname answers 400 with the localized key (the raw
	// English fmt.Errorf message would not be translated by the UI).
	if errors.Is(err, errInvalidUserNickname) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidUserNickname")
		return
	}
	// A rejected config value names the offending field in the user's
	// language. The generic `invalid_value` body this replaces was
	// unactionable: the API helper surfaces only `error`, so the user saw
	// "invalid_value" and could not tell which of the four usage-meter
	// fields was wrong, let alone what the rule is.
	var valueErr *configValueError
	if errors.As(err, &valueErr) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, valueErr.MsgKey, valueErr.templateData())
		return
	}
	writeJSON(w, http.StatusBadRequest, map[string]any{
		strReqError: "invalid_value",
		"message":   err.Error(),
	})
}

// applyPluginDisableEffects runs every registered plugin's OnDisable / SwitchEffect
// hook for the features THIS patch switched.
//
// It is the generalized form of the hand-written helpers it replaced
// (clearForgeBindingsOnDisable / the share half of applyFeatureDisableEffects):
// the destructive work lives on the plugin, and the handler only owns the
// timing (after writeConfigYAML succeeded) and the "did this patch touch the
// switch" test.
//
// Two hook shapes, because two kinds of switch exist:
//   - OnDisable: one direction only ("off means revoke" — forge bindings,
//     share links). Called only when the patch sets enabled=false.
//   - SwitchEffect: both directions (tasks: off cancels runs and discards
//     queued events, on restarts cron). Called with the new value either way.
//
// A plugin qualifies when it declares a Section and that section carries
// `enabled` in the patch. Absent `enabled` means "this patch did not touch the
// switch", so sub-setting edits never trigger a revoke.
func applyPluginDisableEffects(patch map[string]any) []string {
	var warnings []string
	for _, p := range plugins.All() {
		if p.Section == "" {
			continue
		}
		if p.OnDisable == nil && p.SwitchEffect == nil {
			continue
		}
		section, ok := patch[p.Section].(map[string]any)
		if !ok {
			continue
		}
		// enabled 的"出现"是判据，不是它的值：只有补丁真的碰了开关才触发
		// 副作用，改子配置项（mail.sync_window 之类）不该撤销任何东西。
		enabled, ok := section["enabled"].(bool)
		if !ok {
			continue
		}
		// 双向开关两个方向都要跑（关掉取消执行、打开重排 cron）；
		// OnDisable 只在关的方向跑。
		if p.SwitchEffect != nil {
			warnings = append(warnings, p.SwitchEffect(enabled)...)
			continue
		}
		if !enabled {
			warnings = append(warnings, p.OnDisable()...)
		}
	}
	return warnings
}

// applyUnclaimedConfigEffects 应用那些**不属于任何插件**的配置段副作用。
//
// 名字里不再是"Disable"：任务总开关迁到 plugins.Plugin.SwitchEffect 之后
// （见 TasksSwitchEffect），这里只剩 tasks.timezone —— 它不是开关，任何一次
// 修改都要重排 cron，与"开了还是关了"无关，所以既不属于 OnDisable 也不属于
// SwitchEffect。它是本包唯一还认识具体功能字段的地方，写在这里是因为时区
// 只是调度器的一个参数，够不上"功能生命周期"。
//
// 与 applyPluginDisableEffects 一样，跑在配置写盘成功之后：破坏性动作不能
// 发生在"其实没存上"的情况下。
func applyUnclaimedConfigEffects(patch map[string]any) []string {
	var warnings []string

	if tasksMap, ok := patch["tasks"].(map[string]any); ok {
		if tz, ok := tasksMap["timezone"].(string); ok {
			// Re-registers every cron entry under the new zone. A change to the
			// zone is not destructive, so a failure is only a warning.
			if err := service.GlobalScheduler.SetTimezone(tz); err != nil {
				warnings = append(warnings, fmt.Sprintf("tasks.timezone could not be applied: %v", err))
			}
		}
	}

	return warnings
}

func validatePatchFields(patch map[string]any, prefix string) ([]string, error) {
	var fields []string
	for key, value := range patch {
		path := key
		if prefix != "" {
			path = prefix + "." + key
		}

		if nested, ok := value.(map[string]any); ok {
			// A path that is itself a configurable leaf must not receive a map:
			// recursing would silently accept an empty object, and the merged
			// YAML (e.g. `wallpaper_enabled: {}`) would then fail to unmarshal
			// into the typed config on the next startup.
			//
			// `helper_model.tasks.<scene>` 是个例外：它两边都算 —— 收 null（当叶子
			// 走），也收对象（当容器递归）。所以用 isHelperModelTaskLeaf 把"这个
			// 路径是纯标量叶子"和"这个路径可 PATCH"分开判。
			if IsPatchablePath(path) && !isHelperModelTaskContainer(path) {
				return nil, fmt.Errorf("field '%s' must be a scalar value, not an object", path)
			}
			// An object is only allowed when it can contain something
			// configurable. Without this, an object with no whitelisted
			// descendant — an empty one, or one whose keys were all removed
			// from the whitelist — would recurse into nothing and be accepted,
			// writing an unvalidated subtree into config.yaml.
			if !hasPatchableDescendant(path) {
				return nil, fmt.Errorf("field '%s' is not allowed", path)
			}
			nestedFields, err := validatePatchFields(nested, path)
			if err != nil {
				return nil, err
			}
			fields = append(fields, nestedFields...)
		} else {
			if !IsPatchablePath(path) {
				return nil, fmt.Errorf("field '%s' is not allowed", path)
			}
			fields = append(fields, path)
		}
	}
	return fields, nil
}

// hasPatchableDescendant reports whether any whitelisted path lives under the
// given object path, i.e. whether the object is a legitimate container rather
// than an unknown or fully-removed subtree.
func hasPatchableDescendant(path string) bool {
	prefix := path + "."
	for p := range PatchableConfigPaths {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	// 功能声明的字段同样算"这个对象里有可改的东西"（mail.*、kb.* 这类整个
	// 配置段）。只看核心表会让 `{"mail": {...}}` 被判成"不允许的子树"，于是
	// 所有功能开关都改不了。
	for p := range config.AllFields() {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	for p := range plugins.ConfigPaths() {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	// helper_model.tasks 下面的路径是动态的（9 个场景 × 2 字段），不在上面
	// 任何一张静态表里。不认它，`{"helper_model":{"tasks":{...}}}` 会先被判成
	// "不允许的子树"——每次保存场景模型都是 400。
	if helperModelTasksHasPatchableDescendant(prefix) {
		return true
	}
	return false
}

// helperModelTasksHasPatchableDescendant says "yes" for the containers above the
// per-scene leaves: `helper_model.tasks` and `helper_model.tasks.<scene>`.
//
// 判断用已知场景表，所以 `helper_model.tasks.nonsense` 仍然不算容器 ——
// 那个名字校验层会拒。
func helperModelTasksHasPatchableDescendant(prefix string) bool {
	const root = "helper_model.tasks"
	// tasks_cleared 是个布尔叶子，不是容器 —— 它不该被这条判断当成容器。
	if prefix == root+"_cleared" {
		return false
	}
	if !strings.HasPrefix(prefix, root) {
		return false
	}
	rest := strings.TrimPrefix(prefix, root)
	if rest == "" || rest == "." {
		return true // helper_model.tasks
	}
	rest = strings.TrimPrefix(rest, ".")
	// helper_model.tasks.<scene>（叶子下面不该再有东西，但这条正则式判断只负责
	// 回答"这个对象是不是有内容的容器"）
	if i := strings.Index(rest, "."); i >= 0 {
		rest = rest[:i]
	}
	_, known := model.SummaryTaskByID(model.SummaryTask(rest))
	return known
}

// errUserNicknameTaken is the sentinel for a user.nickname that collides
// with an existing agent's name. serveConfigPatch maps it to 409 (a conflict),
// unlike a malformed value which stays a 400.
var errUserNicknameTaken = errors.New("user nickname is already used by an agent")

// errInvalidUserNickname is the sentinel for a user.nickname that fails the
// format check. serveConfigPatch maps it to a localized 400 (InvalidUserNickname)
// rather than echoing the raw English message.
var errInvalidUserNickname = errors.New("invalid user nickname")

// configValueError is a config PATCH failure tied to one specific field.
//
// serveConfigPatch renders it through i18n, so the settings panel says WHICH
// value is wrong, in the user's language. Without it every rejected value
// collapsed into the generic `invalid_value` body — that body's `error` field is
// all the API helper keeps, so the specific reason (English-only, in `message`)
// never reached the user.
type configValueError struct {
	// MsgKey is the message id in internal/i18n/locales.
	MsgKey string
	// Field is the config path that failed, e.g. "usage_meter.period_days".
	Field string
	// Data supplies the template variables the message references.
	Data map[string]any
}

func (e *configValueError) Error() string {
	return fmt.Sprintf("%s: %s", e.Field, e.MsgKey)
}

// templateData merges the field path into the message variables, so every
// rejected value carries a machine-readable `detail.field` next to its
// localized text.
func (e *configValueError) templateData() map[string]any {
	out := make(map[string]any, len(e.Data)+1)
	for k, v := range e.Data {
		out[k] = v
	}
	out["field"] = e.Field
	return out
}

// aiSummaryProviderError reports a rejected helper_model provider binding.
//
// These used to be bare fmt.Errorf values, which serveConfigPatch turned into
// the generic `invalid_value` body — and the API helper surfaces only `error`,
// so the user saw "invalid_value" and could not tell that the provider (not the
// model, not the backend) was the problem.
func aiSummaryProviderError(field, reason string) error {
	return &configValueError{
		MsgKey: "ProviderInvalid",
		Field:  field,
		Data:   map[string]any{"Reason": reason},
	}
}

// effectiveModelFromPatch returns the model a helper_model patch would leave
// behind: the patched value when present, otherwise the stored one.
func effectiveModelFromPatch(patch map[string]any, stored string) string {
	if m, ok := patch["model"].(string); ok {
		return m
	}
	return stored
}

// validateHelperProviderBinding checks that a provider can back an auxiliary
// model, and that the model is one it actually serves.
//
// field is the settings path to report the error against — "helper_model" for
// the general model, "helper_model.tasks.<scene>" for a scene's own.
//
// The rules: the row must exist, it must speak openai or anthropic (the only
// two wire formats the summarizer implements), it must have an endpoint (a
// key-only provider only injects credentials into an agent's environment), and
// when it curates a model list the chosen model has to be in it.
func validateHelperProviderBinding(field string, providerID int64, modelName string) error {
	provider := model.GetProvider(providerID)
	if provider == nil {
		return aiSummaryProviderError(field+".provider_id",
			fmt.Sprintf("provider %d not found", providerID))
	}
	if provider.Protocol != model.ProviderProtocolAnthropic && provider.Protocol != model.ProviderProtocolOpenAI {
		return aiSummaryProviderError(field+".provider_id",
			fmt.Sprintf("provider %q speaks %s, but the summary model only supports openai/anthropic", provider.Name, provider.Protocol))
	}
	// A provider without a base_url only injects credentials into an agent's
	// environment (see docs/spec/features/model-providers.md); it has nowhere to
	// send a completion request. Binding one here used to succeed and then leave
	// every summary feature silently disabled, because SummaryEndpoint reports
	// "not configured".
	if provider.BaseURL == "" {
		return aiSummaryProviderError(field+".provider_id",
			fmt.Sprintf("provider %q has no API endpoint, so it cannot back the summary model", provider.Name))
	}
	// When the provider curates its models, the summary model must be one of
	// them — otherwise the picker offers what the endpoint rejects.
	if len(provider.Models) > 0 && modelName != "" && !slices.Contains(provider.Models, modelName) {
		return aiSummaryProviderError(field+".model",
			fmt.Sprintf("%q is not in the model list of provider %q", modelName, provider.Name))
	}
	return nil
}

// validateHelperModelTasks checks the per-scene overrides in a helper_model
// patch. Each scene follows the same rules as the general model, and the scene
// key itself must be one we know: a typo would otherwise be stored and never
// read.
func validateHelperModelTasks(tasks map[string]any) error {
	for id, raw := range tasks {
		task := model.SummaryTask(id)
		if _, known := model.SummaryTaskByID(task); !known {
			return aiSummaryProviderError("helper_model.tasks",
				fmt.Sprintf("%q is not a known scene", id))
		}
		if err := validateHelperModelTaskEntry(id, task, raw); err != nil {
			return err
		}
	}
	return nil
}

// validateHelperModelTaskEntry validates one scene entry. A null entry is not an
// error: it clears the scene (back to 「跟随通用辅助模型」).
func validateHelperModelTaskEntry(id string, task model.SummaryTask, raw any) error {
	entry, ok := raw.(map[string]any)
	if !ok {
		if raw == nil {
			return nil
		}
		return aiSummaryProviderError("helper_model.tasks."+id, "must be an object or null")
	}
	modelName := ""
	if rm, present := entry["model"]; present {
		s, ok := rm.(string)
		if !ok {
			return aiSummaryProviderError("helper_model.tasks."+id+".model", "must be a string")
		}
		modelName = s
	}
	providerID, cleared, err := helperModelTaskProviderID(id, entry)
	if err != nil || cleared {
		return err
	}
	// Switching the scene to another provider without naming a model keeps the
	// previously stored model (see applyConfigPatch) — validate that effective
	// pair, not the empty patch value.
	effectiveModel := modelName
	if effectiveModel == "" {
		if tc, ok := model.ConfigInstance.HelperModel.Tasks[task]; ok {
			effectiveModel = tc.Model
		}
	}
	return validateHelperProviderBinding("helper_model.tasks."+id, providerID, effectiveModel)
}

// helperModelTaskProviderID reads a scene entry's provider_id. cleared reports
// that the entry is a null binding: the whole scene is being cleared, so the
// caller must not validate the rest (clients echo the previous model alongside
// the null and the null wins).
func helperModelTaskProviderID(id string, entry map[string]any) (providerID int64, cleared bool, err error) {
	rp, present := entry["provider_id"]
	if !present {
		// A scene entry without a provider is not a binding: applyConfigPatch
		// would ignore it. Reject rather than return 200 for a no-op.
		return 0, false, aiSummaryProviderError("helper_model.tasks."+id+".provider_id",
			"is required to bind a scene model")
	}
	if rp == nil {
		return 0, true, nil
	}
	n, ok := rp.(float64)
	if !ok || n <= 0 {
		return 0, false, aiSummaryProviderError("helper_model.tasks."+id+".provider_id",
			"must be a positive provider id")
	}
	return int64(n), false, nil
}

// normalizeUserIdentityInPatch trims the identity strings IN PLACE, before
// validation, storage and the YAML write. The nickname is a routing target and
// the parser trims each target, so a value like "  User  " would key the byName
// map differently from how it is looked up — the user would become
// unaddressable. Trimming here makes the validated value, the stored value, the
// on-disk value and the frontend all agree. An all-whitespace nickname trims to
// "" and is then rejected by validUserNickname.
func normalizeUserIdentityInPatch(patch map[string]any) {
	user, ok := patch["user"].(map[string]any)
	if !ok {
		return
	}
	if v, ok := user["nickname"].(string); ok {
		user["nickname"] = strings.TrimSpace(v)
	}
	if v, ok := user["profile"].(string); ok {
		user["profile"] = strings.TrimSpace(v)
	}
}

// validUserNickname reports whether s is a usable user nickname. An EMPTY
// value is valid: it means "not configured", and the fallback literal is
// applied where the name is used (group routing / UI). The rest is written
// verbatim into the group-routing tag's targets attribute, so the protocol
// delimiters (double quote, angle brackets, comma) and control characters are
// rejected — the parser splits targets on commas and closes the attribute on a
// quote. Internal spaces are allowed.
func validUserNickname(s string) bool {
	if utf8.RuneCountInString(s) > model.MaxUserNicknameRunes {
		return false
	}
	for _, r := range s {
		if r == '"' || r == '<' || r == '>' || r == ',' || r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// validMeetingAttendeeName reports whether s is a usable 参会称呼. An EMPTY
// value is valid: it means "not configured". The value is rendered verbatim as
// a member-list row and as the speaker of a transcript line, so control
// characters are rejected; every other character is allowed, because this name
// never enters the group-routing protocol.
func validMeetingAttendeeName(s string) bool {
	if utf8.RuneCountInString(strings.TrimSpace(s)) > model.MaxMeetingAttendeeRunes {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// validUserProfile reports whether s fits the prompt-injection budget. The
// profile is optional, so an empty value is valid.
func validUserProfile(s string) bool {
	return utf8.RuneCountInString(strings.TrimSpace(s)) <= model.MaxUserProfileRunes
}

// usageMeterAgentIDs decodes the rule's agent filter. The wire shape is a JSON
// array of ids; anything else (a bare string, a non-string element) is a client
// error rather than something to coerce, because coercing would persist a rule
// that silently monitors the wrong set.
func usageMeterAgentIDs(raw any) ([]string, bool) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(arr))
	for _, e := range arr {
		s, ok := e.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// validateUsageMeterRule checks a usage-meter rule that has already been merged
// with the stored config, so a partial PATCH is validated against the values it
// will actually run with.
//
// Every field is optional. A rule with nothing configured is valid (it means
// "off in practice" — the meter reports nothing), and so is any subset:
// an anchor with no quota, a quota with no anchor, an anchor with no period.
// The point of the feature is to show the largest thing the user's input
// supports, so a missing field is a smaller readout, not an error.
//
// What is NOT allowed is a value the arithmetic cannot use: an unparsable
// anchor, an unknown metric or cycle mode, or a negative quota / period. Those
// would silently produce wrong numbers rather than obviously missing ones.
func validateUsageMeterRule(r model.UsageMeterConfig) error {
	if r.Quota < 0 {
		return &configValueError{MsgKey: "UsageMeterQuotaNegative", Field: "usage_meter.quota"}
	}
	if r.PeriodDays < 0 {
		return &configValueError{
			MsgKey: "UsageMeterPeriodRange", Field: "usage_meter.period_days",
			Data: map[string]any{"Max": model.MaxUsageMeterPeriodDays},
		}
	}
	if !model.IsValidUsageMeterCycleMode(r.CycleMode) {
		return &configValueError{MsgKey: "UsageMeterCycleModeInvalid", Field: "usage_meter.cycle_mode"}
	}
	// An empty anchor is legal ("since the beginning of the ledger"). Only a
	// value that is present but unparsable is an error.
	if r.AnchorDate != "" {
		// Parsed in local time to match how the service interprets the anchor: a
		// date-only value means 00:00, a date-time value means that wall-clock
		// instant, both in the server's timezone.
		if _, err := model.ParseUsageMeterAnchor(r.AnchorDate); err != nil {
			return &configValueError{MsgKey: "UsageMeterAnchorInvalid", Field: "usage_meter.anchor_date"}
		}
	}
	// PeriodDays only governs "fixed" cycles. In "monthly" mode the cycle
	// length comes from the calendar, so a stored day count is dormant.
	if model.NormalizeUsageMeterCycleMode(r.CycleMode) == model.UsageMeterCycleFixed {
		if r.PeriodDays > model.MaxUsageMeterPeriodDays {
			return &configValueError{
				MsgKey: "UsageMeterPeriodRange",
				Field:  "usage_meter.period_days",
				Data:   map[string]any{"Max": model.MaxUsageMeterPeriodDays},
			}
		}
	}
	// Metric may be empty on a rule that was never configured; the service
	// treats that as "disabled" until ApplyDefaults fills the default in.
	if r.Metric != "" && !model.IsValidUsageMeterMetric(r.Metric) {
		return &configValueError{MsgKey: "UsageMeterMetricInvalid", Field: "usage_meter.metric"}
	}
	if len(r.AgentIDs) > model.MaxUsageMeterAgents {
		return &configValueError{
			MsgKey: "UsageMeterAgentsTooMany", Field: "usage_meter.agent_ids",
			Data: map[string]any{"Max": model.MaxUsageMeterAgents},
		}
	}
	for _, id := range r.AgentIDs {
		if strings.TrimSpace(id) == "" {
			return &configValueError{MsgKey: "UsageMeterAgentsInvalid", Field: "usage_meter.agent_ids"}
		}
	}
	return nil
}

// applySTTVLLMPatch writes the OpenAI-compatible engine's own fields.
func applySTTVLLMPatch(cfg *model.STTEngineConfig, patch map[string]any) {
	if v, ok := patch["base_url"].(string); ok {
		cfg.BaseURL = v
	}
	if v, ok := patch["api_key"].(string); ok {
		cfg.APIKey = v
	}
	if v, ok := patch["model"].(string); ok {
		cfg.Model = v
	}
	if v, ok := patch["language"].(string); ok {
		cfg.Language = v
	}
	if v, ok := patch["chunk_ms"].(float64); ok {
		cfg.ChunkMs = int(v)
	}
	if v, ok := patch["final_recheck"].(bool); ok {
		cfg.FinalRecheck = v
	}
}

// applySTTDoubaoPatch writes the Volcano Engine engine's own fields.
func applySTTDoubaoPatch(cfg *model.STTDoubaoConfig, patch map[string]any) {
	if v, ok := patch["api_key"].(string); ok {
		cfg.APIKey = v
	}
	if v, ok := patch["resource_id"].(string); ok {
		cfg.ResourceID = v
	}
	if v, ok := patch["enable_itn"].(bool); ok {
		cfg.EnableITN = v
	}
	if v, ok := patch["enable_punc"].(bool); ok {
		cfg.EnablePunc = v
	}
	if v, ok := patch["enable_ddc"].(bool); ok {
		cfg.EnableDDC = v
	}
	if v, ok := patch["output_zh_variant"].(string); ok {
		cfg.OutputZHVariant = v
	}
	if v, ok := patch["end_window_size"].(float64); ok {
		cfg.EndWindowSize = int(v)
	}
	if v, ok := patch["streaming"].(bool); ok {
		cfg.Streaming = v
	}
}

// applySTTAlibabaPatch writes the Alibaba Cloud engine's own fields.
func applySTTAlibabaPatch(cfg *model.STTAlibabaConfig, patch map[string]any) {
	if v, ok := patch["api_key"].(string); ok {
		cfg.APIKey = v
	}
	if v, ok := patch["base_url"].(string); ok {
		cfg.BaseURL = v
	}
	if v, ok := patch["model"].(string); ok {
		cfg.Model = v
	}
	if v, ok := patch["file_model"].(string); ok {
		cfg.FileModel = v
	}
	if v, ok := patch["language"].(string); ok {
		cfg.Language = v
	}
	if v, ok := patch["enable_itn"].(bool); ok {
		cfg.EnableITN = v
	}
	if v, ok := patch["enable_punc"].(bool); ok {
		cfg.EnablePunc = v
	}
	if v, ok := patch["enable_ddc"].(bool); ok {
		cfg.EnableDDC = v
	}
	if v, ok := patch["end_window_size"].(float64); ok {
		cfg.EndWindowSize = int(v)
	}
	if v, ok := patch["hotword_table_id"].(string); ok {
		cfg.HotwordTableID = v
	}
	if v, ok := patch["streaming"].(bool); ok {
		cfg.Streaming = v
	}
}

// applySTTTencentPatch writes the Tencent Cloud engine's own fields.
func applySTTTencentPatch(cfg *model.STTTencentConfig, patch map[string]any) {
	if v, ok := patch["secret_id"].(string); ok {
		cfg.SecretID = v
	}
	if v, ok := patch["secret_key"].(string); ok {
		cfg.SecretKey = v
	}
	if v, ok := patch["app_id"].(string); ok {
		cfg.AppID = v
	}
	if v, ok := patch["model"].(string); ok {
		cfg.Model = v
	}
	if v, ok := patch["enable_itn"].(bool); ok {
		cfg.EnableITN = v
	}
	if v, ok := patch["enable_ddc"].(bool); ok {
		cfg.EnableDDC = v
	}
	if v, ok := patch["end_window_size"].(float64); ok {
		cfg.EndWindowSize = int(v)
	}
	if v, ok := patch["hotword_table_id"].(string); ok {
		cfg.HotwordTableID = v
	}
	if v, ok := patch["streaming"].(bool); ok {
		cfg.Streaming = v
	}
}

func validatePatchValues(patch map[string]any) error { //nolint:gocognit,gocyclo // exhaustive config validation
	// language: only locales the bundled translation tables actually carry.
	// An unknown value would make every background-localized string fall back
	// to the message key, so it is rejected rather than stored.
	if v, ok := patch["language"].(string); ok {
		if !validUILanguages[v] {
			return fmt.Errorf("language must be one of: zh,en")
		}
	}
	if user, ok := patch["user"].(map[string]any); ok {
		if v, ok := user["nickname"].(string); ok {
			if !validUserNickname(v) {
				return errInvalidUserNickname
			}
			// Bidirectional uniqueness: the nickname must not shadow an existing
			// agent (the agent-side guard rejects the reverse). Exact match, to
			// mirror AgentNameTaken. v is already trimmed by
			// normalizeUserIdentityInPatch. An empty value means "use the
			// fallback", which is the reserved "User" name — no collision check
			// is needed for the empty string itself.
			if v != "" && agentstore.AgentNameTaken(v, "") {
				return errUserNicknameTaken
			}
		}
		if v, ok := user["profile"].(string); ok && !validUserProfile(v) {
			return &configValueError{
				MsgKey: "InvalidUserProfile",
				Field:  "user.profile",
				Data:   map[string]any{"Max": model.MaxUserProfileRunes},
			}
		}
	}
	if chat, ok := patch["chat"].(map[string]any); ok {
		if v, ok := chat["group_max_speeches"].(float64); ok && v < 1 {
			return fmt.Errorf("chat.group_max_speeches must be a positive integer")
		}
		// The card cap must stay ≥ 1: 0 would mean "hide the section", which is
		// not what the setting is for (an empty active set already hides it).
		if v, ok := chat["recent_project_cards_max_count"].(float64); ok && v < 1 {
			return fmt.Errorf("chat.recent_project_cards_max_count must be at least 1")
		}
		// Same reasoning for the window: 0 hours would mean "nothing is recent",
		// which reads as the feature being off rather than as a preference.
		if v, ok := chat["recent_project_cards_window_hours"].(float64); ok && v < 1 {
			return fmt.Errorf("chat.recent_project_cards_window_hours must be at least 1")
		}
	}
	if meeting, ok := patch["meeting"].(map[string]any); ok {
		// 参会称呼: an empty value means "not configured" (the UI applies its own
		// fallback). Anything else must survive being written verbatim into the
		// member list, a transcript label and chat.md, so control characters are
		// refused — a newline there forges an extra line in a document that is
		// later read as the record of the meeting. Unlike user.nickname, the
		// group-routing delimiters and agent-name uniqueness do not apply: a
		// meeting name is only ever read.
		if v, ok := meeting["attendee_name"].(string); ok {
			if !validMeetingAttendeeName(v) {
				return &configValueError{
					MsgKey: "InvalidMeetingAttendeeName",
					Field:  "meeting.attendee_name",
					Data:   map[string]any{"Max": model.MaxMeetingAttendeeRunes},
				}
			}
		}
		// Empty means "follow the transcript"; anything else must be a locale
		// the prompt builder knows how to instruct the model in.
		if v, ok := meeting["language"].(string); ok && v != "" && v != "zh" && v != "en" {
			return fmt.Errorf("meeting.language must be one of: zh,en (or empty to follow the transcript)")
		}
		if v, ok := meeting["minutes_max_tokens"].(float64); ok {
			n := int(v)
			// 0 = auto (follow the summary model's published output limit);
			// anything else is a manual cap inside the advertised range.
			if n != 0 && (n < model.MinMeetingMinutesMaxTokens || n > model.MaxMeetingMinutesMaxTokens) {
				return &configValueError{
					MsgKey: "MeetingMinutesMaxTokensRange",
					Field:  "meeting.minutes_max_tokens",
					Data: map[string]any{
						"Min": model.MinMeetingMinutesMaxTokens,
						"Max": model.MaxMeetingMinutesMaxTokens,
					},
				}
			}
		}
		// 0 = the built-in default; a negative budget would make the agent stop
		// before its first round, which reads as "the agent did nothing".
		if v, ok := meeting["agent_minutes_max_rounds"].(float64); ok && v < 0 {
			return fmt.Errorf("meeting.agent_minutes_max_rounds must not be negative")
		}
	}
	if rawLive, present := patch["live"]; present {
		// The section is an object with a single numeric leaf. A scalar or
		// array here would otherwise be silently dropped by applyConfigPatch
		// (a 200 that changed nothing).
		live, ok := rawLive.(map[string]any)
		if !ok {
			return fmt.Errorf("live must be an object")
		}
		if raw, present := live["tcp_port"]; present {
			v, ok := raw.(float64)
			if !ok || v < 0 || v > 65535 || v != float64(int(v)) {
				return fmt.Errorf("live.tcp_port must be an integer between 0 and 65535")
			}
			if v != 0 {
				port := int(v)
				// The relay is bound on the same machine as the main HTTP
				// server and the SSH tunnel; sharing a port with either would
				// make the bind fail at meeting start and silently drop the
				// meeting to UDP.
				mainPort := model.ConfigInstance.Port
				if mainPort == 0 {
					mainPort = model.ServerPort
				}
				if mainPort > 0 && port == mainPort {
					return fmt.Errorf("live.tcp_port %d conflicts with the main server port", port)
				}
				sshPort := model.ConfigInstance.PortForward.Port
				if sshPort == 0 && mainPort > 0 {
					sshPort = mainPort + 1
				}
				if sshPort > 0 && port == sshPort {
					return fmt.Errorf("live.tcp_port %d conflicts with the SSH tunnel port", port)
				}
			}
		}
	}
	tts, ok := patch["tts"].(map[string]any)
	if ok {
		if engine, ok := tts["engine"].(string); ok {
			if !validTTSEngines[engine] {
				return fmt.Errorf("tts.engine must be one of: edge,openai,alibaba,tencent,volcano,minimax")
			}
		}
		if speed, ok := tts["speed"].(float64); ok {
			if speed < 0.5 || speed > 3.0 {
				return fmt.Errorf("tts.speed must be between 0.5 and 3.0")
			}
		}
		// Validate engine-specific sub-configs
		if openai, ok := tts["openai"].(map[string]any); ok {
			if v, ok := openai["base_url"].(string); ok && v != "" {
				if _, err := url.ParseRequestURI(v); err != nil {
					return fmt.Errorf("tts.openai.base_url must be a valid URL")
				}
			}
			if v, ok := openai["stream_mode"].(string); ok {
				if !validOpenAIStreamModes[v] {
					return fmt.Errorf("tts.openai.stream_mode must be one of: auto,sse,audio")
				}
			}
		}
		if alibaba, ok := tts[engineAlibaba].(map[string]any); ok {
			if v, ok := alibaba["base_url"].(string); ok && v != "" {
				if _, err := url.ParseRequestURI(v); err != nil {
					return fmt.Errorf("tts.alibaba.base_url must be a valid URL")
				}
			}
		}
		if tencent, ok := tts[engineTencent].(map[string]any); ok {
			if v, ok := tencent["voice_type"].(float64); ok && v < 0 {
				return fmt.Errorf("tts.tencent.voice_type must be a positive integer")
			}
		}
		if minimax, ok := tts[engineMinimax].(map[string]any); ok {
			if v, ok := minimax["base_url"].(string); ok && v != "" {
				if _, err := url.ParseRequestURI(v); err != nil {
					return fmt.Errorf("tts.minimax.base_url must be a valid URL")
				}
			}
		}
	}

	if sttVal, ok := patch["stt"].(map[string]any); ok {
		if v, ok := sttVal["provider"].(string); ok && v != "" {
			if !validSTTProviders[v] {
				return fmt.Errorf("stt.provider must be one of: vllm,doubao,alibaba,tencent")
			}
		}
		if v, ok := sttVal["shortcut_key"].(string); ok && v == "" {
			return fmt.Errorf("stt.shortcut_key must not be empty")
		}
		if v, ok := sttVal["voice_gate_sensitivity"].(string); ok {
			if !validVoiceSensitivities[v] {
				return fmt.Errorf("stt.voice_gate_sensitivity must be one of: conservative,standard,aggressive")
			}
		}
		if v, ok := sttVal["barge_in"].(string); ok {
			if !validBargeInModes[v] {
				return fmt.Errorf("stt.barge_in must be one of: off,any,keyword")
			}
		}
		if v, ok := sttVal["silence_send_seconds"].(float64); ok && v < 0 {
			return fmt.Errorf("stt.silence_send_seconds must not be negative")
		}
		if v, ok := sttVal["idle_exit_seconds"].(float64); ok && v < 0 {
			return fmt.Errorf("stt.idle_exit_seconds must not be negative")
		}
		if vllm, ok := sttVal["vllm"].(map[string]any); ok {
			if v, ok := vllm["base_url"].(string); ok && v != "" {
				if _, err := url.ParseRequestURI(v); err != nil {
					return fmt.Errorf("stt.vllm.base_url must be a valid URL")
				}
			}
			if v, ok := vllm["chunk_ms"].(float64); ok && v <= 0 {
				return fmt.Errorf("stt.vllm.chunk_ms must be positive")
			}
		}
		if alibaba, ok := sttVal["alibaba"].(map[string]any); ok {
			if v, ok := alibaba["base_url"].(string); ok && v != "" {
				if _, err := url.ParseRequestURI(v); err != nil {
					return fmt.Errorf("stt.alibaba.base_url must be a valid URL")
				}
			}
		}
	}

	if skills, ok := patch["skills"].(map[string]any); ok {
		if v, ok := skills["refresh_hours"].(float64); ok && v < 0 {
			return fmt.Errorf("skills.refresh_hours must be non-negative")
		}
		if dirs, ok := skills["dirs"].([]any); ok {
			for i, raw := range dirs {
				d, _ := raw.(string)
				if d == "" {
					return &configValueError{
						MsgKey: "SkillDirEmpty",
						Field:  fmt.Sprintf("skills.dirs[%d]", i),
					}
				}
				// Global directories must be absolute. A bare name used to be
				// joined onto the user's home, which silently made "skills" mean
				// "~/skills" — a place the user never picked and could not see
				// in the field afterwards. Only the per-project list (written
				// through PUT /api/skills/project-dirs) resolves a relative
				// entry against the project, where "inside this project" is the
				// natural reading.
				if !filepath.IsAbs(d) {
					return &configValueError{
						MsgKey: "SkillDirNotAbsolute",
						Field:  fmt.Sprintf("skills.dirs[%d]", i),
					}
				}
			}
		}
		if repos, ok := skills["repos"].([]any); ok {
			for i, raw := range repos {
				repo, ok := raw.(map[string]any)
				if !ok {
					return fmt.Errorf("skills.repos[%d] must be an object", i)
				}
				u, _ := repo["url"].(string)
				if strings.TrimSpace(u) == "" {
					return fmt.Errorf("skills.repos[%d].url must not be empty", i)
				}
				if _, err := url.ParseRequestURI(u); err != nil {
					return fmt.Errorf("skills.repos[%d].url must be a valid URL", i)
				}
			}
		}
	}

	// MCP server list. Structural rules (name/transport/required field) live in
	// model.ValidateMCPServers so the API layer does not duplicate them; the two
	// checks below are handler-level because they depend on the environment or on
	// a standard library parser.
	if mcpPatch, ok := patch["mcp"].(map[string]any); ok {
		if raw, ok := mcpPatch["servers"].([]any); ok {
			servers, err := parseMCPServers(raw)
			if err != nil {
				return err
			}
			if err := model.ValidateMCPServers(servers); err != nil {
				return err
			}
			for i, srv := range servers {
				if srv.Transport != model.MCPTransportStdio {
					// url.ParseRequestURI rejects "not a url" while allowing
					// http/https/ws; the scheme check keeps it to the two the
					// ACP transports actually use.
					u, err := url.ParseRequestURI(srv.URL)
					if err != nil || (u.Scheme != relayProxySchemeHTTP && u.Scheme != relayProxySchemeHTTPS) {
						return fmt.Errorf("mcp.servers[%d].url must be an http(s) URL", i)
					}
					continue
				}
				// Reject a command that cannot be found. This is the most common
				// configuration mistake and the only one we can catch before the
				// agent tries to start it — failing here turns a silent no-op into
				// an error at save time.
				if _, err := exec.LookPath(srv.Command); err != nil {
					return fmt.Errorf("mcp.servers[%d].command %q not found in PATH", i, srv.Command)
				}
			}
		}
	}

	// Usage meter. Validation is cross-field on the MERGED value (existing
	// config overlaid with the patch), because a partial patch — e.g. only
	// `quota` — must be validated against the anchor and metric it will
	// actually run with, not against empty strings.
	if um, ok := patch["usage_meter"].(map[string]any); ok {
		effective := model.ConfigInstance.UsageMeter
		// A present-but-wrong-typed value is an ERROR, not "skip this field".
		// Skipping would leave the bad value in the patch, which writeConfigYAML
		// writes verbatim: a string quota persists as `quota: "5000000"` and the
		// NEXT STARTUP FAILS to unmarshal the config and exits. The frontend
		// happens to send numbers today; the server must not depend on that.
		if raw, present := um["enabled"]; present {
			v, ok := raw.(bool)
			if !ok {
				return &configValueError{MsgKey: "UsageMeterEnabledNotBool", Field: "usage_meter.enabled"}
			}
			effective.Enabled = v
		}
		if raw, present := um["anchor_date"]; present {
			v, ok := raw.(string)
			if !ok {
				return &configValueError{MsgKey: "UsageMeterAnchorNotString", Field: "usage_meter.anchor_date"}
			}
			effective.AnchorDate = v
		}
		if raw, present := um["cycle_mode"]; present {
			v, ok := raw.(string)
			if !ok {
				return &configValueError{MsgKey: "UsageMeterCycleModeInvalid", Field: "usage_meter.cycle_mode"}
			}
			effective.CycleMode = v
		}
		if raw, present := um["period_days"]; present {
			v, ok := raw.(float64)
			if !ok {
				return &configValueError{MsgKey: "UsageMeterPeriodNotNumber", Field: "usage_meter.period_days"}
			}
			effective.PeriodDays = int(v)
		}
		if raw, present := um["metric"]; present {
			v, ok := raw.(string)
			if !ok {
				return &configValueError{MsgKey: "UsageMeterMetricNotString", Field: "usage_meter.metric"}
			}
			effective.Metric = v
		}
		if raw, present := um["agent_ids"]; present {
			ids, ok := usageMeterAgentIDs(raw)
			if !ok {
				return &configValueError{MsgKey: "UsageMeterAgentsInvalid", Field: "usage_meter.agent_ids"}
			}
			effective.AgentIDs = ids
		}
		if raw, present := um["quota"]; present {
			v, ok := raw.(float64)
			if !ok {
				return &configValueError{MsgKey: "UsageMeterQuotaNotNumber", Field: "usage_meter.quota"}
			}
			effective.Quota = v
		}
		if err := validateUsageMeterRule(effective); err != nil {
			return err
		}
	}

	// ── Cross-field consistency checks ──────────────────────────
	cfg := model.ConfigInstance

	// 1b. When summarize.tts_backend is "api", helper_model.api.base_url must not be empty.
	effectiveTTSBackend := cfg.Summarize.TTSBackend
	ttsBackendSwitchedToAPI := false
	if aiSummary, ok := patch["helper_model"].(map[string]any); ok {
		// Validate the pair the patch would produce, not just the changed key:
		// a model edit is only meaningful against its provider's list.
		providerID := int64(0)
		if pid := cfg.HelperModel.ProviderID; pid != nil {
			providerID = *pid
		}
		if raw, present := aiSummary["provider_id"]; present {
			if raw == nil {
				providerID = 0
			} else {
				n, ok := raw.(float64)
				if !ok || n <= 0 {
					return aiSummaryProviderError("helper_model.provider_id", "must be a positive provider id")
				}
				providerID = int64(n)
			}
		}
		if providerID > 0 {
			if err := validateHelperProviderBinding("helper_model", providerID, effectiveModelFromPatch(aiSummary, cfg.HelperModel.Model)); err != nil {
				return err
			}
		}
		// 场景（tasks）的校验：每个场景绑定的提供商必须能用，模型必须在该
		// 提供商自己的模型表里 —— 和通用辅助模型同一套规则。这里逐项检查，
		// 而不是等它运行时才发现「场景配了却指向一个不存在的提供商」。
		if raw, ok := aiSummary["tasks"].(map[string]any); ok {
			if err := validateHelperModelTasks(raw); err != nil {
				return err
			}
		}
	}

	if summarize, ok := patch["summarize"].(map[string]any); ok {
		if v, ok := summarize["tts_backend"].(string); ok {
			if v == "api" && cfg.Summarize.TTSBackend != "api" {
				ttsBackendSwitchedToAPI = true
			}
			effectiveTTSBackend = v
		}
	}
	if effectiveTTSBackend == "api" && !ttsBackendSwitchedToAPI {
		configured := cfg.HelperModel.SummaryConfigured()
		if aiSummary, ok := patch["helper_model"].(map[string]any); ok {
			if raw, present := aiSummary["provider_id"]; present {
				if n, ok := raw.(float64); ok && n > 0 {
					configured = true
				} else if raw == nil {
					configured = false
				}
			}
		}
		if !configured {
			return aiSummaryProviderError("helper_model.provider_id",
				`is required when summarize.tts_backend is "api"`)
		}
	}

	// 2. Engine-specific model path requirements.
	// When the patch switches tts.engine to a new value, skip required-field
	// validation for the *target* engine — the user hasn't had a chance to
	// fill in the sub-config yet (frontend auto-saves one field at a time).
	// Only enforce when the engine is already set to that value (i.e. the
	// user is saving sub-config fields for the current engine).
	effectiveEngine := cfg.TTS.Engine
	engineSwitched := false
	if tts, ok := patch["tts"].(map[string]any); ok {
		if v, ok := tts["engine"].(string); ok && v != cfg.TTS.Engine {
			effectiveEngine = v
			engineSwitched = true
		}
	}
	switch effectiveEngine {
	case strOpenAI:
		if engineSwitched {
			break // will be validated after user fills in sub-config
		}
		// base_url, model and voice are all required: the provider has no
		// sensible default for any of them (a guessed model name would fail
		// upstream with a confusing error, and voice is server-dependent).
		effectiveBaseURL := cfg.TTS.OpenAI.BaseURL
		effectiveModel := cfg.TTS.OpenAI.Model
		effectiveVoice := cfg.TTS.OpenAI.Voice
		if tts, ok := patch["tts"].(map[string]any); ok {
			if openai, ok := tts["openai"].(map[string]any); ok {
				if v, ok := openai["base_url"].(string); ok {
					effectiveBaseURL = v
				}
				if v, ok := openai["model"].(string); ok {
					effectiveModel = v
				}
				if v, ok := openai["voice"].(string); ok {
					effectiveVoice = v
				}
			}
		}
		if effectiveBaseURL == "" {
			return fmt.Errorf("tts.openai.base_url is required when tts.engine is \"openai\"")
		}
		if effectiveModel == "" {
			return fmt.Errorf("tts.openai.model is required when tts.engine is \"openai\"")
		}
		if effectiveVoice == "" {
			return fmt.Errorf("tts.openai.voice is required when tts.engine is \"openai\"")
		}
	case engineAlibaba:
		if engineSwitched {
			break
		}
		// The endpoint, model and voice have documented defaults, so only the
		// key is required — an unconfigured key would otherwise fail with an
		// opaque 401 on the first spoken reply.
		if effectiveTTSString(patch, engineAlibaba, "api_key", cfg.TTS.Alibaba.APIKey) == "" {
			return fmt.Errorf("tts.alibaba.api_key is required when tts.engine is \"alibaba\"")
		}
	case engineTencent:
		if engineSwitched {
			break
		}
		if effectiveTTSString(patch, engineTencent, "secret_id", cfg.TTS.Tencent.SecretID) == "" {
			return fmt.Errorf("tts.tencent.secret_id is required when tts.engine is \"tencent\"")
		}
		if effectiveTTSString(patch, engineTencent, "secret_key", cfg.TTS.Tencent.SecretKey) == "" {
			return fmt.Errorf("tts.tencent.secret_key is required when tts.engine is \"tencent\"")
		}
	case engineVolcano:
		if engineSwitched {
			break
		}
		if effectiveTTSString(patch, engineVolcano, "api_key", cfg.TTS.Volcano.APIKey) == "" {
			return fmt.Errorf("tts.volcano.api_key is required when tts.engine is \"volcano\"")
		}
	case engineMinimax:
		if engineSwitched {
			break
		}
		if effectiveTTSString(patch, engineMinimax, "api_key", cfg.TTS.Minimax.APIKey) == "" {
			return fmt.Errorf("tts.minimax.api_key is required when tts.engine is \"minimax\"")
		}
	}

	// 3. default_agent must be an existing, enabled agent ID.
	if v, ok := patch["default_agent"].(string); ok && v != "" {
		if model.AgentSetLoaded() && !model.HasAgent(v) {
			list := model.GetAgentList()
			available := make([]string, 0, len(list))
			for _, a := range list {
				available = append(available, a.ID)
			}
			return fmt.Errorf("default_agent \"%s\" not found (available: %s)", v, strings.Join(available, ", "))
		}
		if a := model.GetAgent(v); a != nil && a.Disabled {
			return fmt.Errorf("default_agent \"%s\" is disabled", v)
		}
		// A project-scoped agent cannot be the global default: the default
		// fallback is used from every project, so scoping it would leave other
		// projects without a usable default. Mirrors CannotScopeDefaultAgent.
		if a := model.GetAgent(v); a != nil && a.ProjectID != nil {
			return fmt.Errorf("default_agent \"%s\" is project-scoped", v)
		}
	}

	// Validate summarize section
	if summarize, ok := patch["summarize"].(map[string]any); ok {
		if v, ok := summarize["tts_backend"].(string); ok {
			if !validSummarizeBackends[v] {
				return fmt.Errorf("summarize.tts_backend must be one of: , simple, api, auto")
			}
		}
		if v, ok := summarize["auto_junk_ratio"].(float64); ok {
			if v <= 0 || v > 1 {
				return fmt.Errorf("summarize.auto_junk_ratio must be between 0 (exclusive) and 1")
			}
		}
	}

	chat, ok := patch["chat"].(map[string]any)
	if ok {
		for _, key := range []string{"initial_messages", "page_size", "system_prompt_interval", "fork_context_budget"} {
			if v, ok := chat[key].(float64); ok && v < 0 {
				return fmt.Errorf("chat.%s must be non-negative", key)
			}
		}
		// fork_context_budget must be >= 1: the PATCH path does not re-run
		// ApplyDefaults, so a stored 0 would be echoed back by GET /api/config
		// while BoundForkContext silently substitutes the default — the UI and
		// the server would disagree. (0 is only meaningful in config.yaml, where
		// ApplyDefaults rewrites it before it can be observed.)
		if v, ok := chat["fork_context_budget"].(float64); ok && v < 1 {
			return fmt.Errorf("chat.fork_context_budget must be at least 1")
		}
		// auto_continue_max_retries: -1 is the "unlimited" sentinel and 0 means
		// "feature on, no retries". Anything below -1 is unrepresentable.
		if v, ok := chat["auto_continue_max_retries"].(float64); ok && v < -1 {
			return fmt.Errorf("chat.auto_continue_max_retries must be at least -1")
		}
		// restart_resume_window_minutes: 0 means "no age bound", so only negative
		// values are unrepresentable.
		if v, ok := chat["restart_resume_window_minutes"].(float64); ok && v < 0 {
			return fmt.Errorf("chat.restart_resume_window_minutes must be non-negative")
		}
		// chat.compaction.*: -1 is the "no reserve / no keep budget" sentinel,
		// 0 means "use the default". Anything below -1 is unrepresentable, and
		// a wrong JSON type is rejected here so it never lands in the config.
		if comp, ok := chat["compaction"].(map[string]any); ok {
			if v, ok := comp["enabled"]; ok {
				if _, isBool := v.(bool); !isBool {
					return fmt.Errorf("chat.compaction.enabled must be a boolean")
				}
			}
			for _, key := range []string{"reserve_tokens", "keep_recent_tokens"} {
				v, ok := comp[key]
				if !ok {
					continue
				}
				n, isNum := v.(float64)
				if !isNum {
					return fmt.Errorf("chat.compaction.%s must be a number", key)
				}
				if n < -1 {
					return fmt.Errorf("chat.compaction.%s must be at least -1", key)
				}
			}
		}
	}
	if err := config.Validate(patch); err != nil {
		return err
	}

	if ghCfg, ok := patch["git_history"].(map[string]any); ok {
		if v, ok := ghCfg["page_size"].(float64); ok && (v < 1 || v > model.MaxGitHistoryPageSize) {
			return fmt.Errorf("git_history.page_size must be between 1 and %d", model.MaxGitHistoryPageSize)
		}
	}
	session, ok := patch["session"].(map[string]any)
	if ok {
		if v, ok := session["max_count"].(float64); ok && v < 0 {
			return fmt.Errorf("session.max_count must be non-negative")
		}
		if v, ok := session["deleted_retention_days"].(float64); ok && v < 0 {
			return fmt.Errorf("session.deleted_retention_days must be non-negative")
		}
	}
	recentProjects, ok := patch["recent_projects"].(map[string]any)
	if ok {
		if v, ok := recentProjects["max_count"].(float64); ok && v < 1 {
			return fmt.Errorf("recent_projects.max_count must be at least 1")
		}
	}
	upload, ok := patch["upload"].(map[string]any)
	if ok {
		if v, ok := upload["max_size_mb"].(float64); ok && v < 0 {
			return fmt.Errorf("upload.max_size_mb must be non-negative")
		}
		if v, ok := upload["max_files"].(float64); ok && v < 0 {
			return fmt.Errorf("upload.max_files must be non-negative")
		}
		if v, ok := upload["retention_days"].(float64); ok && v < 1 {
			// 0 cannot mean "keep forever" here: ApplyDefaults rewrites any
			// non-positive value to 30 on the next startup, so accepting 0 would
			// silently turn "keep forever" into "delete after 30 days".
			// Disabling retention is what "keep forever" is expressed with.
			return fmt.Errorf("upload.retention_days must be at least 1")
		}
	}

	// RAG numeric fields. batch_size is load-bearing: it becomes the SQL LIMIT
	// for GetUnindexedMessages, so 0 silently stops indexing and a negative
	// value means "no limit" and would pull every unindexed message at once.
	if ragVal, ok := patch["rag"].(map[string]any); ok {
		if v, ok := ragVal["batch_size"].(float64); ok && v < 1 {
			return fmt.Errorf("rag.batch_size must be at least 1")
		}
		if v, ok := ragVal["chunk_size"].(float64); ok && v < 1 {
			return fmt.Errorf("rag.chunk_size must be at least 1")
		}
		if v, ok := ragVal["chunk_overlap"].(float64); ok && v < 0 {
			return fmt.Errorf("rag.chunk_overlap must be non-negative")
		}
		if v, ok := ragVal["search_limit"].(float64); ok && v < 1 {
			return fmt.Errorf("rag.search_limit must be at least 1")
		}
		if v, ok := ragVal["search_pool_size"].(float64); ok && v < 1 {
			return fmt.Errorf("rag.search_pool_size must be at least 1")
		}
	}

	// push_always must be a real boolean: a string "true" would pass the
	// whitelist, miss the type assertion in applyConfigPatch, get written to
	// config.yaml as-is, and then fail to unmarshal into the bool field on the
	// next start.
	if raw, present := patch["push_always"]; present {
		if _, ok := raw.(bool); !ok {
			return fmt.Errorf("push_always must be a boolean")
		}
	}

	// Validate push_mode value
	if v, ok := patch["push_mode"].(string); ok {
		if v != "native" && v != "dingtalk" && v != "feishu" && v != "wechat" && v != "webhook" && v != "disabled" {
			return fmt.Errorf("push_mode must be one of: native, dingtalk, feishu, wechat, webhook, disabled")
		}
		// Selecting Webhook without a URL would leave the channel "on" and
		// silently sending nothing. The settings form blocks Save, but an API
		// client can reach this path directly, so refuse it here too.
		if v == "webhook" {
			url := model.ConfigInstance.Webhook.URL
			if wh, ok := patch["webhook"].(map[string]any); ok {
				if s, ok := wh["url"].(string); ok {
					url = s
				}
			}
			if strings.TrimSpace(url) == "" {
				return fmt.Errorf("webhook.url is required when push_mode is webhook")
			}
		}
	}

	// port_forward.transport — the server-side switch clients follow. The
	// retired "both" is still accepted (old clients send it) and normalized to
	// h2 on apply; anything unrecognized is a 400 rather than a stored value
	// that would only be converged on the next load.
	if pf, ok := patch["port_forward"].(map[string]any); ok {
		if raw, present := pf[jsonTransport]; present {
			v, ok := raw.(string)
			if !ok {
				return fmt.Errorf("port_forward.transport must be a string")
			}
			if !model.IsValidPortForwardTransport(v) {
				return fmt.Errorf("port_forward.transport must be one of: ssh,h2,both")
			}
		}
	}

	if wh, ok := patch["webhook"].(map[string]any); ok {
		if v, ok := wh["url"].(string); ok && strings.TrimSpace(v) != "" {
			// Trim before parsing: a pasted URL often carries a leading space,
			// and NormalizeWebhook trims it on apply anyway.
			u, err := url.Parse(strings.TrimSpace(v))
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return fmt.Errorf("webhook.url must be an absolute http(s) URL")
			}
		}
	}

	if fs, ok := patch["file_search"].(map[string]any); ok {
		if v, ok := fs["display_limit"].(float64); ok && (v < 10 || v > 500) {
			return fmt.Errorf("file_search.display_limit must be between 10 and 500")
		}
	}

	// fonts.dir — custom font directory. Empty is allowed (resolves to the
	// default <DataDir>/fonts at request time); a non-empty value must be an
	// absolute path so resolution is unambiguous regardless of server CWD.
	if fontsVal, ok := patch["fonts"].(map[string]any); ok {
		if v, ok := fontsVal["dir"].(string); ok && v != "" && !filepath.IsAbs(v) {
			return fmt.Errorf("fonts.dir must be an absolute path or empty (default)")
		}
	}

	// drawio.download_url — an absolute http(s) URL, or empty for the built-in
	// mirrors. Validated here so a typo fails immediately instead of surfacing
	// minutes later as an opaque "download failed".
	if drawioVal, ok := patch["drawio"].(map[string]any); ok {
		if v, ok := drawioVal["download_url"].(string); ok && strings.TrimSpace(v) != "" {
			u, err := url.Parse(strings.TrimSpace(v))
			if err != nil || (u.Scheme != relayProxySchemeHTTP && u.Scheme != relayProxySchemeHTTPS) || u.Host == "" {
				return fmt.Errorf("drawio.download_url must be an absolute http(s) URL")
			}
		}
	}

	// appearance — the wallpaper *resources* (gallery items, Bing cache) are
	// written only by the dedicated theme endpoints, never by a config PATCH.
	// The per-device choices (source / on-off / selected image / panel opacity)
	// are browser localStorage, so a PATCH carrying them is rejected by the
	// whitelist rather than silently written.

	return nil
}

func applyConfigPatch(patch map[string]any) { //nolint:gocognit,gocyclo // exhaustive config patch application
	cfg := &model.ConfigInstance

	// Top-level fields
	if v, ok := patch["default_agent"].(string); ok {
		cfg.DefaultAgent = v
		model.DefaultAgentID = v
	}

	if v, ok := patch["language"].(string); ok {
		cfg.Language = v
	}

	if v, ok := patch["welcome_dismissed"].(bool); ok {
		cfg.WelcomeDismissed = v
	}

	if v, ok := patch["push_mode"].(string); ok {
		cfg.PushMode = v
		// WeChat has no Enabled flag either: its gate is PushMode == "wechat"
		// && BotToken != "" (see model.WeChatConfig). DingTalk and Feishu lost
		// their Enabled fields too — PushMode is the single source of truth.
	}

	if v, ok := patch["push_always"].(bool); ok {
		cfg.PushAlways = v
	}

	if tlsMap, ok := patch["tls"].(map[string]any); ok {
		if v, ok := tlsMap["cert_dir"].(string); ok {
			cfg.TLS.CertDir = v
		}
	}

	if fontsMap, ok := patch["fonts"].(map[string]any); ok {
		if v, ok := fontsMap["dir"].(string); ok {
			cfg.Fonts.Dir = v
		}
	}

	if drawioMap, ok := patch["drawio"].(map[string]any); ok {
		if v, ok := drawioMap["download_url"].(string); ok {
			cfg.Drawio.DownloadURL = strings.TrimSpace(v)
		}
	}

	if shellEnvMap, ok := patch["shell_env"].(map[string]any); ok {
		if v, ok := shellEnvMap["inherit"].(bool); ok {
			cfg.ShellEnv.Inherit = v
		}
	}

	if mcpMap, ok := patch["mcp"].(map[string]any); ok {
		if raw, ok := mcpMap["servers"].([]any); ok {
			// Validation already ran; a parse error here would mean the two
			// disagree, so fall back to leaving the old list rather than
			// writing a half-decoded one.
			if servers, err := parseMCPServers(raw); err == nil {
				cfg.MCP.Servers = servers
			}
		}
	}

	if skillsMap, ok := patch["skills"].(map[string]any); ok {
		skillsChanged := false
		if v, ok := skillsMap["dirs"].([]any); ok {
			cfg.Skills.Dirs = parseSkillDirs(v)
			skillsChanged = true
		}
		if v, ok := skillsMap["refresh_hours"].(float64); ok {
			cfg.Skills.RefreshHours = int(v)
		}
		if v, ok := skillsMap["repos"].([]any); ok {
			cfg.Skills.Repos = parseSkillRepos(v)
			skillsChanged = true
		}
		if skillsChanged {
			// The scan result is now stale. Invalidate + rescan so a newly
			// configured local directory shows up immediately.
			//
			// No git sync is started here on purpose: syncing is driven by
			// exactly three triggers (startup, the periodic worker, and the
			// manual POST /api/skills/refresh). Kicking one off from a config
			// PATCH would do network IO behind the write lock and would make
			// every config edit depend on a remote being reachable.
			skill.Global().Invalidate()
			skill.Global().ScanAll()
		}
	}

	if user, ok := patch["user"].(map[string]any); ok {
		if v, ok := user["nickname"].(string); ok {
			// Pending private notes are keyed by the user's ADDRESSABLE name,
			// which is the fallback literal when the config is empty. Compare
			// those effective targets, not the raw strings: clearing a nickname
			// changes the target from the old name to "User" (and setting one
			// changes it from "User" to the new name).
			oldTarget := model.UserNickname
			if oldTarget == "" {
				oldTarget = model.DefaultUserNickname
			}
			newTarget := v
			if newTarget == "" {
				newTarget = model.DefaultUserNickname
			}
			if oldTarget != newTarget {
				service.RenameUserPendingBcc(oldTarget, newTarget)
			}
			cfg.User.Nickname = v
		}
		if v, ok := user["profile"].(string); ok {
			cfg.User.Profile = v
		}
	}

	if chat, ok := patch["chat"].(map[string]any); ok {
		if v, ok := chat["initial_messages"].(float64); ok {
			cfg.Chat.InitialMessages = int(v)
		}
		if v, ok := chat["page_size"].(float64); ok {
			cfg.Chat.PageSize = int(v)
		}
		if v, ok := chat["system_prompt_interval"].(float64); ok {
			cfg.Chat.SystemPromptInterval = int(v)
		}
		if v, ok := chat["recommend_enabled"].(bool); ok {
			cfg.Chat.RecommendEnabled = v
		}
		if v, ok := chat["recommend_context_messages"].(float64); ok {
			cfg.Chat.RecommendContextMessages = int(v)
		}
		if v, ok := chat["fork_context_budget"].(float64); ok {
			cfg.Chat.ForkContextBudget = int(v)
		}
		if v, ok := chat["auto_continue_enabled"].(bool); ok {
			cfg.Chat.AutoContinueEnabled = v
		}
		if v, ok := chat["auto_continue_max_retries"].(float64); ok {
			cfg.Chat.AutoContinueMaxRetries = int(v)
		}
		if v, ok := chat["restart_resume_window_minutes"].(float64); ok {
			cfg.Chat.RestartResumeWindowMinutes = int(v)
		}
		if v, ok := chat["auto_rename_enabled"].(bool); ok {
			cfg.Chat.AutoRenameEnabled = v
		}
		if v, ok := chat["group_max_speeches"].(float64); ok {
			cfg.Chat.GroupMaxSpeeches = int(v)
		}
		if v, ok := chat["recent_project_cards_max_count"].(float64); ok {
			cfg.Chat.RecentProjectCardsMaxCount = int(v)
		}
		if v, ok := chat["recent_project_cards_window_hours"].(float64); ok {
			cfg.Chat.RecentProjectCardsWindowHours = int(v)
		}
		if v, ok := chat["session_sort_recent"].(bool); ok {
			cfg.Chat.SessionSortRecent = v
		}
		if comp, ok := chat["compaction"].(map[string]any); ok {
			if v, ok := comp["enabled"].(bool); ok {
				cfg.Chat.Compaction.Enabled = v
				cfg.Chat.Compaction.EnabledSet = true
			}
			if v, ok := comp["reserve_tokens"].(float64); ok {
				cfg.Chat.Compaction.ReserveTokens = int(v)
			}
			if v, ok := comp["keep_recent_tokens"].(float64); ok {
				cfg.Chat.Compaction.KeepRecentTokens = int(v)
			}
		}
	}

	if session, ok := patch["session"].(map[string]any); ok {
		if v, ok := session["max_count"].(float64); ok {
			cfg.Session.MaxCount = int(v)
		}
		if v, ok := session["deleted_retention_enabled"].(bool); ok {
			cfg.Session.DeletedRetentionEnabled = v
		}
		if v, ok := session["deleted_retention_days"].(float64); ok {
			cfg.Session.DeletedRetentionDays = int(v)
		}
		if v, ok := session["delete_acp_on_destroy"].(bool); ok {
			cfg.Session.DeleteACPOnDestroy = v
		}
	}

	if rp, ok := patch["recent_projects"].(map[string]any); ok {
		if v, ok := rp["max_count"].(float64); ok {
			cfg.RecentProjects.MaxCount = int(v)
		}
	}

	if upload, ok := patch["upload"].(map[string]any); ok {
		if v, ok := upload["max_size_mb"].(float64); ok {
			cfg.Upload.MaxSizeMB = int(v)
		}
		if v, ok := upload["max_files"].(float64); ok {
			cfg.Upload.MaxFiles = int(v)
		}
		if v, ok := upload["retention_enabled"].(bool); ok {
			cfg.Upload.RetentionEnabled = v
		}
		if v, ok := upload["retention_days"].(float64); ok {
			cfg.Upload.RetentionDays = int(v)
		}
	}

	// 功能自己声明并写入自己的配置段。清单、校验、赋值都在
	// internal/plugin/config/<id>.go，这里不再按功能逐个分支。
	config.Apply(cfg, patch)

	if tts, ok := patch["tts"].(map[string]any); ok {
		if v, ok := tts["engine"].(string); ok {
			cfg.TTS.Engine = v
		}
		if v, ok := tts["speed"].(float64); ok {
			cfg.TTS.Speed = v
		}
		if v, ok := tts["voice"].(string); ok {
			cfg.TTS.Voice = v
		}
		if v, ok := tts["max_cache_files"].(float64); ok {
			cfg.TTS.MaxCacheFiles = int(v)
		}
		// OpenAI TTS sub-config
		if openai, ok := tts["openai"].(map[string]any); ok {
			if v, ok := openai["base_url"].(string); ok {
				cfg.TTS.OpenAI.BaseURL = v
			}
			if v, ok := openai["api_key"].(string); ok {
				cfg.TTS.OpenAI.APIKey = v
			}
			if v, ok := openai["model"].(string); ok {
				cfg.TTS.OpenAI.Model = v
			}
			if v, ok := openai["voice"].(string); ok {
				cfg.TTS.OpenAI.Voice = v
			}
			if v, ok := openai["stream_mode"].(string); ok {
				cfg.TTS.OpenAI.StreamMode = v
			}
		}
		// Vendor engines write only their own section, so editing one engine
		// never touches another's saved credentials.
		if alibaba, ok := tts[engineAlibaba].(map[string]any); ok {
			if v, ok := alibaba["api_key"].(string); ok {
				cfg.TTS.Alibaba.APIKey = v
			}
			if v, ok := alibaba["base_url"].(string); ok {
				cfg.TTS.Alibaba.BaseURL = v
			}
			if v, ok := alibaba["model"].(string); ok {
				cfg.TTS.Alibaba.Model = v
			}
			if v, ok := alibaba["voice"].(string); ok {
				cfg.TTS.Alibaba.Voice = v
			}
		}
		if tencent, ok := tts[engineTencent].(map[string]any); ok {
			if v, ok := tencent["secret_id"].(string); ok {
				cfg.TTS.Tencent.SecretID = v
			}
			if v, ok := tencent["secret_key"].(string); ok {
				cfg.TTS.Tencent.SecretKey = v
			}
			if v, ok := tencent["voice_type"].(float64); ok {
				cfg.TTS.Tencent.VoiceType = int(v)
			}
		}
		if volcano, ok := tts[engineVolcano].(map[string]any); ok {
			if v, ok := volcano["api_key"].(string); ok {
				cfg.TTS.Volcano.APIKey = v
			}
			if v, ok := volcano["resource_id"].(string); ok {
				cfg.TTS.Volcano.ResourceID = v
			}
			if v, ok := volcano["voice"].(string); ok {
				cfg.TTS.Volcano.Voice = v
			}
		}
		if minimax, ok := tts[engineMinimax].(map[string]any); ok {
			if v, ok := minimax["api_key"].(string); ok {
				cfg.TTS.Minimax.APIKey = v
			}
			if v, ok := minimax["group_id"].(string); ok {
				cfg.TTS.Minimax.GroupID = v
			}
			if v, ok := minimax["base_url"].(string); ok {
				cfg.TTS.Minimax.BaseURL = v
			}
			if v, ok := minimax["model"].(string); ok {
				cfg.TTS.Minimax.Model = v
			}
			if v, ok := minimax["voice"].(string); ok {
				cfg.TTS.Minimax.Voice = v
			}
		}
	}

	if sttVal, ok := patch["stt"].(map[string]any); ok {
		if v, ok := sttVal["provider"].(string); ok {
			cfg.STT.Provider = v
		}
		if v, ok := sttVal["shortcut_key"].(string); ok {
			cfg.STT.ShortcutKey = v
		}
		// Each engine writes only its own section, so editing one engine never
		// touches another's saved credentials.
		if v, ok := sttVal["vllm"].(map[string]any); ok {
			applySTTVLLMPatch(&cfg.STT.VLLM, v)
		}
		if v, ok := sttVal["doubao"].(map[string]any); ok {
			applySTTDoubaoPatch(&cfg.STT.Doubao, v)
		}
		if v, ok := sttVal["alibaba"].(map[string]any); ok {
			applySTTAlibabaPatch(&cfg.STT.Alibaba, v)
		}
		if v, ok := sttVal["tencent"].(map[string]any); ok {
			applySTTTencentPatch(&cfg.STT.Tencent, v)
		}
		if v, ok := sttVal["mic_echo_cancel"].(bool); ok {
			cfg.STT.MicEchoCancel = v
		}
		if v, ok := sttVal["mic_noise_suppress"].(bool); ok {
			cfg.STT.MicNoiseSuppress = v
		}
		if v, ok := sttVal["mic_auto_gain"].(bool); ok {
			cfg.STT.MicAutoGain = v
		}
		if v, ok := sttVal["mic_band_filter"].(bool); ok {
			cfg.STT.MicBandFilter = v
		}
		if v, ok := sttVal["voice_gate"].(bool); ok {
			cfg.STT.VoiceGate = v
		}
		if v, ok := sttVal["voice_gate_sensitivity"].(string); ok {
			cfg.STT.VoiceGateSensitivity = v
		}
		if v, ok := sttVal["trigger_words"].(string); ok {
			cfg.STT.TriggerWords = v
		}
		if v, ok := sttVal["silence_send_seconds"].(float64); ok {
			cfg.STT.SilenceSendSeconds = int(v)
		}
		if v, ok := sttVal["idle_exit_seconds"].(float64); ok {
			cfg.STT.IdleExitSeconds = int(v)
		}
		if v, ok := sttVal["barge_in"].(string); ok {
			cfg.STT.BargeIn = v
		}
		if v, ok := sttVal["barge_in_words"].(string); ok {
			cfg.STT.BargeInWords = v
		}
		if v, ok := sttVal["hotword_mode"].(string); ok {
			cfg.STT.HotwordMode = v
		}
		if v, ok := sttVal["hotwords"].(string); ok {
			cfg.STT.Hotwords = v
		}
		if v, ok := sttVal["context_mode"].(string); ok {
			cfg.STT.ContextMode = v
		}
		if v, ok := sttVal["context_text"].(string); ok {
			cfg.STT.ContextText = v
		}
	}

	if rag, ok := patch["rag"].(map[string]any); ok {
		if v, ok := rag["vector_enabled"].(bool); ok {
			cfg.RAG.VectorEnabled = v
		}
		if v, ok := rag["base_url"].(string); ok {
			cfg.RAG.BaseURL = v
		}
		if v, ok := rag["model"].(string); ok {
			cfg.RAG.Model = v
		}
		if v, ok := rag["api_key"].(string); ok {
			cfg.RAG.APIKey = v
		}
		if v, ok := rag["chunk_size"].(float64); ok {
			cfg.RAG.ChunkSize = int(v)
		}
		if v, ok := rag["chunk_overlap"].(float64); ok {
			cfg.RAG.ChunkOverlap = int(v)
		}
		if v, ok := rag["batch_size"].(float64); ok {
			cfg.RAG.BatchSize = int(v)
		}
		if v, ok := rag["search_limit"].(float64); ok {
			cfg.RAG.SearchLimit = int(v)
		}
		if v, ok := rag["search_pool_size"].(float64); ok {
			cfg.RAG.SearchPoolSize = int(v)
		}
	}

	if live, ok := patch["live"].(map[string]any); ok {
		if v, ok := live["tcp_port"].(float64); ok {
			cfg.Live.TCPPort = int(v)
		}
	}

	if pf, ok := patch["port_forward"].(map[string]any); ok {
		if v, ok := pf["port"].(float64); ok {
			cfg.PortForward.Port = int(v)
		}
		if v, ok := pf["allowed_ports"].(string); ok {
			cfg.PortForward.AllowedPorts = v
		}
		// Only applied when the patch carries it: omitting the field must not
		// reset the operator's choice.
		if v, ok := pf["transport"].(string); ok {
			cfg.PortForward.Transport = model.NormalizePortForwardTransport(v)
		}
	}

	if summarize, ok := patch["summarize"].(map[string]any); ok {
		if v, ok := summarize["tts_backend"].(string); ok {
			cfg.Summarize.TTSBackend = v
		}
		if v, ok := summarize["auto_junk_ratio"].(float64); ok {
			cfg.Summarize.AutoJunkRatio = v
		}
	}

	if aiSummary, ok := patch["helper_model"].(map[string]any); ok {
		if v, ok := aiSummary["model"].(string); ok {
			cfg.HelperModel.Model = v
		}
		// provider_id is the only way to point the summary model at an
		// endpoint; null clears it.
		if raw, present := aiSummary["provider_id"]; present {
			if raw == nil {
				cfg.HelperModel.ProviderID = nil
			} else if n, ok := raw.(float64); ok && n > 0 {
				pid := int64(n)
				cfg.HelperModel.ProviderID = &pid
			}
		}
		// 每个场景单独配的模型。null 表示清掉这个场景自己的配置（回到跟随
		// 通用辅助模型），所以这里按 key 逐个处理而不是整表替换 —— 否则
		// 一次只改一个场景的 PATCH 会把其它场景一起抹掉。
		if tasks, ok := aiSummary["tasks"].(map[string]any); ok {
			for id, raw := range tasks {
				task := model.SummaryTask(id)
				if _, known := model.SummaryTaskByID(task); !known {
					// validateHelperModelTasks 已经拒了这一种，走不到这里。
					// 留一条注释而不是静默 continue：真的走到这里说明校验被
					// 绕过了（比如 patch 不是 map 的形状），静默跳过会让用户
					// 以为配上去了其实没有。
					continue
				}
				entry, isObj := raw.(map[string]any)
				if !isObj {
					// null：清掉这个场景自己的配置。用 delete 而不是赋零值
					// —— 赋零值会留下一个 tasks.<scene>: {} 的空条目，落盘
					// 后用户会在 config.yaml 里看见它，以为它还在生效。
					delete(cfg.HelperModel.Tasks, task)
					continue
				}
				var pid *int64
				var prevModel string
				if tc, ok := cfg.HelperModel.Tasks[task]; ok {
					pid = tc.ProviderID
					prevModel = tc.Model
				}
				if rp, present := entry["provider_id"]; present {
					if rp == nil {
						// 清掉提供商 = 整个场景回到跟随通用辅助模型。
						delete(cfg.HelperModel.Tasks, task)
						continue
					}
					if n, ok := rp.(float64); ok && n > 0 {
						v := int64(n)
						pid = &v
					}
				}
				if pid == nil {
					// 校验层已经拒了「只带 model 不带 provider_id」的条目；走到
					// 这里说明 patch 旁路了校验，不静默写一个没有提供商的条目。
					continue
				}
				// 写之前先确保 map 存在：零值 Config 的 Tasks 是 nil，直接
				// 赋值会 panic（assignment to entry in nil map），而"第一次
				// 给场景配模型"恰好就是这条路。
				if cfg.HelperModel.Tasks == nil {
					cfg.HelperModel.Tasks = make(map[model.SummaryTask]model.SummaryTaskConfig, len(tasks))
				}
				// patch 没带 model 时沿用旧值（校验层validateHelperModelTasks
				// 校验的就是这个"生效对"）；旧的 `m, _ := entry["model"]` 会把
				// model 置空，与校验口径不一致。
				m, _ := entry["model"].(string)
				if _, present := entry["model"]; !present {
					m = prevModel
				}
				cfg.HelperModel.Tasks[task] = model.SummaryTaskConfig{ProviderID: pid, Model: m}
			}
		}
		// 「一键全部用同一个」= 清空所有场景自己的配置。
		if raw, present := aiSummary["tasks_cleared"]; present {
			if b, ok := raw.(bool); ok && b {
				cfg.HelperModel.Tasks = nil
			}
		}
		if len(cfg.HelperModel.Tasks) == 0 {
			cfg.HelperModel.Tasks = nil
		}
	}

	if meeting, ok := patch["meeting"].(map[string]any); ok {
		if v, ok := meeting["attendee_name"].(string); ok {
			// Sanitized like the value the live-share room itself applies, so
			// the stored name and the name a viewer sees are the same string.
			cfg.Meeting.AttendeeName = model.SanitizeMeetingAttendeeName(v)
		}
		if v, ok := meeting["auto_minutes"].(bool); ok {
			cfg.Meeting.AutoMinutes = v
		}
		if v, ok := meeting["proofread"].(bool); ok {
			cfg.Meeting.Proofread = v
		}
		if v, ok := meeting["language"].(string); ok {
			cfg.Meeting.Language = v
		}
		if v, ok := meeting["file_excerpts"].(bool); ok {
			cfg.Meeting.FileExcerpts = v
		}
		if v, ok := meeting["minutes_max_tokens"].(float64); ok {
			cfg.Meeting.MinutesMaxTokens = int(v)
		}
		if v, ok := meeting["agent_minutes"].(bool); ok {
			cfg.Meeting.AgentMinutes = v
		}
		if v, ok := meeting["agent_minutes_max_rounds"].(float64); ok {
			cfg.Meeting.AgentMinutesMaxRounds = int(v)
		}
	}

	if dingtalk, ok := patch["dingtalk"].(map[string]any); ok {
		if v, ok := dingtalk["app_key"].(string); ok {
			cfg.DingTalk.AppKey = v
		}
		if v, ok := dingtalk["app_secret"].(string); ok {
			cfg.DingTalk.AppSecret = v
		}
		if v, ok := dingtalk["agent_id"].(float64); ok {
			cfg.DingTalk.AgentID = int64(v)
		}
		if v, ok := dingtalk["users"].([]any); ok {
			users := make([]string, 0, len(v))
			for _, u := range v {
				if s, ok := u.(string); ok && s != "" {
					users = append(users, s)
				}
			}
			cfg.DingTalk.Users = users
		}
	}

	if feishu, ok := patch["feishu"].(map[string]any); ok {
		if v, ok := feishu["app_id"].(string); ok {
			cfg.Feishu.AppID = v
		}
		if v, ok := feishu["app_secret"].(string); ok {
			cfg.Feishu.AppSecret = v
		}
		if v, ok := feishu["users"].([]any); ok {
			users := make([]string, 0, len(v))
			for _, u := range v {
				if s, ok := u.(string); ok && s != "" {
					users = append(users, s)
				}
			}
			cfg.Feishu.Users = users
		}
	}

	if wh, ok := patch["webhook"].(map[string]any); ok {
		if v, ok := wh["url"].(string); ok {
			cfg.Webhook.URL = v
		}
		if v, ok := wh["method"].(string); ok {
			cfg.Webhook.Method = v
		}
		if v, ok := wh["format"].(string); ok {
			cfg.Webhook.Format = v
		}
		if v, ok := wh["body"].(string); ok {
			cfg.Webhook.Body = v
		}
		if v, ok := wh["headers"].(string); ok {
			cfg.Webhook.Headers = v
		}
		if v, ok := wh["timeout_seconds"].(float64); ok {
			cfg.Webhook.TimeoutSeconds = int(v)
		}
		if v, ok := wh["retry_count"].(float64); ok {
			cfg.Webhook.RetryCount = int(v)
		}
		// Fill defaults and clamp now: this function does not re-run
		// ApplyDefaults, so a blank method would otherwise stay blank in memory
		// until the next restart.
		model.NormalizeWebhook(&cfg.Webhook)
	}

	if fs, ok := patch["file_search"].(map[string]any); ok {
		if v, ok := fs["display_limit"].(float64); ok {
			cfg.FileSearch.DisplayLimit = int(v)
		}
	}

	if gh, ok := patch["git_history"].(map[string]any); ok {
		if v, ok := gh["page_size"].(float64); ok {
			cfg.GitHistory.PageSize = int(v)
		}
	}

	// Usage meter: the rule itself. The two internal state fields
	// (notified_cycle_start / notified_stage) are NOT patchable — they are
	// written by the service layer under configMutex.
	//
	// A rule that actually CHANGED re-arms notification: the user asked for a
	// different budget, so the new budget deserves its own warning instead of
	// inheriting the old one's "already told you" flag. A patch that leaves the
	// rule identical must NOT re-arm — the settings panel sends the whole panel
	// on every save, so an unconditional clear would re-notify the user every
	// time they opened the panel and pressed save without changing anything.
	if um, ok := patch["usage_meter"].(map[string]any); ok {
		before := cfg.UsageMeter
		// Normalize the BASELINE the same way as the post-patch value below, so
		// the change detection compares like with like. An empty cycle_mode IS
		// "fixed" and an empty metric IS the default, so filling them in must not
		// register as "the user changed the rule" — that would re-arm the
		// notification and clear the quota on a save that changed nothing.
		before.CycleMode = model.NormalizeUsageMeterCycleMode(before.CycleMode)
		if before.Metric == "" {
			before.Metric = model.UsageMeterMetricCost
		}
		if v, ok := um["enabled"].(bool); ok {
			cfg.UsageMeter.Enabled = v
		}
		if v, ok := um["anchor_date"].(string); ok {
			cfg.UsageMeter.AnchorDate = v
		}
		if v, ok := um["cycle_mode"].(string); ok {
			cfg.UsageMeter.CycleMode = v
		}
		if v, ok := um["period_days"].(float64); ok {
			cfg.UsageMeter.PeriodDays = int(v)
		}
		if v, ok := um["metric"].(string); ok {
			cfg.UsageMeter.Metric = v
		}
		if v, ok := um["agent_ids"]; ok {
			ids, idsOK := usageMeterAgentIDs(v)
			if !idsOK {
				// The validator rejected this shape before we got here; a
				// hand-built patch that skipped it must not silently clear the
				// filter either, so leave the stored value alone.
				slog.Warn("settings: ignoring malformed usage_meter.agent_ids")
			} else {
				cfg.UsageMeter.AgentIDs = ids
			}
		}
		if v, ok := um["quota"].(float64); ok {
			cfg.UsageMeter.Quota = v
		}
		// A metric change invalidates the quota's meaning ($20 becoming 20
		// tokens). Clear it here, in the SAME patch, rather than leaving it to a
		// second client request: two writes would expose a window where the new
		// metric runs against the old quota's number, and the worker wakes
		// within seconds of a PATCH.
		if _, quotaInPatch := um["quota"]; !quotaInPatch && before.Metric != cfg.UsageMeter.Metric {
			cfg.UsageMeter.Quota = 0
		}
		// Clamp the period to the range the arithmetic can aggregate. Unlike the
		// quota-derived defaults, 0 is a MEANINGFUL value here ("no cycle"), so
		// it is left alone rather than replaced with a synthesized 30 days —
		// that would silently reset the user's running total every month.
		if cfg.UsageMeter.PeriodDays < 0 {
			cfg.UsageMeter.PeriodDays = 0
		}
		if cfg.UsageMeter.PeriodDays > model.MaxUsageMeterPeriodDays {
			cfg.UsageMeter.PeriodDays = model.MaxUsageMeterPeriodDays
		}
		// A rule the user just configured (anything set, but no enable flag
		// written) is implicitly on: the whole panel is sent on save, and a
		// checkbox the user never touched reads as false. Only a rule with
		// nothing configured stays off, so an untouched panel cannot turn a
		// working meter off by accident.
		//
		// Deliberately NOT here: enabling is not implied by the patch. The
		// settings panel always sends `enabled` (it is a field of the panel), so
		// inferring it would only cover hand-written API calls — at the price of
		// making every partial patch look like a change and re-arming the
		// notification. Upgrades are covered by ApplyDefaults instead.
		//
		// Mirror ApplyDefaults for the shape a rule needs in order to compute
		// anything. Without this, a rule created from a fresh install (where the
		// metric has never been written) would reach the service with an empty
		// metric and report itself disabled until the next restart: the panel
		// would look saved while the capsule stayed a placeholder.
		if model.UsageMeterConfigured(cfg.UsageMeter) {
			cfg.UsageMeter.CycleMode = model.NormalizeUsageMeterCycleMode(cfg.UsageMeter.CycleMode)
			if cfg.UsageMeter.Metric == "" {
				cfg.UsageMeter.Metric = model.UsageMeterMetricCost
			}
		}
		changed := before.Enabled != cfg.UsageMeter.Enabled ||
			before.AnchorDate != cfg.UsageMeter.AnchorDate ||
			before.CycleMode != cfg.UsageMeter.CycleMode ||
			before.PeriodDays != cfg.UsageMeter.PeriodDays ||
			before.Metric != cfg.UsageMeter.Metric ||
			!slices.Equal(before.AgentIDs, cfg.UsageMeter.AgentIDs) ||
			before.Quota != cfg.UsageMeter.Quota
		if changed {
			cfg.UsageMeter.NotifiedCycleStart = ""
			cfg.UsageMeter.NotifiedStage = ""
		}
	}

	// Also update global variables for hot-reloadable fields
	applyHotReloadGlobals()
}

// applyHotReloadGlobals syncs the package-level "hot-reload" variables from
// ConfigInstance. Called after a successful patch (and on rollback).
func applyHotReloadGlobals() {
	cfg := model.ConfigInstance
	model.ChatInitialMessages = cfg.Chat.InitialMessages
	model.ChatPageSize = cfg.Chat.PageSize
	model.ChatSystemPromptInterval = cfg.Chat.SystemPromptInterval
	model.ChatRecommendEnabled = cfg.Chat.RecommendEnabled
	model.ChatForkContextBudget = cfg.Chat.ForkContextBudget
	model.ChatAutoContinueEnabled = cfg.Chat.AutoContinueEnabled
	model.ChatAutoContinueMaxRetries = cfg.Chat.AutoContinueMaxRetries
	model.ChatRestartResumeWindowMinutes = cfg.Chat.RestartResumeWindowMinutes
	model.ChatAutoRenameEnabled = cfg.Chat.AutoRenameEnabled
	model.UserNickname = cfg.User.Nickname
	model.UserProfile = cfg.User.Profile
	model.ChatGroupMaxSpeeches = cfg.Chat.GroupMaxSpeeches
	model.ChatRecentProjectCardsMaxCount = cfg.Chat.RecentProjectCardsMaxCount
	model.ChatRecentProjectCardsWindowHours = cfg.Chat.RecentProjectCardsWindowHours
	model.ChatSessionSortRecent = cfg.Chat.SessionSortRecent
	model.Language = cfg.Language
	model.SessionMaxCount = cfg.Session.MaxCount
	model.RecentProjectsMaxCount = cfg.RecentProjects.MaxCount
	model.UploadMaxSizeMB = cfg.Upload.MaxSizeMB
	model.UploadMaxFiles = cfg.Upload.MaxFiles
	model.TTSMaxCacheFiles = cfg.TTS.MaxCacheFiles
	model.DefaultAgentID = cfg.DefaultAgent

	// Hot-reload TTS voice and speed on the existing speech provider.
	// This is a defensive fallback for when reconfigureOnHotReload is nil
	// (e.g., in tests). When reconfigureOnHotReload is set (production),
	// it recreates the entire provider from the full config, making these
	// mutations redundant. Kept for test compatibility.
	curProvider := GetSpeechProvider()
	if cfg.TTS.Voice != "" {
		// tts.voice belongs to the Edge engine; the OpenAI engine has its own
		// tts.openai.voice, applied below. They are deliberately separate: a
		// shared field meant picking an Edge voice rewrote the OpenAI voice (and
		// the settings page reset it again on every engine switch).
		if p, ok := curProvider.(*speech.EdgeTTSProvider); ok {
			p.Voice = cfg.TTS.Voice
		}
	}
	if p, ok := curProvider.(*speech.OpenAITTSProvider); ok {
		p.BaseURL = cfg.TTS.OpenAI.BaseURL
		p.APIKey = cfg.TTS.OpenAI.APIKey
		p.Model = cfg.TTS.OpenAI.Model
		p.Voice = cfg.TTS.OpenAI.Voice
		p.StreamMode = cfg.TTS.OpenAI.StreamMode
	}
	if cfg.TTS.Speed > 0 {
		if p, ok := curProvider.(*speech.EdgeTTSProvider); ok {
			ratePercent := int((cfg.TTS.Speed - 1.0) * 100)
			if ratePercent > 0 {
				p.Rate = fmt.Sprintf("+%d%%", ratePercent)
			} else if ratePercent < 0 {
				p.Rate = fmt.Sprintf("%d%%", ratePercent)
			} else {
				p.Rate = "+0%"
			}
		}
		if p, ok := curProvider.(*speech.OpenAITTSProvider); ok {
			p.Speed = cfg.TTS.Speed
		}
	}

	// Reconfigure subsystems (TTS engine swap, summarize reconstruction,
	// terminal reconfigure). Set by main.go.
	if reconfigureOnHotReload != nil {
		reconfigureOnHotReload()
	}
}

// ServeConfigPassword handles POST /api/config/password.
// Validates the current password, then writes the new password as a SHA-256
// hash to config.yaml. The change takes effect after server restart.
func ServeConfigPassword(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo // password change with verification
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	// Rate limiting — reuse the login limiter
	remoteIP, _, _ := net.SplitHostPort(r.RemoteAddr)
	if remoteIP == "" {
		remoteIP = r.RemoteAddr
	}
	limiter := getLoginLimiter()
	if limiter.isBlocked(remoteIP) {
		slog.Warn("password change blocked: too many failures", slog.String("ip", remoteIP))
		writeLocalizedErrorf(w, r, http.StatusTooManyRequests, "TooManyLoginAttempts")
		return
	}

	// Parse request body
	body, err := io.ReadAll(io.LimitReader(r.Body, 4*1024))
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			strReqError: "invalid_json",
			"message":   "failed to parse request body as JSON",
		})
		return
	}

	// The live password may be one this install generated on first start (it
	// lives in <data-dir>/auto-password and is printed in the startup banner).
	// Nobody chose that string, so "prove you know the old password" would only
	// ask the user to retype a random hex blob the browser session already
	// proved possession of by logging in. In that state current_password is
	// optional; the settings dialog hides the field to match.
	configMutex.RLock()
	autoGenerated := model.PasswordIsAutoGenerated
	enterpriseOn := model.ConfigInstance.Auth.Enterprise.Enabled
	configMutex.RUnlock()

	// Validate inputs
	//
	// With enterprise login on, an empty new password is not just a missing
	// field: it would leave the company directory as the only way in, and there
	// is no offline login. The settings endpoint refuses to enable enterprise
	// login without a local password and cfgwrite refuses every write that
	// could remove it; this is the third door, closed with a message that says
	// why instead of the generic "required".
	if req.NewPassword == "" && enterpriseOn {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			strReqError: "enterprise_requires_local_password",
			"message":   "enterprise login is on: keep a local password as the way back in",
		})
		return
	}
	if req.NewPassword == "" || (req.CurrentPassword == "" && !autoGenerated) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			strReqError: "empty_password",
			"message":   "current_password and new_password are required",
		})
		return
	}
	if utf8.RuneCountInString(req.NewPassword) < 8 {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			strReqError: "password_too_short",
			"message":   "new password must be at least 8 characters",
		})
		return
	}
	if utf8.RuneCountInString(req.NewPassword) > 32 {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			strReqError: "password_too_long",
			"message":   "new password must be at most 32 characters",
		})
		return
	}
	hasLetter := false
	hasDigit := false
	for _, ch := range req.NewPassword {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') {
			hasLetter = true
		}
		if ch >= '0' && ch <= '9' {
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			strReqError: "password_no_letter_digit",
			"message":   "new password must contain both letters and digits",
		})
		return
	}

	// Verify current password
	configMutex.RLock()
	var authenticated bool
	if autoGenerated {
		// Auto-generated password: there is no user-chosen secret to check
		// against, and the caller is already authenticated by the session
		// cookie (this route sits behind middleware.Auth).
		authenticated = true
	} else if model.PasswordIsSHA256 {
		// Password stored as SHA-256 hash — hash submitted password and compare
		hash := sha256.Sum256([]byte(req.CurrentPassword + "clawbench-salt"))
		candidate := hex.EncodeToString(hash[:])
		authenticated = subtle.ConstantTimeCompare([]byte(candidate), []byte(model.SessionToken)) == 1
	} else if model.PasswordHash != nil {
		// Plaintext password — bcrypt verification
		authenticated = bcrypt.CompareHashAndPassword(model.PasswordHash, []byte(req.CurrentPassword)) == nil
	}
	configMutex.RUnlock()

	if !authenticated {
		limiter.recordFailure(remoteIP)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			strReqError: "wrong_password",
			"message":   "current password is incorrect",
		})
		return
	}

	limiter.reset(remoteIP)

	// Compute SHA-256 hash of the new password
	hash := sha256.Sum256([]byte(req.NewPassword + "clawbench-salt"))
	hashedPassword := "sha256:" + hex.EncodeToString(hash[:])

	// Write to config.yaml under write lock
	configMutex.Lock()
	defer configMutex.Unlock()

	// Save old value for rollback on disk write failure
	oldPassword := model.ConfigInstance.Password
	oldAutoGenerated := model.PasswordIsAutoGenerated

	// Update in-memory config. The new password is a real user choice, so clear
	// the auto-generated flag — otherwise writeConfigYAML would strip the very
	// password this handler is trying to persist.
	model.ConfigInstance.Password = hashedPassword
	model.PasswordIsAutoGenerated = false

	// Write to disk
	patch := map[string]any{"password": hashedPassword}
	if err := writeConfigYAML(patch); err != nil {
		// Rollback memory state
		model.ConfigInstance.Password = oldPassword
		model.PasswordIsAutoGenerated = oldAutoGenerated
		slog.Error("failed to write config.yaml after password change", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			strReqError: "write_failed",
			"message":   fmt.Sprintf("failed to write config.yaml: %v", err),
		})
		return
	}

	// Also remove the auto-password file (if any) since user has set an explicit password
	autoPasswordFile := filepath.Join(model.DataDir, "auto-password")
	_ = os.Remove(autoPasswordFile)

	// Update in-memory auth state so the change takes effect immediately
	// (ISS-197 partial fix: password change should not require restart for auth)
	newSHA256Hash := hex.EncodeToString(hash[:])
	model.SessionToken = newSHA256Hash
	model.PasswordIsSHA256 = true
	model.PasswordHash = nil // SHA-256 mode: no bcrypt
	// Rotate the cookie token so old sessions are invalidated
	model.CookieToken = model.GenerateRandomToken(32)
	model.PersistCookieToken(model.CookieToken)

	slog.Info("password changed via settings API (in-memory auth state updated, old sessions invalidated)")
	writeJSON(w, http.StatusOK, map[string]any{
		"needs_restart": false, // Auth state updated in-memory; no restart needed for auth
	})
}

// ServeConfigRestart handles POST /api/config/restart — triggers server restart.
//
// The restart is set in motion SYNCHRONOUSLY and a failure is reported as 500.
// It used to be fired from a goroutine after a 200ms delay and always answered
// 200 "restarting": when the sentinel could not be launched (the running
// binary's path was gone, e.g. after an npm reinstall retired the package
// directory) the client was told the restart was underway, reloaded itself,
// and landed back on the very same process with no indication anything failed.
// Only the server log knew.
//
// Answering after the call is safe on the success path: the restart only
// signals shutdown, and srv.Shutdown drains in-flight requests, so this
// response is delivered before the listener closes.
func ServeConfigRestart(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	// Under the desktop app the process is a child of the shell: restarting it
	// here would either leave the shell holding a dead pipe (the server exits
	// and nothing brings it back) or hand the port to a sentinel process the
	// shell does not own. Settings that need a restart therefore apply on the
	// next start of the app, and the panel hides this action.
	if managedRefusal(w, r) {
		return
	}

	if restartFunc == nil {
		slog.Warn("restart function not set, cannot restart server")
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "RestartUnavailable")
		return
	}

	if err := restartFunc(); err != nil {
		slog.Error("restart failed", "error", err)
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "RestartFailed",
			map[string]any{"Error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		jsonKeyStatus: "restarting",
	})
}

// LaunchSentinelProcess starts a sentinel process that waits for the current
// process to exit, then starts a new one. Returns the sentinel cmd on success.
func LaunchSentinelProcess() (*exec.Cmd, error) {
	return launchSentinel()
}

// IsRunningUnderSupervisor detects if the process is managed by a supervisor
// that will restart it after exit: systemd, Docker/Podman, Kubernetes, etc.
//
// A container is reported as supervised unconditionally: the runtime destroys
// the namespace when PID 1 exits, so a sentinel child would be killed before it
// could restart anything — the runtime's restart policy is the only recovery.
func IsRunningUnderSupervisor() bool {
	if isContainerized() {
		return true
	}
	// systemd: a process is supervised when it IS the MainPID of its unit, or
	// when the MainPID is its DIRECT parent (a launcher such as npm's
	// bin/clawbench shim that dies with its child — see below). Merely
	// inheriting INVOCATION_ID is not enough — a process started via
	// setsid/nohup from a systemd agent shell (e.g. tat_agent) also inherits
	// INVOCATION_ID, but systemd will NOT restart it when it exits. Treating
	// it as supervised made upgrades shut down forever waiting for a restart
	// that never comes.
	if unit := currentSystemdUnit(); unit != "" {
		mainPID := unitMainPID(unit)
		if mainPID != "" {
			if mainPID == strconv.Itoa(os.Getpid()) {
				return true
			}
			// A unit's MainPID may be a launcher that spawns the real server
			// as its child (possibly through one intermediate shell). npm's
			// `bin/clawbench` shim is exactly that: node is MainPID, the
			// platform binary is its child, sometimes via `/bin/sh -c`. systemd
			// still owns the unit, and the launcher exits as soon as its child
			// does, so the unit — and therefore this process — is supervised.
			//
			// Walk up at most two ancestors (the parent and grandparent). A
			// process started with setsid/nohup from a systemd agent shell
			// shares the unit's cgroup and INVOCATION_ID, but is not the
			// launcher's child; systemd will not restart it, and treating it as
			// supervised is the "fake death" bug this check exists to prevent.
			// Limiting to two hops keeps that boundary while covering the
			// launcher -> shell -> binary topology.
			if pid, err := strconv.Atoi(mainPID); err == nil && ancestorWithinHops(os.Getpid(), pid, 2) {
				return true
			}
		}
	}
	// NOTE: PPid==1 (re-parented to init) is NOT evidence of a supervisor. It
	// happens whenever the parent dies — e.g. a server launched by the restart
	// sentinel, or started via setsid/nohup. Treating it as supervised would
	// make the next config-panel restart skip launching a sentinel and simply
	// shut down, leaving the service permanently down.
	return false
}

// parentPIDOf returns the parent PID of pid, or 0 when it cannot be read.
// It is a package-level var so tests can stub the ancestor chain without
// depending on the real process tree.
func readParentPID(pid int) int {
	// Linux: /proc/<pid>/stat's PPid field (cheaper and always present when
	// /proc exists).
	if b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		// comm can contain spaces and parens; PPid follows the LAST ')'.
		if i := strings.LastIndexByte(string(b), ')'); i >= 0 {
			fields := strings.Fields(string(b[i+1:]))
			if len(fields) > 1 {
				if ppid, err := strconv.Atoi(fields[1]); err == nil {
					return ppid
				}
			}
		}
	}
	// macOS/BSD: ps -o ppid= -p <pid>.
	// Bounded by a short timeout so a stalled `ps` cannot block the
	// supervisor-detection path (same reason systemctlShowMainPID does).
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-o", "ppid=", "-p", strconv.Itoa(pid))
	platform.HideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return 0
	}
	ppid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0
	}
	return ppid
}

// parentPIDOf reads the parent PID of pid; a var so tests can stub the chain.
var parentPIDOf = readParentPID

// ancestorWithinHops reports whether target is pid itself or one of its
// ancestors within hops levels (hops=1 => self or direct parent).
func ancestorWithinHops(pid, target, hops int) bool {
	if pid <= 0 || target <= 0 {
		return false
	}
	cur := pid
	for i := 0; i <= hops; i++ {
		if cur == target {
			return true
		}
		if cur <= 1 {
			return false
		}
		cur = parentPIDOf(cur)
	}
	return false
}

// isContainerized reports whether the process runs inside a container. It is a
// package-level var so tests can force the container branch without a real
// container.
var isContainerized = platform.IsContainer

// systemdCgroupPath points at the cgroup file used to discover the current
// systemd unit. It is a package-level var so tests can point it at fixtures.
var systemdCgroupPath = "/proc/self/cgroup"

// systemctlShowFunc queries a unit's MainPID. It is a package-level var so
// tests can stub it without a live systemd.
var systemctlShowFunc = systemctlShowMainPID

// currentSystemdUnit returns the systemd unit name this process belongs to
// (e.g. "tat_agent.service"), or "" when not inside any .service unit.
func currentSystemdUnit() string {
	data, err := os.ReadFile(systemdCgroupPath)
	if err != nil {
		return ""
	}
	for _, rawLine := range strings.Split(string(data), "\n") {
		// e.g. "0::/system.slice/tat_agent.service". Trim a trailing \r so the
		// parsing is robust when the input has CRLF line endings (e.g. cgroup
		// fixture files checked out by git on Windows, which converts LF to
		// CRLF when no .gitattributes pins them).
		line := strings.TrimSuffix(rawLine, "\r")
		// e.g. "0::/system.slice/tat_agent.service"
		if idx := strings.LastIndex(line, "/"); idx >= 0 {
			name := line[idx+1:]
			if strings.HasSuffix(name, ".service") && !strings.Contains(name, " ") {
				return name
			}
		}
	}
	return ""
}

// unitMainPID queries the given unit's MainPID via systemctl. It returns ""
// when systemctl is unavailable or the unit is inactive (MainPID 0), and
// callers treat "" as "not supervised" — the fail-safe direction.
func unitMainPID(unit string) string {
	pid := strings.TrimSpace(systemctlShowFunc(unit))
	if pid == "" || pid == "0" { // unit inactive → MainPID reset to 0
		return ""
	}
	return pid
}

// systemdUnitNamePattern is the subset of systemd unit-name characters we
// accept before handing a name to systemctl. The unit comes from a cgroup path
// on disk, so treat it as untrusted: a name that does not match is not ours.
var systemdUnitNamePattern = regexp.MustCompile(`^[A-Za-z0-9:_.@\\-]+\.service$`)

// systemctlShowMainPID shells out to `systemctl show` for a unit's MainPID.
// It uses CommandContext with a short timeout so a hung systemctl (e.g. a
// stalled DBus) cannot block the upgrade/restart path indefinitely.
func systemctlShowMainPID(unit string) string {
	if !systemdUnitNamePattern.MatchString(unit) {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// No shell is involved: exec.CommandContext passes argv directly, and the
	// unit name is constrained by systemdUnitNamePattern above.
	cmd := exec.CommandContext(ctx, "systemctl", "show", "-p", "MainPID", "--value", unit) //nolint:gosec // validated above; argv-only, no shell
	platform.HideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// joinArgs joins command-line args into a space-separated string with proper
// shell quoting. Single quotes within args are escaped using the '\” idiom.
func joinArgs(args []string) string {
	var buf strings.Builder
	for i, arg := range args {
		if i > 0 {
			buf.WriteByte(' ')
		}
		buf.WriteString(shellQuote(arg))
	}
	return buf.String()
}

// shellQuote wraps a string in single quotes, escaping any embedded single
// quotes using the '\” idiom safe for POSIX shells.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// mergeUsageMeterStateIntoPatch returns a shallow copy of patch whose
// usage_meter object also carries the two service-owned notification-state
// fields from the CURRENT in-memory config.
//
// Needed because a rule change clears that state in memory (see
// applyConfigPatch) while writeConfigYAML only merges the keys the patch
// mentions — so without this the cleared state never reaches disk, and a
// restart before the new rule notifies would resurrect the old stage and
// suppress the notification for the rest of the cycle.
//
// The values are read from ConfigInstance rather than taken as arguments: at
// this point applyConfigPatch has already applied the new rule and cleared the
// state, so memory is the authority. Caller must hold configMutex.
func mergeUsageMeterStateIntoPatch(patch map[string]any) map[string]any {
	um, ok := patch["usage_meter"].(map[string]any)
	if !ok {
		return patch
	}
	merged := make(map[string]any, len(um)+2)
	for k, v := range um {
		merged[k] = v
	}
	merged["notified_cycle_start"] = model.ConfigInstance.UsageMeter.NotifiedCycleStart
	merged["notified_stage"] = model.ConfigInstance.UsageMeter.NotifiedStage

	out := make(map[string]any, len(patch))
	for k, v := range patch {
		out[k] = v
	}
	out["usage_meter"] = merged
	return out
}

// mergeGeneratedWebDAVPasswordIntoPatch 把"刚刚自动生成的 WebDAV 密码"并进
// 将要写盘的那份 patch。
//
// 为什么需要这一步：applyConfigPatch 会在开启共享且密码为空时生成一个密码，
// 但它生成的是 ConfigInstance 里的值，而 writeConfigYAML 只合并 patch 里出现过
// 的键。不补这一下，密码只活在内存里——服务一重启就换一个，而用户已经把它填
// 进了访达/资源管理器，于是挂载毫无征兆地开始 401。
//
// 只在确实是服务器生成的时候补：用户自己填的密码本来就在 patch 里，重复写一遍
// 无害但也无意义；而把一个用户密码塞进一份本来没动密码的 patch 会污染
// changedFields 的语义。
func mergeGeneratedWebDAVPasswordIntoPatch(patch map[string]any) map[string]any {
	return mergeGeneratedWebDAVPassword(patch, model.ConfigInstance.WebDAV)
}

func mergeGeneratedWebDAVPassword(patch map[string]any, dav model.WebDAVConfig) map[string]any {
	if !dav.PasswordAuto || dav.Password == "" {
		return patch
	}
	// 用户在这份 patch 里显式给了一个非空密码（那 applyWebDAV 会把 PasswordAuto
	// 清掉，上面已经返回），或这份 patch 根本没碰 webdav 段，都不该改写别人的
	// 写法。
	//
	// 空字符串不算"显式给了密码"：认证对空密码一律拒绝，它只能是"给我生成一个"
	// 的意思（设置页的编辑框留空保存就走这条路），所以继续往下补生成值。
	davMap, ok := patch["webdav"].(map[string]any)
	if !ok {
		// patch 里没有 webdav 段，但密码是刚生成的——只有当这次 patch 打开了
		// 共享才可能发生，此时补一个只含密码的最小段。
		return withWebDAVCredentials(patch, nil, dav.Password)
	}
	if v, hasPassword := davMap["password"]; hasPassword {
		if s, _ := v.(string); s != "" {
			return patch
		}
	}
	return withWebDAVCredentials(patch, davMap, dav.Password)
}

// withWebDAVCredentials 复制 patch（不改调用方的那份，它还要用于热更新与
// changedFields 判定）并补上 generated 的密码。
//
// 用户名不写：它是固定的，读的时候由 ApplyDefaults 统一填，没必要在文件里
// 留一份可能与代码不一致的副本。
func withWebDAVCredentials(patch map[string]any, davMap map[string]any, password string) map[string]any {
	merged := make(map[string]any, len(davMap)+2)
	for k, v := range davMap {
		merged[k] = v
	}
	merged["password"] = password
	merged["password_auto"] = true

	out := make(map[string]any, len(patch))
	for k, v := range patch {
		out[k] = v
	}
	out["webdav"] = merged
	return out
}

// mergeWebDAVAutoFlagIntoPatch 让 config.yaml 里的 password_auto 与内存一致。
//
// 用户改成自己的密码时，applyWebDAV 会把 ConfigInstance 里的 PasswordAuto
// 清掉，但那个键并不在 patch 里（用户只发了 password），于是文件里会留下上一次
// 生成的 true。下次启动把它读回来，设置页就会把用户自己的密码当成"服务器生成
// 的"明文摊在屏幕上——正是这个标记本来要避免的事。
//
// 只在 patch 碰了 webdav 段时动它：别的段保存时顺手改写 webdav，会让一次无关
// 的保存出现在 changedFields 里。
func mergeWebDAVAutoFlagIntoPatch(patch map[string]any) map[string]any {
	return mergeWebDAVAutoFlag(patch, model.ConfigInstance.WebDAV)
}

func mergeWebDAVAutoFlag(patch map[string]any, dav model.WebDAVConfig) map[string]any {
	davMap, ok := patch["webdav"].(map[string]any)
	if !ok {
		return patch
	}
	if _, has := davMap["password"]; !has {
		return patch
	}
	// 上面那个合并函数已经把生成场景写全了（password + password_auto: true），
	// 这里只需处理"用户自己给了密码"这一支。
	if _, has := davMap["password_auto"]; has {
		return patch
	}
	merged := make(map[string]any, len(davMap)+1)
	for k, v := range davMap {
		merged[k] = v
	}
	merged["password_auto"] = dav.PasswordAuto

	out := make(map[string]any, len(patch))
	for k, v := range patch {
		out[k] = v
	}
	out["webdav"] = merged
	return out
}
