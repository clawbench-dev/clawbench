//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"clawbench/internal/cardreq"

	"clawbench/internal/ai"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/service"
)

// overviewSession is one row of the cross-project overview response.
type overviewSession struct {
	ID                string                     `json:"id"`
	Title             string                     `json:"title"`
	Backend           string                     `json:"backend"`
	AgentID           string                     `json:"agentId"`
	AgentName         string                     `json:"agentName,omitempty"`
	AgentAvatar       string                     `json:"agentAvatar,omitempty"`
	AgentTakeoverFrom string                     `json:"agentTakeoverFrom,omitempty"`
	Model             string                     `json:"model"`
	SessionType       string                     `json:"sessionType,omitempty"`
	Running           bool                       `json:"running"`
	PendingCard       bool                       `json:"pendingCard"`
	UnreadCount       int                        `json:"unreadCount"`
	UpdatedAt         time.Time                  `json:"updatedAt"`
	GroupMembers      []model.GroupMemberPreview `json:"groupMembers,omitempty"`
}

// overviewProjectGroup is one project card: either a group with active rows,
// or (via LastActiveAt) a project that was merely touched inside the recency
// window and therefore renders collapsed.
type overviewProjectGroup struct {
	Name     string            `json:"name"`
	Sessions []overviewSession `json:"sessions"`
	// LastActiveAt is set ONLY on groups that have no active session (they
	// exist because the project was touched inside the recency window). It
	// is what the collapsed card shows instead of a session count.
	LastActiveAt string `json:"lastActiveAt,omitempty"`
}

// ServeSessionsOverview handles GET /api/ai/sessions/overview.
// Returns sessions across ALL projects that are running, pending approval, or
// have unread messages, grouped by project name, PLUS projects that merely saw
// activity inside the recency window (those groups carry `lastActiveAt` and no
// sessions). Requires auth (session cookie); no project cookie needed since it
// spans projects.
func ServeSessionsOverview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}
	sessions, err := service.GetOverviewSessions()
	if err != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("failed to load overview sessions")))
		return
	}
	runningIDs := service.GetRunningSessionIDs()
	runningSet := make(map[string]bool, len(runningIDs))
	for _, id := range runningIDs {
		runningSet[id] = true
	}
	// The caller's project decides which agents it can resolve itself: this
	// endpoint spans projects, so a row's agent may be scoped to the session's
	// project and invisible in GET /api/agents here (see agentDisplayIdentity).
	// Scoping is judged against the CALLER, not the session's project, because
	// that is what the client's lookup sees.
	callerProject := middleware.GetProjectFromCookie(r)
	groups, groupIDs, total := buildOverviewGroups(sessions, runningSet,
		cardreq.Default().PendingSessionIDs(), callerProject)
	// A project whose directory is gone cannot be opened, so it has no place in
	// this list: its sessions would be dead rows the user can only stare at.
	// Dropping the card keeps the overview to projects that actually exist —
	// the same rule the recent-project cards below follow.
	groups, total = dropMissingProjectDirs(groups, total)
	attachOverviewGroupMembers(groups, groupIDs)
	groups = appendRecentProjectCards(groups, callerProject)
	writeJSON(w, http.StatusOK, map[string]any{"projects": groups, "total": total})
}

// dropMissingProjectDirs removes groups whose project directory no longer
// exists and adjusts the session total to match what is actually returned.
func dropMissingProjectDirs(groups []*overviewProjectGroup, total int) ([]*overviewProjectGroup, int) {
	kept := make([]*overviewProjectGroup, 0, len(groups))
	for _, g := range groups {
		if !projectDirExists(g.Name) {
			total -= len(g.Sessions)
			continue
		}
		kept = append(kept, g)
	}
	return kept, total
}

// projectDirExists reports whether path is a directory that still exists.
func projectDirExists(path string) bool {
	if path == "" {
		return false
	}
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// buildOverviewGroups keeps only rows worth showing (running, pending approval
// or unread) and groups them by project in first-seen order.
func buildOverviewGroups(sessions []model.ChatSession, runningSet, pendingSet map[string]bool, callerProject string) ([]*overviewProjectGroup, []string, int) {
	groups := []*overviewProjectGroup{}
	groupByName := map[string]*overviewProjectGroup{}
	groupIDs := []string{}
	total := 0
	for _, s := range sessions {
		running := runningSet[s.ID]
		pending := pendingSet[s.ID]
		if !running && !pending && s.UnreadCount <= 0 {
			continue
		}
		g, ok := groupByName[s.ProjectPath]
		if !ok {
			g = &overviewProjectGroup{Name: s.ProjectPath}
			groupByName[s.ProjectPath] = g
			groups = append(groups, g)
		}
		if service.IsGroupSessionType(s.SessionType) {
			groupIDs = append(groupIDs, s.ID)
		}
		agentName, agentAvatar := "", ""
		if s.AgentID != "" {
			agentName, agentAvatar = agentDisplayIdentity(s.AgentID, callerProject)
		}
		g.Sessions = append(g.Sessions, overviewSession{
			ID:                s.ID,
			Title:             s.Title,
			Backend:           s.Backend,
			AgentID:           s.AgentID,
			AgentName:         agentName,
			AgentAvatar:       agentAvatar,
			AgentTakeoverFrom: s.AgentTakeoverFrom,
			Model:             s.Model,
			SessionType:       s.SessionType,
			Running:           running,
			PendingCard:       pending,
			UnreadCount:       s.UnreadCount,
			UpdatedAt:         s.UpdatedAt,
		})
		total++
	}
	return groups, groupIDs, total
}

// attachOverviewGroupMembers adds the active-member preview to group rows. One
// batch query for all groups on this page (attachGroupMembers works on
// model.ChatSession, so this path inlines the lookup).
func attachOverviewGroupMembers(groups []*overviewProjectGroup, groupIDs []string) {
	membersByGroup, err := service.GroupMembersForGroups(groupIDs)
	if err != nil {
		slog.Warn("failed to load overview group members", "error", err)
		return
	}
	for gi := range groups {
		for si := range groups[gi].Sessions {
			if members := membersByGroup[groups[gi].Sessions[si].ID]; len(members) > 0 {
				groups[gi].Sessions[si].GroupMembers = members
			}
		}
	}
}

// appendRecentProjectCards adds the projects with recent activity but no
// active session right now, so yesterday's work stays one tap away. Excluding
// the caller's own project (it is already the main list) and the projects
// already grouped above (their cards carry rows) keeps one card per project.
// Capped by chat.recent_project_cards_max_count AFTER both exclusions, so the
// cap counts what is actually displayed.
func appendRecentProjectCards(groups []*overviewProjectGroup, callerProject string) []*overviewProjectGroup {
	activePaths := make(map[string]bool, len(groups))
	for _, g := range groups {
		activePaths[g.Name] = true
	}
	recent, err := service.ListRecentlyActiveProjects(callerProject)
	if err != nil {
		slog.Warn("failed to load recently active projects", "error", err)
		return groups
	}
	limit := model.ChatRecentProjectCardsMaxCount
	if limit <= 0 {
		limit = 10
	}
	for _, rp := range recent {
		if activePaths[rp.Path] {
			continue
		}
		// A recent project can be a leftover whose directory was deleted (or a
		// drive that is not mounted): its card could never be opened, so it must
		// not consume a slot either.
		if !projectDirExists(rp.Path) {
			continue
		}
		if len(groups) >= limit {
			break
		}
		groups = append(groups, &overviewProjectGroup{Name: rp.Path, LastActiveAt: rp.LastActiveAt})
		activePaths[rp.Path] = true
	}
	return groups
}

// decorateSessionRows fills the derived fields every session-list response
// carries: live run state, pending-approval state, tags, group member previews
// and the agent display identity. Shared by the current project's list and the
// read-only cross-project list so the two can never drift apart.
func decorateSessionRows(sessions []model.ChatSession, projectPath string) {
	// Batch-check running state: single mutex acquisition instead of N
	runningIDs := service.GetRunningSessionIDs()
	runningSet := make(map[string]bool, len(runningIDs))
	for _, id := range runningIDs {
		runningSet[id] = true
	}
	// Batch-check pending answerable cards (a confirm card waiting for the user):
	// the card registry is the single source for every producer (MCP tool
	// confirmations, ACP permission requests, future blocking questions).
	pendingCardSet := cardreq.Default().PendingSessionIDs()
	for i := range sessions {
		sessions[i].Running = runningSet[sessions[i].ID]
		sessions[i].PendingCard = pendingCardSet[sessions[i].ID]
	}
	attachSessionTags(sessions)
	attachGroupMembers(sessions)
	attachAgentIdentity(sessions, projectPath)
	attachModelNames(sessions)
}

// sessionPageCursor builds the keyset cursor for the last row of a page. The
// timestamp comes from the column the requested sort orders by, and the
// trailing flags carry every other sort key so the next page neither duplicates
// nor skips a row.
func sessionPageCursor(last model.ChatSession, spec service.SessionSortSpec) (cursor string, id string, pinned int, sortOrder int) {
	t := last.UpdatedAt
	if service.SessionCursorColumn(spec) == "created_at" {
		t = last.CreatedAt
	}
	if last.Pinned {
		pinned = 1
	}
	sortOrder = last.SortOrder
	return t.Format("2006-01-02T15:04:05Z"), last.ID, pinned, sortOrder
}

// sessionPageParams is the shared limit/cursor/sort parsing for both the
// project list and the global list. defaultLimit 0 keeps the project list's
// full-list mode when the caller omits limit; maxLimit > 0 caps page size.
type sessionPageParams struct {
	limit           int
	cursor          string
	cursorID        string
	cursorPinned    *bool
	cursorSortOrder *int
	cursorProjectID *int64
	sort            service.SessionSortSpec
}

func parseSessionPageParams(r *http.Request, defaultLimit, maxLimit int) sessionPageParams {
	p := sessionPageParams{limit: defaultLimit}
	if l := r.URL.Query().Get("limit"); l != "" {
		if v, err := strconv.Atoi(l); err == nil && v > 0 {
			p.limit = v
		}
	}
	if maxLimit > 0 && p.limit > maxLimit {
		p.limit = maxLimit
	}
	p.cursor = r.URL.Query().Get("cursor")
	p.cursorID = r.URL.Query().Get("cursor_id")
	if raw := r.URL.Query().Get("cursor_pinned"); raw != "" {
		v := raw == "1" || strings.EqualFold(raw, "true")
		p.cursorPinned = &v
	}
	if raw := r.URL.Query().Get("cursor_sort_order"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil {
			p.cursorSortOrder = &v
		}
	}
	if raw := r.URL.Query().Get("cursor_project_id"); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
			p.cursorProjectID = &v
		}
	}
	// sort=recent|created|manual; omitted falls back to the server's
	// chat.session_sort_recent switch so older clients keep their behavior.
	sortMode := r.URL.Query().Get("sort")
	if sortMode == "" {
		if model.ChatSessionSortRecent {
			sortMode = service.SessionSortRecent
		} else {
			sortMode = service.SessionSortCreated
		}
	}
	p.sort = service.SessionSortSpec{
		Mode:      service.NormalizeSessionSortMode(sortMode),
		HideEmpty: r.URL.Query().Get("hide_empty") == "1",
	}
	if p.cursor != "" {
		// Frontend sends ISO 8601; SQLite stores "YYYY-MM-DD HH:MM:SS".
		p.cursor = strings.ReplaceAll(p.cursor, "T", " ")
		p.cursor = strings.TrimSuffix(p.cursor, "Z")
		p.cursor = strings.TrimSuffix(p.cursor, "+00:00")
	}
	return p
}

