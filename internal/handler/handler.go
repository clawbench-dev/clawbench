package handler

import (
	"net/http"
	"path/filepath"
	"strings"

	"clawbench/internal/confirm"
	"clawbench/internal/frontend"
	"clawbench/internal/mcpserver"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/platform"
	"clawbench/internal/plugins"
	"clawbench/internal/proxy"
	"clawbench/internal/service"
	"clawbench/internal/ws"
)

// jsonKeyStatus is the JSON key "status" used across handler responses (goconst).
const jsonKeyStatus = "status"

// jsonKeyPort is the template field name for the InvalidPortNumber message.
const jsonKeyPort = "Port"

// Shared JSON response/request keys. Spelled once because several endpoints
// emit the same key (goconst): the group member view, the agent patch, and the
// session-limit error all repeat these names.
const (
	jsonName        = "name"
	jsonAgentID     = "agentId"
	jsonBackend     = "backend"
	jsonModel       = "model"
	jsonUsage       = "usage"
	jsonAutoApprove = "autoApprove"
	jsonCruise      = "cruise"
	jsonMaxCount    = "MaxCount"
	jsonSessions    = "sessions"
	jsonCommands    = "commands"
	// jsonTransport names the transport of a server/agent/session in responses
	// and config patches ("stdio" / "http" / "sse" / "acp-stdio" / "ssh" / "h2").
	jsonTransport = "transport"
	// jsonAudioPath is where a synthesized TTS clip landed, relative to the
	// project root. Emitted by both the WS and the HTTP job responses.
	jsonAudioPath = "audioPath"
	// i18nParamPath is the template parameter name used by localized errors
	// that quote a filesystem path ({{.Path}} in the locale files).
	i18nParamPath = "Path"
	// jsonKeyState is the JSON key "state" carried by push login/connection
	// status responses.
	jsonKeyState = "state"
	// jsonKeyCode is the JSON key "code" used by card answers, language lists
	// and enterprise login logs.
	jsonKeyCode = "code"
)

// sessionOwnership describes the outcome of an ownership check.
type sessionOwnership int

const (
	// ownershipOK: the session exists and belongs to the requesting project.
	ownershipOK sessionOwnership = iota
	// ownershipForbidden: the session exists but belongs to another project —
	// or belongs to none at all (an unresolvable project), which must be
	// rejected just the same.
	ownershipForbidden
	// ownershipNoSession: no such (active) session. Reported as 404, so a
	// deleted session does not masquerade as an authorization failure.
	ownershipNoSession
	// ownershipLookupFailed: the lookup itself failed (database error). Must
	// NOT be turned into a 403 — that would mask an outage as a permission
	// problem.
	ownershipLookupFailed
)

// checkSessionOwnership resolves the session's project and classifies it
// against `projectPath`.
//
// Why this exists instead of the inline `sp != "" && sp != projectPath` check
// it replaces: since the project registry migration, GetSessionProjectPath
// resolves the path through a LEFT JOIN on projects, and an unmappable path is
// backfilled to the 0 sentinel — which never has a projects row (the table is
// AUTOINCREMENT). Such a session therefore resolves to "", and the old
// `!= ""` short-circuit read that as "no project to compare" and let the
// request through. The column it used to read was NOT NULL, so "" could only
// ever mean "session not found"; the JOIN made "" reachable for a real, foreign
// session. The comparison is now unconditional.
func checkSessionOwnership(sessionID, projectPath string) sessionOwnership {
	path, outcome := service.LookupSessionProjectPathActive(sessionID)
	switch outcome {
	case service.SessionMissing:
		return ownershipNoSession
	case service.SessionLookupError:
		return ownershipLookupFailed
	}
	if path != projectPath {
		return ownershipForbidden
	}
	return ownershipOK
}

// checkSessionOwnershipAny is checkSessionOwnership that also accepts an
// ARCHIVED session (soft-deleted rows are still "missing"). It is for
// READ-ONLY endpoints only — the read-only chat shell, tool/thinking details,
// the group roster — so an archived conversation can be looked at without
// being restored first. Writes keep using checkSessionOwnership: an archived
// session takes no messages, settings or archive/delete changes.
func checkSessionOwnershipAny(sessionID, projectPath string) sessionOwnership {
	path, outcome := service.LookupSessionProjectPathAny(sessionID)
	switch outcome {
	case service.SessionMissing:
		return ownershipNoSession
	case service.SessionLookupError:
		return ownershipLookupFailed
	}
	if path != projectPath {
		return ownershipForbidden
	}
	return ownershipOK
}

// requireSessionOwnershipAny is requireSessionOwnership backed by
// checkSessionOwnershipAny (read-only endpoints only, see above).
func requireSessionOwnershipAny(w http.ResponseWriter, r *http.Request, sessionID, projectPath string) bool {
	return writeOwnershipFailure(w, r, checkSessionOwnershipAny(sessionID, projectPath))
}

// requireSessionOwnership writes the appropriate error for a failed ownership
// check and reports whether the request may proceed.
func requireSessionOwnership(w http.ResponseWriter, r *http.Request, sessionID, projectPath string) bool {
	return writeOwnershipFailure(w, r, checkSessionOwnership(sessionID, projectPath))
}

// writeOwnershipFailure writes the error a failed ownership check deserves and
// reports whether the check passed (true = proceed).
func writeOwnershipFailure(w http.ResponseWriter, r *http.Request, res sessionOwnership) bool {
	switch res {
	case ownershipOK:
		return true
	case ownershipNoSession:
		writeLocalizedError(w, r, model.NotFound(nil, "SessionNotFound"))
	case ownershipLookupFailed:
		// A failing lookup is an outage, not a permission problem — reporting
		// 403 here would hide a broken database behind "access denied".
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
	default:
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
	}
	return false
}

