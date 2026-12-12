package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	userguide "clawbench/docs/user-guide"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 检索与用量类工具：历史对话（RAG）、项目、知识库、用量统计、用户手册。
//
// 全部只读。工具的目标是「一个工具一次答完」：后端返回的原始 JSON 字段多、
// 含内部 id 与时间戳，这里统一裁剪成模型真正需要的那几列再交出去，
// 既省 token，也避免模型按内部字段猜测语义。
func init() {
	register(toolsSearch)
}

// toolEnv 是一个工具处理器要用到的东西。Gateway 由 toolsSearch 闭包捕获，
// 不做包级变量——每个模块各持各的，避免注册顺序或测试互相踩。
type toolEnv struct {
	gw *Gateway
}

// 项目类工具共用的可选参数取值：不传 = 当前项目（Gateway 带的项目 cookie）；
// "all" = 跨全部项目（主进程在 RAG 与用量接口上按「没有项目 cookie」判定）。
const projectAll = "all"

// toolsSearch 注册本模块的全部工具。
func toolsSearch(srv *mcp.Server, gw *Gateway) {
	env := toolEnv{gw: gw}

	addTool(srv, &mcp.Tool{
		Name: "search_conversations",
		Description: "Search past conversations (keyword + semantic) and return matching passages with their source. " +
			"Use whenever the user refers to something discussed earlier.",
	}, env.searchConversations)

	addTool(srv, &mcp.Tool{
		Name: "list_projects",
		Description: "List projects with conversation history (most recent first) with path, session count and " +
			"whether the directory exists. Use it to resolve a project the user names.",
	}, env.listProjects)

	addTool(srv, &mcp.Tool{
		Name:        "get_message",
		Description: "Read one historical chat message in full by message_id (from a search).",
	}, env.getMessage)

	addTool(srv, &mcp.Tool{
		Name:        "get_session",
		Description: "Read one historical conversation's transcript, oldest first. Limit caps the messages.",
	}, env.getSession)

	addTool(srv, &mcp.Tool{
		Name: "search_sessions",
		Description: "Search conversations grouped by session (titles + contents), returning matching sessions with " +
			"a few passages. Use to find which conversation; use search_conversations for what was said.",
	}, env.searchSessions)

	addTool(srv, &mcp.Tool{
		Name: "search_knowledge_base",
		Description: "Search the knowledge base, returning title, collection, location and passage. Cite the document " +
			"title and location for every claim.",
	}, env.searchKnowledgeBase)

	addTool(srv, &mcp.Tool{
		Name:        "list_kb_collections",
		Description: "List knowledge base collections visible to the current project with ids, names and doc counts.",
	}, env.listKBCollections)

	addTool(srv, &mcp.Tool{
		Name:        "list_kb_documents",
		Description: "List the documents in one collection (title, status, chunk count).",
	}, env.listKBDocuments)

	addTool(srv, &mcp.Tool{
		Name: "query_usage",
		Description: "Query token and cost usage over a time range. Defaults to the current project; project=\"all\" " +
			"aggregates every project. Answers questions like \"which project cost the most last week\".",
	}, env.queryUsage)

	addTool(srv, &mcp.Tool{
		Name: "read_user_guide",
		Description: "Read the ClawBench user manual. Without topic it lists chapters; with topic it returns matching " +
			"chapters and headings to read next. Use when the user asks how to use a ClawBench feature.",
	}, readUserGuide)
}

// ── 通用小工具 ────────────────────────────────────────────────────────────────

// projectArgs 是项目类工具共用的可选参数。
type projectArgs struct {
	Project string `json:"project,omitempty" jsonschema:"optional: omit = current project, \"all\" = every project"`
}

// scopeAll 报告是否请求了跨项目范围。
func (p projectArgs) scopeAll() bool {
	return strings.EqualFold(strings.TrimSpace(p.Project), projectAll)
}

// gwFor 返回用于本次请求的 Gateway：跨项目时把项目 cookie 清空，
// 让主进程按「没有项目」处理（RAG 与用量接口都是这个语义）。
func (e toolEnv) gwFor(p projectArgs) *Gateway {
	if !p.scopeAll() {
		return e.gw
	}
	cp := *e.gw
	cp.project = ""
	return &cp
}

