//nolint:errcheck,gocyclo,gocognit,gosec,goconst // legacy file, nolint-only approach for diff stability
package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"

	"clawbench/internal/cardsettle"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/ws"
)

const maxChatBodySize = 10 << 20 // 10MB

// implicitSessionMu serializes every "this project has no visible session, so
// create one" decision: the recovery GET (resolveOrCreateProjectSession) and
// the post-removal backfill (backfillSessionAfterRemoval).
//
// Two ways to reach that decision at once were observed. Opening a project
// fires two recovery GETs at almost the same instant (the identity recovery in
// App.vue and the remounted chat panel's first loadHistory); and removing the
// LAST session makes the DELETE's own response and the session_removed
// broadcast both find an empty project. Both readers see "no sessions" before
// either INSERT lands, so each creates its own — two empty "New Session" rows
// where the user expects one. A single process-wide mutex is enough: it is only
// taken when a project has no visible sessions at all, and every write already
// funnels through the store's process-wide write lock.
var implicitSessionMu sync.Mutex

// createImplicitProjectSession inserts the project's first session, using the
// default agent visible in THAT project. Returns the new id and its backend.
//
// Don't pre-fill the agent's default model — leave it empty so the frontend
// falls back to global localStorage preference (cross-project).
func createImplicitProjectSession(r *http.Request, projectPath string) (sessionID, backend string, err error) {
	agentID := resolveDefaultAgentForProject(projectPath)
	agentBackend, _, _, agentOK := resolveAgentConfig(agentID)
	if !agentOK {
		return "", "", errNoAgentAvailable
	}
	createdID, err := service.CreateSession(projectPath, agentBackend, newUnnamedSessionTitle(r, projectPath), agentID, "", "default", "chat")
	if err != nil {
		return "", "", err
	}
	// Same first-session auto probe as POST /api/ai/sessions: a project whose
	// only session was just created implicitly would otherwise show empty
	// pickers too.
	maybeAutoProbeAgentState(model.GetAgent(agentID), projectPath)
	return createdID, agentBackend, nil
}

// errNoAgentAvailable is reported by createImplicitProjectSession when the
// project has no agent to open a session with. Callers turn it into
// "NoAgentsAvailable" (recovery GET) or a silent skip (post-removal backfill:
// the removal itself already succeeded and must not fail over this).
var errNoAgentAvailable = errors.New("no agent available")

// backfillSessionAfterRemoval keeps the "a project always has at least one
// session" invariant after a session is archived or destroyed.
//
// This is the single owner of "what takes over after the last session is
// removed". Before it existed the decision lived in the frontend, and THREE
// independent frontend paths made it (the DELETE response handler, the
// session_removed broadcast handler, and the 404 recovery), so removing the
// only session of a project produced two new ones. Clients now never create a
// replacement — they switch to the id reported here.
//
// Returns "" when the project still has a visible session (nothing to do), when
// no agent is available, or when the insert fails. A failure is only logged: the
// removal already happened, and the caller must not report it as failed. A
// client that got "" and finds nothing left simply calls POST
// /api/ai/sessions itself, which is idempotent from the user's point of view.
func backfillSessionAfterRemoval(r *http.Request, projectPath string) string {
	if projectPath == "" {
		// The session's owning project could not be resolved (already gone), so
		// there is no project to backfill.
		return ""
	}
	implicitSessionMu.Lock()
	defer implicitSessionMu.Unlock()
	if _, _, err := service.GetLatestSessionID(projectPath); err == nil {
		return ""
	} else if !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("post-removal backfill: failed to list sessions", "project", projectPath, "err", err)
		return ""
	}
	createdID, _, err := createImplicitProjectSession(r, projectPath)
	if err != nil {
		if !errors.Is(err, errNoAgentAvailable) {
			slog.Warn("post-removal backfill: failed to create a replacement session", "project", projectPath, "err", err)
		}
		return ""
	}
	slog.Info("post-removal backfill: created replacement session for emptied project",
		"project", projectPath, "session", createdID)
	return createdID
}

// resolveOrCreateProjectSession returns the project's most recently updated
// visible session, creating one (with the default agent for THIS project) when
// the project has none. Reports false after writing the error response itself.
func resolveOrCreateProjectSession(w http.ResponseWriter, r *http.Request, projectPath string) (sessionID, backend string, ok bool) {
	latestID, latestBackend, err := service.GetLatestSessionID(projectPath)
	if err == nil {
		return latestID, latestBackend, true
	}
	if !errors.Is(err, sql.ErrNoRows) {
		model.WriteError(w, model.Internal(fmt.Errorf("failed to find latest session")))
		return "", "", false
	}

	implicitSessionMu.Lock()
	defer implicitSessionMu.Unlock()
	// Re-check under the lock: a concurrent recovery request may have created
	// the session while this one waited.
	if id, be, retryErr := service.GetLatestSessionID(projectPath); retryErr == nil {
		return id, be, true
	} else if !errors.Is(retryErr, sql.ErrNoRows) {
		model.WriteError(w, model.Internal(fmt.Errorf("failed to find latest session")))
		return "", "", false
	}

	createdID, createdBackend, err := createImplicitProjectSession(r, projectPath)
	if err != nil {
		if errors.Is(err, errNoAgentAvailable) {
			writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "NoAgentsAvailable")
		} else {
			model.WriteError(w, model.Internal(fmt.Errorf("failed to create session")))
		}
		return "", "", false
	}
	return createdID, createdBackend, true
}