// writeSessionPageResponse writes the shared list response shape, adding the
// keyset cursor of the last returned row for the next page.
//
// hiddenEmptyCount is non-nil only when the caller asked for hide_empty=1: it
// is how many empty sessions that switch is dropping, so the footer can show
// the "已隐藏 N 个空会话" bar and offer to unhide them.
func writeSessionPageResponse(w http.ResponseWriter, sessions []model.ChatSession, hasMore bool, totalCount *int, hiddenEmptyCount *int, spec service.SessionSortSpec) {
	resp := map[string]interface{}{
		"sessions": sessions,
		"hasMore":  hasMore,
	}
	if totalCount != nil {
		resp["totalCount"] = *totalCount
	}
	if hiddenEmptyCount != nil {
		resp["hiddenEmptyCount"] = *hiddenEmptyCount
	}
	if len(sessions) > 0 {
		last := sessions[len(sessions)-1]
		cur, id, pinned, sortOrder := sessionPageCursor(last, spec)
		resp["nextCursor"] = cur
		resp["nextCursorId"] = id
		resp["nextCursorPinned"] = pinned
		resp["nextCursorSortOrder"] = sortOrder
		if len(spec.ProjectOrder) > 0 {
			// Grouped list cursor: the frozen project ranking + the last row's
			// project id. The client echoes both back; the next page reuses the
			// ranking verbatim, so a message sent mid-scroll cannot reshuffle
			// the groups or skip one.
			resp["nextCursorProjectId"] = last.ProjectID
			resp["nextCursorProjectOrder"] = strings.Join(int64sToStrings(spec.ProjectOrder), ",")
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// int64sToStrings renders the frozen project ranking for the cursor string.
func int64sToStrings(ids []int64) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, strconv.FormatInt(id, 10))
	}
	return out
}

// parseProjectOrder decodes the comma-separated frozen project ranking the
// grouped global list hands back in its cursor ("3,1,7"). Anything unparsable
// is ignored (the caller then recomputes the ranking).
func parseProjectOrder(raw string) []int64 {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	order := make([]int64, 0, len(parts))
	for _, part := range parts {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil {
			return nil
		}
		order = append(order, id)
	}
	return order
}

// ServeGlobalSessions handles GET /api/ai/sessions/global: a paginated list of
// every project's visible non-archived sessions, ordered by the requested sort
// (pinned first, then activity / creation; empty sessions are dropped when
// asked). Spans projects, so the caller's project cookie is never a filter —
// it only resolves agent identity and, with group_by_project=1, lifts the
// caller's project to the front of the grouped list.
func ServeGlobalSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}
	params := parseSessionPageParams(r, 30, 200)
	spec := params.sort
	spec.Cursor = params.cursor
	spec.CursorID = params.cursorID
	spec.CursorPinned = params.cursorPinned
	spec.CursorProjectID = params.cursorProjectID
	spec.TagName = strings.TrimSpace(r.URL.Query().Get("tag"))
	callerProject := middleware.GetProjectFromCookie(r)
	if r.URL.Query().Get("group_by_project") == "1" {
		// group_by_project=1: the frozen project ranking comes from the cursor
		// when present (same paging session), otherwise it is computed once
		// for this first page: caller's project first, then the rest by their
		// most recent activity.
		if order := parseProjectOrder(r.URL.Query().Get("cursor_project_order")); len(order) > 0 {
			spec.ProjectOrder = order
		} else {
			var currentID int64
			if callerProject != "" {
				if id, ok, err := service.ProjectIDByPath(callerProject); err == nil && ok {
					currentID = id
				}
			}
			order, err := service.GlobalProjectOrder(currentID)
			if err != nil {
				model.WriteError(w, model.Internal(fmt.Errorf("failed to load global sessions")))
				return
			}
			spec.ProjectOrder = order
		}
	}
	sessions, hasMore, err := service.GetGlobalSessionsPaged(params.limit, params.cursor, params.cursorID, params.cursorPinned, spec)
	if err != nil {
		if errors.Is(err, service.ErrIncompleteCursor) {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		model.WriteError(w, model.Internal(fmt.Errorf("failed to load global sessions")))
		return
	}
	decorateSessionRows(sessions, callerProject)
	attachWorkflowAgents(sessions, callerProject)
	attachWorkflowRuns(sessions)
	var hiddenEmpty *int
	if spec.HideEmpty {
		if n, herr := service.GetGlobalHiddenEmptySessionCount(spec.TagName); herr == nil {
			hiddenEmpty = &n
		}
	}
	writeSessionPageResponse(w, sessions, hasMore, nil, hiddenEmpty, spec)
}

// ServeSessions handles GET (list) and POST (create) for chat sessions.
func ServeSessions(w http.ResponseWriter, r *http.Request) { //nolint:gocognit,gocyclo // multi-method session handler
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	switch r.Method {
	case http.MethodGet:
		// Optional tag filter: restricts the page to sessions carrying this tag
		// (visible in this project), applied server-side so pagination stays
		// correct. Limit/cursor parsing is shared with the global list.
		tagName := strings.TrimSpace(r.URL.Query().Get("tag"))
		params := parseSessionPageParams(r, 0, 0)
		limit := params.limit
		cursor := params.cursor
		cursorID := params.cursorID
		cursorSortOrder := params.cursorSortOrder
		cursorPinned := params.cursorPinned

		var sessions []model.ChatSession
		var hasMore bool
		var err error
		spec := params.sort
		spec.Cursor = params.cursor
		spec.CursorID = params.cursorID
		spec.CursorPinned = params.cursorPinned
		spec.CursorSortOrder = params.cursorSortOrder

		if limit > 0 {
			sessions, hasMore, err = service.GetSessionsPaged(projectPath, "", limit, cursor, cursorID, cursorSortOrder, cursorPinned, tagName, spec)
		} else {
			sessions, err = service.GetSessions(projectPath, "", spec)
			hasMore = false
			if err == nil && tagName != "" {
				sessions, err = service.FilterSessionsByTag(sessions, projectPath, tagName)
			}
		}
		if err != nil {
			model.WriteError(w, model.Internal(fmt.Errorf("failed to load sessions")))
			return
		}
		decorateSessionRows(sessions, projectPath)
		attachWorkflowAgents(sessions, projectPath)
		attachWorkflowRuns(sessions)
		totalCount, _ := service.GetSessionCount(projectPath)
		var hiddenEmpty *int
		if spec.HideEmpty {
			if n, herr := service.GetHiddenEmptySessionCount(projectPath, tagName); herr == nil {
				hiddenEmpty = &n
			}
		}
		writeSessionPageResponse(w, sessions, hasMore, &totalCount, hiddenEmpty, spec)

	case http.MethodPost:
		// Check session count limit before creating (0 = unlimited)
		if model.SessionMaxCount > 0 {
			if count, cerr := service.GetSessionCount(projectPath); cerr == nil && count >= model.SessionMaxCount {
				writeLocalizedErrorf(w, r, http.StatusConflict, "SessionLimitReached", map[string]any{jsonMaxCount: model.SessionMaxCount})
				return
			}
		}

		var req struct {
			Title   string `json:"title"`
			Backend string `json:"backend"`
			AgentID string `json:"agentId"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxChatBodySize)
		if !decodeJSON(w, r, &req) {
			return
		}
		backend := req.Backend
		agentID := req.AgentID
		resolvedAgentID := agentID
		agentSource := "default"
		// Server-side fallback for the disabled-agent picker filter: an old
		// client (or a race) must not open a NEW session on an agent the user
		// disabled. Only an EXPLICIT agent choice is checked — the default
		// fallback can never be disabled (the PATCH guard refuses it).
		if agentID != "" {
			a := model.GetAgent(agentID)
			if a != nil && a.Disabled {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, "AgentDisabled")
				return
			}
			// Server-side fallback for the project-scope picker filter: a
			// project-only agent must not be used to open a NEW session from a
			// different project. Same reasoning as the disabled check above.
			if a != nil && !agentVisibleInProject(a, projectPath) {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, "AgentNotInProject")
				return
			}
		}
		backend2, _, _, ok := resolveAgentConfig(agentID)
		if !ok {
			writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "NoAgentsAvailable")
			return
		}
		if backend2 != "" {
			backend = backend2
		}
		// Don't pre-fill agent default model into session — leave model empty so
		// the frontend falls back to the global localStorage preference, making the
		// user's model choice persist across projects. The model will be persisted
		// to the session only when the user explicitly sends a message with a modelId.
		agentModel := ""
		if resolvedAgentID == "" {
			// Scope-aware default: model.GetDefaultAgentID() can be an agent
			// scoped to another project (AgentList[0] fallback), so resolve to
			// the first agent visible HERE. See resolveDefaultAgentForProject.
			resolvedAgentID = resolveDefaultAgentForProject(projectPath)
			if resolvedAgentID == "" {
				writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "NoAgentsAvailable")
				return
			}
		}
		// If user explicitly specified an agent, mark source as "user"
		if agentID != "" {
			agentSource = "user"
		}
		if backend == "" {
			backend = "codebuddy"
		}
		title := req.Title
		// A caller-supplied title is deliberately chosen; only the generated
		// "NewSession N" placeholder may be replaced by first-message auto-titling.
		lockTitle := title != ""
		if title == "" {
			title = newUnnamedSessionTitle(r, projectPath)
		}
		createSession := service.CreateSession
		if lockTitle {
			createSession = service.CreateSessionWithLockedTitle
		}
		sessionID, err := createSession(projectPath, backend, title, resolvedAgentID, agentModel, agentSource, "chat")
		if err != nil {
			model.WriteError(w, model.Internal(fmt.Errorf("failed to create session")))
			return
		}
		// A brand-new session for an agent that has never reported its
		// capabilities starts the background probe, so the model/mode/thinking
		// pickers are not empty until the first message. Fire-and-forget: the
		// response below must not wait for a process to start.
		maybeAutoProbeAgentState(model.GetAgent(resolvedAgentID), projectPath)
		setSessionID(w, r, sessionID)
		// Return session count for UI indicator, plus the persisted
		// auto-approve flag (initialized from the agent's configured default) so
		// the frontend reflects server state instead of re-deriving it.
		sessionCount, _ := service.GetSessionCount(projectPath)
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "sessionId": sessionID, jsonBackend: backend, jsonAgentID: resolvedAgentID, "sessionCount": sessionCount, "title": title, "autoApprove": service.GetSessionAutoApprove(sessionID)})

	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// newUnnamedSessionTitle builds the localized placeholder title for a session
// the caller did not name, numbering it per project.
//
// Numbering is per project: the new unnamed session takes
// max(existing numbered unnamed sessions) + 1, so unnamed sessions are numbered
// 1, 2, 3, ... regardless of agent. Explicitly-named sessions don't affect it.
//
// Every unnamed-session creation path must go through here — the manual
// "new session" POST and the implicit creation when a project has no sessions
// at all (AIChat GET). Two paths numbering independently would both hand out
// the same number.
func newUnnamedSessionTitle(r *http.Request, projectPath string) string {
	n, err := service.NextSessionNumber(projectPath, T(r, "NewSession"))
	if err != nil {
		return T(r, "NewSession")
	}
	return T(r, "NewSessionN", map[string]any{"N": n})
}

// ServeSessionsReorder handles PUT /api/ai/sessions/reorder — persists a manual
// drag order for the current project's chat sessions (#492).
//
// The body carries the visible order as `{ids: [...]}`; each session's
// sort_order becomes its index. The client can only reorder rows it has loaded,
// so ids is a prefix of the project's sessions — the untouched tail is
// renumbered after the prefix in its previous relative order (see
// service.ReorderSessions).
func ServeSessionsReorder(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	if !requireMethod(w, r, http.MethodPut) {
		return
	}
	var req struct {
		IDs []string `json:"ids"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxChatBodySize)
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := service.ReorderSessions(projectPath, req.IDs); err != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("failed to reorder sessions")))
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

