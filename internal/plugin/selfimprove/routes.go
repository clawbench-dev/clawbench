package selfimprove

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"clawbench/internal/httpx"
	"clawbench/internal/middleware"
	"clawbench/internal/plugins"
	core "clawbench/internal/selfimprove"
	"clawbench/internal/store"
)

// MountSelfImproveRoutes 挂载自我提升的 HTTP 接口。
func MountSelfImproveRoutes(m plugins.Mount) {
	m.Auth("/api/self-improve/status", ServeStatus)
	m.Auth("/api/self-improve/suggestions", ServeSuggestions)
	m.Auth("/api/self-improve/suggestions/", ServeSuggestionAction)
	m.Auth("/api/self-improve/apply", ServeApply)
	m.Auth("/api/self-improve/run", ServeRun)
	m.Auth("/api/self-improve/sessions/", ServeSessionSummary)
	m.Auth("/api/self-improve/history", ServeHistory)
	m.Auth("/api/self-improve/history/", ServeHistoryAction)
	m.Auth("/api/self-improve/skills", ServeSkills)
	m.Auth("/api/self-improve/skills/checkup", ServeSkillCheckup)
	m.Auth("/api/self-improve/skills/", ServeSkillAction)
	m.Auth("/api/self-improve/memory", ServeMemory)
	m.Auth("/api/self-improve/memory/checkup", ServeMemoryCheckup)
	m.Auth("/api/self-improve/memory/history", ServeMemoryHistory)
	m.Auth("/api/self-improve/memory/history/", ServeMemoryHistoryAction)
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

// ServeSuggestions lists one status bucket. status="" lists everything (used by
// the analysis dedupe, not by the UI).
func ServeSuggestions(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	status := core.Status(strings.TrimSpace(r.URL.Query().Get("status")))
	switch status {
	case "", core.StatusPending, core.StatusAgreed, core.StatusRejected:
	default:
		writeErr(w, http.StatusBadRequest, "未知的状态")
		return
	}
	items, err := core.ListSuggestions(projectID(r), status)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []core.Suggestion{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

// ServeSuggestionAction handles /api/self-improve/suggestions/{id}/decision.
func ServeSuggestionAction(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/self-improve/suggestions/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) != 2 || parts[1] != "decision" || parts[0] == "" {
		writeErr(w, http.StatusNotFound, "接口不存在")
		return
	}
	var body struct {
		Decision string `json:"decision"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	sg, err := core.Default().Decide(parts[0], body.Decision)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, sg)
}

// ServeApply writes the accepted backlog for one project.
func ServeApply(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		ProjectID   int64  `json:"projectId"`
		ProjectPath string `json:"projectPath"`
	}
	// An empty body is valid and means project 0 (globals only).
	_ = httpx.DecodeOptionalJSON(r, &body)
	pid := body.ProjectID
	if pid <= 0 && body.ProjectPath != "" {
		if id, ok, err := store.ProjectIDByPath(body.ProjectPath); err == nil && ok {
			pid = id
		}
	}
	if pid < 0 {
		pid = 0
	}
	applied, failed := core.Default().Apply(r.Context(), pid)
	if failed == nil {
		failed = []core.ApplyFailure{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"applied": applied, "failed": failed})
}

// ServeRun starts one pass in the background: a pass reads this project's
// pending archived / soft-deleted sessions, one model call each, and turns them
// into memory and skill suggestions (all pending until the user decides). The
// UI polls status; the call itself returns immediately because a pass can take
// minutes.
func ServeRun(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		ProjectID   int64  `json:"projectId"`
		ProjectPath string `json:"projectPath"`
	}
	_ = httpx.DecodeOptionalJSON(r, &body)
	pid := body.ProjectID
	if pid <= 0 && body.ProjectPath != "" {
		if id, ok, err := store.ProjectIDByPath(body.ProjectPath); err == nil && ok {
			pid = id
		}
	}
	if pid < 0 {
		pid = 0
	}
	if err := core.Default().RunNow(pid); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"started": true})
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
	// A summary that read NOTHING is not "nothing new to learn": the model was
	// never called on a single message. Confirmations do not change that — they
	// are metadata and the conversation still was not reviewed — but they DO
	// mean something was written, so the 200 path must survive them.
	if res.Messages == 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "SelfImproveNothingToSummarize")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"suggestions": res.Suggestions,
		"skills":      res.Skills,
		"memory":      res.Memory,
		"confirmed":   res.Confirmed,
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

// ServeHistory returns the skill-grouped timeline.
func ServeHistory(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	skills := core.Default().History(projectID(r))
	if skills == nil {
		skills = []core.HistorySkill{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"skills": skills})
}

// ServeHistoryAction handles:
//   - GET  /api/self-improve/history/{skill}?version=<id>   one version + diff
//   - POST /api/self-improve/history/revert                 restore a version
func ServeHistoryAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/self-improve/history/"), "/")
	if rest == "revert" {
		serveRevertSkill(w, r)
		return
	}
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	if rest == "" || strings.Contains(rest, "/") {
		writeErr(w, http.StatusNotFound, "接口不存在")
		return
	}
	versionID := strings.TrimSpace(r.URL.Query().Get("version"))
	if versionID == "" {
		writeErr(w, http.StatusBadRequest, "缺少版本号")
		return
	}
	detail, err := core.Default().VersionDetail(projectID(r), rest, versionID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, detail)
}

// serveRevertSkill restores one skill version (POST .../history/revert).
func serveRevertSkill(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		Skill       string `json:"skill"`
		Version     string `json:"version"`
		ProjectID   int64  `json:"projectId"`
		ProjectPath string `json:"projectPath"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	if body.Skill == "" || body.Version == "" {
		writeErr(w, http.StatusBadRequest, "缺少技能或版本")
		return
	}
	pid := body.ProjectID
	if pid <= 0 && body.ProjectPath != "" {
		if id, ok, err := store.ProjectIDByPath(body.ProjectPath); err == nil && ok {
			pid = id
		}
	}
	if err := core.Default().RevertSkill(pid, body.Skill, body.Version); err != nil {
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

// ServeSkillCheckup runs the skill health report on demand: long-untouched
// skills, descriptions that do not match the body, and skills whose
// descriptions are almost the same text. It only reports; nothing is changed.
//
// The memory tab has had this for a while (memory/checkup); this is its
// counterpart so the two tabs offer the same actions.
func ServeSkillCheckup(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	rep := core.RunSkillCheckup(projectID(r), time.Now())
	httpx.WriteJSON(w, http.StatusOK, rep)
}

// ServeSkillAction edits or deletes one managed skill:
//   - PATCH  /api/self-improve/skills/{name}  {"name":"新名字","description":"新简介"}
//   - DELETE /api/self-improve/skills/{name}
//
// The name in the path is the CURRENT directory name (the identity suggestions
// use). PATCH may rename it; the response carries the skill as it now is.
//
// Unlike memory, delete is a real removal: a skill is a file the user can see
// in the skill list, and the panel has no "archived skills" view to restore
// from. The UI confirms first.
func ServeSkillAction(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPatch, http.MethodDelete) {
		return
	}
	name := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/self-improve/skills/"), "/")
	if name == "" || strings.Contains(name, "/") {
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

	if r.Method == http.MethodDelete {
		if delErr := core.DeleteManagedSkill(scope, pid, name); delErr != nil {
			writeSkillErr(w, delErr)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	var body struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	updated, err := core.EditManagedSkill(scope, pid, name, body.Name, body.Description)
	if err != nil {
		writeSkillErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, updated)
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

// writeSkillErr maps a skill edit/delete failure: a vanished skill is 404, a
// name collision is 409 (the form should say the name is taken), anything else
// is a client error.
func writeSkillErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, core.ErrSkillNotFound):
		writeErr(w, http.StatusNotFound, "这个技能不存在")
	case errors.Is(err, core.ErrSkillNameTaken):
		writeErr(w, http.StatusConflict, "已经有同名技能了")
	default:
		writeErr(w, http.StatusConflict, err.Error())
	}
}

// ServeMemory lists the confirmed memories for the memory tab: global first,
// then the current project's.
//
// Every entry is returned, including archived ones and entries replaced by a
// newer version: "delete" in the UI is an archive, so the list has to show what
// can be restored. The client filters by status/archived_at.
func ServeMemory(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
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
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"global": global, "project": project})
}

// ServeMemoryAction edits or archives one memory entry:
//   - PATCH  /api/self-improve/memory/{id}  {"content":"...","subject":"..."}
//   - DELETE /api/self-improve/memory/{id}
//
// Delete is an archive, not a purge (design 8.6): the entry leaves injection
// and can be restored. An id that exists in neither scope answers 404.
func ServeMemoryAction(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPatch, http.MethodDelete) {
		return
	}
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/self-improve/memory/"), "/")
	if id == "" || strings.Contains(id, "/") {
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
		if err = core.ArchiveMemory(scope, projectIDForScope, id, now); err != nil {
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
	writeErr(w, http.StatusConflict, err.Error())
}

// ServeMemoryCheckup runs the weekly health report on demand: stale entries,
// possible merges and possible global promotions, plus per-scope counts. It
// only reports; nothing is changed.
func ServeMemoryCheckup(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	rep, err := core.RunAndSaveCheckup(projectID(r), time.Now())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rep.Stale == nil {
		rep.Stale = []core.MemoryEntry{}
	}
	if rep.MergeHints == nil {
		rep.MergeHints = []core.MergeHint{}
	}
	if rep.PromoteHints == nil {
		rep.PromoteHints = []core.PromoteHint{}
	}
	httpx.WriteJSON(w, http.StatusOK, rep)
}

// ServeMemoryHistory lists the snapshot history per scope. Memory edits keep a
// whole-scope snapshot before writing, so "revert" is naturally per scope
// (design 7.7 / 8.6): the user picks a version and restores every entry of
// that scope to it.
func ServeMemoryHistory(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	pid := projectID(r)
	groups := []memoryHistoryGroup{{
		Scope:     core.ScopeGlobal,
		ProjectID: 0,
		Versions:  core.ListMemoryVersions(core.ScopeGlobal, 0),
	}}
	if pid > 0 {
		groups = append(groups, memoryHistoryGroup{
			Scope:     core.ScopeProject,
			ProjectID: pid,
			Versions:  core.ListMemoryVersions(core.ScopeProject, pid),
		})
	}
	for i := range groups {
		if groups[i].Versions == nil {
			groups[i].Versions = []core.Version{}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"memories": groups})
}

// memoryHistoryGroup is one scope's timeline in GET /memory/history.
type memoryHistoryGroup struct {
	Scope     core.Scope     `json:"scope"`
	ProjectID int64          `json:"projectId"`
	Versions  []core.Version `json:"versions"`
}

// ServeMemoryHistoryAction handles:
//   - GET  /api/self-improve/memory/history/{version}?scope=&project_path=
//   - POST /api/self-improve/memory/history/revert
func ServeMemoryHistoryAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/self-improve/memory/history/"), "/")
	if rest == "revert" {
		if !httpx.RequireMethod(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Scope       string `json:"scope"`
			Version     string `json:"version"`
			ProjectPath string `json:"projectPath"`
		}
		if !httpx.DecodeJSON(w, r, &body) {
			return
		}
		scope, scopeProjectID, ok := memoryScope(r, body.Scope, body.ProjectPath)
		if !ok {
			writeErr(w, http.StatusBadRequest, "作用域无效")
			return
		}
		if strings.TrimSpace(body.Version) == "" {
			writeErr(w, http.StatusBadRequest, "缺少版本号")
			return
		}
		// Prove the version exists first so a bad id is 404, not a conflict
		// raised from inside the write path.
		if _, err := core.ReadMemoryVersion(scope, scopeProjectID, body.Version); err != nil {
			writeErr(w, http.StatusNotFound, "这一版不存在")
			return
		}
		if err := core.RevertMemoryScope(scope, scopeProjectID, body.Version, time.Now()); err != nil {
			writeMemoryErr(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"reverted": true})
		return
	}
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	if rest == "" || strings.Contains(rest, "/") {
		writeErr(w, http.StatusNotFound, "接口不存在")
		return
	}
	scope, scopeProjectID, ok := memoryScope(r, r.URL.Query().Get("scope"), "")
	if !ok {
		writeErr(w, http.StatusBadRequest, "作用域无效")
		return
	}
	entries, err := core.ReadMemoryVersion(scope, scopeProjectID, rest)
	if err != nil {
		writeErr(w, http.StatusNotFound, "这一版不存在")
		return
	}
	if entries == nil {
		entries = []core.MemoryEntry{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

// memoryScope resolves a requested scope for the memory history endpoints.
// Global is project 0; project scope needs a positive project id, taken from
// a body projectPath when present, else the usual query/cookie resolution.
// Anything else is a client error — an unknown scope must not silently fall
// back to global and show the wrong timeline.
func memoryScope(r *http.Request, raw string, bodyPath string) (core.Scope, int64, bool) {
	switch strings.TrimSpace(raw) {
	case string(core.ScopeGlobal):
		return core.ScopeGlobal, 0, true
	case string(core.ScopeProject):
		pid := int64(0)
		if strings.TrimSpace(bodyPath) != "" && store.ReadDBReady() {
			if id, ok, err := store.ProjectIDByPath(bodyPath); err == nil && ok {
				pid = id
			}
		}
		if pid <= 0 {
			pid = projectID(r)
		}
		if pid <= 0 {
			return "", 0, false
		}
		return core.ScopeProject, pid, true
	}
	return "", 0, false
}
