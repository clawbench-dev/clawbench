package handler

import (
	"errors"
	"net/http"
	"strings"

	"clawbench/internal/kb"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
)

// agent_kb.go 提供智能体详情页「知识库」抽屉的数据源。
//
// 与 GET /api/agents/{id}/skills 同一个形状、同一个用途：回答「这个智能体
// 能用哪些知识库」，并给出每一行现在的勾选状态。勾选状态由服务端按统一判据
// （model.CollectionPicked）算，前端只负责显示——这样前后端不会对「这个库算
// 不算勾上」有两种说法。
//
// 本文件只读知识库（kb.ListCollections），不写：写操作在 internal/plugin/kb
// 里，那才是知识库接口的归属地。

// agentKBCollectionJSON is one row of the per-agent knowledge-base catalog.
type agentKBCollectionJSON struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Scope       string `json:"scope"`
	Description string `json:"description,omitempty"`
	DocCount    int    `json:"doc_count"`
	FailedCount int    `json:"failed_count,omitempty"`
	// Selected reports whether this agent's checklist has the collection on.
	Selected bool `json:"selected"`
}

type agentKBCollectionsResponse struct {
	Collections []agentKBCollectionJSON `json:"collections"`
	// ProjectPath is the project whose collections were included (from the
	// cookie). Empty means no project is selected, so only global collections
	// are listed; the UI uses this to explain why.
	ProjectPath string `json:"project_path,omitempty"`
}

// ServeAgentKBCollections handles GET /api/agents/{id}/kb-collections.
func ServeAgentKBCollections(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/api/agents/")
	agentID := strings.TrimSuffix(path, "/kb-collections")
	if !isValidAgentID(agentID) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	configMutex.RLock()
	agent := model.GetAgent(agentID)
	configMutex.RUnlock()
	if agent == nil {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "AgentNotFound")
		return
	}

	// The collection list is scoped to the requesting project, the same way the
	// knowledge-base panel scopes it: global collections plus the current
	// project's. Another project's collections never appear.
	projectPath := middleware.GetProjectFromCookie(r)
	projectID, _ := projectIDForPath(projectPath)

	cols, err := kb.ListCollections(projectID)
	if err != nil {
		if errors.Is(err, kb.ErrUnavailable) {
			writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "KBUnavailable")
			return
		}
		writeLocalizedError(w, r, model.Internal(err))
		return
	}

	resp := agentKBCollectionsResponse{
		Collections: make([]agentKBCollectionJSON, 0, len(cols)),
		ProjectPath: projectPath,
	}
	for _, c := range cols {
		resp.Collections = append(resp.Collections, agentKBCollectionJSON{
			ID:          c.ID,
			Name:        c.Name,
			Scope:       c.Scope,
			Description: c.Description,
			DocCount:    c.DocCount,
			FailedCount: c.FailedCount,
			Selected:    model.CollectionPicked(agent.KBCollections, c.ID),
		})
	}

	writeJSON(w, http.StatusOK, resp)
}