// ArchiveSession handles DELETE for archiving a single session.
func ArchiveSession(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	if !requireMethod(w, r, http.MethodDelete) {
		return
	}

	sessionID, ok := requireSessionID(w, r)
	if !ok {
		return
	}

	projectPath, ok = resolveArchiveProjectPath(w, r, sessionID, projectPath)
	if !ok {
		return
	}

	// A workflow run session can be archived like any other conversation: the
	// WorkflowRunCancelHook inside service.ArchiveSession ends its run, so the
	// run never stays in a non-terminal state with no visible session.

	// A workflow NODE session (a hidden `workflow_node` row) is one node
	// execution's conversation: the run and the canvas still point at it, and
	// archiving it makes the node view's history 404 while the run keeps
	// listing the execution. The UI hides archive in the node view; this is the
	// server-side half.
	if service.IsWorkflowNodeSession(sessionID) {
		writeLocalizedErrorf(w, r, http.StatusConflict, "WorkflowNodeSessionNotAllowed")
		return
	}

	backend := r.URL.Query().Get("backend")
	if backend == "" {
		backend = "codebuddy"
	}

	// Cancel the running session before archiving to kill the CLI process.
	// This ensures no orphan CLI processes remain after archive.
	if service.IsSessionRunning(sessionID) {
		slog.Info("cancelling running session before archive", "session_id", sessionID)
		service.CancelSession(sessionID)
	}

	// Close the ACP connection for this session before archive
	// (GetSessionAgentID queries WHERE archived=0, so we must read it first)
	// Run in a goroutine because CloseConn calls cmd.Wait() which can
	// block indefinitely if the agent subprocess doesn't exit cleanly,
	// preventing the HTTP response from being sent.
	agentID := service.GetSessionAgentID(sessionID)

	// Capture the owning project BEFORE the row changes: the removal event below
	// is broadcast to every client, and receivers need to know which project lost
	// the row to decide whether it affects their open session.
	removedProject := service.GetSessionProjectPath(sessionID)

	if archiveEmptyIfNeeded(w, r, projectPath, sessionID, agentID) {
		return
	}

	if err := service.ArchiveSession(projectPath, backend, sessionID); err != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("failed to archive session")))
		return
	}

	// Close the ACP connection for a non-empty archived session.
	if agent := model.GetAgent(agentID); agent != nil && agent.SupportsACP() {
		slog.Info("acp: closing connection for archived session", "session_id", sessionID, "agent_id", agentID)
		go ai.GetACPConnManager().CloseConn(sessionID)
	}
	closeGroupMemberConns(sessionID)

	// If that was the project's last session, the server creates the one that
	// takes over — see backfillSessionAfterRemoval. Clients are told about it
	// rather than deciding it themselves.
	replacement := backfillSessionAfterRemoval(r, removedProject)

	// Tell other devices the row left the list. The caller learns this from the
	// response below; without the broadcast, a client with the session open keeps
	// rendering it until it happens to send a message and gets a 404.
	service.BroadcastSessionRemoved(sessionID, removedProject, replacement)

	sessionCount, _ := service.GetSessionCount(projectPath)
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "destroyed": false, "sessionCount": sessionCount, "replacementSessionId": replacement})
}

// resolveArchiveProjectPath 处理 DELETE 的可选 ?project_path=：跨项目列表（全局会话
// 视图）要在不切换工作区 cookie 的情况下操作别的项目的会话。只接受与会话自己
// 所属项目完全一致的取值，与聊天的读/发接口同一条规则。
func resolveArchiveProjectPath(w http.ResponseWriter, r *http.Request, sessionID, projectPath string) (string, bool) {
	qp := service.NormalizeProjectPath(r.URL.Query().Get("project_path"))
	if qp == "" {
		return projectPath, true
	}
	if sp := service.GetSessionProjectPath(sessionID); sp == "" || sp != qp {
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return "", false
	}
	return qp, true
}

// archiveEmptyIfNeeded 处理「空会话直接硬删」这一支，返回 true 表示已经写过响应。
//
// Empty sessions have nothing worth preserving for RAG — hard-delete instead.
// Use GetFinalizedMessageCount to exclude streaming placeholder rows,
// so a session with only a streaming row (e.g. interrupted mid-generation)
// is still considered empty.
//
// 工作流运行会话（主会话）是壳：它自己恒为 0 条聊天记录（对话都在节点会话
// 里），但它背后关联着一整次运行与所有节点会话，绝不能被当成「空会话」硬删
// ——那样会把 task_executions 与运行脱钩。对它永远走软归档。
func archiveEmptyIfNeeded(w http.ResponseWriter, r *http.Request, projectPath, sessionID, agentID string) bool {
	if service.IsWorkflowRunSession(sessionID) {
		return false
	}
	msgCount, err := service.GetFinalizedMessageCount(sessionID)
	if err != nil {
		// Count failure must NOT fall through to the hard-delete branch — the
		// session may have real content and an error returning 0 must never
		// destroy it. Fall back to a regular archive (soft delete).
		slog.Error("archiving session: GetFinalizedMessageCount failed, falling back to soft archive", "session_id", sessionID, "err", err)
		return false
	}
	if msgCount != 0 {
		return false
	}
	archiveEmptySessionHardDelete(w, r, projectPath, sessionID, agentID)
	return true
}

// archiveEmptySessionHardDelete destroys an archived session that has no
// finalized messages. It closes (but does NOT ACP-delete) the agent connection,
// purges RAG chunks, hard-deletes the DB records, and writes the response. The
// empty-session path always terminates the request, so the caller returns
// immediately after invoking it.
//
// This is the ONE deliberate exception to "delete is a soft delete": a session
// with no content has nothing to keep for a retention window, and leaving an
// invisible row behind would only hold a slot in the session limit. Only the
// archive entry point reaches here — the delete endpoint (DestroySession) always
// goes through service.DeleteSession.
func archiveEmptySessionHardDelete(w http.ResponseWriter, r *http.Request, projectPath, sessionID, agentID string) {
	slog.Info("archiving empty session → hard-delete", "session_id", sessionID)

	// Close (but do NOT ACP-delete) the agent connection. The agent-side
	// transcript stays on disk so the session remains recoverable from the
	// external list. Closing alone is safe for empty sessions — their
	// ephemeral mapping is dropped here, and re-discovery happens on the
	// next session/list enumeration.
	// 仅关闭（不 ACP 删除）agent 连接：磁盘上的 agent 会话文件保持原样，
	// 会话仍可从外部列表重新发现。空会话的连接映射在此释放。
	if agent := model.GetAgent(agentID); agent != nil && agent.SupportsACP() {
		slog.Info("acp: closing connection for empty archived session", "session_id", sessionID, "agent_id", agentID)
		go ai.GetACPConnManager().CloseConn(sessionID)
	}
	// A group's members are separate connections keyed by MEMBER row id; close
	// them too so the hard-delete does not leak member agent processes
	// (decision #57). No-op for non-group sessions.
	closeGroupMemberConns(sessionID)

	// Delete RAG chunks (best-effort, no-op if RAG not initialized)
	if chunksDeleted, err := service.PurgeRAGChunksBySessionIDs([]string{sessionID}); err != nil {
		slog.Warn("failed to delete RAG chunks for empty archived session", "session_id", sessionID, "err", err)
	} else if chunksDeleted > 0 {
		slog.Info("deleted RAG chunks for empty archived session", "session_id", sessionID, "chunks", chunksDeleted)
	}

	if err := service.HardDeleteSession(sessionID); err != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("failed to destroy empty session")))
		return
	}

	// Same backfill and broadcast as the soft-archive path: the row left the
	// list, and every other device must drop it (and leave it if it is the one
	// open there).
	replacement := backfillSessionAfterRemoval(r, projectPath)
	service.BroadcastSessionRemoved(sessionID, projectPath, replacement)

	sessionCount, _ := service.GetSessionCount(projectPath)
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "destroyed": true, "sessionCount": sessionCount, "replacementSessionId": replacement})
}

// DestroySession handles DELETE for deleting a session. Delete is a soft
// delete: the conversation disappears from the list, from search and cannot be
// resumed, but its rows stay in the database until the cleanup worker removes
// them after the retention period (default 7 days). The agent connection and
// its native transcript are torn down immediately — the user asked for the
// conversation to be gone, and the retention window is only a grace period
// before the database rows are physically purged.
func DestroySession(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	if !requireMethod(w, r, http.MethodDelete) {
		return
	}

	sessionID, ok := requireSessionID(w, r)
	if !ok {
		return
	}

	// Optional ?project_path= (see ArchiveSession): lets the global session
	// list delete another project's session without switching the workspace
	// cookie. Only an exact match with the session's own project is accepted.
	if qp := service.NormalizeProjectPath(r.URL.Query().Get("project_path")); qp != "" {
		if sp := service.GetSessionProjectPathIncludeArchived(sessionID); sp == "" || sp != qp {
			writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
			return
		}
		projectPath = qp
	}

	// A workflow run session can be deleted like any other conversation: the
	// WorkflowRunCancelHook inside service.DeleteSession ends its run, and the
	// run records keep their own copy of the session id (no orphan rows).

	// A workflow NODE session is owned by its run (see ArchiveSession): deleting
	// it would leave the run's node records pointing at a row that no longer
	// exists.
	if service.IsWorkflowNodeSession(sessionID) {
		writeLocalizedErrorf(w, r, http.StatusConflict, "WorkflowNodeSessionNotAllowed")
		return
	}

	// A conversation can be the execution target of scheduled tasks ("in-chat"
	// mode). Deleting it is still allowed — the alternative is making the user
	// edit every task before they may delete a conversation — but the caller
	// must first learn which tasks will be switched back to "one new session
	// per run". The client re-sends with force=1 after confirming.
	if r.URL.Query().Get("force") != "1" && refuseIfBoundToTasks(w, sessionID) {
		return
	}

	// Capture the owning project and agent BEFORE the row is deleted (see
	// ArchiveSession): GetSessionAgentID only sees active rows, and after the
	// UPDATE the row is archived=1. The cookie is only a fallback: the
	// session's own project is what receivers must be told about.
	removedProject := service.GetSessionProjectPathIncludeArchived(sessionID)
	if removedProject == "" {
		removedProject = projectPath
	}
	agentID := service.GetSessionAgentID(sessionID)

	// Claim the row first: DeleteSession's UPDATE is guarded by
	// deleted_at IS NULL, so a second delete (or a concurrent one) gets
	// ErrSessionNotDeleted and stops before repeating the side effects below.
	if err := service.DeleteSession(removedProject, sessionID); err != nil {
		if errors.Is(err, service.ErrSessionNotDeleted) {
			sessionCount, _ := service.GetSessionCount(projectPath)
			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "destroyed": true, "sessionCount": sessionCount, "replacementSessionId": ""})
			return
		}
		model.WriteError(w, model.Internal(fmt.Errorf("failed to delete session")))
		return
	}

	teardownDestroyedSession(sessionID, agentID)

	// Tell other devices the session is gone (see ArchiveSession). If it was the
	// project's last session, the server has already created the replacement.
	replacement := backfillSessionAfterRemoval(r, removedProject)
	service.BroadcastSessionRemoved(sessionID, removedProject, replacement)

	sessionCount, _ := service.GetSessionCount(projectPath)
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "destroyed": true, "sessionCount": sessionCount, "replacementSessionId": replacement})
}

