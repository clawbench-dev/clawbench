package selfimprove

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"clawbench/internal/httpx"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/plugins"
	core "clawbench/internal/selfimprove"
	"clawbench/internal/store"
)

// MountSelfImproveRoutes 挂载自我提升的 HTTP 接口。
func MountSelfImproveRoutes(m plugins.Mount) {
	m.Auth("/api/self-improve/status", ServeStatus)
	m.Auth("/api/self-improve/run", ServeRun)
	m.Auth("/api/self-improve/run/stop", ServeRunStop)
	m.Auth("/api/self-improve/sessions/", ServeSessionSummary)
	m.Auth("/api/self-improve/skills", ServeSkills)
	m.Auth("/api/self-improve/skills/", ServeSkillAction)
	m.Auth("/api/self-improve/deleted-skills", ServeDeletedSkills)
	m.Auth("/api/self-improve/deleted-skills/", ServeDeletedSkillsAction)
	m.Auth("/api/self-improve/memory", ServeMemory)
	m.Auth("/api/self-improve/memory/clear-deleted", ServeClearDeletedMemory)
	m.Auth("/api/self-improve/memory/", ServeMemoryAction)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	httpx.WriteJSON(w, status, map[string]string{"error": msg})
}

func projectID(r *http.Request) int64 {
	if v := strings.TrimSpace(r.URL.Query().Get("project_id")); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err == nil && id >= 0 {
			return id
		}
	}
	// Accept the same project scope every other endpoint uses: an explicit
	// project_path query, else the clawbench_project cookie. The frontend has
	// the path, not the integer id, and inventing an id client-side (a hash of
	// the path) would silently point at a different project.
	path := strings.TrimSpace(r.URL.Query().Get("project_path"))
	if path == "" {
		path = middleware.GetProjectFromCookie(r)
	}
	if path == "" {
		return 0
	}
	id, ok, err := store.ProjectIDByPath(path)
	if err != nil || !ok {
		return 0
	}
	return id
}

// ServeStatus returns the aggregate the dock badge reads.
func ServeStatus(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	httpx.WriteJSON(w, http.StatusOK, core.Default().StatusOf(projectID(r)))
}

// ServeSuggestions / ServeSuggestionAction are gone: the loop writes as it goes,
// so there is no review queue to list or decide on (design §6).

// ServeApply is gone: the loop writes as it goes and there is no "agreed
// backlog" left to apply (design §6). The route is removed from RegisterRoutes.

// ServeRun starts one pass in the background: a pass reads this project's
// pending archived / soft-deleted sessions, hands each to the learning agent,
// and the agent writes what it learned as it goes. The UI polls status; the
// call itself returns immediately because a pass can take minutes.
func ServeRun(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		ProjectID   int64  `json:"projectId"`
		ProjectPath string `json:"projectPath"`
		// Limit is how many sessions THIS pass takes on (the run dialog's
		// number). 0 falls back to self_improve.max_sessions_per_run; a
		// negative value is a client error rather than "use the default".
		Limit int `json:"limit"`
	}
	_ = httpx.DecodeOptionalJSON(r, &body)
	if body.Limit < 0 {
		writeErr(w, http.StatusBadRequest, "无效的处理数量")
		return
	}
	// A pass always runs for ONE project. projectId=0 means "every project"
	// to RunNow, which is the scheduled pass's job — a manual click must not
	// silently sweep the whole instance, so a missing/invalid project is a 400
	// rather than a fallback to 0. The project comes from the body, else the
	// same cookie/query scope every other endpoint uses.
	pid := body.ProjectID
	switch {
	case pid < 0:
		writeErr(w, http.StatusBadRequest, "无效的项目")
		return
	case pid > 0:
		// explicit body id
	case strings.TrimSpace(body.ProjectPath) != "":
		id, ok, err := store.ProjectIDByPath(body.ProjectPath)
		if err != nil || !ok || id <= 0 {
			writeErr(w, http.StatusBadRequest, "无效的项目")
			return
		}
		pid = id
	default:
		pid = projectID(r)
		if pid <= 0 {
			writeErr(w, http.StatusBadRequest, "需要指定项目")
			return
		}
	}
	if err := core.Default().RunNow(pid, body.Limit); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"started": true})
}