// clip 截断过长文本，避免一条命中就吃满上下文。
func clip(s string, limit int) string {
	r := []rune(s)
	if limit <= 0 || len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}

// formatTime 把时间格式化成 UTC 的 RFC3339；零值返回空串。
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// errFromGateway 把 HTTP 错误翻成模型能看懂、能据此纠错的提示。
// Gateway 已经脱敏，这里只按状态码补充「该改什么」。
func errFromGateway(err error) error {
	var ge *GatewayError
	if !errors.As(err, &ge) {
		return err
	}
	switch ge.Status {
	case http.StatusForbidden:
		// 主进程的「没选项目」是 403 NoProjectSelected / NoProjectSelected；
		// 项目归属不符是 AccessDenied。前者能靠选项目补救，后者不能。
		if strings.Contains(strings.ToLower(ge.Message), "noproject") {
			return errors.New("no project is selected: the current directory is not an open ClawBench project, " +
				"so the project-scoped API cannot tell which project to use; use list_projects to find the one the user means")
		}
		return fmt.Errorf("access denied by ClawBench: %s", ge.Message)
	case http.StatusServiceUnavailable:
		return fmt.Errorf("not available on this ClawBench instance: %s", ge.Message)
	case http.StatusNotFound:
		return fmt.Errorf("not found: %s", ge.Message)
	case http.StatusBadRequest:
		return fmt.Errorf("ClawBench rejected the request: %s (check the argument values)", ge.Message)
	}
	return err
}

// ── 历史对话 ─────────────────────────────────────────────────────────────────

type searchConversationsArgs struct {
	projectArgs
	Query            string `json:"query" jsonschema:"words or a question to search for"`
	ExcludeSessionID string `json:"exclude_session_id,omitempty" jsonschema:"session id to exclude, usually the current conversation"`
	Limit            int    `json:"limit,omitempty" jsonschema:"max passages, default 10, max 50"`
}

// conversationHit 是一条命中给模型看的剪影：不带内部 id、分数与原始时间结构。
type conversationHit struct {
	SessionID    string `json:"session_id"`
	SessionTitle string `json:"session_title"`
	MessageID    int64  `json:"message_id"`
	Role         string `json:"role"`
	Project      string `json:"project,omitempty"`
	CreatedAt    string `json:"created_at,omitempty"`
	Passage      string `json:"passage"`
}

type searchConversationsResult struct {
	Mode  string            `json:"mode"`
	Count int               `json:"count"`
	Note  string            `json:"note,omitempty"`
	Hits  []conversationHit `json:"hits"`
}

func (e toolEnv) searchConversations(ctx context.Context, _ *mcp.CallToolRequest, in searchConversationsArgs) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.Query) == "" {
		return nil, nil, errors.New("query must not be empty")
	}
	limit := clampLimit(in.Limit, 10, 50)
	body := map[string]any{"q": in.Query, "limit": limit}
	if in.ExcludeSessionID != "" {
		body["exclude_session_id"] = in.ExcludeSessionID
	}

	var raw struct {
		Mode    string `json:"mode"`
		Results []struct {
			ChunkText    string    `json:"chunk_text"`
			SessionID    string    `json:"session_id"`
			SessionTitle string    `json:"session_title"`
			MessageID    int64     `json:"message_id"`
			Role         string    `json:"role"`
			ProjectPath  string    `json:"project_path"`
			CreatedAt    time.Time `json:"created_at"`
		} `json:"results"`
	}
	if err := e.gwFor(in.projectArgs).Post(ctx, "/api/rag/search", body, &raw); err != nil {
		return nil, nil, errFromGateway(err)
	}

	out := searchConversationsResult{Mode: raw.Mode}
	all := in.scopeAll()
	current := e.gw.Project()
	for _, h := range raw.Results {
		hit := conversationHit{
			SessionID:    h.SessionID,
			SessionTitle: h.SessionTitle,
			MessageID:    h.MessageID,
			Role:         h.Role,
			CreatedAt:    formatTime(h.CreatedAt),
			Passage:      clip(h.ChunkText, 1200),
		}
		// 只有跨项目搜索才带项目路径；单项目下每条都重复当前项目没有价值。
		if all && h.ProjectPath != current {
			hit.Project = h.ProjectPath
		}
		out.Hits = append(out.Hits, hit)
	}
	out.Count = len(out.Hits)
	if out.Count == 0 {
		out.Note = "no matching passages were found"
	}
	res, err := textResult(out)
	return res, nil, err
}