// refuseIfBoundToTasks answers 409 and reports true when scheduled tasks point
// at this session, so the client can ask the user before the delete lands. A
// lookup failure is logged and treated as "not bound": refusing the delete
// because the check itself broke would be worse than letting it through.
func refuseIfBoundToTasks(w http.ResponseWriter, sessionID string) bool {
	names, err := service.TaskNamesBoundToSession(sessionID)
	if err != nil {
		slog.Warn("failed to check task bindings before destroying session",
			slog.String("session_id", sessionID), slog.String("err", err.Error()))
		return false
	}
	if len(names) == 0 {
		return false
	}
	writeJSON(w, http.StatusConflict, map[string]any{
		"ok":        false,
		"code":      "SessionUsedByTasks",
		"taskNames": names,
		"error":     "session is the execution target of scheduled tasks",
	})
	return true
}

// teardownDestroyedSession does the side effects of a session delete: stop the
// running turn, tear down the agent connection (and its native transcript when
// the setting says so), and drop the RAG chunks so the conversation leaves
// search immediately rather than at purge time.
func teardownDestroyedSession(sessionID, agentID string) {
	// Cancel the running session before destroying to kill the CLI process.
	if service.IsSessionRunning(sessionID) {
		slog.Info("cancelling running session before destroy", "session_id", sessionID)
		service.CancelSession(sessionID)
	}

	// Tear down the agent connection. When session.delete_acp_on_destroy is on
	// (the default) the agent is also asked to delete its own session, so the
	// CLI's data directory keeps no transcript for a conversation the user
	// permanently removed. The call is best-effort: an agent without
	// session/delete, or a failing call, is silently ignored (see
	// ACPConn.deleteACPSession).
	deleteNative := model.ConfigInstance.Session.DeleteACPOnDestroy
	if agentID != "" {
		if agent := model.GetAgent(agentID); agent != nil && agent.SupportsACP() {
			slog.Info("acp: tearing down connection for removed session",
				"session_id", sessionID, "agent_id", agentID, "delete_native", deleteNative)
			go acpTeardown(sessionID, deleteNative)
		}
	}
	teardownGroupMemberConns(sessionID, deleteNative)

	// Delete RAG chunks for this session now, not at purge time: the user
	// expects a deleted conversation to vanish from search immediately. The
	// cleanup worker only removes the remaining database rows later.
	// Best-effort — if RAG is not initialized, this is a no-op.
	if chunksDeleted, err := service.PurgeRAGChunksBySessionIDs([]string{sessionID}); err != nil {
		slog.Warn("failed to delete RAG chunks for deleted session", "session_id", sessionID, "err", err)
	} else if chunksDeleted > 0 {
		slog.Info("deleted RAG chunks for deleted session", "session_id", sessionID, "chunks", chunksDeleted)
	}
}

// closeGroupMemberConns closes the ACP connection of every member of a group.
//
// Each member owns a separate connection keyed by the MEMBER row id, so closing
// the group row's connection (what the archive/destroy paths already do) leaves
// every member agent process running. A group's members must be closed by their
// own ids (decision #57). No-op for non-group sessions.
//
// Each close runs in its own goroutine, matching the existing convention:
// CloseConn may block on cmd.Wait() if the agent does not exit cleanly, and the
// HTTP response must not wait on it.
func closeGroupMemberConns(sessionID string) {
	teardownGroupMemberConns(sessionID, false)
}

// teardownGroupMemberConns is closeGroupMemberConns with the permanent-delete
// option: when deleteNative is set, each member's agent is asked to delete its
// own session before the connection is closed. Archiving passes false — an
// archived conversation must stay recoverable from the agent's own list.
func teardownGroupMemberConns(sessionID string, deleteNative bool) {
	if !service.IsGroupSession(sessionID) {
		return
	}
	// Including REMOVED rows: removal closes the connection itself, but a process
	// that died between the DB write and the close would leave one behind, and
	// the group teardown is the last chance to reap it.
	members, err := service.ListGroupMembersIncludingRemoved(sessionID)
	if err != nil {
		slog.Warn("acp: listing group members to close connections failed", "session_id", sessionID, "err", err)
		return
	}
	for _, m := range members {
		slog.Info("acp: tearing down connection for group member",
			"group_id", sessionID, "member_id", m.ID, "delete_native", deleteNative)
		go acpTeardown(m.ID, deleteNative)
	}
}

// acpTeardown is teardownACPConn behind a variable so tests can observe which
// path the destroy handler took (delete vs close) without a live agent process.
var acpTeardown = teardownACPConn

// teardownACPConn releases one ClawBench session's agent connection. With
// deleteNative it first asks the agent to delete its own session
// (ACP session/delete); DeleteSession already skips the call for agents that
// do not implement it and swallows failures, so this stays best-effort.
func teardownACPConn(sessionID string, deleteNative bool) {
	if deleteNative {
		ai.GetACPConnManager().DeleteSession(sessionID)
		return
	}
	ai.GetACPConnManager().CloseConn(sessionID)
}

// getSessionID retrieves session ID from query param or cookie.
func getSessionID(r *http.Request) string {
	if sessionID := r.URL.Query().Get("session_id"); sessionID != "" {
		return sessionID
	}
	cookie, err := r.Cookie(model.ScopedCookieName("chat_session_id"))
	if err != nil {
		return ""
	}
	return cookie.Value
}

// resolveUpdateTargetSession resolves the target session for PATCH
// /api/ai/session/update. An explicit body sessionId wins over the query
// param / cookie: the frontend sends {sessionId, title} in the body, and the
// cookie may point at a different session (another project, or a background
// refresh). Falling back to the cookie there would rename the WRONG session,
// leaving the intended one unlocked so its first message overwrites the title
// — the "renamed title gets clobbered" bug.
//
// Returns ("", false) after writing an error response when the target is
// missing or not owned by the project.
//
// Ownership is enforced on BOTH paths. Previously only the body-sessionId path
// was checked, so `?session_id=<id of another project's session>` bypassed the
// guard entirely (requireSessionID only checks presence) and let a caller
// rewrite or clear another project's session settings — most damagingly its
// tags, which are the first project-visible data written through this endpoint.
// The check is skipped when no project cookie is present, preserving the
// historical lenient behavior for tests and pre-project callers.
func resolveUpdateTargetSession(w http.ResponseWriter, r *http.Request, bodySessionID string) (string, bool) {
	sessionID := bodySessionID
	if sessionID == "" {
		var ok bool
		sessionID, ok = requireSessionID(w, r)
		if !ok {
			return "", false
		}
	}

	// GetSessionProjectPathAny (not GetSessionFullInfo) so an archived session
	// still resolves to its owning project instead of an empty path.
	projectPath, found := service.GetSessionProjectPathAny(sessionID)
	if !found {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "SessionNotFound")
		return "", false
	}
	// Optional ?project_path= (the global session list) overrides the cookie
	// project; only an exact match with the session's own project is accepted.
	if qp := service.NormalizeProjectPath(r.URL.Query().Get("project_path")); qp != "" {
		if projectPath != qp {
			writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
			return "", false
		}
		return sessionID, true
	}
	if cookieProject := middleware.GetProjectFromCookie(r); cookieProject != "" && projectPath != cookieProject {
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return "", false
	}
	return sessionID, true
}

// sessionUpdateRequest is the PATCH /api/ai/session body.
type sessionUpdateRequest struct {
	// SessionID is the request body's explicit target; it overrides the query
	// parameter and the session cookie.
	SessionID string `json:"sessionId"`
	// ProjectPath re-binds the conversation to another EXISTING project
	// (issue #685). The history stays; see moveSessionToProject.
	ProjectPath    string `json:"projectPath"`
	ModeID         string `json:"modeId"`
	ThinkingEffort string `json:"thinkingEffort"`
	ModelID        string `json:"modelId"`
	// ConfigOptions sets agent-specific select options by the agent's own
	// config-option id, e.g. {"fast-mode": "on"}. This is the generic channel
	// for options ClawBench has no dedicated plumbing for (issue #634);
	// mode/model/thinkingEffort keep their own fields because they carry
	// extra behavior (persistence, per-model validation).
	ConfigOptions map[string]string `json:"configOptions"`
	AutoApprove   *bool             `json:"autoApprove"` // pointer: distinguish "not sent" from false
	Cruise        *bool             `json:"cruise"`      // pointer: distinguish "not sent" from false (auto-cruise)
	Title         string            `json:"title"`
	Pinned        *bool             `json:"pinned"` // pointer: distinguish "not sent" from false
	// Tags replaces the session's full tag set when non-nil. A pointer is
	// required here: `"tags": []` (clear all) must be distinguishable from
	// the field being absent (leave tags untouched), which a plain slice
	// cannot express.
	Tags *[]service.SessionTagRef `json:"tags"`
}

// ServeAISessionUpdate handles PATCH /api/ai/session — immediately persists
// session-scoped settings (mode, thinkingEffort, model) so they
// survive page reload even without sending a chat message.
func ServeAISessionUpdate(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo // 多字段 PATCH 的逐项校验与落库
	if !requireMethod(w, r, http.MethodPatch) {
		return
	}
	var req sessionUpdateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	sessionID, ok := resolveUpdateTargetSession(w, r, req.SessionID)
	if !ok {
		return
	}
	// A workflow NODE session (a hidden `workflow_node` row) is one node
	// execution's own conversation, owned by the run. Its settings are edited
	// through PATCH /api/ai/session/settings (the node view's path); this
	// endpoint's fields — title / pin / tags / move / model / mode / effort /
	// cruise — would rewrite state the run and the canvas read back, so a
	// hand-written request must not reach them. The UI hides these actions in
	// the node view.
	if service.IsWorkflowNodeSession(sessionID) {
		writeLocalizedErrorf(w, r, http.StatusConflict, "WorkflowNodeSessionReadOnly")
		return
	}
	// A workflow run session is a normal session row the user can rename, pin,
	// tag, move, archive and delete like any other row. The run's own settings
	// (model / mode / effort / auto-approve / cruise / extra options) are still
	// refused: they belong to the run, not to the user.
	if service.IsWorkflowRunSession(sessionID) &&
		(req.ModeID != "" || req.ThinkingEffort != "" || req.ModelID != "" ||
			len(req.ConfigOptions) > 0 || req.AutoApprove != nil || req.Cruise != nil) {
		writeLocalizedErrorf(w, r, http.StatusConflict, "WorkflowRunSessionReadOnly")
		return
	}
	// Re-bind first (issue #685). The remaining fields below resolve the
	// session AGAIN on their own (model / effort / extra options look the agent
	// up by session, tags are filed under the session's project), so applying
	// the move before them makes those writes land in the new project instead
	// of leaving a half-moved session behind.
	if req.ProjectPath != "" {
		if err := moveSessionToProject(sessionID, req.ProjectPath); err != nil {
			writeSessionMoveError(w, r, err)
			return
		}
	}
	// Non-model fields first, so a model rejection still leaves them applied
	// (a 422 then means "everything else saved, the model was refused"). Running
	// the model earlier would silently drop transport/autoApprove/title/pinned.
	if err := req.applyNonModelFields(sessionID); err != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("failed to save session tags")))
		return
	}

	// Then the model, and only THEN the effort pick that belongs to it (see
	// applySessionSelection for why the order matters).
	selection, ok := applySessionSelection(w, r, sessionID, &req)
	if !ok {
		return
	}
	modelSwitchDeferred := selection.modelSwitchDeferred
	effectiveEffort := selection.effectiveEffort
	effortAccepted := selection.effortAccepted

	resp := map[string]interface{}{"ok": true, "modelSwitchDeferred": modelSwitchDeferred}
	attachConfigOptionsAfterModelSwitch(resp, sessionID, req.ModelID)
	// The level list is per MODEL, so a switch changes the picker's options.
	// The agent reports the new list only inside the set_config_option
	// RESPONSE (no config_option_update follows), so returning it here is what
	// keeps the open drawer in step — without it the drawer keeps showing the
	// previous model's levels until the next turn, and two sessions on the same
	// agent disagree about the same model.
	if req.ModelID != "" && !modelSwitchDeferred {
		if state := thinkingEffortStateAfterModelSwitch(sessionID); state != nil {
			resp["thinkingEffortState"] = state
		}
	}
	if effectiveEffort != "" {
		resp["thinkingEffort"] = effectiveEffort
	}
	if !effortAccepted {
		// The level was rejected by the agent and deliberately NOT persisted.
		// Without this signal the client would keep showing (and re-sending) a
		// pick the server discarded, so the chip would disagree with the agent
		// for the rest of the session.
		resp["thinkingEffortRejected"] = true
	}
	writeJSON(w, http.StatusOK, resp)
}

