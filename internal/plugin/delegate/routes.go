package delegate

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"clawbench/internal/httpx"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/plugins"
	"clawbench/internal/store"
)

const prefix = "/api/delegate/"

func mountRoutes(m plugins.Mount) {
	auth := func(path string, handler http.HandlerFunc) {
		m.Auth(prefix+path, func(w http.ResponseWriter, r *http.Request) {
			if middleware.IsMCPTokenRequest(r) {
				r = r.Clone(r.Context())
				r.Header.Set("X-Locale", "zh")
				middleware.WithLocalizer(handler)(w, r)
				return
			}
			handler(w, r)
		})
	}
	auth("groups", groupsRoute)
	auth("groups/", groupsRoute)
	auth("sessions", sessionsRoute)
	auth("sessions/", sessionsRoute)
	auth("context", contextRoute)
	auth("capabilities", capabilitiesRoute)
	auth("tasks", submitRoute)
	auth("tasks/", stopRoute)
	auth("approvals/", approvalRoute)
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	var v invalid
	switch {
	case errors.As(err, &v):
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, v.key, v.data)
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, errMemberMissing):
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "DelegateNotFound")
	case errors.Is(err, errSessionLimit):
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "SessionLimitReached", map[string]any{"MaxCount": model.SessionMaxCount})
	default:
		slog.Error("delegate: request failed", "err", err)
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
	}
}

func projectID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	path, ok := httpx.RequireProject(w, r)
	if !ok {
		return 0, false
	}
	id, err := store.ProjectIDForPath(path)
	if err != nil {
		writeError(w, r, err)
	}
	return id, err == nil
}

// requireUser keeps agents away from the group setup: a lead that could edit it
// could make a read-only member an executing one.
func requireUser(w http.ResponseWriter, r *http.Request) bool {
	if middleware.ClassifyMCPToken(r) == middleware.MCPAuthNone {
		return true
	}
	httpx.WriteLocalizedErrorf(w, r, 403, "DelegateUserOnly")
	return false
}

func importableGroupsRoute(w http.ResponseWriter, r *http.Request, pid int64) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	list, err := listImportableGroups(pid, r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"groups": list})
}

func copyGroupsRoute(w http.ResponseWriter, r *http.Request, pid int64, id string) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var in struct {
		ProjectID int64  `json:"projectId"`
		GroupID   string `json:"groupId"`
	}
	if r.ContentLength != 0 && !httpx.DecodeJSON(w, r, &in) {
		return
	}
	from, to, sourceID := pid, pid, id
	if id == "import" {
		if in.ProjectID == pid {
			httpx.WriteLocalizedErrorf(w, r, 400, "DelegateImportOtherProject")
			return
		}
		from, sourceID = in.ProjectID, in.GroupID
	} else if in.ProjectID != 0 {
		to = in.ProjectID
	}
	if id != "import" {
		sourceID, _, _ = strings.Cut(id, "/")
	}
	created, err := copyGroup(r, from, to, sourceID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, 200, created)
}

func groupReadRoute(w http.ResponseWriter, r *http.Request, pid int64, id string) {
	if id == "" {
		list, err := listGroups(pid)
		if err != nil {
			writeError(w, r, err)
			return
		}
		for i := range list {
			list[i].Issues = groupIssues(r, list[i], pid)
		}
		httpx.WriteJSON(w, 200, map[string]any{"groups": list, "projectId": pid})
		return
	}
	g, err := getGroup(pid, id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	g.Issues = groupIssues(r, g, pid)
	httpx.WriteJSON(w, 200, g)
}

func groupWriteRoute(w http.ResponseWriter, r *http.Request, pid int64, id string) {
	if (r.Method == http.MethodPost) != (id == "") {
		httpx.WriteLocalizedErrorf(w, r, 405, "MethodNotAllowed")
		return
	}
	var g group
	if !httpx.DecodeJSON(w, r, &g) {
		return
	}
	g.ID = id
	if err := saveGroup(&g, pid); err != nil {
		writeError(w, r, err)
		return
	}
	g.Issues = groupIssues(r, g, pid)
	httpx.WriteJSON(w, 200, g)
}

func groupDeleteRoute(w http.ResponseWriter, r *http.Request, pid int64, id string) {
	if _, err := getGroup(pid, id); err != nil {
		writeError(w, r, err)
		return
	}
	if _, err := store.WriteExec("DELETE FROM delegate_groups WHERE id=? AND project_id=?", id, pid); err != nil {
		writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, 200, map[string]bool{"ok": true})
}

func groupsRoute(w http.ResponseWriter, r *http.Request) {
	if !requireUser(w, r) {
		return
	}
	pid, ok := projectID(w, r)
	if !ok {
		return
	}
	id := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, prefix+"groups"), "/")
	if id == "importable" {
		importableGroupsRoute(w, r, pid)
		return
	}
	if id == "import" || strings.HasSuffix(id, "/copy") {
		copyGroupsRoute(w, r, pid, id)
		return
	}
	switch r.Method {
	case http.MethodGet:
		groupReadRoute(w, r, pid, id)
	case http.MethodPost, http.MethodPut:
		groupWriteRoute(w, r, pid, id)
	case http.MethodDelete:
		groupDeleteRoute(w, r, pid, id)
	default:
		httpx.WriteLocalizedErrorf(w, r, 405, "MethodNotAllowed")
	}
}