type listProjectsArgs struct{}

type projectInfo struct {
	Path         string `json:"path"`
	Name         string `json:"name"`
	SessionCount int    `json:"session_count"`
	LastActiveAt string `json:"last_active_at,omitempty"`
	Exists       bool   `json:"exists"`
}

type listProjectsResult struct {
	Count    int           `json:"count"`
	Projects []projectInfo `json:"projects"`
}

func (e toolEnv) listProjects(ctx context.Context, _ *mcp.CallToolRequest, _ listProjectsArgs) (*mcp.CallToolResult, any, error) {
	var raw struct {
		Projects []struct {
			Path         string `json:"path"`
			SessionCount int    `json:"session_count"`
			LastActiveAt string `json:"last_active_at"`
			Exists       bool   `json:"exists"`
		} `json:"projects"`
	}
	if err := e.gw.Get(ctx, "/api/conversation-projects", &raw); err != nil {
		return nil, nil, errFromGateway(err)
	}
	out := listProjectsResult{}
	for _, p := range raw.Projects {
		out.Projects = append(out.Projects, projectInfo{
			Path:         p.Path,
			Name:         filepath.Base(p.Path),
			SessionCount: p.SessionCount,
			LastActiveAt: p.LastActiveAt,
			Exists:       p.Exists,
		})
	}
	out.Count = len(out.Projects)
	res, err := textResult(out)
	return res, nil, err
}

type getMessageArgs struct {
	ID int64 `json:"id" jsonschema:"the message_id returned by a search"`
}

// messageView 是一条历史消息给模型看的形态，去掉 projectPath、streaming 等内部字段。
type messageView struct {
	ID        int64    `json:"id"`
	SessionID string   `json:"session_id,omitempty"`
	Role      string   `json:"role"`
	Content   string   `json:"content"`
	CreatedAt string   `json:"created_at,omitempty"`
	Files     []string `json:"files,omitempty"`
}

func (e toolEnv) getMessage(ctx context.Context, _ *mcp.CallToolRequest, in getMessageArgs) (*mcp.CallToolResult, any, error) {
	if in.ID <= 0 {
		return nil, nil, errors.New("id must be a positive message id")
	}
	var raw struct {
		ID        int64     `json:"id"`
		SessionID string    `json:"sessionId"`
		Role      string    `json:"role"`
		Content   string    `json:"content"`
		CreatedAt time.Time `json:"createdAt"`
		Files     []struct {
			Path string `json:"path"`
		} `json:"files"`
	}
	path := "/api/rag/message?" + url.Values{"id": {strconv.FormatInt(in.ID, 10)}}.Encode()
	if err := e.gw.Get(ctx, path, &raw); err != nil {
		return nil, nil, errFromGateway(err)
	}
	var files []string
	for _, f := range raw.Files {
		if f.Path != "" {
			files = append(files, f.Path)
		}
	}
	res, err := textResult(messageView{
		ID:        raw.ID,
		SessionID: raw.SessionID,
		Role:      raw.Role,
		Content:   raw.Content,
		CreatedAt: formatTime(raw.CreatedAt),
		Files:     files,
	})
	return res, nil, err
}

type getSessionArgs struct {
	SessionID string `json:"session_id" jsonschema:"the session_id returned by a search"`
	Limit     int    `json:"limit,omitempty" jsonschema:"optional: return at most this many messages"`
}

type getSessionResult struct {
	SessionID string        `json:"session_id"`
	Total     int           `json:"total"`
	Truncated bool          `json:"truncated,omitempty"`
	Messages  []messageView `json:"messages"`
}

