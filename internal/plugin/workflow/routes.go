package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"clawbench/internal/apphost"
	"clawbench/internal/httpx"
	"clawbench/internal/model"
	"clawbench/internal/plugins"
	"clawbench/internal/store"
)

// routes.go 是插件的 HTTP 接口（规格 13）。
//
// 路径（前端 web/src/components/workflow/api.ts 一一对应）：
//
//	GET    /api/workflows
//	POST   /api/workflows
//	GET    /api/workflows/{id}
//	PUT    /api/workflows/{id}
//	PATCH  /api/workflows/{id}        只改名字
//	DELETE /api/workflows/{id}
//	GET    /api/workflows/{id}/check  结构 + 配置缺失清单（+ 只是提醒的 hint）
//	GET    /api/workflows/{id}/snapshots  运行快照列表（按内容去重）
//	POST   /api/workflows/{id}/run    建运行并异步启动
//	GET    /api/workflow-runs         workflowId / sessionId 过滤
//	GET    /api/workflow-runs/{id}    详情（含节点记录）
//	POST   /api/workflow-runs/{id}/cancel
//	POST   /api/workflow-runs/{id}/resume
//	POST   /api/workflow-runs/{id}/answer
//
// 所有接口都按 cookie 里的项目归属隔离：读别的项目的流程 403，运行同理。
// 错误体统一 {error, code, details:[{nodeId, edgeId, message}]}。

const (
	workflowsPrefix    = "/api/workflows"
	workflowRunsPrefix = "/api/workflow-runs"
)

// workflowSummary 是列表行。卡片上要显示流程的形状与最近一次运行，所以除了
// 名字/节点数还带上缩略图、连线数、用到的智能体与最近运行。
type workflowSummary struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Description string        `json:"description"`
	NodeCount   int           `json:"nodeCount"`
	EdgeCount   int           `json:"edgeCount"`
	Agents      []string      `json:"agents"`
	Preview     *graphPreview `json:"preview,omitempty"`
	LastRun     *runBrief     `json:"lastRun,omitempty"`
	// UsesInput 报告流程里有没有节点用到 {{input}}：前端据此决定点「运行」
	// 时要不要弹初始输入框（没有就用不到输入，直接开跑）。
	UsesInput bool `json:"usesInput"`
	// SourceApp 非空表示来自托管应用（只读，卸载应用时收回）。
	SourceApp string `json:"sourceApp,omitempty"`
	SourceKey string `json:"sourceKey,omitempty"`
	// Scope 是作用域：project（只属于当前项目，默认）或 global（所有项目可见）。
	Scope string `json:"scope"`
	// Issues 是「这条流程还不能运行」的完整清单（结构 + 配置 + 变量引用）。
	// 空数组 = 能跑；半成品流程能保存，但带着非空的 issues。
	Issues    []Issue `json:"issues"`
	CreatedAt string  `json:"createdAt"`
	UpdatedAt string  `json:"updatedAt"`
}

// graphPreview 是列表卡片的形状图：按「第几层」把节点压成一组小方块，
// 不带坐标（缩略图不按坐标缩放，复杂图会缩到看不清）。
type graphPreview struct {
	Nodes []previewNode `json:"nodes"`
	Edges []previewEdge `json:"edges"`
}

type previewNode struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

type previewEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// previewOf 把图压成形状图：节点只留 id 与类型，连线只留首尾。
func previewOf(g Graph) *graphPreview {
	if len(g.Nodes) == 0 {
		return nil
	}
	p := &graphPreview{
		Nodes: make([]previewNode, 0, len(g.Nodes)),
		Edges: make([]previewEdge, 0, len(g.Edges)),
	}
	for _, n := range g.Nodes {
		p.Nodes = append(p.Nodes, previewNode{ID: n.ID, Type: string(n.Type)})
	}
	for _, e := range g.Edges {
		p.Edges = append(p.Edges, previewEdge{From: e.From, To: e.To})
	}
	return p
}

// graphAgents 按出现顺序去重图里用到的智能体 id。
func graphAgents(g Graph) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 2)
	for _, n := range g.Nodes {
		if n.Type != NodeTypeAgent || n.AgentID == "" || seen[n.AgentID] {
			continue
		}
		seen[n.AgentID] = true
		out = append(out, n.AgentID)
	}
	return out
}

// workflowDetail 是单个流程（含图）。
type workflowDetail struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Graph       Graph    `json:"graph"`
	NodeCount   int      `json:"nodeCount"`
	Agents      []string `json:"agents"`
	// UsesInput 同列表行：流程里有没有节点用到 {{input}}。
	UsesInput bool `json:"usesInput"`
	// SourceApp 非空表示来自托管应用（只读，卸载应用时收回）。
	SourceApp string `json:"sourceApp,omitempty"`
	SourceKey string `json:"sourceKey,omitempty"`
	// Scope 是作用域：project（只属于当前项目，默认）或 global（所有项目可见）。
	Scope string `json:"scope"`
	// Issues 同列表行：非空表示这条流程还不能运行。
	Issues    []Issue `json:"issues"`
	CreatedAt string  `json:"createdAt"`
	UpdatedAt string  `json:"updatedAt"`
}