// resolveAttachmentPath resolves a chat attachment path, which may arrive
// either project-relative (a freshly attached item) or ABSOLUTE.
//
// The absolute form is not an edge case: attachments are persisted with their
// resolved absolute path (see AIChat's validatedFileEntries), so anything that
// re-sends a previously attached item — the "最近引用" list, a restored
// attachment draft, a queued message — hands back exactly what the DB holds.
// Passing that through model.ValidatePath is wrong by construction: it joins
// the argument onto the base path, so "/proj/root" + "/proj/root/sub" becomes
// "/proj/root/proj/root/sub" and the os.Stat that follows 404s — which the
// client renders as the generic "发送失败，请重试".
//
// Absolute paths are therefore validated against the configured roots
// (isPathUnderAnyRoot) instead of being re-rooted.
//
// NOTE what that guarantee actually is: "under a configured root", NOT "inside
// the project". On Unix the root list is ["/"] (platform.ListRootPaths), so for
// an absolute path this check passes for anything that exists — the same rule
// /api/fs/list already applies, and the reason it must: the file manager
// browses the whole machine and its "attach to chat" action hands over whatever
// absolute path the user picked. Confining attachments to the project here
// would break that action, so the permissiveness is deliberate.
//
// What is NOT permitted is escaping through the RELATIVE form: those still go
// through model.ValidatePath, which resolves symlinks on both sides and rejects
// anything climbing out of the project root.
func resolveAttachmentPath(w http.ResponseWriter, r *http.Request, basePath, path string) (string, bool) {
	absPath, ok := resolveAttachmentPathQuiet(basePath, path)
	if !ok {
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return "", false
	}
	return absPath, true
}

// resolveAttachmentPathQuiet is {@link resolveAttachmentPath} without the HTTP
// error write, for callers that build a prompt outside a request (the queue
// drain loop) and fall back to the raw path instead of failing the turn.
func resolveAttachmentPathQuiet(basePath, path string) (string, bool) {
	if absPath, ok := asAbsolutePath(basePath, path); ok {
		if !isPathUnderAnyRoot(absPath) {
			return "", false
		}
		return absPath, true
	}
	return model.ValidatePath(basePath, path)
}

// asAbsolutePath reports whether path denotes an absolute location, returning
// its absolute form. The second result is false when path is relative.
//
// filepath.IsAbs alone is not enough on Windows: it requires a volume name, so
// a POSIX-style "/proj/sub" — which the frontend can hand back after normalizing
// separators — reads as RELATIVE there. That fell through to model.ValidatePath,
// which joins it onto the base path ("C:\proj" + "/proj/sub"), so the original
// 404 this whole change fixes came back on Windows only.
//
// A leading separator therefore counts as absolute on Windows too, and the
// volume is taken from basePath (the project drive) because a bare "/x" carries
// none. On POSIX nothing changes: IsAbs already accepts "/x".
func asAbsolutePath(basePath, path string) (string, bool) {
	if filepath.IsAbs(path) {
		absPath, err := filepath.Abs(path)
		if err != nil {
			return "", false
		}
		return absPath, true
	}
	if !platform.IsWindows() || !strings.HasPrefix(path, "/") {
		return "", false
	}
	// Volume-qualify the POSIX-style path so the containment check and the
	// os.Stat that follows see a real Windows path.
	volume := filepath.VolumeName(basePath)
	if volume == "" {
		return "", false
	}
	absPath, err := filepath.Abs(volume + path)
	if err != nil {
		return "", false
	}
	return absPath, true
}

// resolveAgentConfig resolves agent configuration from model.Agents.
// Returns (backend, defaultModelID, systemPrompt, ok).
func resolveAgentConfig(agentID string) (string, string, string, bool) {
	if agentID == "" {
		agentID = model.GetDefaultAgentID()
	}
	if agentID == "" {
		return "", "", "", false
	}
	agent := model.GetAgent(agentID)
	if agent == nil {
		return "", "", "", false
	}
	return agent.Backend, agent.DefaultModelID(), agent.RuntimeSystemPrompt, true
}

// agentVisibleInProject reports whether an agent may be used as a NEW entry in
// the given project. A global agent (ProjectID == nil) is visible everywhere; a
// project-scoped agent is visible only in the project whose id it carries.
//
// This mirrors the /api/agents list filter and is the server-side fallback for
// the client-side picker filter (selectableAgents): an old client or a race
// must not slip a project-only agent into a new session/task/group in another
// project. Existing sessions/tasks are deliberately NOT re-checked — the
// visibility rule gates NEW entries only, so a session created while the agent
// was global keeps running after the agent is scoped.
//
// A resolution error is treated as "not visible" (fail closed): the caller is
// about to create a NEW entry, and refusing is the safe default.
func agentVisibleInProject(agent *model.Agent, projectPath string) bool {
	if agent == nil {
		return false
	}
	if agent.ProjectID == nil {
		return true // global
	}
	projectID, ok, err := service.ProjectIDByPath(projectPath)
	if err != nil || !ok {
		return false
	}
	return *agent.ProjectID == projectID
}