func (e toolEnv) getSession(ctx context.Context, _ *mcp.CallToolRequest, in getSessionArgs) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.SessionID) == "" {
		return nil, nil, errors.New("session_id must not be empty")
	}
	var raw struct {
		SessionID string `json:"session_id"`
		Total     int    `json:"total"`
		Messages  []struct {
			ID        int64     `json:"id"`
			Role      string    `json:"role"`
			Content   string    `json:"content"`
			CreatedAt time.Time `json:"createdAt"`
		} `json:"messages"`
	}
	path := "/api/rag/session?" + url.Values{"id": {in.SessionID}}.Encode()
	if err := e.gw.Get(ctx, path, &raw); err != nil {
		return nil, nil, errFromGateway(err)
	}
	out := getSessionResult{SessionID: raw.SessionID, Total: raw.Total}
	for i, m := range raw.Messages {
		// 超限从尾部截断：老会话的开头才是用户通常会问到的上下文。
		if in.Limit > 0 && i >= in.Limit {
			out.Truncated = true
			break
		}
		out.Messages = append(out.Messages, messageView{
			ID:        m.ID,
			Role:      m.Role,
			Content:   m.Content,
			CreatedAt: formatTime(m.CreatedAt),
		})
	}
	if out.Messages == nil {
		out.Messages = []messageView{}
	}
	res, err := textResult(out)
	return res, nil, err
}

type searchSessionsArgs struct {
	projectArgs
	Query       string `json:"query" jsonschema:"words to match in session titles and message contents"`
	SessionType string `json:"session_type,omitempty" jsonschema:"chat, group, task or all (default all)"`
	Archived    string `json:"archived,omitempty" jsonschema:"active, archived or all (default all)"`
	Limit       int    `json:"limit,omitempty" jsonschema:"max sessions, default 10, max 50"`
}

type sessionPassage struct {
	MessageID int64  `json:"message_id"`
	Role      string `json:"role"`
	Text      string `json:"text"`
}

type sessionHit struct {
	SessionID    string           `json:"session_id"`
	SessionTitle string           `json:"session_title"`
	SessionType  string           `json:"session_type,omitempty"`
	Project      string           `json:"project,omitempty"`
	Archived     bool             `json:"archived,omitempty"`
	CreatedAt    string           `json:"created_at,omitempty"`
	MatchCount   int              `json:"match_count"`
	Passages     []sessionPassage `json:"passages,omitempty"`
}

type searchSessionsResult struct {
	Count int          `json:"count"`
	Note  string       `json:"note,omitempty"`
	Hits  []sessionHit `json:"hits"`
}

func (e toolEnv) searchSessions(ctx context.Context, _ *mcp.CallToolRequest, in searchSessionsArgs) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.Query) == "" {
		return nil, nil, errors.New("query must not be empty")
	}
	limit := clampLimit(in.Limit, 10, 50)
	body := map[string]any{"q": in.Query}
	if in.SessionType != "" {
		body["session_type"] = in.SessionType
	}
	if in.Archived != "" {
		body["archived"] = in.Archived
	}

	var raw struct {
		Sessions []struct {
			SessionID    string    `json:"session_id"`
			SessionTitle string    `json:"session_title"`
			SessionType  string    `json:"session_type"`
			ProjectPath  string    `json:"project_path"`
			Archived     bool      `json:"archived"`
			CreatedAt    time.Time `json:"created_at"`
			MatchCount   int       `json:"match_count"`
			Chunks       []struct {
				MessageID int64  `json:"message_id"`
				Role      string `json:"role"`
				ChunkText string `json:"chunk_text"`
			} `json:"chunks"`
		} `json:"sessions"`
	}
	if err := e.gwFor(in.projectArgs).Post(ctx, "/api/rag/session-search", body, &raw); err != nil {
		return nil, nil, errFromGateway(err)
	}

	out := searchSessionsResult{}
	all := in.scopeAll()
	current := e.gw.Project()
	for i, s := range raw.Sessions {
		if i >= limit {
			break
		}
		hit := sessionHit{
			SessionID:    s.SessionID,
			SessionTitle: s.SessionTitle,
			SessionType:  s.SessionType,
			Archived:     s.Archived,
			CreatedAt:    formatTime(s.CreatedAt),
			MatchCount:   s.MatchCount,
		}
		if all && s.ProjectPath != current {
			hit.Project = s.ProjectPath
		}
		for _, c := range s.Chunks {
			hit.Passages = append(hit.Passages, sessionPassage{
				MessageID: c.MessageID,
				Role:      c.Role,
				Text:      clip(c.ChunkText, 600),
			})
		}
		out.Hits = append(out.Hits, hit)
	}
	out.Count = len(out.Hits)
	if out.Count == 0 {
		out.Note = "no matching sessions were found"
	}
	res, err := textResult(out)
	return res, nil, err
}