// sessionSelectionResult reports what the model/effort part of a session update
// did, so the response can describe it without re-deriving anything.
type sessionSelectionResult struct {
	modelSwitchDeferred bool
	effectiveEffort     string
	effortAccepted      bool
}

// applySessionSelection applies the model and then the effort pick that belongs
// to it. ok=false means the response was already written.
//
// The order matters: the registry's level list is per model, so a pick must be
// validated and pushed only once the agent is actually on the model it was made
// for. Applying the pick before the switch (the previous order) validated
// against the OLD model's list — clearing legitimate picks and keeping ones that
// could never run — and pushed the new level at the old model.
func applySessionSelection(w http.ResponseWriter, r *http.Request, sessionID string, req *sessionUpdateRequest) (sessionSelectionResult, bool) {
	var result sessionSelectionResult
	if req.ModelID != "" {
		deferred, err := applyAndPersistSessionModel(r.Context(), sessionID, req.ModelID)
		if err != nil {
			writeModelSwitchError(w, r, err)
			return result, false
		}
		result.modelSwitchDeferred = deferred
	}

	// Validate against the live list only when the agent is really on the target
	// model. A deferred switch leaves the registry describing the previous one.
	result.effortAccepted = applySessionConfigSelections(
		sessionID, req.ModeID, req.ThinkingEffort, req.ModelID, !result.modelSwitchDeferred,
	)
	if req.ModelID != "" && req.ThinkingEffort == "" {
		// No explicit pick: report what the new model will actually run instead
		// of leaving the old level on the chip.
		result.effectiveEffort = switchSessionEffortToModel(sessionID, req.ModelID, result.modelSwitchDeferred)
	}
	applyExtraConfigOptions(sessionID, req.ConfigOptions)
	return result, true
}

// thinkingEffortStateAfterModelSwitch returns the thinking levels of the model
// the session now runs, for the click-time switch response.
//
// The live connection is authoritative. A switch made before the first message
// has no connection at all, so the list is resolved from the persisted model
// and the registry — without that fallback the drawer keeps the previous
// model's levels, which is issue #637's most common path.
func thinkingEffortStateAfterModelSwitch(sessionID string) *ai.ThinkingEffortState {
	if state := ai.GetACPConnManager().GetCachedStateByClawbenchSID(sessionID).Effort; state != nil {
		return state
	}
	return ai.GetAgentCapabilityRegistry().GetThinkingEffortStateForModel(
		service.GetSessionAgentID(sessionID), service.GetSessionModel(sessionID), "",
	)
}

// applyNonModelFields persists every session-scoped field EXCEPT the model.
// The only failure it reports is a tag conflict: tag writes can genuinely fail
// (e.g. a conflicting definition) and, unlike the settings below, the frontend
// has no optimistic copy to fall back on — so it must be surfaced rather than
// reported as a silent ok.
func (req *sessionUpdateRequest) applyNonModelFields(sessionID string) error {
	if req.AutoApprove != nil {
		applyAutoApprove(sessionID, *req.AutoApprove)
	}
	if req.Cruise != nil {
		applySessionCruise(sessionID, *req.Cruise)
	}
	if title := strings.TrimSpace(req.Title); title != "" {
		// Manual rename: lock the title so the first-message auto-title does
		// not overwrite the user's explicit choice. Trimmed so a whitespace-only
		// value cannot latch a blank title.
		//
		// A group MEMBER row is a hidden session with no meaningful title (its
		// display name lives in agent_name). Renaming one is a no-op with a
		// confusing side effect (it would set title_source), so ignore it. This
		// is defense in depth: member rows are not reachable from the UI, but a
		// hand-crafted request could still name one.
		if !service.IsGroupMemberSession(sessionID) {
			//nolint:errcheck,gosec // best-effort persistence; failure is non-fatal for an idempotent update
			service.SetSessionTitleLocked(sessionID, title)
		}
	}
	if req.Pinned != nil {
		//nolint:errcheck,gosec // best-effort persistence; failure is non-fatal for an idempotent update
		service.UpdateSessionPinned(sessionID, *req.Pinned)
	}
	if req.Tags != nil {
		return applySessionTags(sessionID, *req.Tags)
	}
	return nil
}

// switchSessionEffortToModel re-derives the session's thinking effort after a
// model switch and pushes it to the live agent.
//
// ACP backends advertise levels PER MODEL, so the previous pick must not survive
// a switch: OpenCode rejects a level the new model does not offer ("Invalid
// params: effort not found: low") and the session would keep reporting a level
// the agent never accepted.
//
// CLI backends have STATIC levels (BackendSpec), identical for every model, so a
// switch cannot invalidate the pick — clearing it there would silently discard
// the user's choice and make them re-pick, which is the complaint in issue #552
// wearing a different hat.
//
// The value returned is what the new model will actually run (the agent's
// supported default), or empty for "let the agent keep its own default"; the
// caller omits it from the response in that case.
//
// deferred=true means the agent is still running the PREVIOUS model (busy /
// timed out): the DB is updated, but pushing the new level now would change the
// effort of a session that has not switched yet. The next prompt applies both.
func switchSessionEffortToModel(sessionID, modelID string, deferred bool) string {
	agent := model.GetAgent(service.GetSessionAgentID(sessionID))
	if agent == nil {
		return ""
	}
	isACP := sessionUsesACP(sessionID, agent)

	if !isACP {
		// Model-independent levels: keep the session's pick untouched. Report it
		// so the client can keep showing it; nothing to persist or push.
		if effort, _, ok := service.UserThinkingEffortPick(sessionID); ok {
			return effort
		}
		return service.EffectiveThinkingEffortForModel(agent, modelID, false)
	}

	effort := service.EffectiveThinkingEffortForModel(agent, modelID, true)
	if effort == "" {
		// Nothing configured for this model (or the configured default is not
		// offered here): clear the session's stored pick so the next turn
		// derives from the agent's own report instead of replaying the previous
		// model's level.
		persistContextStateThinkingEffortChange(sessionID, "", modelID)
		return ""
	}
	// The registry's level list is PER MODEL, and after a DEFERRED switch it still
	// describes the model the agent is running right now — not the one the user
	// just picked. Validating against it here made both directions wrong:
	// a level only the NEW model offers was cleared (user loses the pick), and a
	// level only the OLD model offers was kept (rejected on every later turn).
	//
	// So the check only runs when the switch actually happened. In the deferred
	// case the stored pick is trusted and returned as-is; the next prompt
	// re-applies the model and the agent stays authoritative about the level
	// (the ACP layer reports a refusal instead of recording it, so a bad pick
	// cannot get stuck).
	//
	// The list is looked up for the model being switched TO (issue #637). The
	// agent-level list would describe whichever model reported last — accepting
	// levels this model rejects and dropping ones it offers. An UNKNOWN list
	// (nothing advertised yet) must not discard the user's choice — the agent
	// stays authoritative in that case.
	if !deferred {
		if levels := ai.GetAgentCapabilityRegistry().GetThinkingEffortStateForModel(agent.ID, modelID, ""); levels != nil && len(levels.AvailableLevels) > 0 {
			valid := false
			for _, l := range levels.AvailableLevels {
				if l.ID == effort {
					valid = true
					break
				}
			}
			if !valid {
				slog.Info("default effort not offered by this model, clearing it",
					"session_id", sessionID, "agent_id", agent.ID, "model", modelID, "level", effort,
					"available", len(levels.AvailableLevels))
				persistContextStateThinkingEffortChange(sessionID, "", modelID)
				return ""
			}
		}
	}
	persistContextStateThinkingEffortChange(sessionID, effort, modelID)
	if !deferred {
		forwardSessionConfigOption(sessionID, "thought_level", effort)
	}
	return effort
}

// sessionUsesACP reports whether this session's turns go over ACP: they do
// whenever the agent has an ACP command. The per-session transport column is no
// longer an input.
func sessionUsesACP(_ string, agent *model.Agent) bool {
	return agent != nil && agent.SupportsACP()
}

// applySessionTags replaces a session's tag set, filing any brand-new labels
// under the session's OWN project.
//
// The session's project — not the request cookie — is authoritative: filing the
// new label under the cookie's project would drop it from the session's own
// project candidate list whenever the cookie points elsewhere (e.g. tagging
// from the floating window or a cross-project view).
//
// Uses GetSessionProjectPathAny rather than GetSessionFullInfo: the latter
// filters archived=0, so a session archived while the dialog was open would
// resolve to "" and its new tags would be filed under project_path=” — a
// definition no project's candidate list matches, making the tag permanently
// invisible and undeletable from the UI.
func applySessionTags(sessionID string, tags []service.SessionTagRef) error {
	projectPath, found := service.GetSessionProjectPathAny(sessionID)
	if !found {
		// The caller already validated the session exists; reaching here means
		// it was deleted between validation and write. Refuse rather than
		// creating link rows for a session that no longer exists.
		return fmt.Errorf("session %s no longer exists", sessionID)
	}
	return service.SetSessionTags(sessionID, projectPath, tags)
}

// applyAutoApprove persists the auto-approve toggle and syncs it to any live
// ACP connection(s).
//
// Group chats need a fan-out: each member owns its own ACP connection keyed by
// the MEMBER row id, and the permission handler reads the member row's flag —
// so writing the group row alone (whose connection is always nil) made the
// switch dead (decision #61). SetGroupAutoApprove writes every member row plus
// the group row; the live member connections are synced here.
func applyAutoApprove(sessionID string, enabled bool) {
	service.ApplySessionAutoApprove(sessionID, enabled)
}

// applySessionCruise persists the auto-cruise switch.
//
// Auto-cruise (single chat: keep confirming until the AI declares the goal met;
// group: the four hand-back points become confirmation rounds) is stored in the
// session's context_state and read by BuildChatRequest (single chat) and the
// group orchestrator.
//
// Enabling cruise FORCES auto-approve on: cruise only works unattended, and a
// pending permission prompt would stall the loop with no human watching. The
// link is one-directional — disabling cruise does NOT touch auto-approve, since
// the user may still want unattended runs. The caller invokes this AFTER the
// autoApprove block so a request carrying both {autoApprove:false, cruise:true}
// still ends with auto-approve on.
func applySessionCruise(sessionID string, enabled bool) {
	//nolint:errcheck,gosec // best-effort persistence; failure is non-fatal for an idempotent update
	service.SetSessionCruise(sessionID, enabled)
	if enabled {
		applyAutoApprove(sessionID, true)
	}
}