// AIChat handles GET (status/history) and POST (send message) for AI chat.
func AIChat(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	// GET: return full chat history + running status
	if r.Method == http.MethodGet {
		// Check if a specific session is requested
		requestedSessionID := r.URL.Query().Get("session_id")
		// include_archived=1 lets the read-only chat shell look at an ARCHIVED
		// conversation without restoring it first (same idea as the public
		// share page: archiving keeps every message). It never unlocks a write
		// — POST still goes through the strict ownership check.
		includeArchived := r.URL.Query().Get("include_archived") == "1"

		var sessionID string
		var sessionBackend string
		var cachedSessionInfo *service.SessionInfo // reused to avoid extra DB queries

		if requestedSessionID != "" {
			// Use the requested session — single query to get backend + project_path + metadata
			sessionID = requestedSessionID
			if includeArchived {
				cachedSessionInfo = service.GetSessionFullInfoAny(sessionID)
				// A soft-deleted row is gone for the user; delete is not an
				// archive and must stay unreadable.
				if cachedSessionInfo != nil && cachedSessionInfo.Deleted {
					cachedSessionInfo = nil
				}
			} else {
				cachedSessionInfo = service.GetSessionFullInfo(sessionID)
			}
			if cachedSessionInfo == nil {
				writeLocalizedErrorf(w, r, http.StatusNotFound, "SessionNotFound")
				return
			}
			sessionBackend = cachedSessionInfo.Backend
			// Verify the session belongs to the requesting project (ISS-180)
			if cachedSessionInfo.ProjectPath != projectPath {
				writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
				return
			}
		} else {
			// No specific session requested — use lightweight query to find the most recent session
			var resolved bool
			sessionID, sessionBackend, resolved = resolveOrCreateProjectSession(w, r, projectPath)
			if !resolved {
				return
			}
		}

		// Always update cookie with current session ID — EXCEPT for a hidden
		// workflow node session. Node-view history is fetched with the node
		// session's own id; writing it into the cookie would make every later
		// request that falls back to the cookie (send, mark-read, quote note)
		// address a hidden session instead of the run the user is viewing.
		//
		// An ARCHIVED session is skipped for the same reason: it is not in the
		// session list, so a later request that falls back to the cookie would
		// land on a row the user cannot see.
		archivedSession := cachedSessionInfo != nil && cachedSessionInfo.Archived
		if !service.IsWorkflowNodeSession(sessionID) && !archivedSession {
			setSessionID(w, r, sessionID)
		}

		// Note: loading message history must NOT mark the session as read.
		// Automatic reloads (WS reconnect refresh, completion-event refresh,
		// pagination) hit this GET and would otherwise clear the unread badge
		// before the user actually views the session — the Android floating
		// window then never shows an unread state for a background-finished
		// session. "Mark as read" is an explicit user action and goes through
		// POST /api/ai/chat/read (MarkChatRead).

		// Parse pagination params
		// Pagination cursor: before_id (integer message id).
		limit := 0
		beforeID := 0
		if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
			if l, err := strconv.Atoi(limitStr); err == nil && l > 0 {
				limit = l
			}
		}
		if bid := r.URL.Query().Get("before_id"); bid != "" {
			if id, err := strconv.Atoi(bid); err == nil && id > 0 {
				beforeID = id
			}
		}

		// If limit not specified, use config default
		if limit == 0 {
			limit = model.ChatInitialMessages
		}
		// Cap limit to prevent abuse
		if limit > 100 {
			limit = 100
		}

		totalCount := 0
		// 工作流运行会话是**跨会话聚合**的：一次节点执行 = 一条普通会话，它的
		// 消息写在节点会话自己身上，运行会话只放跨节点的东西（系统行、确认卡、
		// 运行级提问）。总览屏要看的是这一整轮发生过什么，所以这里合并读运行
		// 会话 + 该运行下所有节点会话（排序仍按 id，见 workflow_run_history.go）。
		var messages []model.ChatMessage
		var err error
		if service.IsWorkflowRunSessionWithHistory(sessionID) {
			messages, totalCount, err = service.GetWorkflowRunHistoryPaged(projectPath, sessionID, limit, beforeID)
		} else {
			messages, totalCount, err = service.GetChatHistoryPaged(projectPath, sessionBackend, sessionID, limit, beforeID)
		}
		if err == nil {
			// Answerable card blocks carry no state in storage; the settlement
			// table is the authority. Fill it into the response.
			// 聚合视图里每条消息来自不同会话，结算状态要按它自己那条会话查。
			if service.IsWorkflowRunSessionWithHistory(sessionID) {
				for _, sid := range service.WorkflowRunAggregateSessionIDs(sessionID) {
					messages = cardsettle.AnnotateCardStates(sid, messages)
				}
			} else {
				messages = cardsettle.AnnotateCardStates(sessionID, messages)
			}
		}
		// Use cached session info from earlier lookup, or fetch if not yet available
		// (e.g. when session was found via GetLatestSessionID or newly created).
		// This avoids an extra DB query for the common case of switching to an existing session.
		if cachedSessionInfo == nil {
			cachedSessionInfo = service.GetSessionFullInfo(sessionID)
		}
		var sessionTitle, sessionAgentID, sessionModelID, sessionTransport string
		var sessionAutoApprove bool
		var sessionInfoBackend string
		if cachedSessionInfo != nil {
			sessionTitle = cachedSessionInfo.Title
			sessionInfoBackend = cachedSessionInfo.Backend
			sessionAgentID = cachedSessionInfo.AgentID
			sessionModelID = cachedSessionInfo.Model
			sessionAutoApprove = cachedSessionInfo.AutoApprove
		}
		if sessionInfoBackend != "" {
			sessionBackend = sessionInfoBackend
		}
		// Session type drives the frontend's group-vs-single decision. It must NOT
		// be derived from the member roster: useGroupMembers clears the roster on
		// any fetch failure, which would make a group render as a single chat
		// (fork/rewind/model chrome reappearing). Empty for a session that no
		// longer exists.
		if a := model.GetAgent(sessionAgentID); a != nil {
			sessionTransport = a.DeriveTransport()
		}
		sessionType := service.GetSessionType(sessionID)
		// 只读壳要的归属信息：这条会话是哪条定时任务的哪一次执行（scheduled 会话
		// 与定时触发的工作流运行会话 workflow_cron 都不在会话列表里，用户是从任务
		// 详情点进来的，顶部条要能「返回任务」）。普通会话查不到就是 nil，响应里
		// 不带这几个键。
		var taskExec *service.TaskExecutionBySession
		if sessionType == "scheduled" || sessionType == "workflow_cron" {
			taskExec = service.FindTaskExecutionBySession(sessionID)
		}
		// Auto-cruise switch (both group and single chat): read from the
		// session's context_state so the frontend's toggle reflects the persisted
		// truth on load.
		sessionCruise := service.GetSessionCruise(sessionID)
		running := service.IsSessionRunning(sessionID) || service.IsWorkflowRunSessionRunning(sessionID)

		// Session-scoped capability snapshot (mode / thinking effort / models /
		// plan / usage / commands), shared with the member-context endpoint so
		// both surfaces resolve state the same way.
		st := sessionStateSnapshot(sessionID, sessionAgentID)
		modeState, thinkingEffortState, modelListState := st.Mode, st.Effort, st.ModelList
		configOptions := st.ConfigOptions
		planState, usageState := st.Plan, st.Usage
		commands, replayPending := st.Commands, st.ReplayPending
		teamState := st.Team
		// The row's model column is empty for a session created without one
		// (POST /api/ai/sessions, group member rows, workflow node sessions); the
		// turn runs the agent default, so that is what the response must name.
		if sessionModelID == "" {
			sessionModelID = st.TurnModel
		}

		// The queue is returned separately from messages: a queued message has no
		// chat_history row yet, so it cannot appear in `messages`. `queue` is the
		// authoritative snapshot the frontend queue panel rebuilds from.
		queue, queueErr := service.GetQueuedMessages(sessionID)
		if queueErr != nil {
			queue = []model.QueuedMessage{}
		}

		if err != nil {
			messages = []model.ChatMessage{}
		}
		resp := map[string]any{
			"messages": messages, "queue": queue, "running": running, "sessionId": sessionID,
			"sessionTitle": sessionTitle, jsonBackend: sessionBackend, jsonAgentID: sessionAgentID,
			"modelId": sessionModelID, jsonTransport: sessionTransport, "sessionType": sessionType,
			"archived": archivedSession, "autoApprove": sessionAutoApprove, "cruise": sessionCruise,
			"total": totalCount, "modeState": modeState, "thinkingEffortState": thinkingEffortState,
			"configOptions": configOptions, "commands": commands, "modelListState": modelListState,
			"planState": planState, "teamState": teamState, "usageState": usageState,
			"replayPending": replayPending,
		}
		if taskExec != nil {
			resp["taskId"] = taskExec.TaskID
			resp["taskName"] = taskExec.TaskName
			resp["executionId"] = taskExec.ExecutionID
			resp["taskExecutionAt"] = taskExec.CreatedAt
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	if r.Method != http.MethodPost {
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}

	// Get backend from session, not from global state
	sessionID := getSessionID(r)
	if sessionID == "" {
		// No session ID in query param or cookie — this should not happen
		// during normal operation. The frontend always tracks currentSessionId
		// and sends it explicitly. Auto-creating a new session here is dangerous
		// because it creates a "ghost" session that the frontend doesn't know about,
		// causing the user to appear to lose their conversation.
		// Return an error so the frontend can recover explicitly.
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}
	backendName := service.GetSessionBackend(sessionID)
	if backendName == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionBackendNotFound")
		return
	}

	// Verify the session belongs to the requesting project (ISS-180)
	// For POST, sessionID is always from a DB-backed session (auto-created above or from cookie),
	// so an empty sessionProject means the session doesn't exist — will fail at backendName check.
	// Support sending to an external project's session: the frontend passes ?project_path=
	// (the session's owning project), which overrides the cookie project for ownership
	// verification. Only an exact match with the session's own project is accepted, so
	// this cannot be used to bypass access control.
	if qp := service.NormalizeProjectPath(r.URL.Query().Get("project_path")); qp != "" {
		if sp := service.GetSessionProjectPath(sessionID); sp != "" && sp == qp {
			// The session belongs to the requested project. Switch the working
			// project to the session's owner so every subsequent write (user
			// message insert, queued insert, the AI goroutine's streaming
			// placeholder and drain-loop messages) persists under the session's
			// project_path — NOT the current cookie project. Without this,
			// replying from the completion popover while the user has switched
			// to another project orphans the reply under the cookie project,
			// making it invisible when the user returns to the session.
			projectPath = qp
		} else {
			writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
			return
		}
	} else if !requireSessionOwnership(w, r, sessionID, projectPath) {
		return
	}

	// A workflow run session takes no direct chat messages: its timeline is
	// written by the workflow engine (node outputs / cards), and answers to an
	// ask card go through POST /api/workflow-runs/{id}/answer. A plain message
	// here would start a turn on the run row, which has no agent of its own.
	if rejectWorkflowRunSession(w, r, sessionID) {
		return
	}

	// Decode request body BEFORE the running check so we can enqueue when busy
	var req struct {
		Message        string            `json:"message"`
		QueueID        string            `json:"queueId"`
		FilePaths      []string          `json:"filePaths"`
		Files          []model.FileEntry `json:"files"`
		AgentID        string            `json:"agentId"`
		ModelID        string            `json:"modelId"`
		ThinkingEffort string            `json:"thinkingEffort"`
		ModeID         string            `json:"modeId"`
		ClientID       string            `json:"clientId"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxChatBodySize)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}

	// Allow empty message if files are provided
	if req.Message == "" && len(req.Files) == 0 && len(req.FilePaths) == 0 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MessageOrFilesRequired")
		return
	}

	// Validate file paths
	allFilePaths := req.FilePaths

	basePath, _ := filepath.Abs(projectPath)
	// Always use project root as workDir for CLI backends. Using filepath.Dir(attachment)
	// breaks --resume because Claude/Codebuddy CLI looks up session files by cwd — a different
	// cwd means it can't find the existing session, producing "No conversation found" errors.
	fileDir := basePath

	// Validate all attached file paths. A path may arrive project-relative (a
	// fresh attach) or absolute (anything re-sending a persisted attachment —
	// see resolveAttachmentPath); both are contained-checked before use.
	validatedFilePaths := make([]string, 0, len(allFilePaths))
	validatedDirPaths := make([]string, 0, len(allFilePaths))
	for _, fp := range allFilePaths {
		fAbsPath, ok := resolveAttachmentPath(w, r, basePath, fp)
		if !ok {
			return
		}
		info, statErr := os.Stat(fAbsPath)
		// A path inside an archive has no stat entry: take the entry's kind
		// from the archive listing so attaching one still works.
		kind := attachmentKind(virtualScope(basePath, fp), fAbsPath, infoIfNoErr(info, statErr))
		if kind == kindNone {
			writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFound", map[string]any{i18nParamPath: fp})
			return
		}
		if kind == entryTypeDir {
			validatedDirPaths = append(validatedDirPaths, fAbsPath)
		} else {
			validatedFilePaths = append(validatedFilePaths, fAbsPath)
		}
	}

	// Validate file entries are within project and determine isDir via os.Stat.
	// URL entries carry an external address, not a local path: they are passed
	// through untouched and never resolved against the filesystem. Quote
	// entries carry text, not a path, and are likewise never resolved.
	validatedFileEntries := make([]model.FileEntry, 0, len(req.Files))
	for _, fEntry := range req.Files {
		if fEntry.IsItem() {
			entry, ok := validatedItemEntry(w, r, basePath, fEntry)
			if !ok {
				return
			}
			validatedFileEntries = append(validatedFileEntries, entry)
			continue
		}
		if fEntry.IsQuote() {
			validatedFileEntries = append(validatedFileEntries, validatedQuoteEntry(fEntry))
			continue
		}
		if fEntry.IsURL() {
			entry, ok := validatedURLEntry(w, r, fEntry)
			if !ok {
				return
			}
			validatedFileEntries = append(validatedFileEntries, entry)
			continue
		}
		fAbsPath, ok := resolveAttachmentPath(w, r, basePath, fEntry.Path)
		if !ok {
			return
		}
		info, statErr := os.Stat(fAbsPath)
		kind := attachmentKind(virtualScope(basePath, fEntry.Path), fAbsPath, infoIfNoErr(info, statErr))
		if kind == kindNone {
			writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFound", map[string]any{i18nParamPath: fEntry.Path})
			return
		}
		validatedFileEntries = append(validatedFileEntries, model.FileEntry{
			Path:      fAbsPath,
			IsDir:     kind == entryTypeDir,
			StartLine: fEntry.StartLine,
			EndLine:   fEntry.EndLine,
		})
	}

	// Derive file/dir/link buckets from validatedFileEntries for prompt
	// prefixing, excluding entries already covered by filePaths
	// (cross-deduplication).
	filePathsSet := make(map[string]struct{}, len(validatedFilePaths)+len(validatedDirPaths))
	for _, p := range append(validatedFilePaths, validatedDirPaths...) {
		filePathsSet[p] = struct{}{}
	}

	attachmentParts := model.ClassifyAttachments(validatedFileEntries, filePathsSet)

	prompt := req.Message
	// Slash commands (e.g. /reload-plugins, /compact) must be sent as-is to ACP
	// agents — they detect commands by the leading "/" prefix. Prepending file
	// paths or system instructions would break command detection.
	isSlashCmd := ai.IsACPSlashCommand(req.Message)
	if !isSlashCmd {
		prompt = model.ApplyAttachmentPrefixes(prompt, validatedFilePaths, validatedDirPaths, attachmentParts)
	}

	// User-message injection: the explicit "#skill" reference, detected on raw
	// req.Message and prepended after the file path prefixes so the AI sees
	// both. A message with no resolvable skill is returned unchanged, read here
	// as "no injection".
	injected := processSkillCommand(req.Message, projectPath, agentReadsSkillsByTool(req.AgentID))
	if injected != req.Message {
		prompt = injected + "\n\n" + prompt
	}

	// The user asking for /compact is itself a compaction signal: the agent
	// rewrites the context, so the system prompt must be re-injected on the turn
	// AFTER this one (this turn is the command, not a model call). Flagging here
	// rather than waiting for the agent's own report also covers agents that do
	// not announce the compaction on the wire.
	//
	// GROUP SESSIONS ARE EXCLUDED. A group's /compact is NOT implemented: the
	// orchestrator has no compact handling, so the text is persisted on the
	// timeline and injected to members as ordinary user speech — nothing is
	// compacted. Flagging the group row here therefore set a flag with no
	// consumer that could ever clear it: a group row never runs a turn, and the
	// only reader of `compacted` (BuildChatRequest → ConsumeSessionCompacted)
	// is reached with MEMBER row ids, never the group id. The column would stay
	// 1 forever, silently claiming the group was compacted.
	if ai.IsCompactCommand(req.Message) && !service.IsGroupSession(sessionID) {
		service.MarkSessionCompacted(sessionID)
	}

	// allFiles uses validated entries (with resolved absolute paths and isDir from os.Stat)
	allFiles := validatedFileEntries

	// Determine if the user message carries file attachments for conditional prompt injection
	hasAttachments := len(req.FilePaths) > 0 || len(req.Files) > 0

	// Resolve agent config early (needed for both enqueue and execution paths).
	// Shared resolution: explicit pick → session's agent → default.
	//
	// An EXPLICIT pick is re-gated here: sending is "run a turn with this agent",
	// so the same `disabled` / project-scope rules that gate every creation entry
	// must apply. Without this, both switches were pure UI filters — a disabled
	// agent still ran, and a project-scoped agent ran from another project's
	// session. An empty agentId keeps the session's own agent (validated at
	// creation; re-checking would break sessions whose agent was scoped later).
	if msgKey := explicitAgentRejection(req.AgentID, projectPath); msgKey != "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, msgKey)
		return
	}
	effectiveAgentID := service.ResolveAgentID(sessionID, req.AgentID)

	// Persist user's model selection to session so that subsequent GET requests
	// return the correct modelId. This ensures the frontend can restore the
	// user's choice after stream completion instead of resetting to agent default.
	//
	// A model CHANGE also re-binds the session's thinking effort, exactly like
	// the PATCH paths do (session_settings.go / chat_session.go): the levels are
	// PER MODEL, so the previous model's pick must not survive — OpenCode rejects
	// a level the new model does not offer ("effort not found"), and the session
	// would keep reporting a level the agent never accepted. This send path used
	// to only UPDATE the column, so a model change made by sending a message left
	// the old pick in place.
	//
	// Only on an actual change: the client sends the CURRENT chip value on every
	// send, and re-deriving the effort for an unchanged model would overwrite the
	// user's explicit pick with the agent default. "Current" is the resolved
	// model (the column, else the agent default), the same key the effort pick
	// was stored under.
	if req.ModelID != "" {
		previousModel := currentEffortModelKey(sessionID)
		service.UpdateSessionModel(sessionID, req.ModelID)
		if previousModel != req.ModelID {
			switchSessionEffortToModel(sessionID, req.ModelID, false)
		}
	}

	// Persist the mode the turn is ABOUT to run with, for the same reason.
	//
	// Mode has no column of its own — it lives only in context_state (see
	// applySessionOverrides) — and the PATCH the picker fires is best-effort on
	// the client. When that PATCH did not land, this request is the only place
	// the choice can be recorded, and NOT recording it is what made a run
	// silently fall back: turn 1 runs req.ModeID (explicit override), while
	// every later turn of the same run — auto-cruise confirmation rounds,
	// queued messages, the drain loop — rebuilds the request with an empty
	// override and inherits context_state, which still holds the previous mode.
	// The agent then re-reports its own default and the chip follows it.
	//
	// Unlike thinkingEffort, this does not launder an agent default into a user
	// pick: mode has no userPicked distinction, and a mode_update from the agent
	// is already persisted the same way (buildContextStatePatch).
	if req.ModeID != "" {
		persistContextStateModeChange(sessionID, req.ModeID)
	}

	// NOTE: `thinkingEffort` on the send is deliberately NOT treated as a user
	// pick (issue #552).
	//
	// The frontend sends the CURRENT chip value on every direct send, and that
	// value is legitimately the agent's own per-model default when the user has
	// configured nothing (see reconcileThinkingEffort). Persisting it here would
	// launder the agent's "low" into a user pick — re-creating the exact bug —
	// and would freeze the global default the moment a message was sent. The
	// explicit pick is recorded by the PATCH the picker fires when the user
	// actually clicks a level; this request only applies it to the turn.

	// Sync auto-approve mode from DB to ACPConn on prompt
	if conn := ai.GetACPConnManager().GetConn(sessionID); conn != nil {
		conn.SetAutoApprove(service.GetSessionAutoApprove(sessionID))
	}

	// Prevent concurrent sessions for the same session ID
	runCtx, claimed := service.TryClaimSessionRun(sessionID)

	// A group member compaction drives that member's ACP connection directly
	// (POST /api/group/member-compact). If a group turn started now, the member
	// would get a SECOND prompt on the same ACP session: the agent answers
	// "Session is busy" (the user's message fails with an error bubble),
	// RegisterSession overwrites the compaction's stream channel (its events are
	// silently dropped), and promptCancel is overwritten too, leaving one prompt
	// uncancellable. So treat "a member is compacting" exactly like "a group turn
	// is running": give the claim back and let the enqueue block below hold the
	// message until the compaction finishes (it wakes the queue on completion).
	if claimed && service.IsGroupSession(sessionID) && service.GroupHasCompactingMember(sessionID) {
		service.SetSessionRunning(sessionID, false, true)
		claimed = false
	}

	// Group-chat delegation (decisions #45/#46/#58/#72): a message to a group is
	// driven by the group orchestrator (host routes, members speak), NOT a
	// single-agent turn. It is handled AFTER the claim so a message arriving
	// while a group turn runs takes the ordinary enqueue path below — exactly
	// like single chat — and the running group drain loop picks it up. Two
	// concurrent group orchestrators on one timeline would interleave member
	// turns, so queueing is the only safe behavior.
	//
	// Attachments are supported (decision #65): persisted on the user row and
	// rendered into each member's injected context, not into the content.
	if service.IsGroupSession(sessionID) {
		if claimed {
			// Idle: this request owns the run. Materialize the first message
			// into the timeline, then drain the queue with the group runner.
			msgID, saveErr := service.AddChatMessage(projectPath, backendName, sessionID, "user", req.Message, allFiles, false, T(r, "FileMessage"))
			if saveErr != nil {
				service.FinishSessionRun(sessionID)
				model.WriteError(w, model.Internal(fmt.Errorf("failed to save message")))
				return
			}
			ws.EmitToSession(sessionID, ai.StreamEvent{
				Type: "user_message",
				UserMessage: &ai.UserMessageData{
					MessageID:      msgID,
					Content:        req.Message,
					Files:          allFiles,
					SenderClientID: req.ClientID,
					QueueID:        req.QueueID,
				},
			})
			go func() {
				// The drain loop writes to the DB between member turns and holds
				// its runner until the loop ends, so it is one session-run
				// goroutine of its own.
				sessionRunDone := service.BeginSessionRunActivity()
				defer sessionRunDone()

				defer service.FinishClaimedSessionRun(runCtx, sessionID)
				service.RunGroupDrainLoop(runCtx, sessionID, projectPath, msgID, req.Message, allFiles)
			}()
			// Return msgId like the single-agent idle path does. The frontend
			// adopts it for its optimistic user bubble so the bubble sorts by DB
			// id in place; without it the bubble stays transient (after every
			// DB-backed message) while the self-echo renders the row in place —
			// the reported "message appears twice, one stuck at the bottom until
			// a session switch rebuilds the array".
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "sessionId": sessionID, "group": true, "msgId": msgID})
			return
		}
		// Busy: fall through to the shared enqueue block below (identical to
		// single chat), so the running group drain loop claims it.
	}

	if !claimed {
		// Session already running — enqueue the message. The running drain loop
		// claims and materializes it.
		//
		// Deliberately NOT auto-injecting into the running turn here: joining
		// the current reply is an explicit choice the user makes on the queued
		// entry (POST /api/ai/queue/inject). Sending always queues, so the
		// behavior is identical for every backend and the message is visible
		// (and actionable) in the queue instead of silently disappearing into
		// the reply being written.
		//
		// The row is inserted here, AFTER the claim above. That order matters:
		// the claim marks the live runner as having pending work, and a runner
		// about to exit consumes that mark on its next retire check. Inserting
		// afterwards would leave the mark consumed with the row not yet visible,
		// and the runner would exit before it could claim — stranding the
		// message until the reaper's next pass. A row that is already visible
		// when the runner re-checks cannot be missed.
		// Mint the queue id before inserting so the queue_added broadcast below
		// carries the same id the row stores — the later queue_drain/queue_inject
		// events carry the stored id, so broadcasting the client's empty value
		// would leave clients holding an entry they can never match.
		effectiveQueueID := req.QueueID
		if effectiveQueueID == "" {
			effectiveQueueID = service.NewQueueID()
		}
		if _, err := service.AddQueuedMessage(projectPath, backendName, sessionID, req.Message, allFiles, effectiveQueueID, T(r, "FileMessage")); err != nil {
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "EnqueueFailed")
			return
		}
		// Re-mark the runner as having pending work. The claim above already set
		// this, but a retire pass may have consumed the mark between the claim
		// and the insert above; re-marking now that the row exists makes the
		// guarantee unconditional rather than depending on timing.
		//
		// EXCEPT while a group member is compacting: the claim was deliberately
		// released above (see the compaction gate), so there is no runner to
		// wake — and starting one would re-create exactly the concurrent-prompt
		// defect the gate exists to prevent. The compaction wakes the queue
		// itself when it finishes (wakeQueuedAfterCompaction).
		if !service.IsGroupSession(sessionID) || !service.GroupHasCompactingMember(sessionID) {
			service.WakeSessionRunner(sessionID)
		}

		// Announce the queued message so other devices render it in the queue
		// panel. SenderClientID lets the sending device skip its own echo.
		ws.EmitToSession(sessionID, ai.StreamEvent{
			Type: "queue_added",
			QueueAdded: &ai.QueueAddedData{
				QueueID:        effectiveQueueID,
				Text:           req.Message,
				Files:          allFiles,
				SenderClientID: req.ClientID,
			},
		})

		writeJSON(w, http.StatusOK, map[string]any{
			"running": true,
			"queued":  true,
		})
		return
	}

	msgID, err := service.AddChatMessage(projectPath, backendName, sessionID, "user", req.Message, allFiles, false, T(r, "FileMessage"))
	if err != nil {
		service.SetSessionRunning(sessionID, false, true) // skipEvent: session never actually started
		model.WriteError(w, model.Internal(fmt.Errorf("failed to save message")))
		return
	}
	// Emit user_message to other session subscribers for cross-device sync.
	// SenderClientID allows the sending device to skip its own echo; QueueID is
	// the frontend-generated id so the sender can adopt this message's DB id
	// from MessageID (its optimistic bubble carries the same id).
	ws.EmitToSession(sessionID, ai.StreamEvent{
		Type: "user_message",
		UserMessage: &ai.UserMessageData{
			MessageID:      msgID,
			Content:        req.Message,
			Files:          allFiles,
			SenderClientID: req.ClientID,
			QueueID:        req.QueueID,
		},
	})

	writeJSON(w, http.StatusOK, map[string]any{"started": true, "sessionId": sessionID, "msgId": msgID})

	// The context came from the claim, so it is both the one the runner owns and
	// the one CancelSession will cancel. It is captured at claim time on purpose:
	// a lookup here could find nothing if a cancel landed in between, and by now
	// the user message has already been persisted with queued=0 — the reaper only
	// scans queued rows, so a message skipped here would be lost outright.
	ctx := runCtx

	slog.Info("about to start ai goroutine", slog.String("project", projectPath))

	go func() {
		// Counted for the whole goroutine, before the panic net: this body reads
		// the DB (history, attachments, the request builder) before it ever
		// calls service.RunTurn, and the drain loop at the end keeps writing
		// after the last turn returns. See service.BeginSessionRunActivity.
		sessionRunDone := service.BeginSessionRunActivity()
		defer sessionRunDone()

		defer func() {
			if r := recover(); r != nil {
				slog.Error(
					"AI goroutine panicked",
					slog.String("session", sessionID),
					slog.Any("panic", r),
					slog.String("stack", string(debug.Stack())),
				)
				// Retire the runner and cancel its context in one step, so the
				// session cannot be left running with nothing to cancel it.
				service.FinishSessionRun(sessionID)
				// The run ended here (the panic unwound the drain loop before any of
				// its terminal exits), so auto-cruise must not stay armed.
				service.DisarmCruiseOnRunEnd(sessionID)
				// Emit error event to WS clients
				ws.EmitToSession(sessionID, ai.StreamEvent{Type: "error", Error: "AI internal error, please retry", Reason: ai.ReasonPanic})
				// Push cancelled notification — panic is a terminal state
				service.EmitSessionPushNotification(sessionID, "cancelled")
				// Persist error to database
				errMsg := "AI internal error, please retry"
				errContent, _ := json.Marshal(map[string]any{"blocks": []any{map[string]string{"type": "error", liveNoteTextKey: errMsg, "reason": ai.ReasonPanic}}})
				service.FinalizeStreamingMessage(projectPath, backendName, sessionID, string(errContent))
			}
		}()
		slog.Info("ai goroutine started", slog.String("project", projectPath))
		// Single cleanup: removes the runner and cancels its context. Replaces the
		// previous three separate defers (clear flag / cancel / unregister) whose
		// execution order was load-bearing and left a window where the session was
		// still "running" with no cancel func registered.
		defer service.FinishClaimedSessionRun(runCtx, sessionID)
		// Mark session as not-running BEFORE sending terminal WS event.
		// Without this, a race exists: the "done" event reaches the client,
		// which calls loadHistory(), but the deferred SetSessionRunning(false)
		// hasn't run yet, so the API returns running=true and the frontend
		// reconnects WS in a loop — leaving the stop button stuck.
		// By setting running=false first, loadHistory() always sees the
		// correct terminal state.
		markDoneAndSendFinal := func(event ai.StreamEvent) {
			defer service.ConcludeSessionRun(runCtx, sessionID)() // no event — we emit directly
			// Emit terminal event to WS clients via StreamHub
			ws.EmitToSession(sessionID, event)
			// DingTalk/Feishu push — EmitSessionEvent is skipped above, so push
			// must be triggered here for normal completion.
			// Skip for cancelled: CancelSession already calls EmitSessionEvent("cancelled")
			// which handles push. Skip for error: no meaningful push content.
			if event.Type == "done" {
				// Only the first terminal state may push + broadcast "completed".
				// If a concurrent CancelSession already claimed the terminal guard
				// (broadcasting "cancelled"), EmitSessionPushNotification returns
				// false and we must NOT also broadcast "completed" — otherwise
				// clients see cancelled followed by a contradictory completed
				// (ISS-247 reverse race).
				if !service.EmitSessionPushNotification(sessionID, "completed") {
					return
				}
				// Broadcast the terminal status to ALL clients (not just the
				// session's StreamHub subscribers). Clients that missed the
				// stream-level "done" (WS blip, another device, scheduled run)
				// rely on this to clear the session's running flag.
				service.EmitSessionEventWSOnly(sessionID, "completed", false)
			}
		}
		// Mark ACP connection as idle when the session goroutine exits.
		// Previously this used CloseConn, which caused a race: the goroutine
		// sets session-running=false, then a new request starts and reuses the
		// connection, but the deferred CloseConn still fires and kills the
		// process mid-prompt. MarkIdle is safe because idleSweep will close
		// the connection after the idle timeout only if no new request has
		// claimed it.
		defer func() {
			if agent := model.GetAgent(effectiveAgentID); agent != nil && agent.SupportsACP() {
				slog.Info("acp: marking connection idle for completed session", "session_id", sessionID, "agent_id", effectiveAgentID)
				ai.GetACPConnManager().MarkIdle(sessionID)
			}
		}()

		// Build the first chat request.
		var firstOpts []service.ChatRequestOption
		// The current message is already persisted (msgID above), so the
		// self-hosted backend's replayed history must stop just before it —
		// otherwise the prompt reaches the model twice.
		firstOpts = append(firstOpts, service.WithCurrentMessageID(msgID))
		// The attachments of THIS message: the built-in backend needs them to
		// point the model at an attached picture, and the prompt only names it.
		if turnFiles := turnFilesForModel(allFiles, validatedFilePaths); len(turnFiles) > 0 {
			firstOpts = append(firstOpts, service.WithTurnFiles(turnFiles))
		}
		firstChatReq := buildChatRequest(prompt, sessionID, projectPath, backendName, effectiveAgentID, req.ModelID, req.ThinkingEffort, req.ModeID, fileDir, hasAttachments, firstOpts...)

		// Execute first message
		result := executeStreamRun(ctx, r, projectPath, sessionID, backendName, effectiveAgentID, firstChatReq, fileDir)

		// Drain loop: keep executing queued messages after normal completion
		service.RunDrainLoop(service.DrainConfig{
			SessionID:   sessionID,
			ProjectPath: projectPath,
			BackendName: backendName,
			ExecuteRunWithMessage: func(msgID int64, row service.QueuedRow) service.DrainResult {
				qMsg := row.ToModel()
				nextChatReq, buildErr := buildChatRequestFromQueue(qMsg, msgID, sessionID, projectPath, backendName, effectiveAgentID, fileDir)
				if buildErr != nil {
					return service.DrainResult{Err: buildErr.Error()}
				}
				nextChatReq.AwaitBackground = row.ExecutionID > 0
				nextResult := executeStreamRun(ctx, r, projectPath, sessionID, backendName, effectiveAgentID, nextChatReq, fileDir)
				return service.DrainResult{
					CancelReason:   nextResult.cancelReason,
					Err:            nextResult.err,
					Empty:          nextResult.empty,
					AbnormalReason: nextResult.abnormalReason,
					MsgID:          nextResult.msgID,
					GoalSatisfied:  nextResult.goalSatisfied,
				}
			},
			// Resume an abnormally terminated turn by sending a localized
			// "continue" and running one more turn. The prompt/queueID come from
			// the shared runner; the request is built here because the handler
			// owns the agent/model overrides.
			AutoContinue: service.NewAutoContinueRunner(service.AutoContinueRunnerConfig{
				Ctx:         ctx,
				SessionID:   sessionID,
				ProjectPath: projectPath,
				RunTurn: func(prompt string) service.DrainResult {
					// The continue prompt is persisted by the turn runner, which
					// makes it the newest row — bound the replayed history there
					// so the built-in backend does not see it twice.
					retryOpts := []service.ChatRequestOption{service.WithCurrentMessageID(service.LastChatMessageID(sessionID))}
					retryChatReq := buildChatRequest(prompt, sessionID, projectPath, backendName, effectiveAgentID, req.ModelID, req.ThinkingEffort, req.ModeID, fileDir, false, retryOpts...)
					retryResult := executeStreamRun(ctx, r, projectPath, sessionID, backendName, effectiveAgentID, retryChatReq, fileDir)
					return service.DrainResult{
						CancelReason:   retryResult.cancelReason,
						Err:            retryResult.err,
						Empty:          retryResult.empty,
						AbnormalReason: retryResult.abnormalReason,
						MsgID:          retryResult.msgID,
					}
				},
			}),
			// Single-chat auto-cruise: after a clean turn, keep the AI working
			// through confirmation rounds until it declares the goal met (see
			// service/cruise.go). Nil here would mean "never cruise"; the
			// runner itself checks the session's switch.
			CruiseContinue: service.NewCruiseRunner(service.CruiseRunnerConfig{
				Ctx:         ctx,
				SessionID:   sessionID,
				ProjectPath: projectPath,
				BackendName: backendName,
				RunTurn: func(prompt string) service.DrainResult {
					// Same bound as auto-continue: the confirmation prompt is
					// persisted by the runner before the request is built.
					confirmOpts := []service.ChatRequestOption{service.WithCurrentMessageID(service.LastChatMessageID(sessionID))}
					confirmReq := buildChatRequest(prompt, sessionID, projectPath, backendName, effectiveAgentID, req.ModelID, req.ThinkingEffort, req.ModeID, fileDir, false, confirmOpts...)
					confirmResult := executeStreamRun(ctx, r, projectPath, sessionID, backendName, effectiveAgentID, confirmReq, fileDir)
					return service.DrainResult{
						CancelReason: confirmResult.cancelReason,
						Err:          confirmResult.err,
						Empty:        confirmResult.empty,
						// A confirmation round can fail too (quota exhausted
						// mid-cruise). Without this the loop sees a clean finish
						// and keeps starting rounds against an account that
						// cannot answer, up to the speech cap.
						AbnormalReason: confirmResult.abnormalReason,
						MsgID:          confirmResult.msgID,
						GoalSatisfied:  confirmResult.goalSatisfied,
					}
				},
			}),
			// An intermediate answer in a multi-message drain is its own
			// completed turn: notify now rather than waiting for the whole
			// queue (see DrainConfig.OnTurnAnswered).
			OnTurnAnswered: func() {
				service.EmitTurnAnsweredNotification(sessionID)
			},
			MarkDoneAndSendFinal: markDoneAndSendFinal,
		}, service.DrainResult{
			CancelReason:   result.cancelReason,
			Err:            result.err,
			Empty:          result.empty,
			AbnormalReason: result.abnormalReason,
			MsgID:          result.msgID,
			// Deliberately NOT carrying the first turn's GoalSatisfied: the
			// strict rule is that only a CONFIRMATION round ends the run, so a
			// tag in the user's own turn must not stop it (see cruise.go).
		})
	}()
}

// sessionState holds the session-scoped capability state that both the chat
// history response and the group member-context endpoint return.
type sessionState struct {
	Mode          any
	Effort        any
	ConfigOptions any
	ModelList     any
	Plan          any
	Usage         any
	Team          any
	Commands      []ai.AvailableCommandInfo
	ReplayPending bool
	// TurnModel is the model the session's NEXT turn will run (the resolved
	// value: stored column, else the agent default). Empty when the turn leaves
	// the choice to the agent — an ACP agent that has not reported its models
	// yet. Callers put it in the response's `modelId`, which is what the info
	// bar and the settings drawer name as "current".
	TurnModel string
}

// isBuiltinAgent reports whether an agent runs on the in-process backend.
//
// It has no ACP connection, but that is not a reason to hide the options this
// build defines itself.
func isBuiltinAgent(agentID string) bool {
	a := model.GetAgent(agentID)
	return a != nil && a.BuiltinBackend
}

// sessionStateSnapshot resolves a session's cached ACP state, falling back to
// the agent-level registry and then to the persisted context_state.
//
// Shared by GET /api/ai/chat and GET /api/group/member-context: a group member
// row is a session too, and its settings drawer needs exactly this state. Two
// copies would drift — one would learn about a new fallback source and the
// other would keep showing a stale mode.
func sessionStateSnapshot(sessionID, sessionAgentID string) sessionState {
	var st sessionState
	if sessionID == "" {
		return st
	}
	// No transport gate here: the cached snapshot is keyed by SESSION, so only
	// a session that actually ran over ACP has one to read. The in-process
	// agent has no connection but still falls through to the agent-level
	// registry, where this build publishes its static mode/thinking options.
	// Bailing out on "not an ACP agent" would also blank a session whose agent
	// row is missing or has lost its command, even though its context_state
	// still holds the last real selection.
	if s := ai.GetACPConnManager().GetCachedStateByClawbenchSID(sessionID); s.Mode != nil || s.Effort != nil || s.ConfigOptions != nil || len(s.Commands) > 0 || s.ModelList != nil || s.Plan != nil || s.Usage != nil || s.Team != nil || s.ReplayPending {
		st.Mode = s.Mode
		st.Effort = s.Effort
		// Assigned even when empty: a non-nil empty list means "the agent used
		// to offer an option and no longer does", which the drawer must act on.
		st.ConfigOptions = s.ConfigOptions
		st.Commands = s.Commands
		st.ModelList = s.ModelList
		st.Plan = s.Plan
		st.Usage = s.Usage
		st.Team = s.Team
		st.ReplayPending = s.ReplayPending
	} else if sessionAgentID != "" {
		// No session-level mapping yet (new session, never sent a message).
		// Fall back to agent-level registry so mode/thinking/command chips
		// appear immediately without requiring the first message.
		// Note: Usage is NOT restored from agent-level registry — it is
		// per-session and using the agent-level cache would show another
		// session's context usage. It is resolved from DB fallback below.
		reg := ai.GetAgentCapabilityRegistry()
		agentCap := reg.Get(sessionAgentID)
		if agentCap != nil && agentCap.HasData() {
			if ms := reg.GetModeState(sessionAgentID, ""); ms != nil {
				st.Mode = ms
			}
			// Levels are per MODEL (issue #637): use the model this session
			// will run, not whichever model last refreshed the agent-level
			// list. The session row survives a restart, so this is also what
			// makes the drawer correct before the first message after a restart.
			//
			// A session created without a model (and every group-member row)
			// stores "", which would find nothing — resolve the agent's default,
			// the model its first turn will actually run. Same rule as
			// sessionOffersThinkingEffort.
			effortModel := service.GetSessionModelAny(sessionID)
			if effortModel == "" {
				if a := model.GetAgent(sessionAgentID); a != nil {
					effortModel = a.DefaultModelID()
				}
			}
			if es := reg.GetThinkingEffortStateForModel(sessionAgentID, effortModel, ""); es != nil {
				st.Effort = es
			}
			if cmds := reg.GetCommands(sessionAgentID); len(cmds) > 0 {
				st.Commands = cmds
			}
			if ml := reg.GetModelListState(sessionAgentID, ""); ml != nil {
				st.ModelList = ml
			}
			// Generic agent options are per MODEL (issue #746), so they are
			// resolved against the model this session will run — the same rule
			// the effort list above follows. Without this a new session had no
			// list until its first message created an ACP session.
			if extras := reg.GetExtraConfigOptions(sessionAgentID, effortModel); len(extras) > 0 {
				// The registry knows the options, not the value: overlay the
				// per-model default this agent remembers so the drawer opens on
				// what the next turn will actually run.
				var picks map[string]string
				if a := model.GetAgent(sessionAgentID); a != nil {
					picks = a.ConfigOptionsForModel(effortModel)
				}
				st.ConfigOptions = applyConfigOptionPicks(extras, picks)
			}
		}
	}

	// Ship the same shape as GET /api/agents: the raw ACP list plus the
	// CLI list and the resolved list. Without this the client would have
	// to merge the two itself, and a consumer that only has the ACP half
	// (modelListState.models) would drop the CLI models.
	if ml, ok := st.ModelList.(*ai.ModelListState); ok && ml != nil && sessionAgentID != "" {
		if enriched := ai.EnrichModelList(sessionAgentID, ml); enriched != nil {
			st.ModelList = enriched
		}
	}

	// DB fallback: if any state is still nil after in-memory lookups,
	// try to restore from persisted context_state (survives server restart).
	//
	// Thinking effort is restored ONLY when the user picked it. The same
	// context_state entry also receives the value the AGENT reports for
	// itself (its per-model default, "low" for most OpenCode models);
	// presenting that as the session's current effort is what made new
	// sessions look stuck on low (issue #552). Dropping it here lets the
	// client fall back to the per-model / global default, which is what
	// the next turn will actually use.
	//
	// Mode needs the "has no selection" test, not just nil: GetCachedStateBy
	// ClawbenchSID builds Mode from the agent-level list whenever the registry
	// knows the options, so Mode is non-nil with an EMPTY currentModeId on a
	// connection whose session-level mode was never set (a fresh conn, or one
	// seeded before the mode was persisted). Treating that as "already known"
	// skipped the fallback and left the chip blank until the next send, even
	// though context_state held the choice.
	// The built-in agent always consults context_state: its registry answer
	// carries a derived default selection, which would otherwise look like a
	// real per-session choice and mask the one the user persisted.
	ctxState := service.GetContextStateAny(sessionID)
	if st.Mode == nil || modeStateHasNoSelection(st.Mode) || st.Effort == nil || st.Usage == nil ||
		st.ConfigOptions != nil || isBuiltinAgent(sessionAgentID) {
		if ctxState != nil {
			// The per-session record wins over the agent-level registry for the
			// parts it covers. The registry is keyed by AGENT and shared by every
			// session of that agent, so it knows which options exist but not
			// which one this session is on; preferring it left the drawer with a
			// list and no selection even though the session had one persisted.
			//
			// A stored mode with no currentModeId is no better than what we
			// already have, so it only replaces an ABSENT mode — otherwise the
			// fallback could turn a populated list into an empty selection.
			if ctxState.Mode != nil && (ctxState.Mode.CurrentModeID != "" || st.Mode == nil) {
				merged := *ctxState.Mode
				// The persisted patch carries only the selection. Keep the
				// option list resolved above when it has none: the built-in
				// agent's modes never arrive as ACP events, so replacing the
				// list with the stored (empty) one would leave the drawer with
				// a selection and nothing to select from.
				if len(merged.AvailableModes) == 0 {
					if prev, ok := st.Mode.(*ai.ModeState); ok && prev != nil {
						for _, m := range prev.AvailableModes {
							merged.AvailableModes = append(merged.AvailableModes, service.ModeDef{ID: m.ID, Name: m.Name, Level: m.Level})
						}
					}
				}
				// A stored list written before the level tables existed carries
				// no level, so the drawer would name those modes by the agent's
				// own label. Re-derive it in place: the level is a property of
				// the code, not of the stored row, and this is the list the
				// client actually receives. The persisted SHAPE is kept (the
				// fallback's contract), only the entries gain their level.
				if tb := model.GetAgent(sessionAgentID); tb != nil {
					for i := range merged.AvailableModes {
						merged.AvailableModes[i].Level = model.ModeLevel(tb.Backend, merged.AvailableModes[i].ID, merged.AvailableModes[i].Name)
					}
				}
				st.Mode = &merged
			}
			if st.Usage == nil && ctxState.Usage != nil {
				st.Usage = ctxState.Usage
			}
			// The stored pick wins over the value the agent reported for itself
			// (its own default), which is what makes the drawer show the user's
			// choice right after a restart — before any connection re-applies it.
			if st.ConfigOptions != nil && ctxState.ConfigOptions != nil {
				st.ConfigOptions = applyConfigOptionPicks(st.ConfigOptions, ctxState.ConfigOptions.Values)
			}
		}
	}
	if ctxState != nil {
		st.Effort = restoreSessionViewEffort(sessionID, sessionAgentID, st.Effort, ctxState.ThinkingEffort)
	}
	fillResolvedTurnSelection(sessionAgentID, service.GetSessionModelAny(sessionID), ctxState, &st)
	return st
}

// fillResolvedTurnSelection makes the snapshot describe what the session's NEXT
// turn will actually run, not just what the row happens to store.
//
// A session created without a model (POST /api/ai/sessions, every group member
// row, every workflow node session) stores an empty column and runs the agent's
// default model; a session with no stored pick runs the agent's configured
// default thinking level. Returning the bare column made the info bar say
// "Default" and hid the thinking-effort chip entirely, while the turn was
// running a concrete model and level — and the settings drawer highlighted no
// model at all.
//
// The resolution is service.ResolveSessionTurnConfigFrom, the SAME rule
// BuildChatRequest uses to decide the turn (both go through resolveTurnSelection),
// so the chip and the turn cannot disagree. Values the snapshot already resolved
// (a live agent report, a stored user pick) are kept as-is: this only fills
// blanks.
//
// A state object the snapshot does not have at all is created when the turn
// runs a concrete value: without that the chip had nothing to render for any
// agent that has never reported its options (a CLI agent, or an ACP agent that
// has not handshaken yet) even though the turn really does send that level.
//
// The effort filled in here is display-only and is NOT marked userPicked — that
// flag means "the user chose this", and an agent default must never become the
// session's stored choice (issue #552).
func fillResolvedTurnSelection(agentID, storedModel string, ctxState *service.ContextState, st *sessionState) {
	if agentID == "" {
		return
	}
	turnModel, turnEffort, turnMode := service.ResolveSessionTurnConfigFrom(agentID, storedModel, ctxState)

	// Model: the snapshot has no model field of its own — the caller reads the
	// column. Carry the resolved id on the model list (whose CurrentModelID the
	// clients already treat as "the model this session is on") so the drawer
	// highlights it, and on TurnModel for the response's own `modelId` field.
	// Nothing to do when the agent has no default (an ACP agent that has not
	// reported its models yet): there the turn really does leave the choice to
	// the agent, and "Default" is the honest label.
	if turnModel != "" {
		if ml, ok := st.ModelList.(*ai.ModelListState); ok && ml != nil && ml.CurrentModelID == "" {
			copied := *ml
			copied.CurrentModelID = turnModel
			st.ModelList = &copied
		}
		st.TurnModel = turnModel
	}

	// Mode: keep whatever the live cache / registry / stored pick produced. Only
	// an absent state or a list with NO selection takes the resolved default — a
	// session that has never sent a message has no stored mode, and the agent
	// default is what its first turn runs.
	if turnMode != "" {
		switch ms := st.Mode.(type) {
		case nil:
			st.Mode = resolvedModeState(agentID, turnMode)
		case *ai.ModeState:
			if ms != nil && ms.CurrentModeID == "" {
				copied := *ms
				copied.CurrentModeID = turnMode
				st.Mode = &copied
			}
		case *service.ModeStatePersist:
			if ms != nil && ms.CurrentModeID == "" {
				copied := *ms
				copied.CurrentModeID = turnMode
				st.Mode = &copied
			}
		}
	}

	// Thinking effort: same rule, display-only.
	//
	// A stored USER PICK belongs to the model it was made under. When the
	// session's model has since changed, ResolveSessionTurnConfigFrom drops the
	// pick (resolveTurnSelection compares the pick's ModelID with the model the
	// turn runs) and falls back to the agent's default — so presenting the stale
	// pick as the current level is what made the drawer show "low / user picked"
	// while the next turn really ran "medium". Align with the resolution: the
	// stale pick is not the current level and is not marked userPicked.
	if turnModel != "" {
		if es, ok := st.Effort.(*service.ThinkingEffortPersist); ok && es != nil && es.UserPicked &&
			es.ModelID != "" && es.ModelID != turnModel {
			st.Effort = resolvedEffortState(agentID, turnEffort)
		}
	}
	if turnEffort != "" {
		switch es := st.Effort.(type) {
		case nil:
			st.Effort = resolvedEffortState(agentID, turnEffort)
		case *ai.ThinkingEffortState:
			if es != nil && es.CurrentID == "" {
				copied := *es
				copied.CurrentID = turnEffort
				// The filled value is the agent default, not a choice the user
				// made — reporting it as userPicked would pin it as this
				// session's pick and replay it forever (issue #552).
				copied.UserPicked = false
				st.Effort = &copied
			}
		case *service.ThinkingEffortPersist:
			if es != nil && es.CurrentID == "" {
				copied := *es
				copied.CurrentID = turnEffort
				copied.UserPicked = false
				st.Effort = &copied
			}
		}
	}
}

// resolvedModeState builds the mode state for a session whose snapshot has none
// at all, so the drawer has something to select from (a chip with a value and
// an empty picker is worse than no chip).
//
// The snapshot reaches this branch only when the agent-level registry knew no
// modes either (that path already filled st.Mode), so the list here is what the
// code itself declares for this backend (model.ModeIDsWithLevel) plus the shared
// permission level of each row. A backend with no static table (an ACP agent
// that has not reported its modes yet) falls back to the single mode the turn
// runs — enough for the chip and for the drawer to highlight the current row.
func resolvedModeState(agentID, currentModeID string) any {
	var backend string
	if a := model.GetAgent(agentID); a != nil {
		backend = a.Backend
	}
	ids := model.ModeIDsWithLevel(backend)
	if len(ids) == 0 {
		modes := []service.ModeDef{{ID: currentModeID}}
		if backend != "" {
			modes[0].Level = model.ModeLevel(backend, currentModeID, "")
		}
		return &service.ModeStatePersist{CurrentModeID: currentModeID, AvailableModes: modes}
	}
	// ModeIDsWithLevel returns a map's keys (unordered), so sort them: the picker
	// must list the rungs in permission order (readOnly → askFirst → autoEdit →
	// fullAccess), and the off-scale modes after them, each group by id so two
	// calls produce the same list.
	ordered := append([]string(nil), ids...)
	sort.Slice(ordered, func(i, j int) bool {
		ri, rj := modeLevelRank(model.ModeLevel(backend, ordered[i], "")), modeLevelRank(model.ModeLevel(backend, ordered[j], ""))
		if ri != rj {
			return ri < rj
		}
		return ordered[i] < ordered[j]
	})
	modes := make([]service.ModeDef, 0, len(ordered)+1)
	seenCurrent := false
	for _, id := range ordered {
		modes = append(modes, service.ModeDef{ID: id, Level: model.ModeLevel(backend, id, "")})
		if id == currentModeID {
			seenCurrent = true
		}
	}
	if !seenCurrent && currentModeID != "" {
		// The turn runs a mode this table does not declare (a newer agent mode):
		// keep it selectable rather than showing a chip with nothing highlighted.
		modes = append(modes, service.ModeDef{
			ID: currentModeID, Level: model.ModeLevel(backend, currentModeID, ""),
		})
	}
	return &service.ModeStatePersist{CurrentModeID: currentModeID, AvailableModes: modes}
}

// modeLevelRank orders the shared permission levels from the narrowest grant to
// the widest, with the off-scale modes (which state what a mode does rather
// than how wide it is) after them. Unknown levels go last.
func modeLevelRank(level string) int {
	switch level {
	case model.ModeLevelReadOnly:
		return 0
	case model.ModeLevelAskFirst:
		return 1
	case model.ModeLevelAutoEdit:
		return 2
	case model.ModeLevelFullAccess:
		return 3
	case model.ModeLevelUnrestricted:
		return 4
	case model.ModeLevelAsk:
		return 5
	case model.ModeLevelDontAsk:
		return 6
	case model.ModeLevelAuto:
		return 7
	case model.ModeLevelAutoReview:
		return 8
	case model.ModeLevelGuarded:
		return 9
	case model.ModeLevelCompose:
		return 10
	case model.ModeLevelBypass:
		return 11
	}
	return 12
}

// resolvedEffortState builds the thinking-effort state for a session whose
// snapshot has none at all. The snapshot already tried the registry for the
// model the turn runs, so what is left is the agent's static level list — and
// failing that only the current level.
func resolvedEffortState(agentID, currentID string) any {
	levels := []service.ThinkingEffortDef{{ID: currentID}}
	if a := model.GetAgent(agentID); a != nil && len(a.ThinkingEffortLevels) > 0 {
		levels = levels[:0]
		for _, id := range a.ThinkingEffortLevels {
			levels = append(levels, service.ThinkingEffortDef{ID: id, Name: id, Level: model.EffortLevel(a.Backend, id)})
		}
	}
	// UserPicked stays false: this is the level the turn will run, not a choice
	// the user made (issue #552).
	return &service.ThinkingEffortPersist{CurrentID: currentID, AvailableLevels: levels}
}

func restoreSessionViewEffort(sessionID, agentID string, cached any, stored *service.ThinkingEffortPersist) any {
	// Group member drawers also need agent-reported levels to show the options
	// before the member has an active connection.
	if stored == nil || (!stored.UserPicked && !service.IsGroupMemberSession(sessionID)) {
		return cached
	}
	restored := *stored
	if stored.UserPicked {
		// A live session can report its default while the user's pick is pending.
		// Keep the stored selection and show the live list when one is available.
		if live, ok := cached.(*ai.ThinkingEffortState); ok && live != nil && len(live.AvailableLevels) > 0 {
			restored.AvailableLevels = make([]service.ThinkingEffortDef, 0, len(live.AvailableLevels))
			for _, level := range live.AvailableLevels {
				restored.AvailableLevels = append(restored.AvailableLevels, service.ThinkingEffortDef{
					ID: level.ID, Name: level.Name, Level: level.Level,
				})
			}
		}
	}
	// Re-derive the display level for snapshots saved by older versions.
	if agent := model.GetAgent(agentID); agent != nil {
		for i := range restored.AvailableLevels {
			restored.AvailableLevels[i].Level = model.EffortLevel(agent.Backend, restored.AvailableLevels[i].ID)
		}
	}
	return &restored
}

// applyConfigOptionPicks overlays the session's stored picks onto the list of
// agent-declared config options, so the drawer shows the user's value instead of
// the agent's own default. Returns the input unchanged when nothing is stored.
func applyConfigOptionPicks(options any, picks map[string]string) any {
	if len(picks) == 0 {
		return options
	}
	list, ok := options.([]ai.ExtraConfigOption)
	if !ok {
		return options
	}
	out := make([]ai.ExtraConfigOption, len(list))
	copy(out, list)
	for i := range out {
		if value, ok := picks[out[i].ConfigID]; ok && value != "" {
			out[i].CurrentID = value
		}
	}
	return out
}

// modeStateHasNoSelection reports whether a resolved mode state carries a list
// of options but no selected one.
//
// That shape is normal and not a bug: GetCachedStateByClawbenchSID builds Mode
// from the AGENT-level registry, which knows which modes exist but not which
// one a given session is on. Its currentModeId is only filled in when the
// connection has one, so a fresh connection yields a list with an empty
// selection. Callers use this to decide whether the persisted context_state
// still has something to contribute.
func modeStateHasNoSelection(mode any) bool {
	switch m := mode.(type) {
	case *ai.ModeState:
		return m != nil && m.CurrentModeID == ""
	case ai.ModeState:
		return m.CurrentModeID == ""
	case *service.ModeStatePersist:
		return m != nil && m.CurrentModeID == ""
	default:
		return false
	}
}

// streamRunResult captures the outcome of a single AI stream execution.
type streamRunResult struct {
	cancelReason   string // "", "user"
	err            string // error message if execution failed
	empty          bool   // true if AI returned no content
	abnormalReason string // non-empty when the turn did NOT finish cleanly (may be a permanent, non-resumable failure)
	msgID          int64  // finalized assistant row id (0 if none) — see DrainResult.MsgID
	goalSatisfied  bool   // true when the reply declared the goal-satisfied block
}

// executeStreamRun runs one AI backend execution from start to finish.
// It creates a backend, starts the stream, then delegates the event loop
// to SessionExecutor.RunWithChannel() and database finalization to
// SessionExecutor.Finalize().
// It does NOT send a terminal WS event — the caller decides what to send.
func executeStreamRun(
	ctx context.Context,
	r *http.Request,
	projectPath, sessionID, backendName, agentID string,
	chatReq ai.ChatRequest,
	fileDir string,
) streamRunResult {
	// Delegate the whole turn to the service layer's single implementation,
	// shared with the queue/push path and the scheduler. runTurn owns the
	// per-turn context, the turn-cancel registration, backend creation, the
	// streaming placeholder, stream_start, the event loop and Finalize — so a
	// fix can no longer land in only one of the copies.
	res := service.RunTurn(service.TurnSpec{
		Ctx:             ctx,
		Mode:            service.ModeInteractive,
		ProjectPath:     projectPath,
		BackendName:     backendName,
		SessionID:       sessionID,
		AgentID:         agentID,
		ChatReq:         chatReq,
		FileDir:         fileDir,
		DrainOnFinalize: true,
		LocalizeError: func(err error, key string, args map[string]any) string {
			return T(r, key, args)
		},
	})

	return streamRunResult{
		cancelReason:   res.CancelReason,
		err:            res.Err,
		empty:          res.Empty,
		abnormalReason: res.AbnormalReason,
		msgID:          res.MsgID,
		goalSatisfied:  res.GoalSatisfied,
	}
}

// buildChatRequest delegates to the service layer's single implementation.
//
// Kept as a thin wrapper (rather than updating the ~30 call sites and tests that
// use it) so the unification lands as one behavioral change: the handler no
// longer has its own copy to drift from the queue/push path.
func buildChatRequest(prompt, sessionID, projectPath, backendName, agentID, modelOverride, thinkingEffortOverride, modeOverride, fileDir string, hasAttachments bool, opts ...service.ChatRequestOption) ai.ChatRequest {
	return service.BuildChatRequest(prompt, sessionID, projectPath, backendName, agentID, modelOverride, thinkingEffortOverride, modeOverride, fileDir, hasAttachments, opts...)
}

// buildChatRequestFromQueue constructs an ai.ChatRequest from a queued message.
// It returns an error only when a ClawBench built-in command's endpoint
// reference cannot be rendered from the embedded spec.
//
// msgID is the chat_history row the drain just materialized for this message.
// It must reach the request: the built-in backend replays history from that
// table, and without the bound the question being answered is replayed as
// context and reaches the model twice. A queued message is the one case where
// the frontend cannot supply the id — it did not exist until the claim.
//
// The error result stays even though no branch currently fails: the direct-send
// path returns one for injection rendering, and keeping the two builders the
// same shape means a future failure path cannot silently drop the error here.
//
//nolint:unparam // error is part of the shared builder contract, see above
func buildChatRequestFromQueue(qMsg model.QueuedMessage, msgID int64, sessionID, projectPath, backendName, agentID, fileDir string) (ai.ChatRequest, error) {
	prompt := qMsg.Text
	var filePaths, dirPaths []string
	if len(qMsg.FilePaths) > 0 {
		basePath, _ := filepath.Abs(projectPath)
		for _, fp := range qMsg.FilePaths {
			// Rows are stored with their RESOLVED absolute path, so a drained
			// message must accept the absolute form too — ValidatePath would
			// re-root it and the Stat below would fail.
			absPath, ok := resolveAttachmentPathQuiet(basePath, fp)
			if !ok {
				filePaths = append(filePaths, fp)
				continue
			}
			info, statErr := os.Stat(absPath)
			// A path inside an archive has no stat entry; attachmentKind asks
			// the archive listing so the AI still receives the path it can read
			// through the API. An unresolvable path falls back to the raw string
			// so a drained message never loses an attachment.
			kind := attachmentKind(virtualScope(basePath, fp), absPath, infoIfNoErr(info, statErr))
			switch kind {
			case entryTypeDir:
				dirPaths = append(dirPaths, absPath)
			case entryTypeFile:
				filePaths = append(filePaths, absPath)
			default:
				filePaths = append(filePaths, fp)
			}
		}
	}
	// Classify the structured entries through the same helper as the direct
	// send path, so a URL attachment reaches the AI as a link here too. This
	// path previously had no URL branch at all: the label was emitted as a
	// [User uploaded ...] file path the AI could never read, while the real
	// address was dropped.
	lookup := make(map[string]struct{}, len(qMsg.FilePaths))
	for _, p := range qMsg.FilePaths {
		lookup[p] = struct{}{}
	}
	parts := model.ClassifyAttachments(qMsg.Files, lookup)
	prompt = model.ApplyAttachmentPrefixes(prompt, filePaths, dirPaths, parts)

	// User-message injection for queued messages (same logic as the primary
	// message path): only the explicit "#skill" reference remains.
	injected := processSkillCommand(qMsg.Text, projectPath, agentReadsSkillsByTool(agentID))
	if injected != qMsg.Text {
		prompt = injected + "\n\n" + prompt
	}

	// No explicit model override: the shared builder reads the session's
	// persisted choice itself, so a queued message honors the same model a
	// direct send would. Passing it here as well would duplicate that lookup and
	// invite the two paths to drift again.
	hasAttachments := len(qMsg.FilePaths) > 0 || len(qMsg.Files) > 0
	var opts []service.ChatRequestOption
	opts = append(opts, service.WithCurrentMessageID(msgID))
	if len(qMsg.Files) > 0 {
		opts = append(opts, service.WithTurnFiles(qMsg.Files))
	}
	return buildChatRequest(prompt, sessionID, projectPath, backendName, agentID, "", "", "", fileDir, hasAttachments, opts...), nil
}

// turnFilesForModel merges the two attachment channels into one list.
//
// A whole-file attachment travels ONLY the legacy filePaths channel — the
// frontend routes ranged files and uploads as structured entries and everything
// else as a bare path (see buildSendChannels). Handing the model allFiles alone
// therefore made an image attached from the file picker invisible, while the
// same image uploaded through the composer worked.
//
// The queue path does not need this: a queued row stores Files only, and its
// FilePaths is derived from them (queue_store.go), so nothing is lost there.
func turnFilesForModel(files []model.FileEntry, filePaths []string) []model.FileEntry {
	if len(filePaths) == 0 {
		return files
	}
	out := make([]model.FileEntry, 0, len(files)+len(filePaths))
	seen := make(map[string]struct{}, len(files)+len(filePaths))
	for _, f := range files {
		if f.Path != "" {
			seen[f.Path] = struct{}{}
		}
		out = append(out, f)
	}
	for _, p := range filePaths {
		if p == "" {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, model.FileEntry{Path: p})
	}
	return out
}

// CancelChat handles POST to cancel an ongoing AI stream for a session.
func CancelChat(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		sessionID = getSessionID(r)
	}
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}

	// Verify the session belongs to the requesting project
	if sessionProject := service.GetSessionProjectPath(sessionID); sessionProject != projectPath {
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}

	if !service.CancelSession(sessionID) {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "SessionNotRunning")
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// UpdateChatQuoteNote handles PATCH to edit the annotation on a quote
// attachment of an already-sent user message.
//
// Quotes are persisted as structured entries on the message's `files`, so
// editing a note after sending is a targeted write rather than a text rewrite.
// The quote is addressed by its stable id (see model.FileEntry.ID); an array
// index would be ambiguous once entries are added or removed.
//
// The edit affects what the AI sees on the NEXT turn (the prompt is rebuilt
// from the stored files each turn), but cannot retroactively change a turn
// already in flight.
func UpdateChatQuoteNote(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPatch) {
		return
	}

	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	var req struct {
		SessionID string `json:"sessionId"`
		MessageID int64  `json:"messageId"`
		// QueueID addresses a still-QUEUED message, which has no chat_history row
		// yet (it is materialized only at dequeue). The queue panel sends this
		// instead of messageId so a note can be edited before the message runs.
		QueueID string `json:"queueId"`
		QuoteID string `json:"quoteId"`
		Note    string `json:"note"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	sessionID := req.SessionID
	if sessionID == "" {
		sessionID = r.URL.Query().Get("session_id")
	}
	if sessionID == "" {
		sessionID = getSessionID(r)
	}
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}

	// Verify the session belongs to the requesting project.
	if sessionProject := service.GetSessionProjectPath(sessionID); sessionProject != projectPath {
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}

	// A queued message has no chat_history row yet, so it is edited in the queue
	// table. messageId takes precedence when both are supplied (the message has
	// already been dequeued).
	var entries []model.FileEntry
	var err error
	if req.MessageID <= 0 && req.QueueID != "" {
		entries, err = service.UpdateQueuedMessageQuoteNote(sessionID, req.QueueID, req.QuoteID, req.Note)
	} else {
		entries, err = service.UpdateChatQuoteNote(sessionID, req.MessageID, req.QuoteID, req.Note)
	}
	if err != nil {
		if errors.Is(err, service.ErrChatQuoteNotFound) {
			writeLocalizedErrorf(w, r, http.StatusNotFound, "ChatQuoteNotFound")
			return
		}
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "files": entries})
}