func ownsSession(r *http.Request, sid string) bool {
	path := middleware.GetProjectFromCookie(r)
	return path != "" && store.GetSessionProjectPath(sid) == path
}

func leadCaller(r *http.Request) (string, bool) {
	id, ok := middleware.MCPSessionID(r)
	if !ok || !ownsSession(r, id) {
		return "", false
	}
	_, err := snapshot(id)
	return id, err == nil
}

func requireLead(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, ok := leadCaller(r)
	if !ok {
		httpx.WriteLocalizedErrorf(w, r, 403, "DelegateLeadOnly")
	}
	return id, ok
}

func contextRoute(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	if _, ok := middleware.MCPSessionID(r); !ok {
		httpx.WriteLocalizedErrorf(w, r, 403, "DelegateLeadOnly")
		return
	}
	_, lead := leadCaller(r)
	httpx.WriteJSON(w, 200, map[string]bool{"lead": lead})
}

func writeTask(w http.ResponseWriter, r *http.Request, lead, id string, limit int, mcp bool) {
	tasks, err := queryTasks(`WHERE id=? AND lead_session_id=? AND EXISTS
		(SELECT 1 FROM chat_sessions s WHERE s.id=lead_session_id AND s.deleted_at IS NULL)`, id, lead)
	if err == nil && len(tasks) != 1 {
		err = sql.ErrNoRows
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeReport(w, r, tasks[0], limit, mcp)
}

func createSessionRoute(w http.ResponseWriter, r *http.Request) {
	if !requireUser(w, r) || !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	pid, ok := projectID(w, r)
	if !ok {
		return
	}
	var in struct {
		GroupID string `json:"groupId"`
	}
	if !httpx.DecodeJSON(w, r, &in) {
		return
	}
	g, err := getGroup(pid, in.GroupID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if issues := groupIssues(r, g, pid); len(issues) != 0 {
		httpx.WriteLocalizedErrorf(w, r, 400, "DelegateGroupUnavailable", map[string]any{"Issues": strings.Join(issues, " / ")})
		return
	}
	title := httpx.T(r, "NewSession")
	if n, numberErr := runtime.NextNumber(middleware.GetProjectFromCookie(r), title); numberErr == nil {
		title = httpx.T(r, "NewSessionN", map[string]any{"N": n})
	}
	out, err := createLead(pid, g, title)
	if err != nil {
		writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, 200, out)
}

func sessionsRoute(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, prefix+"sessions"), "/")
	if lead, action, found := strings.Cut(sid, "/"); found {
		if action == "workers" {
			workersRoute(w, r, lead)
			return
		}
		if action == "member" {
			memberRoute(w, r, lead)
			return
		}
		controlRoute(w, r, lead, action)
		return
	}
	if sid == "" {
		createSessionRoute(w, r)
		return
	}
	readSessionRoute(w, r, sid)
}

