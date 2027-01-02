package workflow

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// store.go 管三张表：workflows / workflow_runs / workflow_run_nodes。
//
// 写一律走 store.WriteExec（全进程一把写锁），读走 store.ReadDB（WAL 下不
// 阻塞写）。运行态只有一份，就在这三张表里，内存里不另存副本（规格第 6 节）。

// sqlScanner 覆盖 *sql.Row 与 *sql.Rows 共有的 Scan。
type sqlScanner interface {
	Scan(dest ...any) error
}

// 流程的作用域：项目只属于当前项目，全局对所有项目可见（project_id = 0）。
const (
	ScopeProject = "project"
	ScopeGlobal  = "global"
)

// parseScope 把请求里的 scope 解析成落库的 project_id：global → 0，
// project → 调用方项目 id；未知值报 400。
func parseScope(scope string, callerProjectID int64) (int64, error) {
	switch scope {
	case ScopeProject:
		return callerProjectID, nil
	case ScopeGlobal:
		return 0, nil
	default:
		return 0, errInvalidGraph(Issue{Message: "scope 只能是 project 或 global"})
	}
}

// Workflow 是 workflows 的一行。Graph 已解析（含默认值补齐）。
type Workflow struct {
	ID          string
	ProjectID   int64
	Name        string
	Description string
	Graph       Graph
	// SourceApp / SourceKey 非空表示这条流程来自托管应用（source_key 是清单里的
	// 工作流 id）。应用自带的流程是全局的（project_id=0）、只读，卸载时收回。
	SourceApp string
	SourceKey string
	CreatedAt string
	UpdatedAt string
}

// Scope 返回这条流程的作用域。应用自带的流程与 project_id = 0 的流程都是全局的。
func (w *Workflow) Scope() string {
	if w.ProjectID == 0 || w.SourceApp != "" {
		return ScopeGlobal
	}
	return ScopeProject
}

// Run 是 workflow_runs 的一行。
type Run struct {
	ID           string
	WorkflowID   string
	WorkflowName string
	ProjectID    int64
	Snapshot     Graph
	State        RunState
	Input        string
	Status       RunStatus
	WaitReason   string
	// Unattended 是这次运行的模式：true = 无人值守（审批自动通过、节点提问跳过、
	// 交接卡自动提交，AI 自主决定下一步）。定时触发的运行建出来就是 true；手动
	// 运行默认 false（交互式：节点开了「交接前问我」时写出交接卡会停下来等用户点
	// 「提交到下一步」），执行中可以临时打开，只管这一次运行，下一次运行重新按默认。
	//
	// 它不是流程配置：画布上的「自动同意审批」是另一回事（见 Graph.AutoApprove），
	// 两者是「或」的关系——谁开都算开。
	Unattended   bool
	Trigger      string
	TriggerRef   string
	SessionID    string
	TotalNodes   int
	DoneNodes    int
	SkippedNodes int
	CurrentNode  string
	Round        int
	Error        string
	StartedAt    string
	FinishedAt   string
	UpdatedAt    string

	// ProjectPath 是运行所属项目的路径（内存字段，不落库——由 project_id 反查）。
	ProjectPath string
}

// RunNode 是 workflow_run_nodes 的一行。
type RunNode struct {
	ID     string `json:"id"`
	RunID  string `json:"runId"`
	NodeID string `json:"nodeId"`
	// NodeName / SessionID 是前端建「节点会话 id → 发言人」映射的键，必须有。
	NodeName    string     `json:"nodeName"`
	NodeType    string     `json:"nodeType"`
	AgentID     string     `json:"agentId"`
	Model       string     `json:"model"`
	Iteration   int        `json:"iteration"`
	ExecSeq     int        `json:"execSeq"`
	Status      NodeStatus `json:"status"`
	SessionID   string     `json:"sessionId"`
	MessageID   int64      `json:"messageId"`
	InputPrompt string     `json:"inputPrompt"`
	Output      string     `json:"output"`
	// Error 是这一行停下时的原因（节点 paused 时：已暂停（你点的）/ 超时 /
	// 还没写出交接卡 / 交接卡格式不对…，见 runner.go 的 reason* 常量）。
	Error      string `json:"error"`
	StartedAt  string `json:"startedAt"`
	FinishedAt string `json:"finishedAt"`
}