// ── 知识库 ───────────────────────────────────────────────────────────────────

type searchKnowledgeBaseArgs struct {
	Query         string  `json:"query" jsonschema:"what to look for in the knowledge base"`
	CollectionIDs []int64 `json:"collection_ids,omitempty" jsonschema:"restrict to these collection ids"`
	Limit         int     `json:"limit,omitempty" jsonschema:"max passages, default 8, max 50"`
}

type kbHit struct {
	DocumentTitle  string `json:"document_title"`
	CollectionName string `json:"collection_name"`
	Location       string `json:"location,omitempty"`
	Passage        string `json:"passage"`
}

type kbSearchResult struct {
	Mode  string  `json:"mode"`
	Count int     `json:"count"`
	Note  string  `json:"note,omitempty"`
	Hits  []kbHit `json:"hits"`
}

func (e toolEnv) searchKnowledgeBase(ctx context.Context, _ *mcp.CallToolRequest, in searchKnowledgeBaseArgs) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.Query) == "" {
		return nil, nil, errors.New("query must not be empty")
	}
	body := map[string]any{"q": in.Query, "limit": clampLimit(in.Limit, 8, 50)}
	if len(in.CollectionIDs) > 0 {
		body["collection_ids"] = in.CollectionIDs
	}

	var raw struct {
		Mode    string `json:"mode"`
		Results []struct {
			DocumentTitle  string `json:"document_title"`
			CollectionName string `json:"collection_name"`
			Location       string `json:"location"`
			ChunkText      string `json:"chunk_text"`
		} `json:"results"`
	}
	if err := e.gw.Post(ctx, "/api/kb/search", body, &raw); err != nil {
		return nil, nil, errFromGateway(err)
	}
	out := kbSearchResult{Mode: raw.Mode}
	for _, h := range raw.Results {
		out.Hits = append(out.Hits, kbHit{
			DocumentTitle:  h.DocumentTitle,
			CollectionName: h.CollectionName,
			Location:       h.Location,
			Passage:        clip(h.ChunkText, 1200),
		})
	}
	out.Count = len(out.Hits)
	if out.Count == 0 {
		out.Note = "nothing in the knowledge base matched; say so instead of guessing"
	}
	res, err := textResult(out)
	return res, nil, err
}

type listKBCollectionsArgs struct{}

type kbCollectionInfo struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Scope       string `json:"scope"`
	Description string `json:"description,omitempty"`
	DocCount    int    `json:"doc_count"`
	FailedCount int    `json:"failed_count,omitempty"`
}

type listKBCollectionsResult struct {
	Count       int                `json:"count"`
	Collections []kbCollectionInfo `json:"collections"`
}

func (e toolEnv) listKBCollections(ctx context.Context, _ *mcp.CallToolRequest, _ listKBCollectionsArgs) (*mcp.CallToolResult, any, error) {
	var raw struct {
		Collections []struct {
			ID          int64  `json:"id"`
			Name        string `json:"name"`
			Scope       string `json:"scope"`
			Description string `json:"description"`
			DocCount    int    `json:"doc_count"`
			FailedCount int    `json:"failed_count"`
		} `json:"collections"`
	}
	if err := e.gw.Get(ctx, "/api/kb/collections", &raw); err != nil {
		return nil, nil, errFromGateway(err)
	}
	out := listKBCollectionsResult{}
	for _, c := range raw.Collections {
		out.Collections = append(out.Collections, kbCollectionInfo{
			ID:          c.ID,
			Name:        c.Name,
			Scope:       c.Scope,
			Description: c.Description,
			DocCount:    c.DocCount,
			FailedCount: c.FailedCount,
		})
	}
	out.Count = len(out.Collections)
	res, err := textResult(out)
	return res, nil, err
}

type listKBDocumentsArgs struct {
	CollectionID int64 `json:"collection_id" jsonschema:"the collection id from list_kb_collections"`
}