// ServeRunStop cancels the pass in flight (the panel's 停止 button).
//
//	POST /api/self-improve/run/stop
//
// Sessions already processed keep their ledger rows; the rest stay pending for
// the next pass. "Nothing was running" is not an error: the click may land
// right after the pass ended on its own, and answering 409 would show a failure
// for a state the user asked for anyway.
func ServeRunStop(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	// The pass in flight is process-wide; the caller's project decides whether
	// it may be stopped. A panel for another project gets stopped=false rather
	// than killing a pass it does not own.
	stopped := core.Default().StopPass(projectID(r))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"stopped": stopped})
}

// ServeSessionSummary turns ONE chat session into queue records on demand: the
// "总结经验" button on the chat Action Bar.
//
// It is deliberately synchronous (unlike ServeRun): one session is one model
// call, the caller is a person waiting for a result, and there is no progress
// file to poll. Every refusal is a localized message key with its own status,
// so the UI can show the sentence in the user's language instead of relaying
// whatever the core package happened to say in Chinese.
//
// It does NOT page through this project's archived sessions: that is
// /api/self-improve/run, a different question ("整理一遍") with its own button.
func ServeSessionSummary(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	// POST /api/self-improve/sessions/{id}/summary
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/self-improve/sessions/"), "/")
	parts := strings.Split(rest, "/")
	sessionID := ""
	if len(parts) == 2 && parts[1] == "summary" {
		sessionID = strings.TrimSpace(parts[0])
	}
	if sessionID == "" {
		writeErr(w, http.StatusNotFound, "接口不存在")
		return
	}
	// A session id is a slug (uuid-ish). Anything else cannot name a session,
	// so say so here instead of running a query that is certain to miss.
	if !sessionIDRE.MatchString(sessionID) {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "SessionNotFound")
		return
	}
	// The body is decoded but NOT trusted for scope: the owning project is read
	// from the session row below. projectPath is accepted only because older
	// clients (and every other self-improve endpoint) send it.
	var body struct {
		ProjectPath string `json:"projectPath"`
	}
	_ = httpx.DecodeOptionalJSON(r, &body)

	src := core.DefaultSource()
	if src == nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusServiceUnavailable, "SelfImproveNoSessionSource")
		return
	}
	// The project comes from the session itself, never from the request: a
	// summary must land in the project that owns the conversation, and the
	// client only ever knows a path.
	pid, ok, err := sessionProjectID(sessionID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "SessionNotFound")
		return
	}

	res, err := core.Default().AnalyzeOne(r.Context(), src, core.SourceSession{ID: sessionID, ProjectID: pid})
	if err != nil {
		writeSummaryErr(w, r, err)
		return
	}
	// A pass that read NOTHING is not "nothing new to learn": the agent was
	// never called on a single message. A pass that read something and changed
	// nothing is a real answer ("nothing to save").
	if res.Messages == 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "SelfImproveNothingToSummarize")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"skills": res.Skills,
		"memory": res.Memory,
		"report": res.Report,
	})
}

// sessionIDRE is the shape of a session id (uuid-ish: letters, digits, - and _).
var sessionIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// sessionProjectID is a package var so tests can drive the 404 path without a
// real database (the plugin package otherwise only has model.DataDir).
var sessionProjectID = store.SessionProjectID

// writeSummaryErr maps one analysis failure to its status and message key.
//
// The four outcomes are different answers to the person who pressed the
// button, so they must not collapse into one 409 with an internals sentence:
// "the switch is off" is not a conflict, "the model is missing" is a
// precondition, and "could not read the conversation" is a server fault while
// "already busy" is a retry-later.
func writeSummaryErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, core.ErrDisabled):
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "SelfImproveDisabled")
	case errors.Is(err, core.ErrBusy):
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "SelfImproveBusy")
	case errors.Is(err, core.ErrNoSource):
		httpx.WriteLocalizedErrorf(w, r, http.StatusServiceUnavailable, "SelfImproveNoSessionSource")
	case errors.Is(err, core.ErrNoModel):
		httpx.WriteLocalizedErrorf(w, r, http.StatusPreconditionFailed, "SelfImproveNoModel")
	case errors.Is(err, core.ErrReadSession):
		writeErr(w, http.StatusInternalServerError, err.Error())
	default:
		// A model call that failed or a reply we could not parse: not the
		// user's fault and not fixable by retrying the same click forever, but
		// retrying once is reasonable — so it is a conflict with the detail.
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "SelfImproveSummaryFailed", map[string]any{"Error": err.Error()})
	}
}