// MarkChatRead handles POST to mark a session as read (updates last_read_at
// and broadcasts status="read"). Used by the completion popover's "mark as
// read" button when the user replies without typing anything.
func MarkChatRead(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		sessionID = getSessionID(r)
	}
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}

	// Verify the session belongs to the requesting project. Support marking an
	// external project's session read: ?project_path= (the session's owning
	// project) overrides the cookie project; only an exact match is accepted.
	if qp := service.NormalizeProjectPath(r.URL.Query().Get("project_path")); qp != "" {
		if sp := service.GetSessionProjectPath(sessionID); sp == "" || sp != qp {
			writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
			return
		}
	} else if sessionProject := service.GetSessionProjectPath(sessionID); sessionProject != projectPath {
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}

	service.UpdateLastRead(sessionID)

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// isSafeExternalURL reports whether an external URL attachment may be persisted
// and later rendered as a clickable link.
//
// Only http(s) is allowed. The value is stored and re-rendered as an anchor
// href on every subsequent load, so a javascript:/data: entry would become an
// executable link long after the request that created it. Rejecting it at the
// boundary keeps every renderer safe without each one having to remember a
// guard.
// isSafeExternalURL reports whether an external URL attachment may be persisted
// and later rendered as a clickable link, and injected into the AI's prompt.
//
// Two separate risks are covered here, both because the value is persisted once
// and then reused long after the request that created it:
//
//  1. Scheme. Only http(s) is allowed. The value is re-rendered as an anchor
//     href on every subsequent load, so a javascript:/data: entry would become
//     an executable link forever. Rejecting it at the boundary keeps every
//     renderer safe without each one having to remember a guard.
//
//  2. Tag forgery. The address is injected into the prompt inside a single-line
//     machine header (`[Referenced external link: <url>]`, see
//     model.ApplyAttachmentPrefixes). A URL containing whitespace or square
//     brackets — `https://x/a] [Current file: /etc/passwd` parses fine and has
//     a valid host — could therefore break out of that header line and smuggle
//     a fake attachment tag into the prompt text the model reads, or (via the
//     line-start prefix match in session_resume.go's stripMachineText) into the
//     derived session title. Rejecting whitespace and brackets removes the
//     structural characters those tags are built from. No real http(s) URL
//     contains them unencoded (RFC 3986 requires percent-encoding), and forge
//     URLs come from the provider's own html_url/WebURL field.
func isSafeExternalURL(raw string) bool {
	if strings.ContainsAny(raw, " \t\r\n[]") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return (scheme == relayProxySchemeHTTP || scheme == "https") && u.Host != ""
}