// runSummary 是运行列表行。
type runSummary struct {
	ID           string `json:"id"`
	WorkflowID   string `json:"workflowId"`
	WorkflowName string `json:"workflowName"`
	SessionID    string `json:"sessionId"`
	Status       string `json:"status"`
	Trigger      string `json:"trigger"`
	TotalNodes   int    `json:"totalNodes"`
	DoneNodes    int    `json:"doneNodes"`
	SkippedNodes int    `json:"skippedNodes"`
	CurrentNode  string `json:"currentNode"`
	Round        int    `json:"round"`
	Error        string `json:"error"`
	StartedAt    string `json:"startedAt"`
	FinishedAt   string `json:"finishedAt"`
	// Unattended 是这次运行的模式：true = 无人值守（审批自动通过、提问跳过、
	// 流转不确认），false = 交互式（每个节点流转前弹确认框）。定时触发默认 true。
	Unattended bool `json:"unattended"`
	// Phase 是展示口径（见 RunStatus.Phase）：running 且有节点停住等你处理时是
	// "waiting"（界面写「部分暂停 · 等你处理」），其余等于 Status。
	Phase string `json:"phase"`
	// WaitReason 是 paused 的来源（manual / restart / node）：界面据此说「你点的
	// 暂停」还是「服务重启被打断」。
	WaitReason string `json:"waitReason"`
	// ElapsedMs 是这次运行「实际在跑」的累计毫秒数（不含停在提问 / 确认上的等待），
	// 界面概览头部显示「总耗时」。由服务端唯一解析（含「锚点 → 现在」那段），
	// 前端只搬运。
	ElapsedMs int64 `json:"elapsedMs"`
}

// runDetail 是运行详情；nodes 用 RunNode 自己的 camelCase JSON 标签。
type runDetail struct {
	runSummary
	Input        string                `json:"input"`
	Nodes        []*RunNode            `json:"nodes"`
	Graph        Graph                 `json:"graph"`
	NodeStatuses map[string]NodeStatus `json:"nodeStatuses"`
	// PausedCount 是停在「已暂停、等你处理」的节点数（运行在并行时仍是 running）。
	PausedCount int `json:"pausedCount"`
}

// countPausedNodes 数账本里 paused 的节点。
func countPausedNodes(statuses map[string]NodeStatus) int {
	n := 0
	for _, st := range statuses {
		if st == NodePaused {
			n++
		}
	}
	return n
}

// MountWorkflowRoutes 把工作流接口挂到插件路由表。
func MountWorkflowRoutes(m plugins.Mount) {
	// 注意顺序：更长的前缀先匹配，否则 /api/workflows/{id} 会吃掉 /check、/run。
	m.Auth(workflowsPrefix+"/", handleWorkflowByID)
	m.Auth(workflowsPrefix, handleWorkflowCollection)
	m.Auth(workflowRunsPrefix+"/", handleRunByID)
	m.Auth(workflowRunsPrefix, handleRunCollection)
}

// ---------------------------------------------------------------------------
// 流程（workflows）
// ---------------------------------------------------------------------------

func handleWorkflowCollection(w http.ResponseWriter, r *http.Request) {
	project, ok := httpx.RequireProject(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		listWorkflowSummaries(w, r, project)
	case http.MethodPost:
		createWorkflowRoute(w, r, project)
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func listWorkflowSummaries(w http.ResponseWriter, r *http.Request, project string) {
	projectID, err := store.ProjectIDForPath(project)
	if err != nil {
		writeWorkflowError(w, r, err)
		return
	}
	wfs, err := listWorkflows(projectID)
	if err != nil {
		writeWorkflowError(w, r, err)
		return
	}
	lastRuns, err := latestRuns(projectID)
	if err != nil {
		writeWorkflowError(w, r, err)
		return
	}
	out := make([]workflowSummary, 0, len(wfs))
	for _, wf := range wfs {
		s := workflowSummary{
			ID: wf.ID, Name: wf.Name, Description: wf.Description,
			NodeCount: len(wf.Graph.Nodes), EdgeCount: len(wf.Graph.Edges),
			Agents: graphAgents(wf.Graph), Preview: previewOf(wf.Graph),
			UsesInput: graphUsesInput(wf.Graph),
			SourceApp: wf.SourceApp, SourceKey: wf.SourceKey,
			Scope:     wf.Scope(),
			Issues:    checkWorkflow(wf.Graph),
			CreatedAt: wf.CreatedAt, UpdatedAt: wf.UpdatedAt,
		}
		if rb, ok := lastRuns[wf.ID]; ok {
			brief := rb
			s.LastRun = &brief
		}
		out = append(out, s)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"workflows": out})
}

type workflowInput struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Graph       *Graph  `json:"graph"`
	// Scope 缺省（或空）时：新建 = project（项目），更新 = 保持原作用域。
	Scope *string `json:"scope"`
}

