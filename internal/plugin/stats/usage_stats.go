package stats

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"clawbench/internal/httpx"

	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/usagestats"
)

// detailKey is the JSON detail key identifying the rejected query parameter.
const detailKey = "reason"

// resolveUsageScope decides which projects a stats request may read, writing
// the error response and returning false when the request must not proceed.
//
// It returns the project path to filter on, which is "" for scope=all (the
// caller must then drop the project predicate entirely rather than filter on an
// empty string — see service.UsageStats).
//
// Split out of ServeUsageStats so the gate can be tested on its own and so the
// handler's remaining body stays within the project's complexity budget.
func resolveUsageScope(w http.ResponseWriter, r *http.Request, rawScope string) (usagestats.UsageScope, string, bool) {
	scope := usagestats.UsageScope(rawScope)
	projectPath := middleware.GetProjectFromCookie(r)
	switch scope {
	case "", usagestats.ScopeProject:
		if projectPath == "" {
			slog.Warn("handler: ServeUsageStats — project cookie is empty",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path))
			httpx.WriteLocalizedError(w, r, model.Forbidden(model.ErrProjectNotSet, "NoProjectSelected"))
			return "", "", false
		}
		return usagestats.ScopeProject, projectPath, true
	case usagestats.ScopeAll:
		// Cross-project reads require an authenticated caller. A logged-in
		// browser session may request them: it can already read every project's
		// usage one at a time by switching projects, so the instance-wide
		// aggregate grants no capability the session did not already have. The
		// check is IsAuthenticated (session cookie OR local AI token), not
		// IsLocalhost — the loopback address alone proves nothing.
		if !middleware.IsAuthenticated(r) {
			httpx.WriteLocalizedErrorf(w, r, http.StatusForbidden, "AccessDenied")
			return "", "", false
		}
		// The cookie is deliberately ignored, not merged: scope=all is the
		// instance-wide view, and the panel keeps its project cookie attached
		// (the browser sends it automatically on every request). Returning an
		// empty path drops the project predicate entirely, so a stale cookie
		// can never silently narrow an "all projects" request.
		return usagestats.ScopeAll, "", true
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest", map[string]any{detailKey: "scope"})
		return "", "", false
	}
}

// parseUsageAgentIDs collects the repeated `agent` query values, dropping empty
// ones: a form control with no selection sends `agent=`, which means "no
// filter" and must not reach the service as a blank id.
func parseUsageAgentIDs(values []string) []string {
	ids := make([]string, 0, len(values))
	for _, v := range values {
		if v != "" {
			ids = append(ids, v)
		}
	}
	return ids
}

// ServeUsageStats handles GET /api/usage/stats.
// Aggregates token/credit/cost usage within a time range, grouped by the
// requested dimensions.
//
// Query params:
//
//	start / end   RFC3339 timestamps (UTC). Required.
//	dims          repeated, e.g. dims=model&dims=backend (1..4)
//	metrics       repeated, e.g. metrics=total&metrics=cost (>=1) — used only
//	              as a client hint; the backend always returns every SUM so the
//	              frontend can toggle columns without a refetch.
//	sort          metric id for ordering (default "total")
//	order         "asc" | "desc" (default "desc")
//	trend         "1" → group by day × dims
//	top           trend: number of top dim combos to keep (default 10)
//	limit         max rows (default 50, max 200)
//	scope         "project" (default) | "all" — see below
//	agent         repeated agent id; omit for every agent
//
// Project scope: by default the range is restricted to the project named by
// the project cookie, which is required. scope=all aggregates every project on
// the instance and is granted to any authenticated caller — the browser stats
// panel's "all projects" toggle and the local AI token that drives the
// /cb-usage slash command both use it. An unauthenticated caller is refused.
// The project cookie is ignored (not merged) in scope=all, so a stale cookie
// cannot narrow an instance-wide request.
func ServeUsageStats(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}

	q := r.URL.Query()

	// Resolve scope before touching the project cookie: scope=all deliberately
	// has no project, and requireProject would reject the request outright.
	scope, projectPath, ok := resolveUsageScope(w, r, q.Get("scope"))
	if !ok {
		return
	}

	startStr := q.Get("start")
	endStr := q.Get("end")
	start, err := time.Parse(time.RFC3339, startStr)
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest", map[string]any{detailKey: "start"})
		return
	}
	end, err := time.Parse(time.RFC3339, endStr)
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest", map[string]any{detailKey: "end"})
		return
	}

	dims := make([]usagestats.UsageDim, 0, 4)
	for _, v := range q["dims"] {
		dims = append(dims, usagestats.UsageDim(v))
	}
	metrics := make([]usagestats.UsageMetric, 0, 7)
	for _, v := range q["metrics"] {
		metrics = append(metrics, usagestats.UsageMetric(v))
	}
	// Empty values are dropped rather than forwarded: `agent=` is what a form
	// control sends for "no filter", and the service rejects an empty id.
	agentIDs := parseUsageAgentIDs(q["agent"])

	params := usagestats.UsageParams{
		ProjectPath: projectPath,
		Scope:       scope,
		AgentIDs:    agentIDs,
		Start:       start,
		End:         end,
		Dims:        dims,
		Metrics:     metrics,
		SortBy:      usagestats.UsageMetric(q.Get("sort")),
		SortDesc:    true,
		Trend:       q.Get("trend") == "1",
	}
	if q.Get("order") == "asc" {
		params.SortDesc = false
	}
	if v := q.Get("limit"); v != "" {
		if n, convErr := strconv.Atoi(v); convErr == nil {
			params.Limit = n
		}
	}
	if v := q.Get("top"); v != "" {
		if n, convErr := strconv.Atoi(v); convErr == nil && n > 0 {
			params.TopN = n
		}
	}

	result, err := usagestats.UsageStats(r.Context(), params)
	if err != nil {
		var vErr *usagestats.UsageStatsError
		if errors.As(err, &vErr) {
			// Report a stable machine-readable code in detail; never surface the
			// server's English Error() text to the UI.
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest", map[string]any{detailKey: vErr.Code})
			return
		}
		httpx.WriteLocalizedError(w, r, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, result)
}