// State 是 state_json 的引擎账本（规格 7.2：边计数、返工计数、已计数节点、
// 边判定留痕）。
type RunState struct {
	// EdgeCounts 是每条边被走了几次（回边上限用它）。
	EdgeCounts map[string]int `json:"edgeCounts,omitempty"`
	// Counted 是已计入进度分子的节点（只增不减，规格 10.1）。
	Counted map[string]bool `json:"counted,omitempty"`
	// Verdicts 是每条边最近一次的判定（走了/没走），就绪判定读它。
	Verdicts map[string]bool `json:"verdicts,omitempty"`
	// Rounds 是每个节点当前轮次（回边重新激活 +1）。
	Rounds map[string]int `json:"rounds,omitempty"`
	// NodeStatuses 是每个节点当前状态（与最新记录一致；引擎用它算就绪）。
	NodeStatuses map[string]NodeStatus `json:"nodeStatuses,omitempty"`
	// WaitStartedAt 是进入当前 waiting_* 的时刻（空 = 不在等待）。
	WaitStartedAt string `json:"waitStartedAt,omitempty"`
	// ActiveSec 是已累计的非等待执行秒数（运行总时长上限用，规格 9.7）。
	ActiveSec int `json:"activeSec,omitempty"`
	// ElapsedSec 是已累计的非等待执行秒数，**不清零**（界面「总耗时」用）。
	// 与 ActiveSec 同源累加，但用户点「继续」时 resetClock 只清 ActiveSec——
	// 超时判定要重新给满上限，而总耗时不该被点一次「继续」抹掉。
	ElapsedSec int `json:"elapsedSec,omitempty"`
	// ActiveStartedAt 是当前这段 active 计时的起点（结算后刷新）。
	ActiveStartedAt string `json:"activeStartedAt,omitempty"`
	// Manual 是待拼进下一轮提示词的人工补充（用户的回答 / 接着聊的内容），按节点 id 存。
	// 从 Run 的内存字段挪进来：不落库的话服务一重启就丢。
	Manual map[string]string `json:"manual,omitempty"`
	// Resume 标记某个节点的下一次启动是「接着原会话说」（短提示词），值是原因：
	//   "answer"  —— 用户回答了提问 / 接着聊
	//   "chat"    —— 在会话里接着聊
	//   "restart" —— 暂停 / 服务重启后点「继续」
	//   "nudge"   —— 暂停原因是「没写卡 / 卡坏 / 走向没命中…」，点「继续」发催卡提示
	// 启动时消费掉（delete），之后照常走完整任务书。
	Resume map[string]string `json:"resume,omitempty"`
	// ResumeDetail 是续跑时随原因带的一句补充（目前只有「交接卡格式不对：<原因>」
	// 里的 <原因>，喂给 handoffRepairNudgeText），与 Resume 配对、启动时一起消费。
	ResumeDetail map[string]string `json:"resumeDetail,omitempty"`
	// AutoSubmitHandoff 标记某节点这一轮出卡后自动提交（不等「交接前问我」）：
	// 运行中（部分暂停）点「现在交接」时置上，那一轮结束时消费掉（出卡 → 提交，
	// 没出卡 → 清掉，别留到下一次）。
	AutoSubmitHandoff map[string]bool `json:"autoSubmitHandoff,omitempty"`
}

func (s *RunState) ensure() {
	if s.EdgeCounts == nil {
		s.EdgeCounts = map[string]int{}
	}
	if s.Counted == nil {
		s.Counted = map[string]bool{}
	}
	if s.Verdicts == nil {
		s.Verdicts = map[string]bool{}
	}
	if s.Rounds == nil {
		s.Rounds = map[string]int{}
	}
	if s.NodeStatuses == nil {
		s.NodeStatuses = map[string]NodeStatus{}
	}
	if s.Manual == nil {
		s.Manual = map[string]string{}
	}
	if s.Resume == nil {
		s.Resume = map[string]string{}
	}
	if s.ResumeDetail == nil {
		s.ResumeDetail = map[string]string{}
	}
	if s.AutoSubmitHandoff == nil {
		s.AutoSubmitHandoff = map[string]bool{}
	}
}

// now 返回统一的入库时间格式（UTC RFC3339）。
func now() string { return time.Now().UTC().Format(time.RFC3339) }

// newID 生成带前缀的行 id。
func newID(prefix string) string {
	return prefix + "_" + randomHex(12)
}

// ---------------------------------------------------------------------------
// workflows
// ---------------------------------------------------------------------------

const workflowCols = `id, project_id, name, description, graph_json, source_app, source_key, created_at, updated_at`

// insertWorkflow 新建一行流程。
func insertWorkflow(w *Workflow) error {
	ts := now()
	w.CreatedAt, w.UpdatedAt = ts, ts
	gj, err := marshalGraph(w.Graph)
	if err != nil {
		return err
	}
	_, err = writeExec(
		`INSERT INTO workflows (`+workflowCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		w.ID, w.ProjectID, w.Name, w.Description, gj, w.SourceApp, w.SourceKey, ts, ts,
	)
	return err
}

// updateWorkflow 整体保存一张图（单行更新）。projectID 是落库的作用域归属
// （0 = 全局，否则是项目 id）。
func updateWorkflow(id, name, description string, g Graph, projectID int64) error {
	gj, err := marshalGraph(g)
	if err != nil {
		return err
	}
	res, err := writeExec(
		`UPDATE workflows SET name = ?, description = ?, graph_json = ?, project_id = ?, updated_at = ? WHERE id = ?`,
		name, description, gj, projectID, now(), id,
	)
	if err != nil {
		return err
	}
	return requireOneRow(res)
}

// getWorkflow 读一行流程。不存在返回 (nil, nil)。
func getWorkflow(id string) (*Workflow, error) {
	row := readDB().QueryRow(`SELECT `+workflowCols+` FROM workflows WHERE id = ?`, id)
	return scanWorkflow(row)
}

// GetWorkflowName 供确认弹窗描述用（cmd/server 注入给 confirm.SetWorkflowNameLookup）。
func GetWorkflowName(id string) (string, bool) {
	wf, err := getWorkflow(id)
	if err != nil || wf == nil || wf.Name == "" {
		return "", false
	}
	return wf.Name, true
}