func createWorkflowRoute(w http.ResponseWriter, r *http.Request, project string) {
	var in workflowInput
	if !httpx.DecodeJSON(w, r, &in) {
		return
	}
	if in.Name == nil || strings.TrimSpace(*in.Name) == "" {
		writeWorkflowError(w, r, errInvalidGraph(Issue{Message: "流程名不能为空"}))
		return
	}
	if in.Graph == nil {
		writeWorkflowError(w, r, errInvalidGraph(Issue{Message: "缺少图"}))
		return
	}
	g := in.Graph.normalized()
	applyAutoLayoutIfBlank(&g)
	projectID, err := store.ProjectIDForPath(project)
	if err != nil {
		writeWorkflowError(w, r, err)
		return
	}
	desc := ""
	if in.Description != nil {
		desc = *in.Description
	}
	scopeProjectID := projectID
	if in.Scope != nil && *in.Scope != "" {
		scopeProjectID, err = parseScope(*in.Scope, projectID)
		if err != nil {
			writeWorkflowError(w, r, err)
			return
		}
	}
	wf := &Workflow{ID: newID("wf"), ProjectID: scopeProjectID, Name: strings.TrimSpace(*in.Name), Description: desc, Graph: g}
	if err := insertWorkflow(wf); err != nil {
		writeWorkflowError(w, r, err)
		return
	}
	writeWorkflowDetail(w, wf)
}

func handleWorkflowByID(w http.ResponseWriter, r *http.Request) {
	project, ok := httpx.RequireProject(w, r)
	if !ok {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, workflowsPrefix+"/")
	id, sub, _ := strings.Cut(rest, "/")
	if id == "" {
		writeWorkflowError(w, r, &GraphError{Status: http.StatusNotFound, Msg: "workflow not found"})
		return
	}
	wf, ok := loadOwnedWorkflow(w, r, project, id)
	if !ok {
		return
	}
	if sub != "" {
		handleWorkflowSub(w, r, project, wf, sub)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeWorkflowDetail(w, wf)
	case http.MethodPut:
		if rejectAppOwnedWorkflow(w, r, wf) {
			return
		}
		updateWorkflowRoute(w, r, project, wf, true)
	case http.MethodPatch:
		if rejectAppOwnedWorkflow(w, r, wf) {
			return
		}
		updateWorkflowRoute(w, r, project, wf, false)
	case http.MethodDelete:
		if rejectAppOwnedWorkflow(w, r, wf) {
			return
		}
		// 先停掉该流程所有未结束的运行，再删流程：否则阻塞中的运行会话会
		// 一直占着，画布永远只读。
		cancelRunsForWorkflow(wf.ID)
		if err := deleteWorkflow(wf.ID); err != nil {
			writeWorkflowError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func writeWorkflowCheck(w http.ResponseWriter, g Graph) {
	issues := checkWorkflow(g)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"issues": issues, "runnable": len(issues) == 0})
}

func handleWorkflowSub(w http.ResponseWriter, r *http.Request, project string, wf *Workflow, sub string) {
	switch sub {
	case "check":
		serveWorkflowCheck(w, r, wf)
	case "snapshots":
		serveWorkflowSnapshots(w, r, project, wf)
	case "run":
		if !requireWorkflowMethod(w, r, http.MethodPost) {
			return
		}
		startWorkflowRun(w, r, project, wf)
	case "generate-name":
		if !requireWorkflowMethod(w, r, http.MethodPost) {
			return
		}
		generateWorkflowNameRoute(w, r, wf)
	case "layout":
		// 画布「自动重排」：只算坐标、不落库，结构不改。请求体是一张图（前端
		// 当前的未保存图），返回 id → 坐标。
		if !requireWorkflowMethod(w, r, http.MethodPost) {
			return
		}
		relayoutWorkflowRoute(w, r)
	default:
		writeWorkflowError(w, r, &GraphError{Status: http.StatusNotFound, Msg: "not found"})
	}
}

// requireWorkflowMethod 校验请求方法；不对时写好 405 并返回 false。
func requireWorkflowMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	return false
}

