// Package workflow 是「工作流」功能：把一张节点图按服务端调度跑成一条会话流。
//
// 三条边界（规格第 6 节）：
//   - 本包**不自己执行 AI**，只调 internal/service 的会话入口；
//   - 运行态只有一份，在 workflow_runs + workflow_run_nodes 里；
//   - 会话消息只在 chat_history 里，本包不复制。
//
// 包内分工：graph.go 是纯函数（校验、边判定、就绪判定），store.go 管三张表，
// engine.go 是调度循环，runner.go 执行单个节点，stream.go 往运行会话写消息，
// routes.go 是 HTTP。
//
// 方向约束：本包可以引 internal/service（tasks 插件先例），service 不许引本包。
package workflow

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// ---------------------------------------------------------------------------
// 图 JSON（规格 7.3）
// ---------------------------------------------------------------------------

// GraphVersion 是 graph_json 的版本号。目前只有 1。
const GraphVersion = 1

// NodeType 是节点类型。只有一种：专家节点。
type NodeType string

const (
	NodeTypeAgent NodeType = "agent"
)

// ConditionType 是边的附加条件类型。
type ConditionType string

const (
	ConditionNone   ConditionType = "none"
	ConditionPrompt ConditionType = "prompt"
)

// Graph 是 graph_json 的顶层结构。
type Graph struct {
	Version int    `json:"version"`
	Nodes   []Node `json:"nodes"`
	Edges   []Edge `json:"edges"`
	// AutoApprove 是工作流级「自动同意审批」开关：开着的流程里，所有节点
	// 智能体的权限申请都自动通过，避免无人值守时卡在审批上。
	AutoApprove bool `json:"autoApprove,omitempty"`

	// 流程级配置（画布头部齿轮 → 右侧面板）。0 / 缺省 = 用全局设置（设置 → 工作流）。
	// RunTimeoutMin 是这条流程单次运行的总时长上限（分钟，只算非等待时间）。
	RunTimeoutMin int `json:"runTimeoutMin,omitempty"`
	// Concurrency 是这条流程同时执行的节点数上限。
	Concurrency int `json:"concurrency,omitempty"`
	// DefaultTimeoutSec 是节点没填单步超时时的默认值（秒）。
	DefaultTimeoutSec int `json:"defaultTimeoutSec,omitempty"`
	// DefaultMaxLoops 是回边没填循环上限时的默认值（次）。
	DefaultMaxLoops int `json:"defaultMaxLoops,omitempty"`
}

// Node 是一个步骤。
type Node struct {
	ID   string   `json:"id"`
	Type NodeType `json:"type"`
	Name string   `json:"name"`
	X    float64  `json:"x"`
	Y    float64  `json:"y"`

	// agent 节点。
	AgentID        string `json:"agentId,omitempty"`
	Model          string `json:"model,omitempty"`
	ThinkingEffort string `json:"thinkingEffort,omitempty"`
	ModeID         string `json:"modeId,omitempty"`
	Prompt         string `json:"prompt,omitempty"`

	// AllowQuestion 是节点级「允许提问」开关（缺省 = 开，见 nodeAllowsQuestion）。
	// 只在交互式运行下生效；无人值守是最高约束，一律不许提问。
	AllowQuestion *bool `json:"allowQuestion,omitempty"`

	// ConfirmBeforeHandoff 是节点级「交接前问我」开关（缺省 = 关，见
	// nodeConfirmsHandoff）。开着：交互式运行下 AI 写出交接卡后停下来，等用户点
	// 「提交到下一步」；关着：卡片自动算已提交、直接往下走。无人值守时不问（最高约束）。
	ConfirmBeforeHandoff *bool `json:"confirmBeforeHandoff,omitempty"`

	// 通用执行参数。0 表示「跟随流程默认」（Graph.DefaultTimeoutSec → 1800），
	// 见 effectiveTimeoutSec。
	TimeoutSec int `json:"timeoutSec,omitempty"`
}

// effectiveTimeoutSec 返回这个节点的单步超时（秒）：节点填了用节点的，没填用
// 流程默认（Graph.DefaultTimeoutSec），再没填用全局默认 1800。
func (g Graph) effectiveTimeoutSec(n Node) int {
	if n.TimeoutSec > 0 {
		return n.TimeoutSec
	}
	if g.DefaultTimeoutSec > 0 {
		return g.DefaultTimeoutSec
	}
	return DefaultTimeoutSec
}

// effectiveMaxLoops 返回这条边的循环上限：边填了用边的，没填用流程默认
// （Graph.DefaultMaxLoops），再没填用全局默认 3。
func (g Graph) effectiveMaxLoops(e Edge) int {
	if e.MaxLoops > 0 {
		return e.MaxLoops
	}
	if g.DefaultMaxLoops > 0 {
		return g.DefaultMaxLoops
	}
	return DefaultMaxLoops
}