// listWorkflows 按项目列流程，最近更新的在前。
//
// 全局流程（project_id = 0，含应用自带的工作流）每个项目都列出来。
func listWorkflows(projectID int64) ([]*Workflow, error) {
	rows, err := readDB().Query(
		`SELECT `+workflowCols+` FROM workflows WHERE project_id = ? OR project_id = 0 OR source_app <> '' ORDER BY updated_at DESC, id`,
		projectID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*Workflow
	for rows.Next() {
		w, err := scanWorkflow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// deleteWorkflow 删一行流程。运行记录不删（规格 12.2：「已运行的记录会保留」）。
func deleteWorkflow(id string) error {
	res, err := writeExec(`DELETE FROM workflows WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return requireOneRow(res)
}

func scanWorkflow(s sqlScanner) (*Workflow, error) {
	var w Workflow
	var gj string
	err := s.Scan(&w.ID, &w.ProjectID, &w.Name, &w.Description, &gj, &w.SourceApp, &w.SourceKey, &w.CreatedAt, &w.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	g, perr := parseGraph([]byte(gj))
	if perr != nil {
		return nil, fmt.Errorf("workflow %s: %w", w.ID, perr)
	}
	w.Graph = g
	return &w, nil
}

// ---------------------------------------------------------------------------
// workflow_runs
// ---------------------------------------------------------------------------

const runCols = `id, workflow_id, workflow_name, project_id, snapshot_json, state_json, input, status,
	wait_reason, unattended, trigger, trigger_ref, session_id, total_nodes, done_nodes, skipped_nodes,
	current_node, round, error, started_at, finished_at, updated_at`

// insertRun 写一行运行。
func insertRun(r *Run) error {
	sj, err := marshalGraph(r.Snapshot)
	if err != nil {
		return err
	}
	stmt, err := marshalState(&r.State)
	if err != nil {
		return err
	}
	ts := now()
	if r.StartedAt == "" {
		r.StartedAt = ts
	}
	r.UpdatedAt = ts
	_, err = writeExec(
		`INSERT INTO workflow_runs (`+runCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.WorkflowID, r.WorkflowName, r.ProjectID, sj, stmt, r.Input, string(r.Status),
		r.WaitReason, r.Unattended, r.Trigger, r.TriggerRef, r.SessionID, r.TotalNodes, r.DoneNodes, r.SkippedNodes,
		r.CurrentNode, r.Round, r.Error, r.StartedAt, r.FinishedAt, r.UpdatedAt,
	)
	if err != nil {
		return err
	}
	// 新运行一建出来就广播：列表里那条运行行立刻能拿到状态/轮次/节点，
	// 不用等别的刷新。
	broadcastRunUpdate(r.ID)
	return nil
}

// getRun 读一行运行。不存在返回 (nil, nil)。
func getRun(id string) (*Run, error) {
	row := readDB().QueryRow(`SELECT `+runCols+` FROM workflow_runs WHERE id = ?`, id)
	return scanRun(row)
}

// runBrief 是「最近一次运行」的摘要（列表卡片用）：状态、进度、开始时间。
type runBrief struct {
	Status     string `json:"status"`
	DoneNodes  int    `json:"doneNodes"`
	TotalNodes int    `json:"totalNodes"`
	StartedAt  string `json:"startedAt"`
}

// latestRuns 取每个流程最近一次运行，按 workflow_id 索引。
//
// SQLite 的裸列语义：查询里只有一个 max() 聚合时，其余裸列取自那一行，
// 所以一条语句就能拿到「每组最新一行」。
func latestRuns(projectID int64) (map[string]runBrief, error) {
	rows, err := readDB().Query(
		`SELECT workflow_id, status, done_nodes, total_nodes, started_at, MAX(started_at)
		 FROM workflow_runs WHERE project_id = ? GROUP BY workflow_id`,
		projectID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]runBrief{}
	for rows.Next() {
		var wfID string
		var b runBrief
		var started, latest string
		if err := rows.Scan(&wfID, &b.Status, &b.DoneNodes, &b.TotalNodes, &started, &latest); err != nil {
			return nil, err
		}
		b.StartedAt = started
		out[wfID] = b
	}
	return out, rows.Err()
}

// runFilter 是运行列表的过滤条件。
type runFilter struct {
	ProjectID  *int64
	WorkflowID string
	SessionID  string
	Statuses   []RunStatus
	Limit      int
}

// listRuns 列运行，最近开始的在前。
func listRuns(f runFilter) ([]*Run, error) {
	q := `SELECT ` + runCols + ` FROM workflow_runs WHERE 1=1`
	var args []any
	if f.ProjectID != nil {
		q += ` AND project_id = ?`
		args = append(args, *f.ProjectID)
	}
	if f.WorkflowID != "" {
		q += ` AND workflow_id = ?`
		args = append(args, f.WorkflowID)
	}
	if f.SessionID != "" {
		q += ` AND session_id = ?`
		args = append(args, f.SessionID)
	}
	if len(f.Statuses) > 0 {
		q += ` AND status IN (` + placeholders(len(f.Statuses)) + `)`
		for _, s := range f.Statuses {
			args = append(args, string(s))
		}
	}
	q += ` ORDER BY started_at DESC, id`
	if f.Limit > 0 {
		q += ` LIMIT ?`
		args = append(args, f.Limit)
	}
	rows, err := readDB().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// runUpdate 是一次运行行的增量更新（只写非零字段）。
type runUpdate struct {
	Status       *RunStatus
	Input        *string
	WaitReason   *string
	CurrentNode  *string
	Round        *int
	Error        *string
	FinishedAt   *string
	TotalNodes   *int
	DoneNodes    *int
	SkippedNodes *int
	State        *RunState
	Unattended   *bool
}

// updateRun 按 runUpdate 更新一行；只有状态允许的调用方才会走到这里。
func updateRun(id string, u runUpdate) error { //nolint:gocyclo // 按字段拼 UPDATE 语句
	sets := []string{"updated_at = ?"}
	args := []any{now()}
	if u.Status != nil {
		sets = append(sets, "status = ?")
		args = append(args, string(*u.Status))
	}
	if u.Input != nil {
		sets = append(sets, "input = ?")
		args = append(args, *u.Input)
	}
	if u.WaitReason != nil {
		sets = append(sets, "wait_reason = ?")
		args = append(args, *u.WaitReason)
	}
	if u.CurrentNode != nil {
		sets = append(sets, "current_node = ?")
		args = append(args, *u.CurrentNode)
	}
	if u.Round != nil {
		sets = append(sets, "round = ?")
		args = append(args, *u.Round)
	}
	if u.Error != nil {
		sets = append(sets, "error = ?")
		args = append(args, *u.Error)
	}
	if u.FinishedAt != nil {
		sets = append(sets, "finished_at = ?")
		args = append(args, *u.FinishedAt)
	}
	if u.TotalNodes != nil {
		sets = append(sets, "total_nodes = ?")
		args = append(args, *u.TotalNodes)
	}
	if u.DoneNodes != nil {
		sets = append(sets, "done_nodes = ?")
		args = append(args, *u.DoneNodes)
	}
	if u.SkippedNodes != nil {
		sets = append(sets, "skipped_nodes = ?")
		args = append(args, *u.SkippedNodes)
	}
	if u.State != nil {
		sj, err := marshalState(u.State)
		if err != nil {
			return err
		}
		sets = append(sets, "state_json = ?")
		args = append(args, sj)
	}
	if u.Unattended != nil {
		sets = append(sets, "unattended = ?")
		args = append(args, *u.Unattended)
	}
	args = append(args, id)
	res, err := writeExec(`UPDATE workflow_runs SET `+joinComma(sets)+` WHERE id = ?`, args...)
	if err != nil {
		return err
	}
	// 一行都没改到（id 不存在）不广播：否则 broadcastRunUpdate 回查不到行，
	// 语义上「没这行还通知」没意义。
	if n, rerr := res.RowsAffected(); rerr == nil && n > 0 {
		broadcastRunUpdate(id)
	}
	return nil
}

// setRunStatusIf 是带前置状态的条件更新（状态机守卫）。
// 返回是否真的更新了一行——false 表示前端拿到的状态已经变了（409）。
func setRunStatusIf(runID string, from []RunStatus, to RunStatus, extra runUpdate) (bool, error) {
	// status 单独写在这里（不经过 runUpdate.Status）：目标状态是必填参数，
	// 而 runUpdate 里那个指针只有 updateRun 用。
	sets := []string{"status = ?", "updated_at = ?"}
	args := []any{string(to), now()}
	apply := func(col string, v any) { sets = append(sets, col+" = ?"); args = append(args, v) }
	if extra.WaitReason != nil {
		apply("wait_reason", *extra.WaitReason)
	}
	if extra.CurrentNode != nil {
		apply("current_node", *extra.CurrentNode)
	}
	if extra.Round != nil {
		apply("round", *extra.Round)
	}
	if extra.Error != nil {
		apply("error", *extra.Error)
	}
	if extra.FinishedAt != nil {
		apply("finished_at", *extra.FinishedAt)
	}
	if extra.DoneNodes != nil {
		apply("done_nodes", *extra.DoneNodes)
	}
	if extra.SkippedNodes != nil {
		apply("skipped_nodes", *extra.SkippedNodes)
	}
	if extra.State != nil {
		sj, err := marshalState(extra.State)
		if err != nil {
			return false, err
		}
		apply("state_json", sj)
	}
	q := `UPDATE workflow_runs SET ` + joinComma(sets) + ` WHERE id = ? AND status IN (` + placeholders(len(from)) + `)`
	args = append(args, runID)
	for _, f := range from {
		args = append(args, string(f))
	}
	res, err := writeExec(q, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err == nil && n > 0 {
		broadcastRunUpdate(runID)
	}
	return n > 0, err
}

// activeRunsForTask 返回某定时任务下未结束的运行（规格 7.4：再触发被跳过）。
func activeRunsForTask(triggerRef string) (int, error) {
	var n int
	err := readDB().QueryRow(
		`SELECT COUNT(*) FROM workflow_runs WHERE trigger_ref = ? AND status IN ('running','paused')`,
		triggerRef,
	).Scan(&n)
	return n, err
}

// markRunningRunsPaused 在启动时把 running 的运行标 paused（wait_reason = restart）。
//
// 规格 9.6：进程重启时还在 running 的运行与节点都标 paused；已经 paused 的
// 节点原样留着（原因不能丢）。运行与节点写的暂停类型是「服务重启中断」
// （wait_reason = restart / 节点原因 restart）——这就是「被这次重启打断」的
// 信号：只有重启那一刻还在 running 的才会是它，手动暂停（manual）、等用户
// 处理（node）、已取消（cancelled）的运行都不碰。启动后由 StartRestartResume
// 挑出 wait_reason = restart 的运行自动续跑（受 chat.auto_continue_enabled
// 开关管）。
//
// 有一条分支例外：**有节点原本就停在等用户处理**的运行（部分暂停，status 仍是
// running）不写 restart——那是等人，不是被打断，wait_reason 记成 node，重启
// 后等用户自己点「继续」。
//
// 账本的 NodeStatuses 也要同步改成 paused：不然重启后点「继续」，账本里节点
// 还写着 running，就绪判定（只认 pending）找不到任何就绪节点，整条运行会被
// 判成「调度卡住：没有任何节点可以推进」。
func markRunningRunsPaused() (int64, error) { //nolint:gocyclo // 查询 + 逐行扫描 + 批量更新
	ids, err := runningRunIDs()
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}

	// 有节点在等用户处理的运行单独记成 node（等人，不是被打断）。
	waiting := map[string]bool{}
	for _, id := range ids {
		if runHasWaitingNode(id) {
			waiting[id] = true
		}
	}
	restartIDs := make([]string, 0, len(ids))
	for _, id := range ids {
		if !waiting[id] {
			restartIDs = append(restartIDs, id)
		}
	}
	ts := now()
	args := make([]any, 0, len(ids)+2)
	args = append(args, ts)
	for _, id := range ids {
		args = append(args, id)
	}
	// 先统一落 paused，再按有没有等用户处理的节点分别写 wait_reason。
	res, err := writeExec(
		`UPDATE workflow_runs SET status = 'paused', error = '', updated_at = ? WHERE status = 'running' AND id IN (`+placeholders(len(ids))+`)`,
		args...,
	)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, nil
	}
	if len(restartIDs) > 0 {
		if werr := setRunWaitReason(WaitReasonRestart, restartIDs); werr != nil {
			return n, werr
		}
	}
	if len(waiting) > 0 {
		waitingIDs := make([]string, 0, len(waiting))
		for id := range waiting {
			waitingIDs = append(waitingIDs, id)
		}
		if werr := setRunWaitReason(WaitReasonNode, waitingIDs); werr != nil {
			return n, werr
		}
	}
	if err := pauseRunningRunNodes(ids, ts); err != nil {
		return n, err
	}
	syncPausedLedger(ids)
	return n, nil
}

// pauseRunningRunNodes 把被中断的运行里还在跑的节点记录标 paused（按 run_id
// 收口）；已经 paused 的节点不动（原因保留）。
func pauseRunningRunNodes(ids []string, ts string) error {
	nodeArgs := make([]any, 0, len(ids)+1)
	nodeArgs = append(nodeArgs, ts)
	for _, id := range ids {
		nodeArgs = append(nodeArgs, id)
	}
	_, err := writeExec(
		`UPDATE workflow_run_nodes SET status = 'paused', error = ?, finished_at = ? WHERE status = 'running' AND run_id IN (`+placeholders(len(ids))+`)`,
		append([]any{reasonRestart}, nodeArgs...)...,
	)
	return err
}

// syncPausedLedger 把账本里 running 的节点改成 paused（「继续」时按 paused 口径
// 回 pending 重跑）。
func syncPausedLedger(ids []string) {
	for _, id := range ids {
		run, rerr := getRun(id)
		if rerr != nil || run == nil {
			continue
		}
		changed := false
		for nid, st := range run.State.NodeStatuses {
			if st == NodeRunning {
				run.State.NodeStatuses[nid] = NodePaused
				changed = true
			}
		}
		if !changed {
			continue
		}
		if uerr := updateRun(id, runUpdate{State: &run.State}); uerr != nil {
			slog.Warn("workflow: persist paused state failed", "run", id, "err", uerr)
		}
	}
}

// runningRunIDs 列出所有 status = running 的运行 id。
func runningRunIDs() ([]string, error) {
	rows, err := readDB().Query(`SELECT id FROM workflow_runs WHERE status = 'running'`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if serr := rows.Scan(&id); serr != nil {
			return nil, serr
		}
		ids = append(ids, id)
	}
	if rerr := rows.Err(); rerr != nil {
		return nil, rerr
	}
	return ids, nil
}

// runHasWaitingNode 报告这条运行里有没有节点本来就停在等用户处理（部分暂停）。
func runHasWaitingNode(id string) bool {
	run, err := getRun(id)
	if err != nil || run == nil {
		return false
	}
	for _, st := range run.State.NodeStatuses {
		if st == NodePaused {
			return true
		}
	}
	return false
}

// setRunWaitReason 给一批运行写同一个 wait_reason。
func setRunWaitReason(reason string, ids []string) error {
	args := make([]any, 0, len(ids)+1)
	args = append(args, reason)
	for _, id := range ids {
		args = append(args, id)
	}
	_, err := writeExec(
		`UPDATE workflow_runs SET wait_reason = ? WHERE id IN (`+placeholders(len(ids))+`)`, args...,
	)
	return err
}

func scanRun(s sqlScanner) (*Run, error) {
	var r Run
	var snap, stmt string
	err := s.Scan(&r.ID, &r.WorkflowID, &r.WorkflowName, &r.ProjectID, &snap, &stmt, &r.Input, &r.Status,
		&r.WaitReason, &r.Unattended, &r.Trigger, &r.TriggerRef, &r.SessionID, &r.TotalNodes, &r.DoneNodes, &r.SkippedNodes,
		&r.CurrentNode, &r.Round, &r.Error, &r.StartedAt, &r.FinishedAt, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	g, perr := parseGraph([]byte(snap))
	if perr != nil {
		return nil, fmt.Errorf("run %s snapshot: %w", r.ID, perr)
	}
	r.Snapshot = g
	st, serr := unmarshalState(stmt)
	if serr != nil {
		return nil, fmt.Errorf("run %s state: %w", r.ID, serr)
	}
	r.State = st
	return &r, nil
}

// ---------------------------------------------------------------------------
// workflow_run_nodes
// ---------------------------------------------------------------------------

const runNodeCols = `id, run_id, node_id, node_name, node_type, agent_id, model, iteration,
	exec_seq, status, session_id, message_id, input_prompt, output, error, started_at, finished_at`

// insertRunNode 写一条节点记录。
func insertRunNode(n *RunNode) error {
	if n.ID == "" {
		n.ID = newID("wfn")
	}
	_, err := writeExec(
		`INSERT INTO workflow_run_nodes (`+runNodeCols+`) VALUES (`+placeholders(17)+`)`,
		n.ID, n.RunID, n.NodeID, n.NodeName, n.NodeType, n.AgentID, n.Model, n.Iteration,
		n.ExecSeq, string(n.Status), n.SessionID, n.MessageID, n.InputPrompt, n.Output, n.Error,
		n.StartedAt, n.FinishedAt,
	)
	return err
}

// latestRunNode 读某节点某轮的最新一条记录。
func latestRunNode(runID, nodeID string, iteration int) (*RunNode, error) {
	row := readDB().QueryRow(
		`SELECT `+runNodeCols+` FROM workflow_run_nodes WHERE run_id = ? AND node_id = ? AND iteration = ? ORDER BY exec_seq DESC LIMIT 1`,
		runID, nodeID, iteration,
	)
	return scanRunNode(row)
}

// latestNodeOutput 取某节点最新一条成功的产出（{{step:id}} 用，规格 8.6）。
func latestNodeOutput(runID, nodeID string) (string, bool) {
	var out string
	err := readDB().QueryRow(
		`SELECT output FROM workflow_run_nodes
		  WHERE run_id = ? AND node_id = ? AND status = 'succeeded' AND output != ''
		  ORDER BY iteration DESC, exec_seq DESC LIMIT 1`,
		runID, nodeID,
	).Scan(&out)
	if err != nil {
		return "", false
	}
	return out, true
}

// listRunNodes 列某次运行的全部节点记录（详情页/结构视图）。
//
// **按实际发生的先后排序**：`started_at` 升序，同一秒内按插入顺序（`rowid`）。
// 不用 `iteration` 打头——循环里同一节点第 2 轮可能早于别的节点第 1 轮跑完，
// 按轮次分组列出就不是「当时的先后」了。`iteration` / `exec_seq` 只做最后兜底。
func listRunNodes(runID string) ([]*RunNode, error) {
	rows, err := readDB().Query(
		`SELECT `+runNodeCols+` FROM workflow_run_nodes WHERE run_id = ?
		  ORDER BY started_at ASC, rowid ASC, iteration ASC, exec_seq ASC, node_id ASC`,
		runID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*RunNode
	for rows.Next() {
		n, err := scanRunNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// writeBackNode 是执行结束时的一次条件更新（规格 9.3）。
//
// 只有 exec_seq 与当前记录一致、且状态仍是「执行中 / 已暂停」时才写。
// 受影响行数为 0 表示这次执行已经被替换（超时、人工继续），调用方必须
// 丢弃结果，更不能广播。
func writeBackNode(nodeRowID string, execSeq int, status NodeStatus, output, errMsg string, messageID int64) (bool, error) {
	res, err := writeExec(
		`UPDATE workflow_run_nodes
		    SET status = ?, output = ?, error = ?, message_id = ?, finished_at = ?
		  WHERE id = ? AND exec_seq = ? AND status IN ('running','paused')`,
		string(status), output, errMsg, messageID, now(), nodeRowID, execSeq,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err == nil && n > 0 {
		broadcastRunUpdate(runIDOfNodeRow(nodeRowID))
	}
	return n > 0, err
}

// resumeRunNode 把一条已暂停 / 待开始 / 执行中的节点记录改回执行中（同一次执行续跑）。
// 返回 false 表示记录状态已经不是可续跑的了。
func resumeRunNode(nodeRowID string, execSeq int) (bool, error) {
	res, err := writeExec(
		`UPDATE workflow_run_nodes
		    SET status = 'running', error = '', finished_at = ''
		  WHERE id = ? AND exec_seq = ? AND status IN ('running','pending','paused')`,
		nodeRowID, execSeq,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err == nil && n > 0 {
		broadcastRunUpdate(runIDOfNodeRow(nodeRowID))
	}
	return n > 0, err
}

// runIDOfNodeRow 查一条节点记录属于哪条运行（广播用；查不到返回空）。
func runIDOfNodeRow(nodeRowID string) string {
	if !dbReady() {
		return ""
	}
	var runID string
	if err := readDB().QueryRow(`SELECT run_id FROM workflow_run_nodes WHERE id = ?`, nodeRowID).Scan(&runID); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("workflow: read node run_id failed", "node_row", nodeRowID, "err", err)
		}
		return ""
	}
	return runID
}

// updateRunNodePrompt 在节点开始前写入替换后的提示词（追溯用）。
func updateRunNodePrompt(nodeRowID string, execSeq int, prompt string) error {
	_, err := writeExec(
		`UPDATE workflow_run_nodes SET input_prompt = ? WHERE id = ? AND exec_seq = ?`,
		prompt, nodeRowID, execSeq,
	)
	return err
}

// setRunNodeSession 记录节点会话 id 与运行会话里那条消息 id。
func setRunNodeSession(nodeRowID string, execSeq int, sessionID string, messageID int64) error {
	res, err := writeExec(
		`UPDATE workflow_run_nodes SET session_id = ?, message_id = ? WHERE id = ? AND exec_seq = ?`,
		sessionID, messageID, nodeRowID, execSeq,
	)
	if err != nil {
		return err
	}
	// 节点会话 id 落库后广播一次：前端靠它建「节点 → 会话」映射（结构视图的
	// 「进入会话」按钮、发言人名字、交接卡的目标），而 startNodeRow 那次广播
	// 发生时这个 id 还是空的。
	if n, rerr := res.RowsAffected(); rerr == nil && n > 0 {
		broadcastRunUpdate(runIDOfNodeRow(nodeRowID))
	}
	return nil
}

// resetNodesPending 把某些节点回 pending（继续时用）。
//
// 只重置指定轮次的记录：各节点轮次不同（回边只把目标那一支 +1），所以按
// (node, iteration) 成对重置，不能拿一个统一轮次盖全部。
//
// 批量重置（resumePending 用）——逐节点调会每个节点发一次 workflow_run_update。
func resetNodesPending(runID string, nodeIDs []string) error {
	if len(nodeIDs) == 0 {
		return nil
	}
	q := `UPDATE workflow_run_nodes SET status = 'pending' WHERE run_id = ? AND node_id IN (` + placeholders(len(nodeIDs)) + `) AND iteration = ? AND status != 'succeeded'`
	args := []any{runID}
	for _, id := range nodeIDs {
		args = append(args, id)
	}
	args = append(args, 0)
	res, err := writeExec(q, args...)
	if err != nil {
		return err
	}
	if n, rerr := res.RowsAffected(); rerr == nil && n > 0 {
		broadcastRunUpdate(runID)
	}
	return nil
}

// nodeIteration 是一次「按节点各自轮次重置」的目标。
type nodeIteration struct {
	nodeID    string
	iteration int
}

// resetNodesPendingByIteration 按各节点自己的轮次把它们回 pending，返回是否真的
// 改到了行（不广播：调用方随后的 updateRun / setRunStatusIf 落账本时一起广播
// 一次，整批恢复只有一条 workflow_run_update）。
//
// ResumeRun 恢复一条多节点运行时要重置 N 个节点；逐节点调 resetNodesPending
// 会发 N 条 workflow_run_update（前端每条都要重新拉一次运行详情）。这里把
// 每个节点各自轮次的条件拼成一条 UPDATE（(node_id=? AND iteration=?) OR …）。
func resetNodesPendingByIteration(runID string, targets []nodeIteration) (bool, error) {
	if len(targets) == 0 {
		return false, nil
	}
	conds := make([]string, 0, len(targets))
	args := []any{runID}
	for _, t := range targets {
		conds = append(conds, `(node_id = ? AND iteration = ?)`)
		args = append(args, t.nodeID, t.iteration)
	}
	q := `UPDATE workflow_run_nodes SET status = 'pending'
	       WHERE run_id = ? AND status != 'succeeded' AND (` + strings.Join(conds, " OR ") + `)`
	res, err := writeExec(q, args...)
	if err != nil {
		return false, err
	}
	n, rerr := res.RowsAffected()
	if rerr != nil {
		return false, rerr
	}
	return n > 0, nil
}

// latestNodeWithSession 取某节点最新一条带会话 id 的记录（追问/继续对话用）。
func latestNodeWithSession(runID, nodeID string) (*RunNode, error) {
	row := readDB().QueryRow(
		`SELECT `+runNodeCols+` FROM workflow_run_nodes
		  WHERE run_id = ? AND node_id = ? AND session_id != ''
		  ORDER BY iteration DESC, exec_seq DESC LIMIT 1`,
		runID, nodeID,
	)
	return scanRunNode(row)
}

// nodeWithSessionByExec 按某一次执行的记录 id 取它的会话（追问定位到那一次
// 执行用）。找不到返回 (nil, nil)。
func nodeWithSessionByExec(runID, nodeID, execID string) (*RunNode, error) {
	row := readDB().QueryRow(
		`SELECT `+runNodeCols+` FROM workflow_run_nodes
		  WHERE id = ? AND run_id = ? AND node_id = ? AND session_id != ''`,
		execID, runID, nodeID,
	)
	return scanRunNode(row)
}

// allNodeSessions 返回某次运行用过的全部节点会话（去重；暂停/取消时全部尝试取消）。
func allNodeSessions(runID string) ([]string, error) {
	rows, err := readDB().Query(
		`SELECT DISTINCT session_id FROM workflow_run_nodes WHERE run_id = ? AND session_id != ''`,
		runID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var sid string
		if err := rows.Scan(&sid); err != nil {
			return nil, err
		}
		out = append(out, sid)
	}
	return out, rows.Err()
}

// markRunningNodesPaused 把还在 running 的节点记录标 paused（暂停 / 取消 /
// 等待超时收尾用），reason 写进 error 列。
//
// 只动 running：已经 paused 的节点保持原样（它停下的原因不能丢）。
func markRunningNodesPaused(runID, reason string) {
	if reason == "" {
		reason = reasonCancelled
	}
	res, err := writeExec(
		`UPDATE workflow_run_nodes SET status = 'paused', error = ?, finished_at = ? WHERE run_id = ? AND status = 'running'`,
		reason, now(), runID,
	)
	if err != nil {
		slog.Warn("workflow: mark running nodes paused", "run", runID, "err", err)
		return
	}
	if n, rerr := res.RowsAffected(); rerr == nil && n > 0 {
		broadcastRunUpdate(runID)
	}
}

// closeOpenNodes 把账本里还没收尾的节点状态改成 paused（取消 / 等待超时收尾用），
// 返回是否真的改了。
//
// 光改 workflow_run_nodes 行不够：账本（run.State.NodeStatuses）是就绪判定与
// 「运行停在哪一步」的唯一来源，不一起改掉，收尾之后状态对不上。
func closeOpenNodes(state *RunState) bool {
	if state == nil {
		return false
	}
	changed := false
	for id, st := range state.NodeStatuses {
		if st == NodeRunning {
			state.NodeStatuses[id] = NodePaused
			changed = true
		}
	}
	return changed
}

// resetRunningNodesPending 把运行中节点的记录状态回 pending（继续时用）。
// 只动 running：已 paused 的节点保持原样（原因不能丢）。
func resetRunningNodesPending(runID string) {
	res, err := writeExec(
		`UPDATE workflow_run_nodes SET status = 'pending', finished_at = '' WHERE run_id = ? AND status = 'running'`,
		runID,
	)
	if err != nil {
		slog.Warn("workflow: reset running nodes failed", "run", runID, "err", err)
		return
	}
	if n, rerr := res.RowsAffected(); rerr == nil && n > 0 {
		broadcastRunUpdate(runID)
	}
}

// activeRunIDsForWorkflow 返回某流程所有未结束的运行 id（删除流程前取消）。
func activeRunIDsForWorkflow(workflowID string) ([]string, error) {
	rows, err := readDB().Query(
		`SELECT id FROM workflow_runs WHERE workflow_id = ? AND status IN ('running','paused')`,
		workflowID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// activeRunIDsForSession 返回某条运行会话对应的未结束运行 id（会话归档/删除时取消）。
func activeRunIDsForSession(sessionID string) ([]string, error) {
	rows, err := readDB().Query(
		`SELECT id FROM workflow_runs WHERE session_id = ? AND status IN ('running','paused')`,
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// nodesWithSession 返回某次运行里所有用过的节点会话（取消用，规格 9.6）。
func nodesWithSession(runID string) ([]*RunNode, error) {
	rows, err := readDB().Query(
		`SELECT `+runNodeCols+` FROM workflow_run_nodes WHERE run_id = ? AND session_id != '' AND status IN ('running','paused')`,
		runID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*RunNode
	for rows.Next() {
		n, err := scanRunNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func scanRunNode(s sqlScanner) (*RunNode, error) {
	var n RunNode
	var status string
	err := s.Scan(&n.ID, &n.RunID, &n.NodeID, &n.NodeName, &n.NodeType, &n.AgentID, &n.Model, &n.Iteration,
		&n.ExecSeq, &status, &n.SessionID, &n.MessageID, &n.InputPrompt, &n.Output, &n.Error, &n.StartedAt, &n.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	n.Status = NodeStatus(status)
	return &n, nil
}

// ---------------------------------------------------------------------------
// 小工具
// ---------------------------------------------------------------------------

// requireOneRow 把「UPDATE/DELETE 没命中」转成 not found。
func requireOneRow(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errNotFound
	}
	return nil
}

var errNotFound = errors.New("not found")

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	s := "?"
	for i := 1; i < n; i++ {
		s += ", ?"
	}
	return s
}

func joinComma(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += ", "
		}
		out += p
	}
	return out
}