// serveWorkflowCheck 处理 /check：GET 查库里保存的图；POST 查请求体里带来的图
// （画布上还没保存的修改）。检查只有服务端一份（checkWorkflow），前端不再自己
// 算一份再合并——两份措辞稍有出入就会把同一件事显示成两行。
func serveWorkflowCheck(w http.ResponseWriter, r *http.Request, wf *Workflow) {
	switch r.Method {
	case http.MethodGet:
		writeWorkflowCheck(w, wf.Graph)
	case http.MethodPost:
		var in workflowInput
		if !httpx.DecodeJSON(w, r, &in) {
			return
		}
		if in.Graph == nil {
			writeWorkflowError(w, r, errInvalidGraph(Issue{Message: "缺少图"}))
			return
		}
		writeWorkflowCheck(w, in.Graph.normalized())
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// serveWorkflowSnapshots 处理 GET /snapshots：列出这条流程保存过的图快照。
func serveWorkflowSnapshots(w http.ResponseWriter, r *http.Request, project string, wf *Workflow) {
	if !requireWorkflowMethod(w, r, http.MethodGet) {
		return
	}
	projectID, err := store.ProjectIDForPath(project)
	if err != nil {
		writeWorkflowError(w, r, err)
		return
	}
	snaps, err := listWorkflowSnapshots(projectID, wf.ID)
	if err != nil {
		writeWorkflowError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"snapshots": snaps})
}

func updateWorkflowRoute(w http.ResponseWriter, r *http.Request, project string, wf *Workflow, replaceGraph bool) {
	var in workflowInput
	if !httpx.DecodeJSON(w, r, &in) {
		return
	}
	name, desc, g := wf.Name, wf.Description, wf.Graph
	if in.Name != nil {
		if strings.TrimSpace(*in.Name) == "" {
			writeWorkflowError(w, r, errInvalidGraph(Issue{Message: "流程名不能为空"}))
			return
		}
		name = strings.TrimSpace(*in.Name)
	}
	if in.Description != nil {
		desc = *in.Description
	}
	scopeProjectID := wf.ProjectID
	if in.Scope != nil && *in.Scope != "" {
		callerID, err := store.ProjectIDForPath(project)
		if err != nil {
			writeWorkflowError(w, r, err)
			return
		}
		scopeProjectID, err = parseScope(*in.Scope, callerID)
		if err != nil {
			writeWorkflowError(w, r, err)
			return
		}
	}
	if in.Graph != nil {
		g = in.Graph.normalized()
		applyAutoLayoutIfBlank(&g)
	} else if replaceGraph {
		// PUT 是整体替换：没带图就保留原图（前端 PUT 总是带图，这里只是宽容）。
		g = wf.Graph
	}
	if err := updateWorkflow(wf.ID, name, desc, g, scopeProjectID); err != nil {
		writeWorkflowError(w, r, err)
		return
	}
	got, err := getWorkflow(wf.ID)
	if err != nil || got == nil {
		writeWorkflowError(w, r, err)
		return
	}
	writeWorkflowDetail(w, got)
}

func startWorkflowRun(w http.ResponseWriter, r *http.Request, project string, wf *Workflow) {
	var in struct {
		Input string `json:"input"`
	}
	if err := httpx.DecodeOptionalJSON(r, &in); err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	run, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: wf.ID, Input: in.Input, Trigger: TriggerManual})
	if err != nil {
		writeWorkflowError(w, r, err)
		return
	}
	// 初始输入由前端在点「运行」时弹窗填好一起带进来，这里直接开跑。
	StartRun(run)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"runId": run.ID, "sessionId": run.SessionID})
}

// loadOwnedWorkflow 读到流程并核对项目归属（不存在 404，别的项目 403）。
func loadOwnedWorkflow(w http.ResponseWriter, r *http.Request, project, id string) (*Workflow, bool) {
	wf, err := getWorkflow(id)
	if err != nil {
		writeWorkflowError(w, r, err)
		return nil, false
	}
	if wf == nil {
		writeWorkflowError(w, r, &GraphError{Status: http.StatusNotFound, Msg: "workflow not found"})
		return nil, false
	}
	projectID, err := store.ProjectIDForPath(project)
	if err != nil {
		writeWorkflowError(w, r, err)
		return nil, false
	}
	// 全局流程（project_id=0，含应用自带的工作流）哪个项目都能读、能运行。
	if wf.ProjectID != projectID && wf.ProjectID != 0 {
		writeWorkflowError(w, r, &GraphError{Status: http.StatusForbidden, Msg: "workflow belongs to another project"})
		return nil, false
	}
	return wf, true
}

// rejectAppOwnedWorkflow 拒绝改写/删除来自应用的流程：它们由应用清单同步，
// 用户改了也会在下次同步被覆盖。要改就复制一份（复制出来的是普通流程）。
func rejectAppOwnedWorkflow(w http.ResponseWriter, r *http.Request, wf *Workflow) bool {
	if wf.SourceApp == "" {
		return false
	}
	writeWorkflowError(w, r, &GraphError{
		Status: http.StatusForbidden,
		Msg:    "来自应用「" + wf.SourceApp + "」的工作流只读：请复制一份再修改",
	})
	return true
}

func writeWorkflowDetail(w http.ResponseWriter, wf *Workflow) {
	httpx.WriteJSON(w, http.StatusOK, toWorkflowDetail(wf))
}

func toWorkflowDetail(wf *Workflow) workflowDetail {
	return workflowDetail{
		ID: wf.ID, Name: wf.Name, Description: wf.Description, Graph: wf.Graph,
		NodeCount: len(wf.Graph.Nodes), Agents: graphAgents(wf.Graph),
		UsesInput: graphUsesInput(wf.Graph),
		SourceApp: wf.SourceApp, SourceKey: wf.SourceKey,
		Scope:     wf.Scope(),
		Issues:    checkWorkflow(wf.Graph),
		CreatedAt: wf.CreatedAt, UpdatedAt: wf.UpdatedAt,
	}
}