// ServeDeletedSkills lists the deleted skills still inside their retention
// window: the skill page's 已删除 section, the counterpart of the deleted
// memories the memory endpoint already returns.
func ServeDeletedSkills(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	items := core.ListDeletedSkills(projectID(r))
	if items == nil {
		items = []core.DeletedSkill{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

// ServeDeletedSkillsAction restores or purges one deleted skill:
//
//	POST /api/self-improve/deleted-skills/{name}/restore
//	POST /api/self-improve/deleted-skills/{name}/purge   （彻底删除，卡片上的删除按钮）
func ServeDeletedSkillsAction(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/self-improve/deleted-skills/"), "/")
	if rest == "clear" {
		ServeClearDeletedSkills(w, r)
		return
	}
	name, action, hasSlash := strings.Cut(rest, "/")
	if !hasSlash || name == "" || (action != "restore" && action != "purge") {
		writeErr(w, http.StatusNotFound, "接口不存在")
		return
	}
	scope, pid, ok, err := core.LocateDeletedSkill(name, projectID(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "这个已删除的技能不存在")
		return
	}
	if action == "purge" {
		if perr := core.PurgeDeletedSkill(scope, pid, name); perr != nil {
			if errors.Is(perr, core.ErrSkillNotFound) {
				writeErr(w, http.StatusNotFound, "这个已删除的技能不存在")
				return
			}
			writeErr(w, http.StatusConflict, perr.Error())
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if err := core.RestoreSkill(scope, pid, name); err != nil {
		if errors.Is(err, core.ErrSkillRestoreConflict) {
			writeErr(w, http.StatusConflict, "已经有同名技能了，先改名或删除它再恢复")
			return
		}
		if errors.Is(err, core.ErrSkillNotFound) {
			writeErr(w, http.StatusNotFound, "这个已删除的技能不存在")
			return
		}
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ServeSkills lists the managed skills for the skill page's ownership badges.
func ServeSkills(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	items, err := core.ListManagedSkills(projectID(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []core.ManagedSkill{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

// ServeSkillAction deletes or moves one managed skill:
//   - DELETE /api/self-improve/skills/{name}
//   - POST   /api/self-improve/skills/{name}/scope  {"scope":"global"|"project"}
//
// The name in the path is the CURRENT directory name (the identity the panel
// and the loop use). A skill has no inline rename/description edit any more:
// it is a markdown file, so the panel opens SKILL.md in the file viewer and
// the file itself is the editor.
//
// The scope move mirrors the memory card's 升为全局 / 降为项目: a move, not a
// copy; `scope` is the TARGET, which also fixes the source (to global takes
// the project's copy, to project takes the global one).
//
// Delete is not a purge: the skill leaves the list and injection at once but
// stays on disk in 回收站 for the retention window, where it can be restored.
// The UI confirms first.
func ServeSkillAction(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/self-improve/skills/"), "/")
	name, action, hasSlash := strings.Cut(rest, "/")
	if hasSlash {
		if action != "scope" || name == "" {
			writeErr(w, http.StatusNotFound, "接口不存在")
			return
		}
		if !httpx.RequireMethod(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Scope string `json:"scope"`
		}
		if !httpx.DecodeJSON(w, r, &body) {
			return
		}
		target := core.Scope(strings.TrimSpace(body.Scope))
		if target != core.ScopeGlobal && target != core.ScopeProject {
			writeErr(w, http.StatusBadRequest, "scope 只能是 global 或 project")
			return
		}
		pid := projectID(r)
		if target == core.ScopeProject && pid <= 0 {
			writeErr(w, http.StatusBadRequest, "当前目录不是项目，无法降为项目技能")
			return
		}
		moved, err := core.MoveManagedSkillScope(name, pid, target)
		if err != nil {
			switch {
			case errors.Is(err, core.ErrSkillNotFound):
				writeErr(w, http.StatusNotFound, "这个技能不存在")
			case errors.Is(err, core.ErrSkillScopeConflict):
				writeErr(w, http.StatusConflict, "目标作用域里已经有同名技能")
			case errors.Is(err, core.ErrSkillNeedsProject):
				writeErr(w, http.StatusBadRequest, "当前目录不是项目，无法在作用域之间搬移这个技能")
			default:
				writeSkillErr(w, err)
			}
			return
		}
		httpx.WriteJSON(w, http.StatusOK, moved)
		return
	}
	if !httpx.RequireMethod(w, r, http.MethodDelete) {
		return
	}
	if name == "" {
		writeErr(w, http.StatusNotFound, "接口不存在")
		return
	}
	scope, pid, ok, err := findManagedSkill(name, projectID(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "这个技能不存在")
		return
	}

	if delErr := core.DeleteManagedSkill(scope, pid, name, core.DeletedByUser, ""); delErr != nil {
		writeSkillErr(w, delErr)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// findManagedSkill locates a managed skill by its directory name across the
// scopes visible to this project. Unlike memory ids, a skill name is NOT
// globally unique (a global and a project skill can share a name), so the
// project scope wins: that is the one the user was looking at.
func findManagedSkill(name string, pid int64) (core.Scope, int64, bool, error) {
	skills, err := core.ListManagedSkills(pid)
	if err != nil {
		return "", 0, false, err
	}
	for _, s := range skills {
		if s.Name == name && s.Scope == core.ScopeProject {
			return core.ScopeProject, pid, true, nil
		}
	}
	for _, s := range skills {
		if s.Name == name && s.Scope == core.ScopeGlobal {
			return core.ScopeGlobal, 0, true, nil
		}
	}
	return "", 0, false, nil
}

// writeSkillErr maps a skill delete failure: a vanished skill is 404, anything
// else is a client error.
func writeSkillErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, core.ErrSkillNotFound):
		writeErr(w, http.StatusNotFound, "这个技能不存在")
	default:
		writeErr(w, http.StatusConflict, err.Error())
	}
}

// ServeClearDeletedMemory empties the 已删除 section of the memory tab: every
// deleted entry of both scopes is thrown away at once, without waiting for the
// retention window. Live entries are never touched.
//
//	POST /api/self-improve/memory/clear-deleted
func ServeClearDeletedMemory(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	n, err := core.ClearDeletedMemory(core.ScopeGlobal, 0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	removed := n
	if pid := projectID(r); pid > 0 {
		n, err := core.ClearDeletedMemory(core.ScopeProject, pid)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		removed += n
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"removed": removed})
}

// ServeClearDeletedSkills empties the 已删除 section of the skill tab.
//
//	POST /api/self-improve/deleted-skills/clear
func ServeClearDeletedSkills(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	removed, err := core.ClearDeletedSkills(projectID(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"removed": removed})
}

// ServeMemory lists the confirmed memories for the memory tab: global first,
// then the current project's.
//
// Every entry is returned, including archived ones and entries replaced by a
// newer version: "delete" in the UI is an archive, so the list has to show what
// can be restored. The client filters by status/archived_at.
//
// POST 同一条路由：写一条记忆（内置 MCP 的 memory_write 工具走这里）。它与
// 「夜间整理」那条通道用同一套存储规则（同主题替换、容量上限、敏感内容丢弃、
// 必须带原话出处），所以写入的条目在面板里看起来与整理出来的一模一样。
func ServeMemory(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet, http.MethodPost) {
		return
	}
	if r.Method == http.MethodPost {
		serveMemoryCreate(w, r)
		return
	}
	pid := projectID(r)
	global, err := core.ListMemory(core.ScopeGlobal, 0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	project := []core.MemoryEntry{}
	if pid > 0 {
		project, err = core.ListMemory(core.ScopeProject, pid)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if global == nil {
		global = []core.MemoryEntry{}
	}
	if project == nil {
		project = []core.MemoryEntry{}
	}
	// The injected block size: computed from the same render the prompt gets,
	// so the panel shows what actually reaches the model each turn.
	liveGlobal := liveEntries(global)
	liveProject := liveEntries(project)
	chars, tokens := core.InjectedMemorySize(liveGlobal, liveProject)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"global":        global,
		"project":       project,
		"inject_chars":  chars,
		"inject_tokens": tokens,
	})
}

// liveEntries filters out archived / merged entries: only those are injected.
func liveEntries(list []core.MemoryEntry) []core.MemoryEntry {
	out := make([]core.MemoryEntry, 0, len(list))
	for _, e := range list {
		if e.Live() {
			out = append(out, e)
		}
	}
	return out
}

// serveMemoryCreate writes one memory: POST /api/self-improve/memory.
//
// 内置 MCP 的 memory_write 工具走这里。它与夜间整理那条通道共用同一套存储
// 规则（同主题替换、每个作用域的上限、敏感内容丢弃、必须带来源），所以工具
// 写进来的条目在面板里和整理出来的长得一样、也受同样的保护。
func serveMemoryCreate(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo // 逐字段校验 + 落库 + 回包
	var body struct {
		Scope     string `json:"scope"`
		Kind      string `json:"kind"`
		Subject   string `json:"subject"`
		Content   string `json:"content"`
		Quote     string `json:"quote"`
		SessionID string `json:"session_id"`
		MessageID int64  `json:"message_id"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	subject := strings.TrimSpace(body.Subject)
	content := strings.TrimSpace(body.Content)
	if subject == "" || content == "" {
		writeErr(w, http.StatusBadRequest, "subject 与 content 都不能为空")
		return
	}
	if n := len([]rune(subject)); n > model.MaxMemorySubjectRunes {
		writeErr(w, http.StatusBadRequest,
			fmt.Sprintf("subject 有 %d 个字，超过 %d 字上限", n, model.MaxMemorySubjectRunes))
		return
	}
	if n := len([]rune(content)); n > model.MaxMemoryContentRunes {
		writeErr(w, http.StatusBadRequest,
			fmt.Sprintf("content 有 %d 个字，超过 %d 字上限（记忆会进每一轮提示词，只留一句话）",
				n, model.MaxMemoryContentRunes))
		return
	}

	scope := core.ScopeProject
	switch strings.ToLower(strings.TrimSpace(body.Scope)) {
	case "", string(core.ScopeProject):
	case string(core.ScopeGlobal):
		scope = core.ScopeGlobal
	default:
		writeErr(w, http.StatusBadRequest, "scope 只能是 global 或 project")
		return
	}
	pid := int64(0)
	if scope == core.ScopeProject {
		pid = projectID(r)
		if pid <= 0 {
			writeErr(w, http.StatusBadRequest, "需要指定项目")
			return
		}
	}

	kind := core.MemoryKind(strings.TrimSpace(body.Kind))
	switch kind {
	case core.MemoryPreference, core.MemoryFact, core.MemoryEnvironment:
	default:
		kind = core.MemoryFact
	}
	// 来源是必填的：一条说不出出处的记忆，事后没法核对。原话可以不填（普通
	// 对话里模型往往直接转述），但会话 id 由调用方带上。
	sessionID := strings.TrimSpace(body.SessionID)
	quote := strings.TrimSpace(body.Quote)
	if sessionID == "" && quote == "" {
		writeErr(w, http.StatusBadRequest, "需要 session_id 或 quote 至少一个，说明这条记忆从哪来")
		return
	}
	// 敏感内容过滤：记忆会随每一轮提示词发出去，所以这里再查一遍（模型可能
	// 把密钥原样引用回来）。
	if pat, hit := core.RedactMemoryText(subject + "\n" + content + "\n" + quote); hit {
		writeErr(w, http.StatusBadRequest, "这条记忆里含有敏感内容（"+pat+"），已拒绝")
		return
	}

	now := time.Now()
	entry := core.MemoryEntry{
		Scope:      scope,
		ProjectID:  pid,
		Kind:       kind,
		Subject:    subject,
		Content:    content,
		Confidence: core.ConfidenceFact,
		Sources: []core.MemorySource{{
			SessionID: sessionID,
			MessageID: body.MessageID,
			Quote:     quote,
			At:        now,
		}},
	}
	stored, _, err := core.UpsertMemory(entry, now)
	if err != nil {
		if errors.Is(err, core.ErrMemoryPinned) {
			// 同主题替换撞上了被钉住的条目：钉住 = AI 也不能改内容。
			writeErr(w, http.StatusConflict, "这条记忆已被钉住，AI 不能修改它")
			return
		}
		writeMemoryErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, stored)
}

// ServeMemoryAction edits, archives, restores or moves one memory entry:
//
//	PATCH  /api/self-improve/memory/{id}  {"content":"...","subject":"..."}
//	DELETE /api/self-improve/memory/{id}
//	POST   /api/self-improve/memory/{id}/restore
//	POST   /api/self-improve/memory/{id}/scope   {"scope":"global"|"project"}
//
// Delete is an archive, not a purge (design 8.6): the entry leaves injection
// and can be restored (POST .../restore). An id that exists in neither scope
// answers 404.
// serveMemorySubAction dispatches the POST-only per-entry sub-actions
// (.../restore, .../scope, .../pin, .../purge). It reports whether the path named one
// of them — an unknown action returns false so the caller falls through to the
// PATCH/DELETE path and answers 405/404 as before.
func serveMemorySubAction(w http.ResponseWriter, r *http.Request, id, action string) bool {
	var handle func(http.ResponseWriter, *http.Request, string)
	switch action {
	case "restore":
		handle = serveMemoryRestore
	case "scope":
		handle = serveMemoryScope
	// 图钉：钉住 = 不许删（用户与 AI 都不行），AI 也不能改它的内容。
	case "pin":
		handle = serveMemoryPin
	// 回收站里单条的彻底删除（卡片上的那个图标按钮）：只删已经进回收站的条目。
	case "purge":
		handle = serveMemoryPurge
	default:
		return false
	}
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return true
	}
	if id == "" {
		writeErr(w, http.StatusNotFound, "接口不存在")
		return true
	}
	handle(w, r, id)
	return true
}

func ServeMemoryAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/self-improve/memory/"), "/")
	id, action, hasSlash := strings.Cut(rest, "/")
	if hasSlash {
		if serveMemorySubAction(w, r, id, action) {
			return
		}
	}
	if !httpx.RequireMethod(w, r, http.MethodPatch, http.MethodDelete) {
		return
	}
	if id == "" || hasSlash {
		writeErr(w, http.StatusNotFound, "接口不存在")
		return
	}
	pid := projectID(r)
	scope, projectIDForScope, current, ok, err := findMemory(id, pid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "这条记忆不存在")
		return
	}

	now := time.Now()
	if r.Method == http.MethodDelete {
		// 删除者由调用方声明：浏览器/面板是用户自己删的（默认），内置 MCP 的
		// memory_write 带 deleted_by=ai，面板上标成「AI 删除的」并显示原因。
		by := core.DeletedByUser
		if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("deleted_by")), string(core.DeletedByAI)) {
			by = core.DeletedByAI
		}
		reason := strings.TrimSpace(r.URL.Query().Get("reason"))
		if err = core.DeleteMemory(scope, projectIDForScope, id, by, reason, now); err != nil {
			writeMemoryErr(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	var body struct {
		Content string `json:"content"`
		Subject string `json:"subject"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	// Subject is optional: the edit form only exposes the sentence. An empty
	// subject keeps the current one so a content-only edit cannot silently
	// create a second entry under a blank topic.
	subject := strings.TrimSpace(body.Subject)
	if subject == "" {
		subject = current.Subject
	}
	updated, err := core.EditMemory(scope, projectIDForScope, id, subject, body.Content, now)
	if err != nil {
		writeMemoryErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, updated)
}

// findMemory locates an entry id across the two scopes visible to this project.
// The UI edits by id alone, not by scope, and an id is globally unique.
func findMemory(id string, pid int64) (core.Scope, int64, core.MemoryEntry, bool, error) {
	global, err := core.ListMemory(core.ScopeGlobal, 0)
	if err != nil {
		return "", 0, core.MemoryEntry{}, false, err
	}
	for _, e := range global {
		if e.ID == id {
			return core.ScopeGlobal, 0, e, true, nil
		}
	}
	if pid > 0 {
		project, err := core.ListMemory(core.ScopeProject, pid)
		if err != nil {
			return "", 0, core.MemoryEntry{}, false, err
		}
		for _, e := range project {
			if e.ID == id {
				return core.ScopeProject, pid, e, true, nil
			}
		}
	}
	return "", 0, core.MemoryEntry{}, false, nil
}

// writeMemoryErr maps a memory edit/archive failure: a vanished entry is 404
// (the UI may be showing a list another tab changed), anything else — an empty
// content or subject — is a client error the form should point at.
func writeMemoryErr(w http.ResponseWriter, err error) {
	if errors.Is(err, core.ErrMemoryNotFound) {
		writeErr(w, http.StatusNotFound, "这条记忆不存在")
		return
	}
	if errors.Is(err, core.ErrMemoryPinned) {
		writeErr(w, http.StatusConflict, "这条记忆已被钉住，AI 不能删除或修改它")
		return
	}
	writeErr(w, http.StatusConflict, err.Error())
}

// serveMemoryPin toggles the user's 图钉 on one memory entry.
//
//	POST /api/self-improve/memory/{id}/pin  {"pinned": true|false}
//
// A pinned entry is locked against the review agent: it cannot be deleted
// (by the AI) and the review agent may not replace its content. The user can
// still edit or delete it at will.
func serveMemoryPin(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		Pinned bool `json:"pinned"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	scope, projectIDForScope, _, ok, err := findMemory(id, projectID(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "这条记忆不存在")
		return
	}
	updated, err := core.SetMemoryPinned(scope, projectIDForScope, id, body.Pinned, time.Now())
	if err != nil {
		if errors.Is(err, core.ErrMemoryNotLive) {
			writeErr(w, http.StatusConflict, "只有生效中的记忆才能钉住")
			return
		}
		writeMemoryErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, updated)
}

// serveMemoryRestore brings an archived entry back to the live list.
func serveMemoryRestore(w http.ResponseWriter, r *http.Request, id string) {
	scope, projectIDForScope, _, ok, err := findMemory(id, projectID(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "这条记忆不存在")
		return
	}
	if err = core.RestoreMemory(scope, projectIDForScope, id, time.Now()); err != nil {
		writeMemoryErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// serveMemoryPurge throws one deleted memory away for good — the per-card 删除
// button in the trash. Unlike DeleteMemory (an archive, recoverable during the
// retention window) this is irreversible; the UI confirms first.
//
//	POST /api/self-improve/memory/{id}/purge
func serveMemoryPurge(w http.ResponseWriter, r *http.Request, id string) {
	scope, projectIDForScope, _, ok, err := findMemory(id, projectID(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "这条记忆不存在")
		return
	}
	if err = core.PurgeDeletedMemoryEntry(scope, projectIDForScope, id); err != nil {
		switch {
		case errors.Is(err, core.ErrMemoryNotFound):
			writeErr(w, http.StatusNotFound, "这条记忆不存在")
		case errors.Is(err, core.ErrMemoryNotDeleted):
			writeErr(w, http.StatusConflict, "这条记忆还在生效列表里，请先删除它")
		default:
			writeMemoryErr(w, err)
		}
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// serveMemoryScope moves one entry between 项目 and 全局 (the card's
// 升为全局 / 降为项目 buttons).
//
//	POST /api/self-improve/memory/{id}/scope  {"scope":"global"|"project"}
//
// The target scope decides where the project id comes from: promoting reads
// the entry's own project (the caller may not promote another project's
// memory), demoting lands it in the project the request is scoped to.
func serveMemoryScope(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		Scope string `json:"scope"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	pid := projectID(r)
	var moved core.MemoryEntry
	var err error
	switch core.Scope(strings.TrimSpace(body.Scope)) {
	case core.ScopeGlobal:
		moved, err = core.MoveMemoryScope(id, pid, time.Now())
	case core.ScopeProject:
		if pid <= 0 {
			writeErr(w, http.StatusBadRequest, "当前目录不是项目，无法降为项目记忆")
			return
		}
		moved, err = core.MoveMemoryScope(id, pid, time.Now())
	default:
		writeErr(w, http.StatusBadRequest, "scope 只能是 global 或 project")
		return
	}
	if err != nil {
		switch {
		case errors.Is(err, core.ErrMemoryNotFound):
			writeErr(w, http.StatusNotFound, "这条记忆不存在")
		case errors.Is(err, core.ErrMemoryScopeConflict):
			writeErr(w, http.StatusConflict, "目标作用域里已有一条同主题的记忆")
		case errors.Is(err, core.ErrMemoryNeedsProject):
			writeErr(w, http.StatusBadRequest, "当前目录不是项目，无法在作用域之间搬移这条记忆")
		case errors.Is(err, core.ErrMemoryNotLive):
			writeErr(w, http.StatusConflict, "只有生效中的记忆才能切换作用域")
		default:
			writeMemoryErr(w, err)
		}
		return
	}
	httpx.WriteJSON(w, http.StatusOK, moved)
}