// explicitAgentRejection reports why an EXPLICIT agent choice may not be used in
// projectPath, or "" when it is allowed.
//
// The send paths (POST /api/ai/chat and POST /api/ai/queue) resolve an agent on
// every message, so without this check the two switches enforced on every
// creation entry — `disabled` and the project scope — were bypassable by
// sending into an already-open session: a disabled agent still ran (and cost
// money / executed tools), and a "only in this project" agent ran in another
// project (its custom system prompt included).
//
// Only an explicit choice is checked. An empty agentID means "keep the session's
// agent", which was validated when the session was created; re-checking it here
// would break sessions whose agent was scoped afterwards (the visibility rule
// deliberately gates NEW entries only, see agentVisibleInProject).
//
// Returns a msgKey the caller renders with writeLocalizedErrorf.
func explicitAgentRejection(agentID, projectPath string) string {
	if agentID == "" {
		return ""
	}
	agent := model.GetAgent(agentID)
	if agent == nil {
		// Unknown id: the caller's own existence check reports InvalidAgentID.
		return ""
	}
	if agent.Disabled {
		return "AgentDisabled"
	}
	if !agentVisibleInProject(agent, projectPath) {
		return "AgentNotInProject"
	}
	return ""
}

// resolveDefaultAgentForProject returns the default agent to use when a caller
// creates a NEW session without an explicit agent choice, scoped to
// projectPath.
//
// model.GetDefaultAgentID() is NOT scope-aware: when no default is configured it
// falls back to AgentList[0], which may be an agent scoped to a different
// project. Using it directly on a create path would let a project-only agent be
// opened as the default in another project — exactly the hole the explicit-agent
// gate closes. This walks the configured default, then every agent in order,
// returning the first one visible in projectPath (matching how
// visibleDefaultAgent picks a fallback for the list).
//
// Returns "" when no agent is visible in this project; callers treat that as
// "no agents available".
func resolveDefaultAgentForProject(projectPath string) string {
	if def := model.GetDefaultAgentID(); def != "" && agentVisibleInProject(model.GetAgent(def), projectPath) {
		return def
	}
	for _, a := range model.GetAgentList() {
		if agentVisibleInProject(a, projectPath) {
			return a.ID
		}
	}
	return ""
}

// requireSessionID extracts session ID from query param or cookie.
// Writes 400 if not found. Returns (sessionID, true) on success.
func requireSessionID(w http.ResponseWriter, r *http.Request) (string, bool) {
	sessionID := getSessionID(r)
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return "", false
	}
	return sessionID, true
}

// Route describes one registered HTTP route. The route table is built once by
// RegisterRoutes and exposed via RegisteredRoutes so tests can assert that the
// OpenAPI spec (internal/api/openapi.yaml) and the live mux stay in sync.
//
// Pattern keeps the http.ServeMux form: an exact path ("/api/tasks") or a
// subtree prefix ending in "/" ("/api/tasks/"). Authenticated records whether
// the handler is wrapped in middleware.Auth, which mirrors the spec's
// `security` declaration.
type Route struct {
	Pattern       string
	Authenticated bool
}

// routeTable accumulates every route registered during RegisterRoutes. It is
// package-level (not returned by value) so the ~141 register calls below do not
// each need to thread a slice through, keeping the diff to the call site
// minimal. RegisterRoutes clears it on entry, so repeated calls in tests do not
// accumulate duplicates.
var routeTable []Route

// RegisteredRoutes returns the routes registered by the most recent
// RegisterRoutes call. Used by drift-guard tests; not for runtime routing.
func RegisteredRoutes() []Route {
	out := make([]Route, len(routeTable))
	copy(out, routeTable)
	return out
}

// registerRoute wraps a handler in the global middleware chain and mounts it.
// Kept separate from the register closures so both the authenticated and the
// public path share one definition of the chain.
func registerRoute(mux *http.ServeMux, pattern string, handler http.HandlerFunc) {
	wrapped := middleware.Chain(
		middleware.RecoverPanic,
		middleware.WithRequestID,
		middleware.RequestLogger,
		middleware.WithLocalizer,
		middleware.NoCache,
	)(handler)
	mux.HandleFunc(pattern, wrapped)
}