// snapshotRunBrief 是快照下面挂的一条运行。
type snapshotRunBrief struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Trigger    string `json:"trigger"`
	SessionID  string `json:"sessionId"`
	StartedAt  string `json:"startedAt"`
	FinishedAt string `json:"finishedAt"`
}

// workflowSnapshot 是一份按内容去重后的运行快照：每次运行都会把当时的工作流
// 冻结进 workflow_runs.snapshot_json；这里把内容完全相同的运行归到一组，
// 列表里一条 = 一张图，下面列出跑过它的那几次运行。
type workflowSnapshot struct {
	// Key 是内容指纹（图的规范化 JSON 的 sha256），同一份内容永远同一个 key。
	Key         string             `json:"key"`
	Graph       Graph              `json:"graph"`
	NodeCount   int                `json:"nodeCount"`
	EdgeCount   int                `json:"edgeCount"`
	Agents      []string           `json:"agents"`
	RunCount    int                `json:"runCount"`
	FirstUsedAt string             `json:"firstUsedAt"`
	LastUsedAt  string             `json:"lastUsedAt"`
	Runs        []snapshotRunBrief `json:"runs"`
}

// snapshotKey 给一张图算内容指纹。先 normalized 补齐缺省值，再 json.Marshal
// （结构体字段顺序固定，输出确定），所以同一份内容永远得到同一个 key。
func snapshotKey(g Graph) string {
	b, err := json.Marshal(g.normalized())
	if err != nil {
		// Graph 里只有字符串/数字/切片，marshal 不会失败；兜底返回空串让每个
		// 快照各自成组，而不是把请求打挂。
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// listWorkflowSnapshots 列出某流程的运行快照（按内容去重），最近用过的在前。
func listWorkflowSnapshots(projectID int64, workflowID string) ([]workflowSnapshot, error) {
	runs, err := listRuns(runFilter{ProjectID: &projectID, WorkflowID: workflowID})
	if err != nil {
		return nil, err
	}
	// listRuns 按 started_at DESC 排好；第一条出现的顺序就是「最近用过」的顺序。
	byKey := map[string]*workflowSnapshot{}
	order := make([]string, 0, len(runs))
	for _, run := range runs {
		key := snapshotKey(run.Snapshot)
		g, ok := byKey[key]
		if !ok {
			g = &workflowSnapshot{
				Key:       key,
				Graph:     run.Snapshot,
				NodeCount: len(run.Snapshot.Nodes),
				EdgeCount: len(run.Snapshot.Edges),
				Agents:    graphAgents(run.Snapshot),
				Runs:      make([]snapshotRunBrief, 0, 1),
			}
			byKey[key] = g
			order = append(order, key)
		}
		g.Runs = append(g.Runs, snapshotRunBrief{
			ID: run.ID, Status: string(run.Status), Trigger: run.Trigger,
			SessionID: run.SessionID, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt,
		})
		g.RunCount = len(g.Runs)
		if g.LastUsedAt == "" || run.StartedAt > g.LastUsedAt {
			g.LastUsedAt = run.StartedAt
		}
		if g.FirstUsedAt == "" || run.StartedAt < g.FirstUsedAt {
			g.FirstUsedAt = run.StartedAt
		}
	}
	out := make([]workflowSnapshot, 0, len(order))
	for _, key := range order {
		out = append(out, *byKey[key])
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// 运行（workflow-runs）
// ---------------------------------------------------------------------------

func handleRunCollection(w http.ResponseWriter, r *http.Request) {
	project, ok := httpx.RequireProject(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}
	projectID, err := store.ProjectIDForPath(project)
	if err != nil {
		writeWorkflowError(w, r, err)
		return
	}
	q := r.URL.Query()
	f := runFilter{ProjectID: &projectID, WorkflowID: q.Get("workflowId"), SessionID: q.Get("sessionId")}
	if s := q.Get("status"); s != "" {
		for _, part := range strings.Split(s, ",") {
			if part = strings.TrimSpace(part); part != "" {
				f.Statuses = append(f.Statuses, RunStatus(part))
			}
		}
	}
	runs, err := listRuns(f)
	if err != nil {
		writeWorkflowError(w, r, err)
		return
	}
	out := make([]runSummary, 0, len(runs))
	for _, run := range runs {
		out = append(out, toRunSummary(run))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"runs": out})
}

func handleRunByID(w http.ResponseWriter, r *http.Request) {
	project, ok := httpx.RequireProject(w, r)
	if !ok {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, workflowRunsPrefix+"/")
	id, sub, _ := strings.Cut(rest, "/")
	if id == "" {
		writeWorkflowError(w, r, &GraphError{Status: http.StatusNotFound, Msg: "run not found"})
		return
	}
	run, ok := loadOwnedRun(w, r, project, id)
	if !ok {
		return
	}
	if sub == "" {
		if r.Method != http.MethodGet {
			httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
			return
		}
		nodes, err := listRunNodes(run.ID)
		if err != nil {
			writeWorkflowError(w, r, err)
			return
		}
		statuses := run.State.NodeStatuses
		if statuses == nil {
			statuses = map[string]NodeStatus{}
		}
		// 已取消的运行不显示「等你处理」：它停着但不再催你（能点「继续」接着跑）。
		pausedCount := countPausedNodes(statuses)
		if run.Status == RunCancelled {
			pausedCount = 0
		}
		summary := toRunSummary(run)
		summary.Phase = run.Status.Phase(pausedCount)
		httpx.WriteJSON(w, http.StatusOK, runDetail{
			runSummary:   summary,
			Input:        run.Input,
			Nodes:        nodes,
			Graph:        run.Snapshot,
			NodeStatuses: statuses,
			PausedCount:  pausedCount,
		})
		return
	}
	if r.Method != http.MethodPost {
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}
	handleRunAction(w, r, run, sub, project)
}

func handleRunAction(w http.ResponseWriter, r *http.Request, run *Run, sub, projectPath string) { //nolint:gocyclo,gocognit // many independent branches; splitting would obscure the flow
	switch sub {
	case "cancel":
		if err := CancelRun(run.ID); err != nil {
			writeWorkflowError(w, r, err)
			return
		}
	case "pause":
		if err := PauseRun(run.ID); err != nil {
			writeWorkflowError(w, r, err)
			return
		}
	case "resume":
		if _, err := ResumeRun(run.ID); err != nil {
			writeWorkflowError(w, r, err)
			return
		}
	case "unattended":
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if !httpx.DecodeJSON(w, r, &in) {
			return
		}
		if err := SetRunUnattended(run.ID, in.Enabled); err != nil {
			writeWorkflowError(w, r, err)
			return
		}
	case "answer":
		var in struct {
			NodeID string `json:"nodeId"`
			Answer string `json:"answer"`
		}
		if !httpx.DecodeJSON(w, r, &in) {
			return
		}
		if _, err := AnswerQuestion(run.ID, in.NodeID, in.Answer); err != nil {
			writeWorkflowError(w, r, err)
			return
		}
	default:
		// nodes/{nodeId}/stop：单节点暂停（终止按钮）——中断这条节点会话当前轮。
		// nodes/{nodeId}/resume：单节点继续——按暂停原因发续跑 / 催卡那一句。
		// nodes/{nodeId}/handoff：「启动交接」——固定发催卡提示跑一轮。
		if nodeID, tail, ok := nodeActionSub(sub); ok && (tail == "stop" || tail == "resume" || tail == "handoff") {
			var in struct {
				ExecID string `json:"execId"`
			}
			if err := httpx.DecodeOptionalJSON(r, &in); err != nil {
				httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
				return
			}
			var err error
			switch tail {
			case "stop":
				err = StopNode(run.ID, nodeID, in.ExecID)
			case "resume":
				err = ResumeNode(run.ID, nodeID, in.ExecID)
			case "handoff":
				err = StartHandoff(run.ID, nodeID, in.ExecID)
			}
			if err != nil {
				writeWorkflowError(w, r, err)
				return
			}
			break
		}
		// nodes/{nodeId}/chat
		if nodeID, ok := nodeChatID(sub); ok {
			var in struct {
				Message string            `json:"message"`
				Files   []model.FileEntry `json:"files"`
				// ExecID 是这一次执行的记录 id（workflow_run_nodes.id）：给了就
				// 定位到那次执行的节点会话，不给回落该节点最新一次执行。
				ExecID string `json:"execId"`
			}
			if !httpx.DecodeJSON(w, r, &in) {
				return
			}
			files, ok := validateNodeChatFiles(w, r, projectPath, in.Files)
			if !ok {
				return
			}
			if err := ChatWithNode(run.ID, nodeID, in.Message, files, in.ExecID); err != nil {
				writeWorkflowError(w, r, err)
				return
			}
			break
		}
		writeWorkflowError(w, r, &GraphError{Status: http.StatusNotFound, Msg: "not found"})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// nodeChatID 从 "nodes/{nodeId}/chat" 里取节点 id。
func nodeChatID(sub string) (string, bool) {
	return nodeSubID(sub, "chat")
}

// nodeActionSub 从 "nodes/{nodeId}/{tail}" 里取节点 id 与动作名。
func nodeActionSub(sub string) (nodeID, tail string, ok bool) {
	rest, ok := strings.CutPrefix(sub, "nodes/")
	if !ok {
		return "", "", false
	}
	nodeID, tail, _ = strings.Cut(rest, "/")
	if nodeID == "" || tail == "" {
		return "", "", false
	}
	return nodeID, tail, true
}

// nodeSubID 从 "nodes/{nodeId}/{tail}" 里取节点 id。
func nodeSubID(sub, wantTail string) (string, bool) {
	rest, ok := strings.CutPrefix(sub, "nodes/")
	if !ok {
		return "", false
	}
	nodeID, tail, _ := strings.Cut(rest, "/")
	if nodeID == "" || tail != wantTail {
		return "", false
	}
	return nodeID, true
}

// validateNodeChatFiles 校验节点追问带的附件，口径与单聊 / 队列一致：
//   - 相对路径按项目目录解析，走 model.ValidatePath（两侧 EvalSymlinks，逃出
//     项目根一律拒绝）；绝对路径只核对是否落在允许的根目录内。
//   - URL 只收 http(s)（与单聊 isSafeExternalURL 同口径）。
//   - 引用原样透传；条目（item）的图片只收平台自己的上传目录（与单聊一致）。
//   - 文件 / 目录必须存在（404），否则 403。
func validateNodeChatFiles(w http.ResponseWriter, r *http.Request, projectPath string, entries []model.FileEntry) ([]model.FileEntry, bool) {
	if len(entries) == 0 {
		return nil, true
	}
	basePath, _ := filepath.Abs(projectPath)
	out := make([]model.FileEntry, 0, len(entries))
	for _, e := range entries {
		if e.IsItem() {
			entry, ok := validatedNodeItemEntry(w, r, basePath, e)
			if !ok {
				return nil, false
			}
			out = append(out, entry)
			continue
		}
		if e.IsQuote() {
			out = append(out, e)
			continue
		}
		if e.IsURL() {
			entry, ok := validatedNodeURLEntry(w, r, e)
			if !ok {
				return nil, false
			}
			out = append(out, entry)
			continue
		}
		abs, ok := resolveNodeChatPath(w, r, basePath, e.Path)
		if !ok {
			return nil, false
		}
		info, err := os.Stat(abs)
		if err != nil {
			httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFound", map[string]any{"Path": e.Path})
			return nil, false
		}
		e.Path = abs
		e.IsDir = info.IsDir()
		out = append(out, e)
	}
	return out, true
}

// resolveNodeChatPath 把一个附件路径解析成绝对路径并核对边界。
//
// 与单聊 resolveAttachmentPath 同一口径：相对路径走 model.ValidatePath
// （两侧 EvalSymlinks，逃出项目根拒绝）；绝对路径（含 Windows 下的
// 盘符风格 / 前导斜杠）只核对是否落在允许的根目录内。
func resolveNodeChatPath(w http.ResponseWriter, r *http.Request, basePath, p string) (string, bool) {
	if p == "" {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return "", false
	}
	if abs, ok := nodeAbsolutePath(basePath, p); ok {
		if !httpx.IsPathUnderAnyRoot(abs) {
			httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
			return "", false
		}
		return abs, true
	}
	abs, ok := model.ValidatePath(basePath, p)
	if !ok {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return "", false
	}
	return abs, true
}

// nodeAbsolutePath 报告 path 是否表示绝对位置，并返回其绝对形式（与单聊
// asAbsolutePath 同一口径：Windows 下前导 "/" 也算绝对，盘符取自 basePath）。
func nodeAbsolutePath(basePath, p string) (string, bool) {
	if filepath.IsAbs(p) {
		abs, err := filepath.Abs(p)
		if err != nil {
			return "", false
		}
		return abs, true
	}
	if runtime.GOOS != "windows" || !strings.HasPrefix(p, "/") {
		return "", false
	}
	volume := filepath.VolumeName(basePath)
	if volume == "" {
		return "", false
	}
	abs, err := filepath.Abs(volume + p)
	if err != nil {
		return "", false
	}
	return abs, true
}

// validatedNodeURLEntry 与单聊 validatedURLEntry 同一口径：去首尾空白、只收
// http(s) 且带主机。
func validatedNodeURLEntry(w http.ResponseWriter, r *http.Request, e model.FileEntry) (model.FileEntry, bool) {
	u := strings.TrimSpace(e.URL)
	if !isSafeNodeChatURL(u) {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidURLAttachment")
		return model.FileEntry{}, false
	}
	return model.FileEntry{Path: e.Path, Kind: "url", URL: u}, true
}

// validatedNodeItemEntry 与单聊 validatedItemEntry 同一口径：title/subtitle
// 去空白、空条目拒绝、图片只收平台上传目录（数量上限 8）、AppID 规范化。
func validatedNodeItemEntry(w http.ResponseWriter, r *http.Request, basePath string, e model.FileEntry) (model.FileEntry, bool) {
	title := strings.TrimSpace(e.Title)
	subtitle := strings.TrimSpace(e.Subtitle)
	text := e.Text
	if title == "" && strings.TrimSpace(text) == "" && len(e.Images) == 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "EmptyItemAttachment")
		return model.FileEntry{}, false
	}
	images, ok := validatedNodeItemImages(w, r, basePath, e.Images)
	if !ok {
		return model.FileEntry{}, false
	}
	return model.FileEntry{
		Kind:     "item",
		Title:    title,
		Subtitle: subtitle,
		Text:     text,
		Images:   images,
		AppID:    validatedNodeItemAppID(e.AppID),
	}, true
}

const nodeItemMaxImages = 8

// nodeUploadNameRE 是平台分配的上传文件名：64 位内容哈希 + 图片扩展名
// （与 handler 的 appUploadNameRE 同一口径）。
var nodeUploadNameRE = regexp.MustCompile(`^[0-9a-f]{64}\.(?:png|jpg|gif|webp)$`)

func validatedNodeItemImages(w http.ResponseWriter, r *http.Request, basePath string, raw []string) ([]string, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	if len(raw) > nodeItemMaxImages {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLargeOrInvalid")
		return nil, false
	}
	root := filepath.Join(basePath, ".clawbench", "uploads")
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, p := range raw {
		clean, ok := validatedNodeUploadPath(w, r, root, p)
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

// validatedNodeUploadPath 校验一个 item 图片路径：只收平台上传目录下的
// 相对正斜杠路径，并解析真实路径（uploads 里可能有指向外面的链接）。
func validatedNodeUploadPath(w http.ResponseWriter, r *http.Request, root, raw string) (string, bool) {
	p := strings.TrimSpace(raw)
	if p == "" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "MissingPath")
		return "", false
	}
	if strings.Contains(p, "\\") || strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return "", false
	}
	clean := path.Clean(p)
	if clean != p || !strings.HasPrefix(clean, ".clawbench/uploads/") {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return "", false
	}
	if !nodeUploadNameRE.MatchString(path.Base(clean)) {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return "", false
	}
	abs, err := apphost.ResolveExistingPath(root, strings.TrimPrefix(clean, ".clawbench/uploads/"))
	if err != nil {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return "", false
	}
	st, err := os.Stat(abs)
	if err != nil || !st.Mode().IsRegular() {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "NoFileProvided")
		return "", false
	}
	return clean, true
}

func validatedNodeItemAppID(raw string) string {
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

// isSafeNodeChatURL 与单聊的 URL 附件同一口径：只收 http(s) 且带主机。
func isSafeNodeChatURL(raw string) bool {
	if strings.ContainsAny(raw, " \t\r\n[]") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return (scheme == "http" || scheme == "https") && u.Host != ""
}

// loadOwnedRun 读到运行并核对项目归属。
func loadOwnedRun(w http.ResponseWriter, r *http.Request, project, id string) (*Run, bool) {
	run, err := getRun(id)
	if err != nil {
		writeWorkflowError(w, r, err)
		return nil, false
	}
	if run == nil {
		writeWorkflowError(w, r, &GraphError{Status: http.StatusNotFound, Msg: "run not found"})
		return nil, false
	}
	projectID, err := store.ProjectIDForPath(project)
	if err != nil {
		writeWorkflowError(w, r, err)
		return nil, false
	}
	if run.ProjectID != projectID {
		writeWorkflowError(w, r, &GraphError{Status: http.StatusForbidden, Msg: "run belongs to another project"})
		return nil, false
	}
	return run, true
}

func toRunSummary(run *Run) runSummary {
	pausedCount := 0
	if run.Status == RunRunning {
		pausedCount = countPausedNodes(run.State.NodeStatuses)
	}
	return runSummary{
		ID: run.ID, WorkflowID: run.WorkflowID, WorkflowName: run.WorkflowName,
		SessionID: run.SessionID, Status: string(run.Status), Trigger: run.Trigger,
		TotalNodes: run.TotalNodes, DoneNodes: run.DoneNodes, SkippedNodes: run.SkippedNodes,
		CurrentNode: run.CurrentNode, Round: run.Round, Error: run.Error,
		StartedAt: run.StartedAt, FinishedAt: run.FinishedAt,
		Unattended: run.Unattended,
		Phase:      run.Status.Phase(pausedCount),
		WaitReason: run.WaitReason,
		ElapsedMs:  runElapsed(&run.State, run.Status == RunRunning, clockNow()).Milliseconds(),
	}
}

// ---------------------------------------------------------------------------
// 错误
// ---------------------------------------------------------------------------

// writeWorkflowError 把带定位信息的错误写成 {error, code, details}。
func writeWorkflowError(w http.ResponseWriter, r *http.Request, err error) {
	if err == nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	var ge *GraphError
	if errors.As(err, &ge) {
		status := ge.Status
		if status == 0 {
			status = http.StatusInternalServerError
		}
		details := ge.Issues
		if len(details) == 0 {
			details = []Issue{{Message: ge.Error()}}
		}
		httpx.WriteJSON(w, status, map[string]any{"error": ge.Error(), "code": status, "details": details})
		return
	}
	if errors.Is(err, errNotFound) {
		httpx.WriteJSON(w, http.StatusNotFound, map[string]any{"error": "not found", "code": http.StatusNotFound})
		return
	}
	slog.Warn("workflow: route failed", "path", r.URL.Path, "err", err)
	httpx.WriteJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "code": http.StatusInternalServerError})
}