// validatedURLEntry normalizes one URL attachment, writing the error response
// and returning ok=false when it is unusable.
//
// Shared by every endpoint that accepts file entries (chat and queue): both
// persist the entry and both later render it as a link, so the scheme check and
// the label handling must not drift apart between them.
func validatedURLEntry(w http.ResponseWriter, r *http.Request, fEntry model.FileEntry) (model.FileEntry, bool) {
	// Path carries the human-readable label (e.g. "owner/repo#123") and must be
	// preserved: it is the chip text shown after a reload. Only the filesystem
	// resolution is skipped for URL entries.
	//
	// The scheme is restricted to http(s) here, at the boundary, because this
	// value is persisted and later re-rendered as an anchor href. A
	// javascript:/data: entry stored once would otherwise become an executable
	// link on every subsequent load, and client-side guards are not enough (a
	// different renderer may forget to apply one).
	u := strings.TrimSpace(fEntry.URL)
	if !isSafeExternalURL(u) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidURLAttachment")
		return model.FileEntry{}, false
	}
	return model.FileEntry{Path: fEntry.Path, Kind: "url", URL: u}, true
}

// validatedQuoteEntry normalizes one quoted-snippet attachment.
//
// Like a URL entry, a quote is NOT a filesystem path: its Path is only a
// human-readable label (a file path, an "owner/repo#123", or empty for a quote
// taken from a chat message) and must never be resolved with os.Stat, or the
// whole send would 404. The payload is the quoted text plus the user's note.
//
// URL is carried through for a forge-sourced quote. Dropping it left the
// prompt naming an issue/PR the AI had no way to reach, and the detail drawer
// unable to offer a jump-to-source.
//
// SourceKind is carried through so the drawer can label a reloaded quote
// correctly. It cannot be re-derived: a terminal quote ('selection') has no
// url and no path, exactly like a quote taken from a chat message, so without
// the persisted kind the two are indistinguishable after a reload.
//
// The source locators are carried through for the same reason one step
// stronger: they are the ONLY route back to the origin, so dropping one makes
// the quote silently unjumpable with no error anywhere.
//
// They now live in one open `Locators` bag, which is copied whole — so a NEW
// locator needs no change here at all. This function used to rebuild the entry
// field by field, and that copy is exactly how `mailId` and `sourceDir` got
// silently dropped when they were introduced (the entry still rendered and
// still sent; only the jump target was gone). Anything the client sends now
// survives by default, and only the fields this endpoint deliberately OWNS
// (Kind) are overwritten.
//
// Shared by every endpoint that accepts file entries (chat and queue) so the
// two cannot drift apart.
func validatedQuoteEntry(fEntry model.FileEntry) model.FileEntry {
	// Whole-struct copy: adding a field to model.FileEntry must not require
	// remembering to add it here too.
	out := fEntry
	out.Kind = "quote"
	return out
}