// sessionExtraConfigOptions returns the session's agent-declared options, or
// nil when the agent has advertised none (callers omit the field then).
//
// Used to refresh the drawer right after a MODEL SWITCH: the set_config_option
// response re-states the option list, and a model without a fast tier drops it.
// Sending the fresh list back in the PATCH response is what removes the toggle
// immediately instead of leaving it on screen until the next turn starts.
func sessionExtraConfigOptions(sessionID string) []ai.ExtraConfigOption {
	conn := ai.GetACPConnManager().GetConn(sessionID)
	if conn != nil {
		return conn.GetExtraConfigOptions()
	}
	// No connection (a new session, or a switch made before the first message):
	// answer for the model the session now runs from the agent-level cache
	// (issue #746). Without this the drawer keeps the previous model's options
	// after a model switch, which is the same defect issue #637 fixed for the
	// thinking-level list.
	agentID := service.GetSessionAgentID(sessionID)
	if agentID == "" {
		return nil
	}
	modelID := service.GetSessionModel(sessionID)
	if modelID == "" {
		if a := model.GetAgent(agentID); a != nil {
			modelID = a.DefaultModelID()
		}
	}
	return ai.GetAgentCapabilityRegistry().GetExtraConfigOptions(agentID, modelID)
}

// attachConfigOptionsAfterModelSwitch adds the refreshed generic option list to
// a PATCH response when the request switched models.
//
// Only after a switch: the list is re-stated by the set_config_option response,
// so it is fresh exactly then. On other requests the key is omitted ("leave the
// client's copy alone") — a JSON null would instead mean "clear".
func attachConfigOptionsAfterModelSwitch(resp map[string]any, sessionID, modelID string) {
	if modelID == "" {
		return
	}
	if extras := sessionExtraConfigOptions(sessionID); extras != nil {
		resp["configOptions"] = extras
	}
}

// applyExtraConfigOptions records and forwards agent-specific config options
// (e.g. codex's "fast-mode": on/off).
//
// Keys are the wire ids the agent itself advertised, so no category resolution
// is needed. Forwarded asynchronously like mode: the click must not wait on the
// agent, which echoes its new state back over the WebSocket.
//
// The pick is PERSISTED before forwarding (issue #746). Before that, a missing
// or busy connection made the click vanish without a trace: the user saw no
// error and the value was gone on the next reload. Storing it in the session's
// context_state is what lets the next turn apply it (see
// ai.ChatRequest.ConfigOptions).
//
// It is stored ONLY for this session. Writing it to the agent would make it the
// default for every other conversation on the same model — the agent-level
// default is configured in Settings instead.
func applyExtraConfigOptions(sessionID string, opts map[string]string) {
	if len(opts) == 0 {
		return
	}
	conn := ai.GetACPConnManager().GetConn(sessionID)
	// Only ids the agent itself advertised are accepted. This is not mere
	// validation: without it the generic channel would be a way to write
	// "mode"/"model" behind the dedicated paths' backs — no persistence, no
	// per-model effort validation, no auto-approve bookkeeping.
	//
	// With no live connection the list comes from the agent-level registry for
	// the model this session will run; when that model's list has never been
	// learned there is nothing to validate against, so the pick is stored and the
	// agent gets the final say when the next turn applies it (a rejected value is
	// dropped there, not retried forever).
	advertised, validate := advertisedExtraConfigOptions(sessionID, conn)
	known := make(map[string]ai.ExtraConfigOption, len(advertised))
	for _, extra := range advertised {
		known[extra.ConfigID] = extra
	}
	accepted := filterAcceptedConfigOptions(sessionID, opts, known, validate)
	if len(accepted) == 0 {
		return
	}
	service.PersistConfigOptionPicks(sessionID, accepted)
	if conn == nil {
		// Stored, not lost: the next turn applies it (see acp Prompt).
		slog.Info("session update: config options stored without a live connection",
			"session_id", sessionID, "count", len(accepted))
		return
	}
	for id, value := range accepted {
		if opt, ok := known[id]; ok && opt.Type == "boolean" {
			parsed, _ := strconv.ParseBool(value)
			forwardSessionConfigOptionBool(sessionID, id, parsed)
			continue
		}
		forwardSessionConfigOption(sessionID, id, value)
	}
}

// filterAcceptedConfigOptions drops picks the agent cannot honor: ids it did not
// advertise (when that is knowable), ids owned by a dedicated channel, and
// non-boolean values for boolean options.
func filterAcceptedConfigOptions(sessionID string, opts map[string]string, known map[string]ai.ExtraConfigOption, validate bool) map[string]string {
	accepted := make(map[string]string, len(opts))
	for id, value := range opts {
		if id == "" || value == "" {
			continue
		}
		// The dedicated channels own these ids: letting them through here would
		// bypass mode/effort/model validation and bookkeeping.
		if isDedicatedConfigID(id) {
			slog.Warn("session update: refusing a dedicated config id on the generic channel",
				"session_id", sessionID, "config_id", id)
			continue
		}
		opt, ok := known[id]
		if validate && !ok {
			slog.Warn("session update: ignoring config option the agent did not advertise",
				"session_id", sessionID, "config_id", id)
			continue
		}
		if ok && opt.Type == "boolean" {
			if _, err := strconv.ParseBool(value); err != nil {
				slog.Warn("session update: ignoring non-boolean value for a boolean option",
					"session_id", sessionID, "config_id", id, "value", value)
				continue
			}
		}
		accepted[id] = value
	}
	return accepted
}

// advertisedExtraConfigOptions resolves the config options to validate a pick
// against, and whether validation is possible at all.
//
// A live connection always knows its own list (an empty one means "this agent
// advertises none", which must reject every id). Without a connection the
// agent-level cache answers for the model the session will run; nil there means
// the list has never been learned, and the pick is stored unvalidated — the
// agent gets the final say when the next turn applies it.
func advertisedExtraConfigOptions(sessionID string, conn *ai.ACPConn) ([]ai.ExtraConfigOption, bool) {
	if conn != nil {
		return conn.GetExtraConfigOptions(), true
	}
	agentID := service.GetSessionAgentID(sessionID)
	if agentID == "" {
		return nil, false
	}
	modelID := service.GetSessionModel(sessionID)
	if modelID == "" {
		if a := model.GetAgent(agentID); a != nil {
			modelID = a.DefaultModelID()
		}
	}
	list := ai.GetAgentCapabilityRegistry().GetExtraConfigOptions(agentID, modelID)
	return list, list != nil
}

// isDedicatedConfigID reports whether an id belongs to a channel with its own
// validation and persistence (mode / model / thinking effort).
func isDedicatedConfigID(id string) bool {
	switch id {
	case "mode", "model", "thought_level", "thinkingEffort", "effort":
		return true
	}
	return false
}

// forwardSessionConfigOption pushes a config-option change to the session's ACP
// agent, if one is connected.
//
// Run asynchronously: the RPC can block for up to 30s if the agent is slow
// (e.g., the Claude bridge adapter starting its CLI subprocess). Blocking the
// HTTP handler would tie up a browser HTTP/1.1 connection and prevent other
// requests (like the session list) from being served.
func forwardSessionConfigOption(sessionID, category, value string) {
	conn := ai.GetACPConnManager().GetConn(sessionID)
	if conn == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		conn.SetSessionConfigOption(ctx, category, value)
	}()
}

// forwardSessionConfigOptionBool is forwardSessionConfigOption for the
// boolean variant of session/set_config_option.
func forwardSessionConfigOptionBool(sessionID, configID string, value bool) {
	conn := ai.GetACPConnManager().GetConn(sessionID)
	if conn == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		conn.SetSessionConfigOptionBool(ctx, configID, value)
	}()
}

// modelSwitchHTTPTimeout bounds the click-time model switch. Kept above the
// agent-side budget (ai.modelSwitchTimeout, 30s) so the client is not the one
// that gives up: a slow-but-successful switch must not be reported as a
// failure. The frontend uses a slightly longer budget still (its own timeout
// must outlast this handler).
//
// DELIBERATELY SYNCHRONOUS, unlike forwardSessionConfigOption above. That
// helper's async comment warns about tying up a browser HTTP/1.1 connection,
// and the trade-off is real here too — but for model it is the point of the
// feature: the user clicked a model and is standing in the picker waiting to
// learn whether it took, so the outcome has to reach THIS response. Reporting
// it over the WebSocket instead would need a new event, a correlation id, and a
// listener for a case that is otherwise a plain request/response.
//
// The cost is bounded in practice: an agent that is BUSY rejects instantly
// (Hermes checks is_running before any I/O), so only a genuine switch pays the
// ~10s, and only when the user just asked for it. Non-ACP sessions (no live
// conn) return immediately.
const modelSwitchHTTPTimeout = 35 * time.Second

// applySessionModel pushes a model selection to the session's live ACP agent.
//
// Returns (deferred=false, nil) when the switch was applied now (or there was
// nothing to push: no live ACP connection, or an ACP session that has not
// started yet).
//
// Returns (deferred=true, nil) when the agent rejected it transiently (busy /
// timed out / connection dropped): the caller still persists the choice, and
// the next prompt re-applies it — the "remember and defer" behavior.
//
// Returns a non-nil error only for a HARD rejection (e.g. the provider is not
// connected), which would fail identically on every retry and must be reported
// to the user immediately instead of being silently deferred.
func applySessionModel(ctx context.Context, sessionID, modelID string) (deferred bool, err error) {
	conn := ai.GetACPConnManager().GetConn(sessionID)
	if conn == nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, modelSwitchHTTPTimeout)
	defer cancel()

	err = conn.ApplyModel(ctx, modelID)
	if err == nil {
		return false, nil
	}
	if ai.IsModelSwitchRetryable(err) {
		// Keep the user's choice (the caller persists it) and re-apply on the
		// next prompt — the same end state as any other agent, whose model has
		// always been applied at prompt time.
		slog.Info("model switch deferred to the next prompt",
			"session_id", sessionID, "model", modelID, "error", err)
		return true, nil
	}
	return false, err
}