// RegisterRoutes registers all HTTP routes with the given mux
func RegisterRoutes(mux *http.ServeMux) {
	routeTable = routeTable[:0]

	// register records an auth-protected route. Authentication is the default,
	// mirroring the OpenAPI spec (every /api/ operation requires the session
	// cookie unless it explicitly declares `security: []`).
	//
	// The feature gate is applied HERE, from the registry, instead of by each
	// handler: a route whose prefix belongs to a registered plugin is refused
	// while that plugin's master switch is off (409, or the plugin's own status
	// — terminal answers 503). Adding an endpoint under an existing prefix
	// therefore needs no new check anywhere; the mail client's send endpoint was
	// reachable while "mail disabled" precisely because this was per-handler.
	register := func(pattern string, handler http.HandlerFunc) {
		h := handler
		if p := plugins.ForRoute(pattern); p != nil {
			h = plugins.Gate(p, h, func(w http.ResponseWriter, r *http.Request, status int, msgKey string) {
				writeLocalizedErrorf(w, r, status, msgKey)
			})
		}
		// 危险动作的确认闸：只对持有 MCP 令牌的工具请求生效，其余请求原样放行。
		// 放在 Auth 里面，未登录的调用方连确认请求都发不出来。
		registerRoute(mux, pattern, middleware.Auth(confirm.Guard(h)))
		routeTable = append(routeTable, Route{Pattern: pattern, Authenticated: true})
	}

	// registerRaw 登记一条"需要登录、但进门方式不止一种"的路由。
	//
	// 它**不套** middleware.Auth：那个中间件在 handler 之前就把没有 cookie 的
	// 请求拒了，而这类路由还要接受应用令牌（应用后端没有 cookie）。判断交给
	// handler 自己（`appTokenAllowed`），路由表照旧记为 Authenticated: true——
	// 这些接口对浏览器来说确实需要登录。
	registerRaw := func(pattern string, handler http.HandlerFunc) {
		registerRoute(mux, pattern, handler)
		routeTable = append(routeTable, Route{Pattern: pattern, Authenticated: true})
	}

	// registerPublic records one of the handful of intentionally-unauthenticated
	// routes. Each has a documented reason at its call site and a matching
	// `security: []` in the spec.
	registerPublic := func(pattern string, handler http.HandlerFunc) {
		registerRoute(mux, pattern, handler)
		routeTable = append(routeTable, Route{Pattern: pattern, Authenticated: false})
	}

	registerPublic("/", ServeIndex)
	registerPublic("/login", ServeLogin)
	// Health probe — intentionally public. Android calls it before the WebView
	// loads, for two things it cannot do later: confirming the target really is
	// a ClawBench server (the "app" field), and reading "version" to drive the
	// blocking version-mismatch dialog. Neither can wait for login, since login
	// itself requires the WebView. It exposes only {app, version}, and the
	// version is already inferable from the publicly downloadable APK.
	registerPublic("/api/health", ServeHealth)
	registerPublic("/api/me", ServeAuthCheck)
	// Enterprise login. These four must be public because the browser reaches
	// them BEFORE it has a session: the login page asks which methods exist,
	// then either posts credentials to the directory or is bounced through the
	// identity provider and back. Everything that reveals or changes settings
	// (`/api/auth/enterprise/config`, `/test`) and the identity snapshot
	// (`/api/auth/identity`) stays authenticated below.
	registerPublic("/api/auth/methods", ServeAuthMethods)
	registerPublic("/api/auth/enterprise/login", ServeEnterpriseLogin)
	registerPublic("/api/auth/enterprise/start", ServeEnterpriseOIDCStart)
	registerPublic("/api/auth/enterprise/callback", ServeEnterpriseOIDCCallback)
	register("/api/auth/identity", ServeAuthIdentity)
	register("/api/auth/enterprise/config", ServeEnterpriseConfig)
	register("/api/auth/enterprise/test", ServeEnterpriseTest)
	// Feature registry: which features exist, whether each is switched on, and
	// whether this server can run it at all. Authenticated like /api/config —
	// the answers are server configuration, not public capabilities.
	register("/api/features", ServeFeatures)
	register("/api/system/resources", ServeSystemResources)
	register("/api/ws/delivery-stats", ServeWSDeliveryStats)
	register("/api/roots", ServeRoots)
	register("/api/config", ServeConfig)
	register("/api/config-center", ServeConfigCenter)
	register("/api/server/instance", ServeServerInstance)
	register("/api/server/addresses", ServeServerAddresses)
	register("/api/config/test", ServeConfigTest)
	register("/api/config/restart", ServeConfigRestart)
	register("/api/config/password", ServeConfigPassword)
	// HTTPS certificate: status + one-click self-signed generation. Both are
	// authenticated: writing a private key is not something an anonymous caller
	// may trigger, and the paths leak the server's data directory.
	register("/api/config/tls", ServeTLSStatus)
	register("/api/config/tls/self-signed", ServeTLSGenerateSelfSigned)
	register("/api/config/tls/delete", ServeTLSDelete)
	register("/api/push/wechat/login", ServeWeChatLogin)
	register("/api/push/dingtalk/login", ServeDingTalkLogin)
	register("/api/push/feishu/login", ServeFeishuLogin)
	register("/api/push/wechat/status", ServeWeChatStatus)
	register("/api/push/wechat/logout", ServeWeChatLogout)
	register("/api/fonts/list", ServeFontsList)
	register("/api/fonts/file", ServeFontFile)
	register("/api/theme/local/upload", ServeThemeLocalUpload)
	register("/api/theme/local/item", ServeThemeLocalUpload)
	register("/api/theme/bing/sync", ServeThemeBingSync)
	register("/api/theme/bing/status", ServeThemeBingStatus)
	register("/api/theme/bing/save-to-gallery", ServeThemeBingSaveToGallery)
	register("/api/file/theme-wallpaper", ServeThemeWallpaperGet)
	register("/api/projects", ServeProjects)
	register("/api/projects/list", ServeProjectRegistryList)
	register("/api/projects/detail", ServeProjectRegistryDetail)
	register("/api/project", ServeProjectSet)
	register("/api/ai/chat", AIChat)
	register("/api/cards/act", ServeCardAct)
	register("/api/cards/pending", ServeCardPending)
	register("/api/cards/answer", ServeCardAnswer)
	register("/api/ai/chat/cancel", CancelChat)
	register("/api/ai/chat/quote", UpdateChatQuoteNote)
	register("/api/ai/chat/read", MarkChatRead)
	register("/api/ai/queue", QueueHandler)
	register("/api/ai/queue/inject", QueueInjectHandler)
	register("/api/ai/queue/interrupt", QueueInterruptHandler)
	register("/api/ai/queue/merge", QueueMergeHandler)
	register("/api/ai/queue/reorder", QueueReorderHandler)
	register("/api/ai/scheduled", ScheduledMessageHandler)
	register("/api/ai/translate", ServeTranslate)
	register("/api/ai/translate/langs", ServeTranslateLangs)
	register("/api/ai/translate/fragments", ServeTranslateFragments)
	register("/api/ai/translate/html-preview", ServeTranslateHTMLPreview)
	register("/api/ai/session/update", ServeAISessionUpdate)
	register("/api/ai/session/settings", ServeSessionSettingsRoute)
	register("/api/ai/session/generate-title", ServeGenerateSessionTitle)
	register("/api/ai/session/tags", ServeSessionTags)
	register("/api/ai/sessions", ServeSessions)
	register("/api/ai/sessions/overview", ServeSessionsOverview)
	register("/api/ai/sessions/global", ServeGlobalSessions)
	register("/api/ai/sessions/reorder", ServeSessionsReorder)
	register("/api/ai/session/archive", ArchiveSession)
	register("/api/ai/session/destroy", DestroySession)
	register("/api/ai/session/resume", ServeSessionResume)
	register("/api/ai/session/acp-load", ServeACPLoadSession)
	register("/api/ai/session/acp-sync", ServeACPSyncSession)
	register("/api/ai/session/fork", ServeForkSession)
	register("/api/ai/session/btw", ServeBtwQuestion)
	register("/api/ai/session/reset", ServeSessionReset)
	register("/api/ai/session/rewind", ServeSessionRewind)
	// Path kept as "user-messages" for compatibility: the frontend is served from
	// disk (no rebuild of the Go binary needed), so a renamed path would 404 for
	// the window where a new frontend talks to an old binary. The handler now
	// returns assistant rows too — the name is historical, the contract is the
	// OpenAPI description.
	register("/api/ai/chat/user-messages", ServeConversationIndex)
	// AI group chat (design docs/plans/2026-10-04-ai-group-chat-design.md).
	register("/api/group/create", ServeGroupCreate)
	register("/api/group/members", ServeGroupMembers)
	register("/api/group/host", ServeGroupHost)
	register("/api/group/member-avatars", ServeGroupMemberAvatars)
	register("/api/group/member-compact", ServeGroupMemberCompact)
	register("/api/group/member-stop", ServeGroupMemberStop)
	register("/api/group/settings", ServeGroupSettings)
	register("/api/ai/chat/tool-call", ServeToolCallDetail)
	register("/api/ai/chat/thinking", ServeThinkingDetail)
	register("/api/upload/file", UploadFile)
	register("/api/upload/check", UploadCheck)
	register("/api/upload/recent", UploadRecent)
	register("/api/share-in/recent", ShareInRecent)
	// Web Share Target for the installed PWA: the browser POSTs a multipart
	// form here when the user shares files from another app. Authenticated on
	// purpose — an unauthenticated share must not write into a project — but
	// wrapped so a rejected request lands on the login page instead of a JSON
	// body (the browser NAVIGATED here, so it renders whatever we return).
	//

	// Cross-agent skill discovery: what was found across every agent's native
	// directory, the user's own directory and cloned git repositories, plus a
	// manual git sync trigger. The settings themselves live in /api/config.
	register("/api/skills", ServeSkills)
	register("/api/skills/refresh", ServeSkillsRefresh)
	register("/api/skills/rescan", ServeSkillsRescan)
	register("/api/skills/delete", ServeSkillsDelete)
	register("/api/skills/write", ServeSkillsWrite)
	register("/api/skills/project-repos", ServeSkillsProjectRepos)
	register("/api/skills/project-dirs", ServeSkillsProjectDirs)

	register("/api/dir", ListDir)
	register("/api/dir/tree", ServeDirTree)
	register("/api/file/list-tree", ServeListTree)
	register("/api/fs/thumb", FileThumb)
	register("/api/fs/file/", GetFile)
	register("/api/git/repos", ServeGitRepos)
	register("/api/git/branch", ServeGitBranch)
	register("/api/git/branches", ServeGitBranches)
	register("/api/git/project-history", ServeGitProjectHistory)
	register("/api/git/file-diff", ServeGitFileDiff)
	register("/api/git/commit-files", ServeGitCommitFiles)
	register("/api/git/commit-detail", ServeGitCommitDetail)
	register("/api/git/history", ServeGitHistory)
	register("/api/git/diff", ServeGitDiff)
	register("/api/git/working-tree", ServeGitWorkingTreeFiles)
	register("/api/git/verify-commits", ServeGitVerifyCommits)
	register("/api/git/worktrees", ServeGitWorktrees)
	register("/api/git/checkout", ServeGitCheckout)
	register("/api/git/fetch", ServeGitFetch)
	register("/api/git/divergence", ServeGitDivergence)
	register("/api/git/tags", ServeGitTags)
	register("/api/file/rename", ServeFileRename)
	register("/api/file/write", ServeFileWrite)
	register("/api/file/delete", ServeFileDelete)
	register("/api/file/batch-exists", ServeFileBatchExists)
	register("/api/file/batch-base64", ServeFileBatchBase64)
	register("/api/file/create", ServeFileCreate)
	register("/api/file/copy", ServeFileCopy)
	register("/api/dir/create", ServeDirCreate)
	register("/api/file/move", ServeFileMove)
	register("/api/file/archive", ServeFileArchive)
	register("/api/file/archive/list", ServeFileArchiveList)
	register("/api/file/archive/entry", ServeFileArchiveEntry)
	register("/api/file/archive/extract", ServeFileArchiveExtract)
	register("/api/file/symbols", ServeFileSymbols)
	register("/api/recent-projects", ServeRecentProjects)
	register("/api/conversation-projects", ServeConversationProjects)
	register("/api/fs/raw/", ServeLocalFile)
	// Backward-compatibility alias for pre-rename Android/desktop clients whose
	// native download bridge still builds /api/local-file/ URLs and which cannot
	// update themselves. Same handler; the legacy prefix additionally accepts the
	// old `?path=` parameter name. See legacyLocalFilePrefix in file.go.
	// Deprecated: remove once no pre-rename client remains in use.
	register(legacyLocalFilePrefix, ServeLocalFile)
	register("/api/agents", ServeAgents)
	register("/api/agents/", ServeAgentSubRoutes)
	// Harness instances: one row per runnable AI (vendor + ACP command + the
	// capability snapshot). Agents point at one through harness_id; scanning
	// creates harnesses, not agents (docs/plans/2026-12-21-harness-split-design.md).
	register("/api/harnesses", ServeHarnesses)
	register("/api/harnesses/", ServeHarnessSubRoutes)
	// 凭证管理（值只写不读，列表只返回名称与用途）。
	register("/api/secrets", ServeSecrets)
	register("/api/secrets/", ServeSecretSubRoutes)
	// 轮换主密钥：换一把新密钥并把全部凭证重新加密，旧密钥文件里不再留旧钥匙。
	register("/api/secrets/rotate-key", ServeSecretRotate)
	// 缺凭证时向用户索要：界面填完直接把值写进凭证库，只把结果交回等待方。
	register("/api/secrets/request/respond", ServeSecretRequestRespond)
	// 内置 MCP 服务的凭证工具桥接（仅接受 MCP 令牌，值不出主进程）。
	register("/api/secrets/tools/list", ServeSecretToolList)
	register("/api/secrets/tools/http", ServeSecretToolHTTP)
	register("/api/secrets/tools/run", ServeSecretToolRun)
	register("/api/secrets/tools/request", ServeSecretToolRequest)

	// MCP 工具的确认回答：人在界面上点按钮，走普通登录鉴权（不是 MCP 令牌）。
	// 危险动作清单与卡点都在 internal/confirm。
	// 工具级开关：浏览器勾选哪些 MCP 工具暴露给模型。走普通登录态。
	register("/api/mcp/tools", mcpserver.ServeTools)
	// Model providers: definitions + presets + connectivity probe.
	register("/api/providers", ServeProviders)
	register("/api/providers/", ServeProviderSubRoutes)
	// Authoritative model catalog (models.dev snapshot): status + refresh.
	register("/api/catalog", ServeCatalog)
	register("/api/backends", ServeBackends)
	// Backend subresources: one-click install and in-app QR sign-in.
	// Both run a command looked up in the registry (never one sent by the
	// client) on the machine serving ClawBench.
	register("/api/backends/", ServeBackendSubRoutes)
	register("/api/tts/generate", TTSGenerate)
	register("/api/tts/preview", TTSPreview)
	register("/api/tts/stream/", TTSStream)
	register("/api/tts/audio/ws", TTSAudioWS)
	register("/api/voice/turn/ws", VoiceTurnWS)
	register("/api/stt/transcribe", STTTranscribe)
	register("/api/stt/transcribe/ws", STTTranscribeWS)
	register("/api/stt/enhancement", STTEnhancementPreview)
	register("/api/stt/enhancement/refresh", STTEnhancementPreview)
	register("/api/voiceprint", ServeVoiceprint)
	register("/api/voiceprint/", ServeVoiceprintSub)
	register("/api/rag/search", ServeRAGSearch)
	register("/api/rag/message", ServeRAGMessage)
	register("/api/rag/message-index-status", ServeRAGMessageIndexStatus)
	register("/api/rag/session-export", ServeRAGSessionExport)
	register("/api/rag/status", ServeRAGStatus)
	register("/api/rag/rebuild", ServeRAGRebuild)
	register("/api/rag/rebuild/status", ServeRAGRebuildStatus)
	register("/api/rag/session-search", ServeRAGSessionSearch)
	register("/api/rag/session-first-message", ServeRAGSessionFirstMessage)

	// Client log collection — auth-protected.
	// This is an append-only write primitive into a file on the server, so an
	// unauthenticated caller could forge log lines or rotate the log file to
	// destroy the previous generation. Both clients have a session by the time
	// they upload: the JS relay is gated on the "Debug Log Capture" setting and
	// only armed from the authenticated app (web/src/utils/appLog.ts), and
	// Android's AppLog.startCapture is invoked from the WebView bridge after
	// login, with the WebView cookie jar available in the same process.
	// Android native and JS frontend both land in the unified
	// {LogDir}/logs/client.log ([js]/[android] markers).
	register("/api/client-log", ServeClientLog)

	// Android APK download — intentionally unauthenticated:
	// APK is a public resource; users need to download it before they can even log in.
	registerPublic("/api/apk", ServeAPK)

	// Desktop client download info — intentionally unauthenticated for the same
	// reason as the APK: the "download desktop app" affordance is shown on the
	// login screen, before a session exists.
	registerPublic("/api/desktop/latest", ServeDesktopLatest)

	// File watch WebSocket (auto-refresh on file changes). Replaced an SSE
	// endpoint: a resident EventSource permanently consumes one of the
	// browser's 6 HTTP/1.1 connections per origin, which starves parallel REST
	// requests on plain-HTTP deployments. Watch-target changes travel over the
	// socket, so there is no separate update endpoint.
	register("/api/file/watch/ws", FileWatchWS)

	// Directory search SSE (recursive fuzzy file search)
	register("/api/dir/search", DirSearch)
	// Ranked top-N variant for the chat input's @ file reference menu: one JSON
	// payload of the best matches instead of a walk-order SSE stream.
	register("/api/dir/search/top", DirSearchTop)

	// Content search SSE (grep-style search inside file contents)
	register("/api/file/content-search", ContentSearch)

	// Port forwarding (registration & detection only; actual forwarding uses SSH tunnels)
	register("/api/proxy/ports", ServeProxyPortAction)
	register("/api/proxy/ports/enabled", ServeProxySetPortEnabled)
	register("/api/proxy/ports/rebind", ServeProxyRebind)
	register("/api/proxy/ports/detect-services", ServeProxyDetectServices)
	register("/api/proxy/detect", ServeProxyDetect)
	// LAN device scan. `where=server` scans from the server itself (same network
	// as the server); `where=client` asks an online client to scan the network
	// the SERVER cannot see, which costs a WS round trip — see internal/lanscan.
	register("/api/proxy/lan-scan", ServeProxyLanScan)
	register("/api/proxy/lan-scan-result", ServeProxyLanScanResult)
	register("/api/proxy/lan-interfaces", ServeProxyLanInterfaces)
	// Bridge devices and mapping targets. Device identities are
	// installation-wide; target/tests are keyed by the mapping's local port.
	register("/api/connections/devices", ServeConnectionDevices)
	register("/api/connections/devices/reconnect", ServeConnectionDeviceReconnect)
	register("/api/connections/devices/interfaces", ServeConnectionDeviceInterfaces)
	register("/api/connections/devices/listen-ports", ServeConnectionDeviceListenPorts)
	registerRaw("/api/connections/device/heartbeat", ServeConnectionDeviceHeartbeat)
	registerRaw("/api/connections/device/ws", ServeConnectionDeviceWS)
	register("/api/connections/test", ServeConnectionTest)
	register("/api/connections/scan", ServeConnectionScan)
	register("/api/connections/pairing-codes", ServeConnectionPairingCode)
	registerPublic("/api/connections/pair", ServeConnectionPair)
	registerPublic("/api/connections/bridge/release", ServeConnectorRelease)
	registerPublic("/api/connections/bridge/download", ServeConnectorDownload)
	registerPublic("/bridge/", ServeConnectorDownloadPage)
	// CORS proxy for Swagger UI "Try it out" — forwards API requests to avoid CORS issues
	register("/api/openapi-proxy", proxy.ServeCORSProxy)

	// SSH tunnel info — split by audience.
	// 1. Android BackgroundService.fetchSSHPort() calls the public one from
	//    native Java (no WebView cookies available) to discover the SSH port
	//    before connecting. Without it, fetchSSHPort gets 401, falls back to
	//    httpPort+1 (wrong port), and the tunnel silently fails.
	//    It therefore exposes ONLY {enabled, port}.
	// 2. The full payload (host, username, host key fingerprint, the generated
	//    `ssh -L` command, connection stats) is consumed exclusively by the
	//    authenticated web UI, so it lives behind auth. The command enumerates
	//    every forwarded port and its internal target host — that is a map of
	//    the operator's internal network.
	registerPublic("/api/ssh/info", ServeSSHInfo)
	register("/api/ssh/info/full", ServeSSHInfoFull)

	// HTTP/2 stream tunnel (-L data plane). One h2 stream per forwarded TCP
	// connection: request body = client->server bytes, response body =
	// server->client bytes, both streaming at once. This is what lets a client
	// forward ports with only the main port open (no 20001, no extra listener).
	// The port whitelist is enforced inside the handler, identically to the SSH
	// direct-tcpip path.
	register("/api/tunnel/stream", TunnelStream)

	// HTTP/2 stream tunnel (-R control plane). A long-lived duplex stream
	// carrying newline-delimited JSON commands; HTTP/2 cannot open a stream
	// from the server side, so the server parks an accepted reverse connection
	// and offers it to the client with a single-use token, which the client
	// redeems by opening /api/tunnel/stream?claim=<token>. The reserved-port /
	// allowed-range guard mirrors the SSH reverse path.
	register("/api/tunnel/control", TunnelControl)

	// Global event WebSocket (replaces polling for session/task status)
	register("/api/ai/events/ws", func(w http.ResponseWriter, r *http.Request) {
		ws.EventsHandler(w, r)
	})

	// Pending events (missed notifications for offline clients)
	register("/api/ai/events/pending", ServePendingEvents)

	// Notification-center log: a browsable history of session/task/forge
	// events. GET lists (with project/kind/time filters + keyset paging);
	// DELETE clears the whole log.

	// Chat quick-send (CRUD for quick-send presets stored in database)
	register("/api/chat/quick-send", ServeChatQuickSend)
	register("/api/chat/quick-send/", ServeChatQuickSendByID)

	// Message clusters (cached cluster suggestions + on-demand computation)
	register("/api/chat/message-clusters", ServeMessageClusters)
	register("/api/chat/message-clusters/compute", ServeMessageClustersCompute)
	register("/api/chat/message-clusters/compute/cancel", ServeMessageClustersComputeCancel)
	register("/api/chat/message-clusters/compute/status", ServeMessageClustersComputeStatus)

	// Conversation recommendation (latest next-step suggestion for a session)
	register("/api/chat/recommendation", ServeChatRecommendation)

	// Self-upgrade
	register("/api/upgrade/check", ServeUpgradeCheck)
	register("/api/upgrade/start", ServeUpgradeStart)
	register("/api/upgrade/status", ServeUpgradeStatus)
	register("/api/upgrade/skip", ServeUpgradeSkip)

	// draw.io editor: downloaded on first use rather than embedded (~118MB).
	// The client polls status while the install runs, then loads the editor
	// from /vendor/drawio/<version>/ (registered below as a static route).
	//
	// status is PUBLIC: the share page has to know whether the editor is
	// installed before it can render a shared .drawio file, and it has no
	// session. It exposes nothing but a version string and a progress counter;
	// the editor files themselves are served unauthenticated anyway.
	registerPublic("/api/drawio/status", ServeDrawioStatus)
	register("/api/drawio/install", ServeDrawioInstall)
	register("/api/drawio/upload", ServeDrawioUpload)

	// 内置功能的接口由功能自己的挂载文件注册（internal/plugin/<id>/routes.go），
	// 这里只把「怎么挂」注入进去，不列出任何功能。
	//
	// 注册表为空时一条插件路由都不挂（见 mountBuiltinRoutes 的头注释）：handler
	// 的单测只覆盖核心路由，插件接口由各自的包测试，需要完整路由表的用例显式
	// 调 registerAllPluginsForTest()。
	//
	// 门控仍然走注册表：mount.Auth 内部调用 plugins.ForRoute，插件没注册就是
	// 不门控、路由照样可达。生产上注册表必然非空（cmd/server 在 RegisterRoutes
	// 之前调 registerPlugins），所以这只影响单测里的降级。
	//
	// 插件声明与路由的对应关系由 cmd/server 的两个守卫核对：
	// TestPluginRegistry_EveryRoutePrefixHasMountedRoutes（声明了前缀就必须
	// 有路由挂上去）与 TestPluginRegistry_DeclaredPrefixesOwnRealRoutes
	// （挂上去的路由必须归同一个插件管）。
	mount := plugins.Mount{
		Auth:   register,
		Public: registerPublic,
		// Raw：套中间件链但不套鉴权，登记为 authenticated=true。
		Raw: func(pattern string, handler http.HandlerFunc) {
			registerRoute(mux, pattern, handler)
			routeTable = append(routeTable, Route{Pattern: pattern, Authenticated: true})
		},
	}
	mountBuiltinRoutes(mount)

	// 应用托管（internal/apphost）的路由。
	//
	// 精确路径（列表、起停、状态）走 register：它们必须是登录用户才能碰。
	// 前缀路径（/api/apps/ 下的转发与纯前端页面）也走 register——应用页面本身
	// 不再要求 cookie，但**页面只能由已登录的人先拿到**，所以入口这一层仍是
	// 鉴权的；页面里发起的 /invoke 请求同样要登录，由平台以真实用户身份代发。
	register("/api/apps", ServeAppsList)
	// 平台能力接口：两条调用方都能来——浏览器（登录态）和**应用后端**（只有平台
	// 发的令牌，没有 cookie，见 apps_platform.go 的 appRequestAllowed）。
	//
	// 平台能力接口的精确路径从 appPlatformRoutes 一张表生成：路由表是"哪些
	// 路径需要登录"的唯一清单，能力表是"哪些能力允许应用令牌"的唯一清单，
	// 两者在 appPlatformRoutes 里对上，新增能力不再需要在这里补一行。
	for _, route := range appPlatformRoutes {
		if !route.Exact {
			continue
		}
		if route.TokenAuth {
			registerRaw(route.Path, appTokenAllowed(route.Handler))
		} else {
			register(route.Path, route.Handler)
		}
	}
	register("/api/apps/", ServeAppPrefix)

	// Market browse / detail / install are fixed paths; source CRUD is a
	// subtree with the kind (and source id) in the path.
	register("/api/markets", ServeMarkets)
	register("/api/markets/updates", ServeMarketUpdates)
	register("/api/markets/", ServeMarketPrefix)

	// 应用页面用的客户端脚本。**公开**：页面是 opaque origin（沙箱），加载脚本时
	// 不一定带 cookie；这段脚本只是"把请求交给父页面"的协议代码，没有秘密。
	// 走鉴权会导致脚本 401、页面里所有能力静默失效。
	registerPublic("/clawbench-app-client.js", ServeAppClientJS)
	// 语音桥同样是公开资源：应用页面在沙箱里，加载自己目录的脚本不带 cookie。

	// Serve static assets from frontend filesystem (disk build dir > embed fallback)
	// http.FileServerFS internally cleans paths before Open(), preventing traversal.
	// For embed.FS, Open() additionally rejects ".." paths. No explicit ISS-055 guard needed.
	// NOTE: all other static paths (/index-*.js, /material-icons/*, etc.) are
	// handled by ServeIndex, which reads directly from the frontend FS.
	fsys := frontend.GetFS()
	mux.Handle("/assets/", http.StripPrefix("/assets/", http.FileServerFS(fsys)))
	// The draw.io editor lives in the DATA directory, not the frontend FS: it is
	// downloaded at runtime, so it is neither part of the build output nor
	// embedded. Registered like /assets/ (unauthenticated static files).
	mux.HandleFunc("/vendor/drawio/", ServeDrawioAsset)
	if !frontend.DiskDirExists() {
		// Dev mode fallbacks: Vite dev server needs these routes
		mux.Handle("/css/", http.StripPrefix("/css/", http.FileServer(http.Dir(filepath.Join("web", "css")))))
		mux.Handle("/js/", http.StripPrefix("/js/", http.FileServer(http.Dir(filepath.Join("web", "js")))))
	}
}