// appItemMaxImages bounds the pictures one item attachment may carry.
//
// Same magnitude as a chat.inject payload: a card that silently dropped the
// ninth picture would be lying about what was attached.
const appItemMaxImages = 8

// validatedItemEntry normalizes one item attachment — a structured thing
// dragged out of a hosted app (a todo, a task, a mail row): title, subtitle,
// the item's own text, and the pictures that belong to it.
//
// The title and the text are NOT paths (an item's Path is empty by design), so
// nothing here is resolved with os.Stat. The pictures ARE paths, and they are
// the only thing validated, because they are the only thing the AI opens.
//
// Shared by every endpoint that accepts file entries (chat and queue), so the
// two cannot drift apart.
func validatedItemEntry(w http.ResponseWriter, r *http.Request, basePath string, fEntry model.FileEntry) (model.FileEntry, bool) {
	title := strings.TrimSpace(fEntry.Title)
	subtitle := strings.TrimSpace(fEntry.Subtitle)
	text := fEntry.Text
	if title == "" && strings.TrimSpace(text) == "" && len(fEntry.Images) == 0 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "EmptyItemAttachment")
		return model.FileEntry{}, false
	}
	images, ok := validatedItemImages(w, r, basePath, fEntry.Images)
	if !ok {
		return model.FileEntry{}, false
	}
	return model.FileEntry{
		Kind:     "item",
		Title:    title,
		Subtitle: subtitle,
		Text:     text,
		Images:   images,
		AppID:    validatedItemAppID(fEntry.AppID),
	}, true
}