// applySessionConfigSelections persists and forwards the mode / thinking-effort
// selections, each only when the request actually carried one.
//
// Config ids are resolved to what the agent advertised (issue #429):
// "mode" is the internal category key; "thought_level" resolves to
// claude-agent-acp's "effort", falling back to the historical "thinkingEffort"
// when unadvertised — otherwise the selector silently fails for agents whose id
// naming differs from ours.
//
// The effort is marked as a USER PICK (issue #552) and remembered per model on
// the agent. Both matter:
//   - without the flag, the next turn cannot tell this choice apart from the
//     agent's own per-model default and would re-derive it from context_state
//     as if the user had chosen whatever the agent last reported;
//   - without the per-model memory, the choice dies with the session, so a new
//     conversation starts again from the agent's "low" default.
//
// modelKey names the model the effort pick belongs to. It is passed explicitly
// when the same request also switches models (the session row still holds the
// previous id at that point); empty means "the session's current model".
//
// Reports whether the effort was accepted. A rejected level is NOT persisted,
// so the client must be told — otherwise it keeps showing (and re-sending) a
// pick the server discarded.
//
// The pick is stored ONLY in this session's context_state. It is deliberately
// NOT written to the agent: that would make it the default for every other
// conversation on the same model (the reported "I changed one chat and all my
// other chats changed too"). The agent-level default is configured in Settings.
func applySessionConfigSelections(sessionID, modeID, thinkingEffort, modelKey string, validate bool) (effortAccepted bool) {
	if modeID != "" {
		// Persist to DB context_state so it survives restarts.
		persistContextStateModeChange(sessionID, modeID)
		forwardSessionConfigOption(sessionID, "mode", modeID)
	}
	if thinkingEffort == "" {
		return true
	}
	modelID := modelKey
	if modelID == "" {
		modelID = currentEffortModelKey(sessionID)
	}
	// Validate BEFORE persisting: a level the agent does not advertise must not
	// become a stored user pick. The ACP layer no longer records a rejected
	// value (so it stays retryable), which means a persisted invalid pick would
	// be re-sent on EVERY turn and shown by GET as the user's choice, with no
	// way for them to notice.
	//
	// `validate` is false exactly when the registry describes a model other than
	// the one the pick belongs to: either the same request switches models (the
	// registry still holds the previous list) or the switch was deferred because
	// the agent was busy. Validating there is wrong in BOTH directions — a level
	// only the new model offers gets cleared, and a level only the old model
	// offers gets kept and rejected forever.
	if validate && !effortAcceptedForSession(sessionID, thinkingEffort) {
		slog.Info("thinking effort not accepted for this agent/model, not persisting the pick",
			"session_id", sessionID, "model", modelID, "level", thinkingEffort)
		return false
	}
	persistContextStateThinkingEffortChange(sessionID, thinkingEffort, modelID)
	// Forward unconditionally: callers apply effort only when the agent is
	// already on the model this pick belongs to (see ServeAISessionUpdate, which
	// switches the model FIRST). Pushing a level at the previous model is what
	// used to make a legitimate pick look like a rejection.
	forwardSessionConfigOption(sessionID, "thought_level", thinkingEffort)
	return true
}

// effortAcceptedForSession reports whether the agent offers this level for the
// model the session runs. An unknown agent (deleted) never blocks the click.
func effortAcceptedForSession(sessionID, level string) bool {
	agent := model.GetAgent(service.GetSessionAgentID(sessionID))
	if agent == nil {
		return true
	}
	return isValidThinkingEffort(agent, level, sessionID)
}

// currentEffortModelKey resolves which model a pick made right now belongs to.
//
// The session's persisted model is authoritative, but a session created via
// POST /api/ai/sessions deliberately stores an empty model (the agent default
// is not pre-filled), so the fallback is the agent's own default — the model
// the very first turn will run. An empty key would make the pick
// model-independent, which is precisely the behavior this feature replaces.
func currentEffortModelKey(sessionID string) string {
	if m := service.GetSessionModel(sessionID); m != "" {
		return m
	}
	agent := model.GetAgent(service.GetSessionAgentID(sessionID))
	if agent == nil {
		return ""
	}
	return agent.DefaultModelID()
}

// applyAndPersistSessionModel applies a model selection at CLICK time and
// persists it.
//
// Applied at click time (not deferred to the next message) because the picker
// wants immediate feedback and the user is standing there when they choose.
//
// Persist AFTER the apply, so a hard rejection (e.g. the provider is not
// connected) is not written to the DB — while a retryable one (agent busy) still
// is, which is the "remember and defer" behavior every other agent has always
// had. Returns deferred=true for that case.
func applyAndPersistSessionModel(ctx context.Context, sessionID, modelID string) (deferred bool, err error) {
	deferred, err = applySessionModel(ctx, sessionID, modelID)
	if err != nil {
		return false, err
	}
	//nolint:errcheck,gosec // best-effort persistence; failure is non-fatal for an idempotent update
	service.UpdateSessionModel(sessionID, modelID)
	return deferred, nil
}

// writeModelSwitchError maps a rejected model switch to an HTTP response the
// frontend can toast. The agent's own explanation (data.details) rides in
// Detail so the toast can name the real cause (e.g. which provider to connect).
func writeModelSwitchError(w http.ResponseWriter, r *http.Request, err error) {
	var mse *ai.ModelSwitchError
	// ApplyModel wraps every failure in a *ModelSwitchError, so this branch is
	// defensive: it keeps a non-nil deref safe if that ever stops being true.
	if !errors.As(err, &mse) {
		slog.Warn("model switch failed", "error", err)
		writeLocalizedErrorf(w, r, http.StatusUnprocessableEntity, "ModelSwitchFailed")
		return
	}
	slog.Warn("model switch rejected", "code", mse.Code, "detail", mse.Detail)
	if mse.Detail == "" {
		// No agent explanation to add — use the bare key rather than a message
		// that dangles on a colon.
		writeLocalizedErrorf(w, r, http.StatusUnprocessableEntity, "ModelSwitchFailed")
		return
	}
	// The template key is Detail so the agent's own explanation reaches the
	// toast text (e.g. which provider to connect); the same map also lands in
	// ErrorResponse.Detail for a client that wants it structured.
	writeLocalizedErrorf(w, r, http.StatusUnprocessableEntity, "ModelSwitchFailedDetail", map[string]any{"Detail": mse.Detail})
}

// attachSessionTags batch-loads tags for a page of sessions and sets them in
// place. Failures are logged and swallowed: tags are decoration, so a tag
// lookup error must not take down the whole session list.
func attachSessionTags(sessions []model.ChatSession) {
	if len(sessions) == 0 {
		return
	}
	ids := make([]string, 0, len(sessions))
	for i := range sessions {
		ids = append(ids, sessions[i].ID)
	}
	tagsBySession, err := service.GetTagsForSessions(ids)
	if err != nil {
		slog.Warn("failed to load session tags", "error", err)
		return
	}
	for i := range sessions {
		for _, t := range tagsBySession[sessions[i].ID] {
			sessions[i].Tags = append(sessions[i].Tags, model.SessionTag{Name: t.Name, Scope: t.Scope})
		}
	}
}

// attachGroupMembers batch-loads the active-member preview for group sessions
// in a page and sets it in place. Only group rows get the field, so a page of
// plain chat sessions pays no extra work. Like attachSessionTags, failures are
// logged and swallowed: the preview is decoration and must not take down the
// list.
func attachGroupMembers(sessions []model.ChatSession) {
	if len(sessions) == 0 {
		return
	}
	groupIDs := make([]string, 0, len(sessions))
	for i := range sessions {
		if service.IsGroupSessionType(sessions[i].SessionType) {
			groupIDs = append(groupIDs, sessions[i].ID)
		}
	}
	if len(groupIDs) == 0 {
		return
	}
	membersByGroup, err := service.GroupMembersForGroups(groupIDs)
	if err != nil {
		slog.Warn("failed to load group members", "error", err)
		return
	}
	for i := range sessions {
		if members := membersByGroup[sessions[i].ID]; len(members) > 0 {
			sessions[i].GroupMembers = members
		}
	}
}

// agentDisplayIdentity resolves an agent id to what a session row needs to
// render its agent chip: the display name and (optionally) the custom avatar.
//
// The client normally resolves both itself from GET /api/agents, but that list
// is scoped to the caller's CURRENT project (see visibleAgentsInProject), while
// session lists are not — the cross-project overview deliberately spans every
// project. A session in another project may therefore run an agent scoped to
// THAT project, and the client's lookup misses: the row degraded to the raw
// agent id with an initial-letter icon (and no brand icon, since the backend id
// is unknown to it too).
//
// So the name is always supplied (a few bytes, and it also covers the
// deleted-agent case), while the avatar — a multi-KB SVG — is supplied ONLY
// when the caller cannot resolve the agent itself, i.e. when it is not visible
// in projectPath. That keeps the payload of a normal row unchanged.
//
// An unknown id returns empty strings, which leaves the client's existing
// fallbacks in place rather than inventing a name.
func agentDisplayIdentity(agentID, projectPath string) (name, avatar string) {
	agent := model.GetAgent(agentID)
	if agent == nil {
		return "", ""
	}
	name = agent.Name
	if !agentVisibleInProject(agent, projectPath) {
		avatar = agent.Avatar
	}
	return name, avatar
}

// attachModelNames fills ModelName (the human-readable model label) so a
// cross-project row whose agent is not in the caller's local agent list still
// shows the model name instead of a blank/raw id. Sessions with no persisted
// model show their agent's effective default model.
func attachModelNames(sessions []model.ChatSession) {
	for i := range sessions {
		agent := model.GetAgent(sessions[i].AgentID)
		id := sessions[i].Model
		if id == "" && agent != nil {
			id = agent.DefaultModelID()
		}
		if id == "" {
			continue
		}
		sessions[i].ModelName = resolveSessionModelName(agent, id)
	}
}

// resolveSessionModelName looks up the display name of a model id within the
// agent's own model list, falling back to the provider-level model name.
func resolveSessionModelName(agent *model.Agent, id string) string {
	if agent != nil {
		if name := agentModelName(agent.Models, id); name != "" {
			return name
		}
		if name := agentModelName(agent.SelectableProviderModels(), id); name != "" {
			return name
		}
	}
	return model.ProviderModelName(id)
}

// agentModelName returns the first model entry's display name matching id.
func agentModelName(models []model.AgentModel, id string) string {
	for _, m := range models {
		if m.ID == id && m.Name != "" {
			return m.Name
		}
	}
	return ""
}