// nodeAllowsQuestion 报告节点级「允许提问」是否打开（缺省 = 开）。
func nodeAllowsQuestion(n Node) bool {
	return n.AllowQuestion == nil || *n.AllowQuestion
}

// nodeConfirmsHandoff 报告节点级「交接前问我」是否打开（缺省 = 关）。
func nodeConfirmsHandoff(n Node) bool {
	return n.ConfirmBeforeHandoff != nil && *n.ConfirmBeforeHandoff
}

// Edge 是从 From 到 To 的连线。
type Edge struct {
	ID        string    `json:"id"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Condition Condition `json:"condition"`
	Default   bool      `json:"default,omitempty"`
	Label     string    `json:"label,omitempty"`
	MaxLoops  int       `json:"maxLoops,omitempty"`
}

// Condition 是边的附加条件。
//
//	none   — 无附加条件
//	prompt — 条件提示词：用户写一句白话条件，引擎用隐藏的边 id 让模型选择走向
type Condition struct {
	Type   ConditionType `json:"type"`
	Prompt string        `json:"prompt,omitempty"`
}

// 默认值与上限（规格 7.3 / 9.7）。
const (
	DefaultTimeoutSec = 1800
	DefaultMaxLoops   = 3

	MinTimeoutSec      = 60
	MaxTimeoutSec      = 7200
	MinMaxLoops        = 1
	MaxMaxLoops        = 20
	MaxNodesPerGraph   = 50
	MaxEdgesPerGraph   = 100
	DefaultConcurrency = 3

	// 流程级配置的取值范围（与 web/src/plugins/workflow/settings.ts 的全局设置一致）。
	MinRunTimeoutMin = 5
	MaxRunTimeoutMin = 1440
	MinConcurrency   = 1
	MaxConcurrency   = 10
)

// normalize 把缺省值补齐，返回补齐后的节点副本（不修改原节点）。
//
// TimeoutSec 不补：0 = 跟随流程默认（Graph.DefaultTimeoutSec → 1800），运行时
// 才按当时的流程默认算（见 effectiveTimeoutSec），保存时不把默认值烤进节点。
func (n Node) normalize() Node {
	return n
}

// normalize 把缺省值补齐，返回补齐后的边副本。
// MaxLoops 同样不补：0 = 跟随流程默认（Graph.DefaultMaxLoops → 3）。
func (e Edge) normalize() Edge {
	if e.Condition.Type == "" {
		e.Condition.Type = ConditionNone
	}
	return e
}

// parseGraph 解析并补齐缺省值。
//
// 未知字段直接拒绝（规格 8.7：「拼错的字段名不要静默忽略」）。这里不用
// encoding/json 的 DisallowUnknownFields：它按大小写不敏感匹配 Go 字段名，
// 但**不同 Go 版本行为不一致**（实测 Node 的 "agentID" 在 1.26 的 v2 引擎下
// 不报错，而同样代码的匿名结构会报），也不能保证 CLI/浏览器发来的键与结构体
// 标签逐字一致。改为逐层比对手写键清单，行为与版本无关。
func parseGraph(raw []byte) (Graph, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return Graph{}, fmt.Errorf("invalid graph json: %w", err)
	}
	if err := rejectUnknownKeys(top, "graph", "version", "nodes", "edges", "autoApprove",
		"runTimeoutMin", "concurrency", "defaultTimeoutSec", "defaultMaxLoops"); err != nil {
		return Graph{}, err
	}
	var g Graph
	if v, ok := top["version"]; ok {
		if err := json.Unmarshal(v, &g.Version); err != nil {
			return Graph{}, fmt.Errorf("invalid graph json: version: %w", err)
		}
	}
	for _, f := range []struct {
		key string
		dst *int
	}{
		{"runTimeoutMin", &g.RunTimeoutMin},
		{"concurrency", &g.Concurrency},
		{"defaultTimeoutSec", &g.DefaultTimeoutSec},
		{"defaultMaxLoops", &g.DefaultMaxLoops},
	} {
		if v, ok := top[f.key]; ok {
			if err := json.Unmarshal(v, f.dst); err != nil {
				return Graph{}, fmt.Errorf("invalid graph json: %s: %w", f.key, err)
			}
		}
	}
	if v, ok := top["autoApprove"]; ok {
		if err := json.Unmarshal(v, &g.AutoApprove); err != nil {
			return Graph{}, fmt.Errorf("invalid graph json: autoApprove: %w", err)
		}
	}
	if err := decodeStrictList(top["nodes"], "node", nodeKeys, func(raw json.RawMessage) (Node, error) {
		var n Node
		err := json.Unmarshal(raw, &n)
		return n, err
	}, func(n Node) { g.Nodes = append(g.Nodes, n) }); err != nil {
		return Graph{}, err
	}
	if err := decodeStrictList(top["edges"], "edge", edgeKeys, func(raw json.RawMessage) (Edge, error) {
		var e Edge
		err := json.Unmarshal(raw, &e)
		return e, err
	}, func(e Edge) { g.Edges = append(g.Edges, e) }); err != nil {
		return Graph{}, err
	}
	return g.normalized(), nil
}

var nodeKeys = []string{
	"id", "type", "name", "x", "y", "agentId", "model", "thinkingEffort", "modeId", "prompt",
	"allowQuestion", "confirmBeforeHandoff",
	"timeoutSec",
}

// 老图里删掉过的节点键（脚本节点字段、更早的 clarify / confirm 系列）与已删的
// 重试配置、边的走向字段都不在这里放行：升级时由启动迁移
// MigrateWorkflowGraphCleanup 一次洗净，严格解码遇到残留的旧键直接报错
// （= 迁移没跑）。
var edgeKeys = []string{"id", "from", "to", "condition", "default", "label", "maxLoops"}

var conditionKeys = []string{"type", "prompt"}

// decodeStrictList 逐项核对未知键后解码一个数组。
func decodeStrictList[T any](raw json.RawMessage, kind string, keys []string, decode func(json.RawMessage) (T, error), add func(T)) error {
	if len(raw) == 0 {
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return fmt.Errorf("invalid graph json: %s: %w", kind, err)
	}
	for _, item := range items {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(item, &obj); err != nil {
			return fmt.Errorf("invalid graph json: %s: %w", kind, err)
		}
		if err := rejectUnknownKeys(obj, kind, keys...); err != nil {
			return err
		}
		if kind == "edge" {
			if err := rejectNested(obj["condition"], "condition", conditionKeys); err != nil {
				return err
			}
		}
		v, err := decode(item)
		if err != nil {
			return fmt.Errorf("invalid graph json: %s: %w", kind, err)
		}
		add(v)
	}
	return nil
}

// rejectNested 对嵌套对象做同样的未知键检查。
func rejectNested(raw json.RawMessage, kind string, keys []string) error {
	if len(raw) == 0 {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return fmt.Errorf("invalid graph json: %s: %w", kind, err)
	}
	return rejectUnknownKeys(obj, kind, keys...)
}

// rejectUnknownKeys 报告对象里不在清单内的键。
func rejectUnknownKeys(obj map[string]json.RawMessage, kind string, keys ...string) error {
	allowed := make(map[string]bool, len(keys))
	for _, k := range keys {
		allowed[k] = true
	}
	for k := range obj {
		if !allowed[k] {
			return fmt.Errorf("invalid graph json: unknown field %q in %s", k, kind)
		}
	}
	return nil
}

// normalized 返回补齐缺省值后的图副本。
func (g Graph) normalized() Graph {
	out := Graph{
		Version: g.Version, AutoApprove: g.AutoApprove,
		RunTimeoutMin: g.RunTimeoutMin, Concurrency: g.Concurrency,
		DefaultTimeoutSec: g.DefaultTimeoutSec, DefaultMaxLoops: g.DefaultMaxLoops,
		Nodes: make([]Node, len(g.Nodes)), Edges: make([]Edge, len(g.Edges)),
	}
	for i, n := range g.Nodes {
		out.Nodes[i] = n.normalize()
	}
	for i, e := range g.Edges {
		out.Edges[i] = e.normalize()
	}
	return out
}

// ---------------------------------------------------------------------------
// 运行 / 节点状态（规格 9.1）
// ---------------------------------------------------------------------------

// RunStatus 是 workflow_runs.status 的取值。
type RunStatus string

const (
	RunPending   RunStatus = "pending"
	RunRunning   RunStatus = "running"
	RunPaused    RunStatus = "paused"
	RunSucceeded RunStatus = "succeeded"
	RunCancelled RunStatus = "cancelled"
)

// 运行级 wait_reason 的取值：paused 的来源。
const (
	// WaitReasonManual 用户点了「暂停」（整条运行）。
	WaitReasonManual = "manual"
	// WaitReasonRestart 服务重启打断。
	WaitReasonRestart = "restart"
	// WaitReasonNode 某个节点停住等你处理（没写卡 / 卡写坏 / 走向没命中 / 在问你…）。
	WaitReasonNode = "node"
)

// IsTerminal 报告运行是否已经结束（不能再继续）。只有 succeeded 是终态；
// cancelled 只是「用户叫停、停着能继续」，与 paused 同一条续跑路径。
func (s RunStatus) IsTerminal() bool { return s == RunSucceeded }

// IsClosed 报告运行是否已经不在推进（成功或取消）。已取消的运行能继续，
// 所以它不算终态，但它已经收尾了：写 finished_at、不再往节点会话投递定时消息。
func (s RunStatus) IsClosed() bool { return s == RunSucceeded || s == RunCancelled }

// IsPaused 报告运行是否已暂停（可继续）。
func (s RunStatus) IsPaused() bool { return s == RunPaused }

// IsResumable 报告运行是否停着、任何「接着跑」的动作都能走（暂停 / 取消
// 同一条路，只差界面是否催你）。
func (s RunStatus) IsResumable() bool { return s == RunPaused || s == RunCancelled }

// Phase 是运行状态的**展示口径**（下发给前后端共用一份，不在前端各判一次）：
//   - waiting：还在跑（status=running）但有节点停住等你处理 —— 「部分暂停 · 等你处理」；
//     在跑的分支照跑，停住的那一步也能处理；
//   - 其余原样返回 status 的值（pending / running / paused / succeeded / cancelled）。
//
// 不新增数据库枚举：部分暂停时运行确实在跑，status 仍是 running。
func (s RunStatus) Phase(pausedCount int) string {
	if s == RunRunning && pausedCount > 0 {
		return "waiting"
	}
	return string(s)
}

// NodeStatus 是 workflow_run_nodes.status 的取值。
type NodeStatus string

const (
	NodePending   NodeStatus = "pending"
	NodeRunning   NodeStatus = "running"
	NodePaused    NodeStatus = "paused"
	NodeSucceeded NodeStatus = "succeeded"
	NodeSkipped   NodeStatus = "skipped"
)

// IsFinished 报告节点是否算「已结束」（进度分子只数这两种，规格 10.1）。
// paused 不是终态：暂停的上游不算结束，下游不能被判跳过。
func (s NodeStatus) IsFinished() bool {
	return s == NodeSucceeded || s == NodeSkipped
}

// IsSettled 报告节点本轮是否已有结论（成功 / 跳过）。
//
// IsFinished 只含进度分子那两种，两者等价；保留这个名字是为了让「就绪 / 跳过
// 传播」的调用点读起来是结论而不是进度。
func (s NodeStatus) IsSettled() bool { return s.IsFinished() }

// Exists 报告状态是否属于已定义的枚举（空串不算）。
func (s NodeStatus) Exists() bool { return s != "" }

// CanWriteBack 报告该状态是否允许被一次执行写回（规格 9.3 的条件 UPDATE）。
func (s NodeStatus) CanWriteBack() bool {
	return s == NodeRunning || s == NodePaused
}

// TriggerKind 是工作流的创建来源。
const (
	TriggerManual = "manual"
	TriggerCron   = "cron"
)

// ---------------------------------------------------------------------------
// 错误（规格 13：{error, code, details:[{nodeId, edgeId, message}]}）
// ---------------------------------------------------------------------------

// IssueKindHint 是「只是提醒、不拦人」的检查项类别：只由 GET /api/workflows/{id}/check
// 返回，不进 validateGraph（保存不拦）、不进 checkGraphConfig（运行不拦）。
const IssueKindHint = "hint"

// Issue 是校验/运行错误里一条可定位的问题。
type Issue struct {
	NodeID  string `json:"nodeId,omitempty"`
	EdgeID  string `json:"edgeId,omitempty"`
	Message string `json:"message"`
	// Kind 只有提醒类问题才填（IssueKindHint）；结构 / 配置问题留空（由调用方分类）。
	Kind string `json:"kind,omitempty"`
}

// GraphError 是带定位信息的错误（校验失败、没有命中出边、循环超限等）。
// Error() 只返回第一条问题的描述，details 由 HTTP 层展开。
type GraphError struct {
	Status int
	Msg    string
	Issues []Issue
	// Reason 是写进运行 / 节点 error 列的原因代码（空则用 Msg）。
	Reason string
}

func (e *GraphError) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	if len(e.Issues) > 0 {
		return e.Issues[0].Message
	}
	return "workflow error"
}

// errInvalidGraph 构造 400 + 问题清单。
func errInvalidGraph(issues ...Issue) *GraphError {
	return &GraphError{Status: http.StatusBadRequest, Msg: "graph validation failed", Issues: issues}
}

// errRunError 构造带节点定位的 409（运行态不允许该操作）。
func errRunError(msg, nodeID string) *GraphError {
	return &GraphError{Status: http.StatusConflict, Msg: msg, Issues: []Issue{{NodeID: nodeID, Message: msg}}}
}

// errRunAlreadyFinished 是提交交接卡时运行已经跑完的拒绝原因。
const errRunAlreadyFinished = "run already finished"

// 运行态并发冲突的两种 409 文案：状态已变（重试即刷新）与状态正在变化（稍后重试）。
const (
	errRunStateChanged  = "运行状态已变化，请刷新重试"
	errRunStateChanging = "运行状态正在变化，请稍后重试"
)
