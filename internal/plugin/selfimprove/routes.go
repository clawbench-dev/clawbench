package selfimprove

import (
	"net/http"
	"strconv"
	"strings"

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
	m.Auth("/api/self-improve/history", ServeHistory)
	m.Auth("/api/self-improve/history/", ServeHistoryAction)
	m.Auth("/api/self-improve/skills", ServeSkills)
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

// ServeRun starts one pass in the background. The UI polls status; the call
// itself returns immediately because a pass can take minutes.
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