// attachWorkflowRuns fills WorkflowRun for workflow run sessions so the row
// itself carries the run state (running / waiting / round / active nodes).
// Shared by the project list and the global list — the global list cannot call
// a run endpoint for another project's session (those are scoped to the
// caller's project), so the state must come with the row.
func attachWorkflowRuns(sessions []model.ChatSession) {
	ids := make([]string, 0)
	for i := range sessions {
		if sessions[i].SessionType == "workflow" || sessions[i].SessionType == "workflow_cron" {
			ids = append(ids, sessions[i].ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	briefs := service.GetWorkflowRunBriefsForSessions(ids)
	for i := range sessions {
		if b := briefs[sessions[i].ID]; b != nil {
			sessions[i].WorkflowRun = b
		}
	}
}

// attachWorkflowAgents fills WorkflowAgents for workflow run sessions so the
// global list can render the same stacked-agent preview as the project list.
func attachWorkflowAgents(sessions []model.ChatSession, callerProject string) {
	ids := make([]string, 0)
	for i := range sessions {
		if sessions[i].SessionType == "workflow" || sessions[i].SessionType == "workflow_cron" {
			ids = append(ids, sessions[i].ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	byID := service.GetWorkflowAgentsForSessions(ids)
	for i := range sessions {
		agentIDs := byID[sessions[i].ID]
		if len(agentIDs) == 0 {
			continue
		}
		members := make([]model.GroupMemberPreview, 0, len(agentIDs))
		for _, aid := range agentIDs {
			agent := model.GetAgent(aid)
			if agent == nil {
				continue
			}
			name, avatar := agentDisplayIdentity(aid, callerProject)
			members = append(members, model.GroupMemberPreview{
				ID:      aid,
				AgentID: aid,
				Name:    name,
				Backend: agent.Backend,
				Avatar:  avatar,
			})
		}
		if len(members) > 0 {
			sessions[i].WorkflowAgents = members
		}
	}
}

// attachAgentIdentity fills AgentName (and, for rows the caller could not
// resolve itself, AgentAvatar) on a page of sessions. See
// agentDisplayIdentity for why the client cannot do this alone.
func attachAgentIdentity(sessions []model.ChatSession, projectPath string) {
	for i := range sessions {
		if sessions[i].AgentID == "" {
			continue
		}
		sessions[i].AgentName, sessions[i].AgentAvatar = agentDisplayIdentity(sessions[i].AgentID, projectPath)
	}
}

// ServeSessionTags handles GET/DELETE /api/ai/session/tags.
//
//	GET    → tag candidates for the current project
//	         (?inUse=1 narrows to tags actually carried by a session here,
//	          which is what the session-list filter bar shows)
//	DELETE → delete a tag definition everywhere
//	         (name + optional scope in the query string)
func ServeSessionTags(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	// Optional ?project_path= (the global session list) reads/deletes a
	// session's project-scoped tags without switching the cookie project.
	if qp := service.NormalizeProjectPath(r.URL.Query().Get("project_path")); qp != "" {
		if _, found, err := service.ProjectIDByPath(qp); err != nil || !found {
			writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
			return
		}
		projectPath = qp
	}

	switch r.Method {
	case http.MethodGet:
		// Two distinct views share this endpoint: the dialog needs every
		// selectable candidate (including unused global tags), while the filter
		// bar must not offer a tag that would always yield an empty list.
		inUse := r.URL.Query().Get("inUse") == "1"
		global := r.URL.Query().Get("scope") == "global"
		var tags []service.SessionTag
		var err error
		switch {
		case inUse && global:
			// The global session list's filter bar: tags carried by sessions in
			// any project.
			tags, err = service.ListGlobalTagsInUse()
		case inUse:
			tags, err = service.ListProjectTagsInUse(projectPath)
		default:
			tags, err = service.ListSessionTags(projectPath)
		}
		if err != nil {
			model.WriteError(w, model.Internal(fmt.Errorf("failed to load session tags")))
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"tags": tags})

	case http.MethodDelete:
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		if name == "" {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "TagNameRequired")
			return
		}
		// The scope the client saw identifies WHICH definition to delete when
		// the same name exists both globally and as a project tag. Without it,
		// deleting a project-scoped label could destroy a global label shared
		// by every project. Empty scope keeps the legacy global-first fallback.
		scope := strings.TrimSpace(r.URL.Query().Get("scope"))
		if err := service.DeleteSessionTag(name, projectPath, scope); err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "TagDeleteFailed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})

	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// persistContextStateModeChange updates the mode currentModeId in DB context_state
// using atomic json_set() so it doesn't erase previously saved thinking/usage data.
//
// Thin alias over service.PersistModePick, which owns the write (the workflow
// node session writes the same field from its own package).
func persistContextStateModeChange(sessionID, modeID string) {
	service.PersistModePick(sessionID, modeID)
}

// persistContextStateThinkingEffortChange records an EXPLICIT user effort pick.
// The UserPicked/ModelID flags are what let a later turn tell this apart from
// the agent's own per-model default (issue #552) and know which model the pick
// belongs to.
func persistContextStateThinkingEffortChange(sessionID, effortID, modelID string) {
	service.PersistThinkingEffortPick(sessionID, effortID, modelID)
}

// setSessionID sets session ID in cookie.
// HttpOnly: true prevents JavaScript access, mitigating XSS-based session hijack (ISS-123).
// It goes through setAppCookie so it also survives a switch between HTTP and HTTPS.
func setSessionID(w http.ResponseWriter, _ *http.Request, sessionID string) {
	setAppCookie(w, "chat_session_id", sessionID, 86400*30)
}

// ServeForkSession handles POST /api/ai/session/fork — creates a new session
// (single chat or group) from an existing one.
//
// The body's sessionId is authoritative; the query param / chat_session_id cookie
// is only a fallback. This matters because the cookie is cleared whenever the
// user switches project (see ServeProject), so a client that switched projects
// and forked immediately would otherwise be rejected with SessionIdRequired even
// though it sent a perfectly good sessionId in the body. Reading the body first
// also mirrors resolveUpdateTargetSession, which made the same choice for the
// same reason: the cookie may point at a different session than the one the user
// acted on.
//
// targetKind selects the target shape:
//
//	"chat"  (default) → a single-agent session; agentId optionally overrides the
//	                    source's agent.
//	"group"           → a new group; hostAgentId + memberAgentIds describe it.
//
// The SOURCE may be a single chat or a group in either case. A group source (or
// a group target) does NOT copy message rows — a group timeline stores member
// ROW ids in agent_id, which resolve to nothing in a new session. Those
// combinations carry the source timeline as injected background text instead.
func ServeForkSession(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	var req struct {
		SessionID       string   `json:"sessionId"`
		BeforeMessageID int64    `json:"beforeMessageId"`
		AgentID         string   `json:"agentId"`
		TargetKind      string   `json:"targetKind"`
		HostAgentID     string   `json:"hostAgentId"`
		MemberAgentIDs  []string `json:"memberAgentIds"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxChatBodySize)
	if !decodeJSON(w, r, &req) {
		return
	}
	// Body sessionId wins; fall back to query/cookie for clients that omit it.
	sourceID := req.SessionID
	if sourceID == "" {
		sourceID = getSessionID(r)
	}
	if sourceID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}

	// A workflow run session is a projection of its run: its timeline aggregates
	// every node session, so forking it would copy an interleaved log into a
	// session the run never writes to again. Refused (the UI hides the fork
	// button on run sessions too).
	if rejectWorkflowRunSession(w, r, sourceID) {
		return
	}

	target := req.TargetKind
	if target == "" {
		target = service.ForkTargetChat
	}

	forkReq := service.ForkRequest{
		SourceSessionID: sourceID,
		ProjectPath:     projectPath,
		Title:           buildForkTitle(r, sourceID),
		BeforeMessageID: req.BeforeMessageID,
		Target:          target,
	}

	switch target {
	case service.ForkTargetChat:
		if req.AgentID != "" && !forkAgentAllowed(w, r, req.AgentID, projectPath) {
			return
		}
		forkReq.OverrideAgentID = req.AgentID
	case service.ForkTargetGroup:
		// A group target creates a new user-visible session, so the same limit as
		// POST /api/group/create applies.
		if !groupSessionLimitOK(w, r, projectPath) {
			return
		}
		hostAgentID, specs, ok := forkGroupTarget(w, r, req.HostAgentID, req.MemberAgentIDs, projectPath)
		if !ok {
			return
		}
		forkReq.HostAgentID = hostAgentID
		forkReq.MemberSpecs = specs
	default:
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}

	newSessionID, err := service.ForkSessionTo(forkReq)
	if err != nil {
		writeForkError(w, r, err)
		return
	}

	// Tell the user what happened to the source history. Only written when a
	// background was actually materialized: an empty source renders nothing, and
	// claiming an injection that did not happen would be a lie on the timeline.
	writeForkInjectionNotice(r, newSessionID, projectPath, sourceID, target)

	setSessionID(w, r, newSessionID)
	sessionCount, _ := service.GetSessionCount(projectPath)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":           true,
		"sessionId":    newSessionID,
		"sessionCount": sessionCount,
		"targetKind":   target,
	})
}

// forkGroupTarget validates and resolves a group fork's roster.
//
// It mirrors ServeGroupCreate's rules: a named host must be one of the members
// (an omitted member list falls back to a host-only group), and every member
// must resolve to an enabled agent visible in this project.
func forkGroupTarget(w http.ResponseWriter, r *http.Request, hostAgentID string, memberAgentIDs []string, projectPath string) (string, []service.GroupMemberSpec, bool) {
	agentIDs := memberAgentIDs
	if hostAgentID != "" {
		if len(agentIDs) == 0 {
			agentIDs = []string{hostAgentID}
		} else if !containsString(agentIDs, hostAgentID) {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
			return "", nil, false
		}
	}
	if len(agentIDs) == 0 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return "", nil, false
	}
	specs, ok := groupMemberSpecs(agentIDs, projectPath)
	if !ok {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return "", nil, false
	}
	return hostAgentID, specs, true
}

// forkAgentAllowed applies the new-session agent gates to an explicit fork
// override: the agent must exist, be enabled, and be visible in this project.
// A fork creates a NEW session, so the same rules as session creation apply
// (the picker hides disabled agents, but the server is the authoritative gate).
func forkAgentAllowed(w http.ResponseWriter, r *http.Request, agentID, projectPath string) bool {
	if _, _, _, ok := resolveAgentConfig(agentID); !ok {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAgentID")
		return false
	}
	a := model.GetAgent(agentID)
	if a != nil && a.Disabled {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "AgentDisabled")
		return false
	}
	if a != nil && !agentVisibleInProject(a, projectPath) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "AgentNotInProject")
		return false
	}
	return true
}

// writeForkInjectionNotice records the first timeline row of a forked session
// when its history was carried as background rather than copied rows.
//
// The two variants differ in WHO will receive the background: a group injects it
// into every member's first speech (each speaker has its own seen_cursor), while
// a single chat has one consumer.
func writeForkInjectionNotice(r *http.Request, targetSessionID, projectPath, sourceID, targetKind string) {
	if service.GetForkContext(targetSessionID) == "" {
		return
	}
	sourceTitle, _ := service.GetSessionTitle(sourceID)
	if sourceTitle == "" {
		sourceTitle = T(r, "Session")
	}
	key := "ForkContextInjectedChat"
	if targetKind == service.ForkTargetGroup {
		key = "ForkContextInjectedGroup"
	}
	text := T(r, key, map[string]any{"Title": sourceTitle})
	if targetKind == service.ForkTargetGroup {
		service.WriteGroupSystemNotice(projectPath, targetSessionID, text)
		return
	}
	if _, err := service.AddSystemMessage(projectPath, targetSessionID, text); err != nil {
		slog.Warn("handler: failed to write fork injection notice",
			"session", targetSessionID, "error", err)
	}
}

// buildForkTitle builds the title for a forked session.
// It uses the original session title with a fork emoji prefix.
func buildForkTitle(r *http.Request, sourceID string) string {
	sourceTitle, _ := service.GetSessionTitle(sourceID)
	if sourceTitle == "" {
		sourceTitle = T(r, "Session")
	}
	return T(r, "ForkPrefix") + sourceTitle
}

// writeForkError writes the appropriate error response for a ForkSession error.
func writeForkError(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("handler: failed to fork session", "error", err)
	errMsg := err.Error()
	switch {
	case strings.Contains(errMsg, "session limit"):
		writeLocalizedErrorf(w, r, http.StatusConflict, "SessionLimitReached", map[string]any{jsonMaxCount: model.SessionMaxCount})
	case errors.Is(err, service.ErrGroupMemberLimit):
		writeLocalizedErrorf(w, r, http.StatusConflict, "GroupMemberLimitReached", map[string]any{jsonMaxCount: service.MaxGroupMembers})
	case errors.Is(err, service.ErrFreeGroupNeedsTwoMembers):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
	case strings.Contains(errMsg, "does not belong to project"):
		// The source session lives in another project: a permission failure,
		// matching session rewind's ownership gate (403 AccessDenied), not a
		// server error.
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
	case strings.Contains(errMsg, "group member"):
		// A member row is a hidden connection carrier with no timeline of its
		// own; it is not a forkable conversation.
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidForkPoint")
	case strings.Contains(errMsg, "not found in session") || strings.Contains(errMsg, "must be a user or assistant message") || strings.Contains(errMsg, "streaming message"):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidForkPoint")
	case strings.Contains(errMsg, "not found"):
		writeLocalizedErrorf(w, r, http.StatusNotFound, "SessionNotFound")
	default:
		model.WriteError(w, model.Internal(err))
	}
}