func readSessionRoute(w http.ResponseWriter, r *http.Request, sid string) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	mcp := middleware.ClassifyMCPToken(r) == middleware.MCPAuthValid
	if mcp {
		if caller, ok := leadCaller(r); !ok || caller != sid {
			httpx.WriteLocalizedErrorf(w, r, 403, "DelegateLeadOnly")
			return
		}
	}
	if !ownsSession(r, sid) {
		httpx.WriteLocalizedErrorf(w, r, 403, "DelegateNotFound")
		return
	}
	g, err := snapshot(sid)
	if errors.Is(err, sql.ErrNoRows) {
		var parent string
		if !mcp && store.ReadDB().QueryRow("SELECT lead_session_id FROM delegate_members WHERE session_id=?", sid).Scan(&parent) == nil {
			httpx.WriteJSON(w, 200, map[string]any{"delegate": false, "parentId": parent})
			return
		}
		httpx.WriteJSON(w, 200, map[string]bool{"delegate": false})
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	if taskID := r.URL.Query().Get("taskId"); taskID != "" {
		writeTask(w, r, sid, taskID, g.SummaryLimit, mcp)
		return
	}
	state, err := readState(sid, g)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if mcp {
		state.Tasks = state.Tasks[:min(len(state.Tasks), 12)]
		for i := range state.Tasks {
			state.Tasks[i].Task = clip(state.Tasks[i].Task, 80)
			state.Tasks[i].Result = ""
		}
		for i := range state.Members {
			state.Members[i].Brief = clip(state.Members[i].Brief, 160)
		}
		httpx.WriteJSON(w, 200, withAgentNames(state))
		return
	}
	httpx.WriteJSON(w, 200, state)
}

// withAgentNames adds what the lead cannot look up: it only sees agent ids.
func withAgentNames(state sessionState) any {
	type namedMember struct {
		memberState
		AgentName string `json:"agentName"`
	}
	named := make([]namedMember, 0, len(state.Members))
	for _, m := range state.Members {
		named = append(named, namedMember{m, agentName(m.AgentID)})
	}
	return struct {
		sessionState
		Members []namedMember `json:"members"`
	}{state, named}
}

func submitRoute(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	lead, ok := requireLead(w, r)
	if !ok {
		return
	}
	if e := current.Load(); e == nil || e.ctx.Err() != nil || runtime.ShuttingDown() {
		httpx.WriteLocalizedErrorf(w, r, 503, "DelegateUnavailable")
		return
	}
	var in struct {
		Tasks []taskInput `json:"tasks"`
	}
	if !httpx.DecodeJSON(w, r, &in) {
		return
	}
	batch, tasks, err := submit(lead, in.Tasks)
	if err != nil {
		writeError(w, r, err)
		return
	}
	Wake()
	out := make([]map[string]string, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, map[string]string{"id": t.ID, "member": t.Member, "kind": t.Kind, "status": t.Status})
	}
	httpx.WriteJSON(w, 200, map[string]any{"batchId": batch, "tasks": out})
}

func stopRoute(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	id, suffix, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, prefix+"tasks/"), "/")
	if suffix != "stop" {
		writeError(w, r, sql.ErrNoRows)
		return
	}
	var lead string
	if err := store.ReadDB().QueryRow("SELECT lead_session_id FROM delegate_tasks WHERE id=?", id).Scan(&lead); err != nil {
		writeError(w, r, err)
		return
	}
	if !ownsSession(r, lead) {
		httpx.WriteLocalizedErrorf(w, r, 403, "DelegateNotFound")
		return
	}
	if middleware.ClassifyMCPToken(r) == middleware.MCPAuthValid {
		if caller, ok := leadCaller(r); !ok || caller != lead {
			httpx.WriteLocalizedErrorf(w, r, 403, "DelegateLeadOnly")
			return
		}
	}
	e := current.Load()
	if e == nil {
		httpx.WriteLocalizedErrorf(w, r, 503, "DelegateUnavailable")
		return
	}
	if err := e.requestStop(r.Context(), id); err != nil {
		writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, 200, map[string]bool{"ok": true})
}

func approvalRoute(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	lead, ok := requireLead(w, r)
	if !ok {
		return
	}
	var in struct {
		Decision string `json:"decision"`
	}
	if !httpx.DecodeJSON(w, r, &in) {
		return
	}
	if e := current.Load(); e == nil || !e.decide(lead, strings.TrimPrefix(r.URL.Path, prefix+"approvals/"), in.Decision) {
		httpx.WriteLocalizedErrorf(w, r, 400, "DelegateApprovalInvalid")
		return
	}
	httpx.WriteJSON(w, 200, map[string]bool{"ok": true})
}