type kbDocumentInfo struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	Tags       string `json:"tags,omitempty"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
	ChunkCount int    `json:"chunk_count"`
}

type listKBDocumentsResult struct {
	CollectionID int64            `json:"collection_id"`
	Count        int              `json:"count"`
	Documents    []kbDocumentInfo `json:"documents"`
}

func (e toolEnv) listKBDocuments(ctx context.Context, _ *mcp.CallToolRequest, in listKBDocumentsArgs) (*mcp.CallToolResult, any, error) {
	if in.CollectionID <= 0 {
		return nil, nil, errors.New("collection_id must be a positive id from list_kb_collections")
	}
	var raw struct {
		Documents []struct {
			ID         int64  `json:"id"`
			Title      string `json:"title"`
			Tags       string `json:"tags"`
			Status     string `json:"status"`
			Error      string `json:"error"`
			ChunkCount int    `json:"chunk_count"`
		} `json:"documents"`
	}
	path := "/api/kb/documents?" + url.Values{"collection_id": {strconv.FormatInt(in.CollectionID, 10)}}.Encode()
	if err := e.gw.Get(ctx, path, &raw); err != nil {
		return nil, nil, errFromGateway(err)
	}
	out := listKBDocumentsResult{CollectionID: in.CollectionID}
	for _, d := range raw.Documents {
		out.Documents = append(out.Documents, kbDocumentInfo{
			ID:         d.ID,
			Title:      d.Title,
			Tags:       d.Tags,
			Status:     d.Status,
			Error:      d.Error,
			ChunkCount: d.ChunkCount,
		})
	}
	out.Count = len(out.Documents)
	res, err := textResult(out)
	return res, nil, err
}

// ── 用量 ─────────────────────────────────────────────────────────────────────

type queryUsageArgs struct {
	projectArgs
	Since   string `json:"since" jsonschema:"start: YYYY-MM-DD (UTC day) or RFC3339, e.g. 2026-12-01"`
	Until   string `json:"until" jsonschema:"end: YYYY-MM-DD (whole day included) or RFC3339"`
	GroupBy string `json:"group_by,omitempty" jsonschema:"comma-separated model, backend, agent, project; empty = one total"`
}

type usageTotals struct {
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	TotalTokens  int64   `json:"total_tokens"`
	Credits      float64 `json:"credits"`
	CostUSD      float64 `json:"cost_usd"`
	Messages     int64   `json:"messages"`
}

type usageRow struct {
	Group        map[string]string `json:"group,omitempty"`
	InputTokens  int64             `json:"input_tokens"`
	OutputTokens int64             `json:"output_tokens"`
	TotalTokens  int64             `json:"total_tokens"`
	Credits      float64           `json:"credits"`
	CostUSD      float64           `json:"cost_usd"`
	Messages     int64             `json:"messages"`
}

type queryUsageResult struct {
	Since  string      `json:"since"`
	Until  string      `json:"until"`
	Scope  string      `json:"scope"`
	Totals usageTotals `json:"totals"`
	Rows   []usageRow  `json:"rows,omitempty"`
}

// usageDims 是 /api/usage/stats 接受的聚合维度。
var usageDims = map[string]bool{"model": true, "backend": true, "agent": true, "project": true}

func (e toolEnv) queryUsage(ctx context.Context, _ *mcp.CallToolRequest, in queryUsageArgs) (*mcp.CallToolResult, any, error) {
	start, err := parseUsageBound(in.Since, false)
	if err != nil {
		return nil, nil, fmt.Errorf("since: %w", err)
	}
	end, err := parseUsageBound(in.Until, true)
	if err != nil {
		return nil, nil, fmt.Errorf("until: %w", err)
	}
	if !end.After(start) {
		return nil, nil, errors.New("until must be later than since")
	}
	dims, err := splitDims(in.GroupBy)
	if err != nil {
		return nil, nil, err
	}

	scope := "project"
	if in.scopeAll() {
		scope = projectAll
	}
	q := url.Values{}
	q.Set("start", start.Format(time.RFC3339))
	q.Set("end", end.Format(time.RFC3339))
	q.Set("scope", scope)
	// 接口要求 dims 与 metrics 必填。没要求分组时仍传一个维度以取到 totals，
	// 只是不把 rows 交给模型。
	if len(dims) == 0 {
		q.Add("dims", "backend")
	} else {
		for _, d := range dims {
			q.Add("dims", d)
		}
	}
	q.Add("metrics", "total")
	q.Add("metrics", "input")
	q.Add("metrics", "output")
	q.Add("metrics", "cost")
	q.Set("limit", "50")

	var raw struct {
		Totals *struct {
			Input      int64   `json:"input"`
			Output     int64   `json:"output"`
			Total      int64   `json:"total"`
			Credit     float64 `json:"credit"`
			CostUSD    float64 `json:"costUsd"`
			MessageCnt int64   `json:"messageCnt"`
		} `json:"totals"`
		Rows []struct {
			Key        map[string]string `json:"key"`
			Input      int64             `json:"input"`
			Output     int64             `json:"output"`
			Total      int64             `json:"total"`
			Credit     float64           `json:"credit"`
			CostUSD    float64           `json:"costUsd"`
			MessageCnt int64             `json:"messageCnt"`
		} `json:"rows"`
	}
	if err = e.gwFor(in.projectArgs).Get(ctx, "/api/usage/stats?"+q.Encode(), &raw); err != nil {
		return nil, nil, errFromGateway(err)
	}

	out := queryUsageResult{
		Since: start.Format("2006-01-02T15:04:05Z"),
		Until: end.Format("2006-01-02T15:04:05Z"),
		Scope: scope,
	}
	if raw.Totals != nil {
		out.Totals = usageTotals{
			InputTokens:  raw.Totals.Input,
			OutputTokens: raw.Totals.Output,
			TotalTokens:  raw.Totals.Total,
			Credits:      raw.Totals.Credit,
			CostUSD:      raw.Totals.CostUSD,
			Messages:     raw.Totals.MessageCnt,
		}
	}
	if len(dims) > 0 {
		for _, r := range raw.Rows {
			out.Rows = append(out.Rows, usageRow{
				Group:        r.Key,
				InputTokens:  r.Input,
				OutputTokens: r.Output,
				TotalTokens:  r.Total,
				Credits:      r.Credit,
				CostUSD:      r.CostUSD,
				Messages:     r.MessageCnt,
			})
		}
	}
	res, err := textResult(out)
	return res, nil, err
}

// parseUsageBound 把 YYYY-MM-DD 或 RFC3339 解析成 UTC 时间。
//
// 纯日期按 UTC 整天理解：起始取当天 00:00:00Z；结束且要求含当天时取次日
// 00:00:00Z（接口是半开区间，这样「直到 12-07」包含 12-07 一整天）。
func parseUsageBound(v string, endInclusive bool) (time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, errors.New("date is required (YYYY-MM-DD)")
	}
	if t, err := time.Parse("2006-01-02", v); err == nil {
		if endInclusive {
			return t.Add(24 * time.Hour), nil
		}
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("cannot parse %q: use YYYY-MM-DD or RFC3339 like 2026-12-01T00:00:00Z", v)
}

// splitDims 解析 group_by 并校验维度名。
//
// 未知维度直接报错而不是忽略：静默退回「没有分组」会让模型以为拿到了分组
// 明细，实际上只是一个总数。
func splitDims(raw string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, p := range strings.Split(raw, ",") {
		d := strings.ToLower(strings.TrimSpace(p))
		if d == "" || seen[d] {
			continue
		}
		if !usageDims[d] {
			return nil, fmt.Errorf("unknown group_by value %q: use model, backend, agent or project", d)
		}
		out = append(out, d)
		seen[d] = true
	}
	return out, nil
}

// ── 用户手册 ─────────────────────────────────────────────────────────────────

type readUserGuideArgs struct {
	Topic string `json:"topic,omitempty" jsonschema:"chapter name or feature (e.g. knowledge base, git); omit to list all"`
}

type guideChapter struct {
	File     string   `json:"file"`
	Title    string   `json:"title"`
	Headings []string `json:"headings,omitempty"`
}

type readUserGuideResult struct {
	Dir      string         `json:"dir,omitempty"`
	Count    int            `json:"count"`
	Chapters []guideChapter `json:"chapters"`
	Note     string         `json:"note,omitempty"`
}

// readUserGuide 直接读本地手册，不走 Gateway。
//
// 目录来自 userguide.Dir()（主进程启动时解压）。不把整本手册倒给模型：
// 无 topic 时只列章节，有 topic 时只回命中章节的文件路径与小标题，模型再
// 自己 read 具体文件——一次读完整本会挤爆上下文。
func readUserGuide(_ context.Context, _ *mcp.CallToolRequest, in readUserGuideArgs) (*mcp.CallToolResult, any, error) {
	dir := userguide.Dir()
	if dir == "" {
		return nil, nil, errors.New("the user guide is not available: the ClawBench main process has not extracted it yet")
	}

	chapters, err := loadGuideChapters(dir)
	if err != nil {
		return nil, nil, err
	}

	topic := strings.TrimSpace(in.Topic)
	out := readUserGuideResult{Dir: dir}
	if topic != "" {
		chapters = filterChapters(chapters, topic)
		if len(chapters) == 0 {
			out.Note = fmt.Sprintf("no chapter matched %q; call again without topic to list every chapter", topic)
			res, resErr := textResult(out)
			return res, nil, resErr
		}
	}
	out.Chapters = chapters
	out.Count = len(chapters)
	if topic == "" {
		out.Note = "call again with topic=<chapter> to see its sections, then read the file itself"
	}
	res, err := textResult(out)
	return res, nil, err
}

// loadGuideChapters 读出手册目录下全部 .md 的标题与小标题。
func loadGuideChapters(dir string) ([]guideChapter, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("user guide directory %s no longer exists", dir)
		}
		return nil, fmt.Errorf("cannot read the user guide directory: %w", err)
	}
	var chapters []guideChapter
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, fmt.Errorf("cannot read %s: %w", e.Name(), err)
		}
		chapters = append(chapters, guideChapter{
			File:     full,
			Title:    guideTitle(data, e.Name()),
			Headings: guideHeadings(data),
		})
	}
	// README 置顶（它是目录页），其余按文件名排序，结果稳定可复现。
	sort.SliceStable(chapters, func(i, j int) bool {
		ri, rj := filepath.Base(chapters[i].File), filepath.Base(chapters[j].File)
		if (ri == "README.md") != (rj == "README.md") {
			return ri == "README.md"
		}
		return chapters[i].File < chapters[j].File
	})
	return chapters, nil
}

// guideTitle 取第一个一级标题作章节名；没有就用文件名。
func guideTitle(data []byte, name string) string {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "# "))
		}
	}
	return strings.TrimSuffix(name, ".md")
}

// guideHeadings 收集二、三级标题，最多 12 条。
//
// 只给模型看结构，不让它先把全文读进来；代码块里的 # 注释不算标题。
func guideHeadings(data []byte) []string {
	var out []string
	inFence := false
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if strings.HasPrefix(trimmed, "## ") || strings.HasPrefix(trimmed, "### ") {
			out = append(out, strings.TrimSpace(strings.TrimLeft(trimmed, "#")))
			if len(out) >= 12 {
				break
			}
		}
	}
	return out
}

// filterChapters 按主题筛选：文件名、标题或任一小标题含该词即命中。
// 不区分大小写；中文没有词边界，按子串匹配。
func filterChapters(chapters []guideChapter, topic string) []guideChapter {
	needle := strings.ToLower(topic)
	var out []guideChapter
	for _, c := range chapters {
		if chapterMatches(c, needle) {
			out = append(out, c)
		}
	}
	return out
}

func chapterMatches(c guideChapter, needle string) bool {
	if strings.Contains(strings.ToLower(strings.TrimSuffix(filepath.Base(c.File), ".md")), needle) ||
		strings.Contains(strings.ToLower(c.Title), needle) {
		return true
	}
	for _, h := range c.Headings {
		if strings.Contains(strings.ToLower(h), needle) {
			return true
		}
	}
	return false
}

// clampLimit 把可选的条数参数收进 [defaultN, maxN]。
func clampLimit(v, defaultN, maxN int) int {
	if v <= 0 {
		return defaultN
	}
	if v > maxN {
		return maxN
	}
	return v
}