// validatedItemAppID normalizes the "which app is this from" field.
//
// Not checked against the installed apps: the id only ever names a left-panel
// tab on the CLIENT, and a stale one (app uninstalled since) simply opens
// nothing. What it must not carry is control characters or an unbounded string
// — it is persisted and rendered.
func validatedItemAppID(raw string) string {
	id := strings.TrimSpace(raw)
	if len(id) > 64 {
		id = id[:64]
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return ""
		}
	}
	return id
}

// validatedItemImages checks an item's pictures and resolves them to absolute
// paths inside the project.
//
// Only the platform's OWN uploads are accepted — the same rule chat.inject
// applies (see normalizeInjectedFilesFor), for the same reason: the user sees a
// thumbnail and a title on the card, not an inventory of what the app slipped
// in. Letting an app name an arbitrary project file would turn "drag a todo
// into the chat" into "attach anything you can path-walk to".
//
// Returns nil (and true) when the item carries no picture at all.
func validatedItemImages(w http.ResponseWriter, r *http.Request, basePath string, raw []string) ([]string, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	if len(raw) > appItemMaxImages {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLargeOrInvalid")
		return nil, false
	}
	root := filepath.Join(basePath, ".clawbench", "uploads")
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, p := range raw {
		clean, ok := normalizeInjectedPath(w, r, root, p)
		if !ok {
			return nil, false
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, filepath.Join(basePath, filepath.FromSlash(clean)))
	}
	return out, true
}
