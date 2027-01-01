package workflow

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// graph.go 是图语义的纯函数部分：结构校验（8.7）、边判定（8.2）、
// 就绪/汇聚/跳过（8.3）、环里的边识别（8.3/8.4）。这里不碰 DB，也不碰会话。

// ---------------------------------------------------------------------------
// 图索引
// ---------------------------------------------------------------------------

// graphIndex 是图的预计算索引，所有语义判定都走它，避免每次重新扫边。
type graphIndex struct {
	graph Graph

	byID   map[string]*Node
	out    map[string][]*Edge
	in     map[string][]*Edge
	nodeID []string

	// back 是「回边」集合（edge id → 是不是回边），建索引时按 DFS 一次算好，
	// 见 computeBackEdges。
	back map[string]bool
}

// newNodeIndex 为一张已经通过 runValidate 的图建索引。
func newNodeIndex(g Graph) *graphIndex {
	idx := &graphIndex{
		graph: g,
		byID:  make(map[string]*Node, len(g.Nodes)),
		out:   make(map[string][]*Edge, len(g.Nodes)),
		in:    make(map[string][]*Edge, len(g.Nodes)),
	}
	for i := range g.Nodes {
		n := &g.Nodes[i]
		idx.byID[n.ID] = n
		idx.nodeID = append(idx.nodeID, n.ID)
	}
	for i := range g.Edges {
		e := &g.Edges[i]
		idx.out[e.From] = append(idx.out[e.From], e)
		idx.in[e.To] = append(idx.in[e.To], e)
	}
	idx.computeBackEdges()
	return idx
}

// computeBackEdges 按 DFS 标出回边：一条边指向「当前递归路径上还在走」的
// 节点（灰色）就是回边——它收口了一个环，把流程送回上游。
//
// 为什么不能用「目标能走回源」这种可达性判据：在一个简单环 a→b→c→a 里，
// 三条边都满足「目标能走回源」（删掉任何一条，剩下的路仍能绕一圈），于是
// 正向的 a→b 也被当成回边：它在第 0 轮被忽略（节点永远不就绪），走通它时
// 还会把 b 的轮次 +1 并按它自己的 MaxLoops 计数（用户配在收口边 c→a 上的
// 循环上限根本不生效，默认的 3 次先撞上限）。按 DFS 标只有收口的那一条
// （c→a）是回边，与规格 8.4「回边指向上游、maxLoops 是这条边最多走几次」一致。
//
// 校验保证图只有一个入口节点；从入口开始 DFS 覆盖全图。没有入口的图（校验
// 没过的测试图）按节点顺序把剩下的连通块也走一遍，结果同样确定。
func (idx *graphIndex) computeBackEdges() {
	const (
		white = 0 // 还没走到
		gray  = 1 // 在当前递归路径上
		black = 2 // 已经走完
	)
	color := make(map[string]int, len(idx.nodeID))
	idx.back = make(map[string]bool)
	var visit func(u string)
	visit = func(u string) {
		color[u] = gray
		for _, e := range idx.out[u] {
			switch color[e.To] {
			case gray:
				idx.back[e.ID] = true
			case white:
				visit(e.To)
			}
		}
		color[u] = black
	}
	for _, id := range idx.nodeID {
		if color[id] == white {
			visit(id)
		}
	}
}

// isBackEdge 报告一条边是不是「回边」——一条把流程送回上游、收口了一个环的边。
//
// 判据（见 computeBackEdges）：从入口做 DFS，指向当前递归路径上节点的边
// （含自环）是回边。简单环 a→b→c→a 里只有收口的那条 c→a 算；二元互指
// a→b、b→a 里只有后走到的 b→a 算；链 a→b 里一条都不是。
//
// 它决定 `maxLoops` 计在谁头上（规格 8.4：回边是「最多被走几次」的那条线）。
func (idx *graphIndex) isBackEdge(e *Edge) bool {
	if e == nil {
		return false
	}
	if e.From == e.To {
		return true // 自环
	}
	return idx.back[e.ID]
}

// isCycleEdge 报告一条边在不在环里——目标能沿有向边走回源（含自环）。
//
// 这比 isBackEdge 松：环 a→b→c→a 里三条边都算「环里的边」。就绪判定
// （规格 8.3 第 2 条：环里的边不参与「等所有上游到齐」、走通时重新激活目标）
// 用的正是这个松口径——沿着环每走一圈，环里的每个节点都要重新进入、轮次 +1，
// 只认收口边的话下一圈就只有入口那个节点会重跑。
func (idx *graphIndex) isCycleEdge(e *Edge) bool {
	if e == nil {
		return false
	}
	if e.From == e.To {
		return true
	}
	return idx.canReach(e.To, e.From)
}

// canReach 报告从 from 沿有向边出发能否到达 to。
func (idx *graphIndex) canReach(from, to string) bool {
	if from == to {
		return true
	}
	return idx.reachableFrom(from)[to]
}

// reachableFrom 返回从 start 出发能到达的所有节点（不含 start 自身，除非有环回到它）。
func (idx *graphIndex) reachableFrom(start string) map[string]bool {
	seen := map[string]bool{start: true}
	queue := []string{start}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, e := range idx.out[cur] {
			if !seen[e.To] {
				seen[e.To] = true
				queue = append(queue, e.To)
			}
		}
	}
	return seen
}

// ---------------------------------------------------------------------------
// 结构校验（规格 8.7「保存时」）
// ---------------------------------------------------------------------------

// validateGraph 做「图跑不动」的结构校验，返回全部问题（不短路）。
// 数据库/智能体相关的「配置缺失」不在这里（见 checkConfig）。
func validateGraph(g Graph) []Issue {
	issues := make([]Issue, 0, 4)
	add := func(nodeID, edgeID, format string, args ...any) {
		issues = append(issues, Issue{NodeID: nodeID, EdgeID: edgeID, Message: fmt.Sprintf(format, args...)})
	}

	validateGraphSize(g, add)
	issues = append(issues, validateGraphLimits(g)...)
	if len(g.Nodes) == 0 {
		return issues
	}
	seenNode := validateNodes(g, &issues)
	validateEdges(g, seenNode, &issues)
	if len(issues) > 0 {
		// 端点不齐全时往下算可达/回边只会产生噪音，直接返回。
		return issues
	}
	return append(issues, validateGraphStructure(g, add)...)
}

// validateGraphSize 校验节点/边数上限与「空图」。
func validateGraphSize(g Graph, add issueAdder) {
	if len(g.Nodes) > MaxNodesPerGraph {
		add("", "", "节点数超过上限 %d", MaxNodesPerGraph)
	}
	if len(g.Edges) > MaxEdgesPerGraph {
		add("", "", "边数超过上限 %d", MaxEdgesPerGraph)
	}
	if len(g.Nodes) == 0 {
		add("", "", "至少需要一个节点")
	}
}

// issueAdder 是 validateGraph 内部追加问题的闭包签名。
type issueAdder = func(nodeID, edgeID, format string, args ...any)

// validateNodes 校验节点 id 唯一与单节点字段，返回 id 集合。
func validateNodes(g Graph, issues *[]Issue) map[string]bool {
	seen := map[string]bool{}
	for _, n := range g.Nodes {
		if n.ID == "" {
			*issues = append(*issues, Issue{Message: "节点缺少 id"})
			continue
		}
		if seen[n.ID] {
			*issues = append(*issues, Issue{NodeID: n.ID, Message: "节点 id 重复：" + n.ID})
		}
		seen[n.ID] = true
		*issues = append(*issues, validateNode(n)...)
	}
	return seen
}

// validateEdges 校验边 id 唯一、端点存在、同一对节点之间不重复与边自身字段。
func validateEdges(g Graph, seenNode map[string]bool, issues *[]Issue) {
	seenEdge := map[string]bool{}
	seenPair := map[[2]string]string{} // 端点对 → 已经占用这条线的边 id
	for _, e := range g.Edges {
		if e.ID == "" {
			*issues = append(*issues, Issue{Message: "边缺少 id"})
			continue
		}
		if seenEdge[e.ID] {
			*issues = append(*issues, Issue{EdgeID: e.ID, Message: "边 id 重复：" + e.ID})
		}
		seenEdge[e.ID] = true
		// 两个节点之间同方向只允许一条边（A→B 不能画两条；B→A 是另一条）。
		pair := [2]string{e.From, e.To}
		if prev, ok := seenPair[pair]; ok {
			*issues = append(*issues, Issue{
				NodeID: e.From, EdgeID: e.ID,
				Message: fmt.Sprintf("从 %s 到 %s 已经有边 %s 了，同一对节点之间只能有一条同方向的线", e.From, e.To, prev),
			})
		} else {
			seenPair[pair] = e.ID
		}
		if !seenNode[e.From] {
			*issues = append(*issues, Issue{NodeID: e.From, EdgeID: e.ID, Message: "边的起点不存在：" + e.From})
		}
		if !seenNode[e.To] {
			*issues = append(*issues, Issue{NodeID: e.To, EdgeID: e.ID, Message: "边的终点不存在：" + e.To})
		}
		*issues = append(*issues, validateEdgeShape(e)...)
	}
}

// validateGraphStructure 校验入口、可达、边条件与回边区间。
func validateGraphStructure(g Graph, add issueAdder) []Issue {
	issues := make([]Issue, 0, 2)
	idx := newNodeIndex(g)

	// 入口节点 = 没有入边。**必须恰好一个**：多个入口会同时就绪、并行开跑，
	// 用户输入也会被多条线同时消费，流程没有唯一的起点。多入口直接拒绝。
	var entries []string
	for _, id := range idx.nodeID {
		if len(idx.in[id]) == 0 {
			entries = append(entries, id)
		}
	}
	if len(entries) == 0 {
		add("", "", "至少需要一个入口节点（没有入边的节点）")
		return issues
	}
	if len(entries) > 1 {
		add("", "", "只能有一个入口节点（没有入边的节点），现在有 %d 个：%s", len(entries), strings.Join(entries, "、"))
	}

	// 所有节点从入口可达。
	reach := map[string]bool{}
	for _, id := range entries {
		maps.Copy(reach, idx.reachableFrom(id))
	}
	for _, id := range idx.nodeID {
		if !reach[id] {
			add(id, "", "节点从入口不可达：%s", id)
		}
	}

	// 同源最多一条 default。
	issues = append(issues, validateEdgeConditions(idx)...)
	// 回边区间不交叉。
	issues = append(issues, validateBackEdgeRanges(idx)...)
	return issues
}

// validateNode 校验单个节点的字段。
func validateNode(n Node) []Issue {
	var issues []Issue
	add := func(format string, args ...any) {
		issues = append(issues, Issue{NodeID: n.ID, Message: fmt.Sprintf(format, args...)})
	}
	switch n.Type {
	case NodeTypeAgent:
		// 智能体/模型/提示词属于「配置缺失」，保存时允许为空（模板先建节点、
		// 用户再逐个配），由 checkGraphConfig 在运行前拦。这里只校验类型。
	default:
		add("未知的节点类型：%q", n.Type)
	}
	if n.TimeoutSec != 0 && (n.TimeoutSec < MinTimeoutSec || n.TimeoutSec > MaxTimeoutSec) {
		add("超时必须在 %d–%d 秒之间", MinTimeoutSec, MaxTimeoutSec)
	}
	return issues
}

// validateGraphLimits 校验流程级的四个可配上限（0 = 跟随全局设置，不校验）。
func validateGraphLimits(g Graph) []Issue {
	var issues []Issue
	add := func(format string, args ...any) {
		issues = append(issues, Issue{Message: fmt.Sprintf(format, args...)})
	}
	if g.RunTimeoutMin != 0 && (g.RunTimeoutMin < MinRunTimeoutMin || g.RunTimeoutMin > MaxRunTimeoutMin) {
		add("单次运行总时长必须在 %d–%d 分钟之间", MinRunTimeoutMin, MaxRunTimeoutMin)
	}
	if g.Concurrency != 0 && (g.Concurrency < MinConcurrency || g.Concurrency > MaxConcurrency) {
		add("同时执行的步骤数必须在 %d–%d 之间", MinConcurrency, MaxConcurrency)
	}
	if g.DefaultTimeoutSec != 0 && (g.DefaultTimeoutSec < MinTimeoutSec || g.DefaultTimeoutSec > MaxTimeoutSec) {
		add("默认单步超时必须在 %d–%d 秒之间", MinTimeoutSec, MaxTimeoutSec)
	}
	if g.DefaultMaxLoops != 0 && (g.DefaultMaxLoops < MinMaxLoops || g.DefaultMaxLoops > MaxMaxLoops) {
		add("默认循环上限必须在 %d–%d 次之间", MinMaxLoops, MaxMaxLoops)
	}
	return issues
}

// validateEdgeShape 校验单条边的字段。
func validateEdgeShape(e Edge) []Issue {
	var issues []Issue
	add := func(format string, args ...any) {
		issues = append(issues, Issue{NodeID: e.From, EdgeID: e.ID, Message: fmt.Sprintf(format, args...)})
	}
	switch e.Condition.Type {
	case ConditionNone:
	case ConditionPrompt:
		if strings.TrimSpace(e.Condition.Prompt) == "" {
			add("条件提示词不能为空")
		}
	default:
		add("未知的条件类型：%q", e.Condition.Type)
	}
	if e.MaxLoops != 0 && (e.MaxLoops < MinMaxLoops || e.MaxLoops > MaxMaxLoops) {
		add("循环上限必须在 %d–%d 之间", MinMaxLoops, MaxMaxLoops)
	}
	return issues
}

// validateEdgeConditions 校验同源边的默认边唯一性。
func validateEdgeConditions(idx *graphIndex) []Issue {
	var issues []Issue
	for _, src := range idx.nodeID {
		defaultEdge := ""
		for _, e := range idx.out[src] {
			if e.Default {
				if defaultEdge != "" {
					issues = append(issues, Issue{
						NodeID: src, EdgeID: e.ID,
						Message: fmt.Sprintf("同一节点最多一条默认边（已有 %s）", defaultEdge),
					})
					continue
				}
				defaultEdge = e.ID
			}
		}
	}
	return issues
}

// graphHints 返回「只是提醒、不拦人」的检查项（Issue.Kind = IssueKindHint）。
//
// 只由 GET /api/workflows/{id}/check 返回：不进 validateGraph（保存不拦）、
// 不进 checkGraphConfig（运行不拦）。目前只有一条：有带条件提示词的出边、却
// 没有任何兜底边（默认边 / 无条件边）的节点——模型一个走向都没命中时，这一步
// 会停下来等你（无人值守下会先自动催它重选，催到上限仍没命中才停）。
func graphHints(g Graph) []Issue {
	idx := newNodeIndex(g)
	var issues []Issue
	for _, src := range idx.nodeID {
		hasPrompt, hasFallback := false, false
		for _, e := range idx.out[src] {
			if e.Condition.Type == ConditionPrompt {
				hasPrompt = true
			}
			if e.Default || e.Condition.Type == ConditionNone || e.Condition.Type == "" {
				hasFallback = true
			}
		}
		if hasPrompt && !hasFallback {
			issues = append(issues, Issue{
				NodeID:  src,
				Message: fmt.Sprintf("节点「%s」有条件边但没有默认边：模型没命中任何走向时流程会停下来等你（建议加一条默认边兜底）", nodeDisplayName(idx, src)),
				Kind:    IssueKindHint,
			})
		}
	}
	return issues
}

// backEdgeSpan 是一条回边圈住的节点集合：从目标走到源、不重复经过目标的最长路径。
type backEdgeSpan struct {
	edge  *Edge
	nodes map[string]bool
}

// backEdgeSpans 返回所有回边及其覆盖集合。
//
// 覆盖集合的算法：删掉这条回边本身之后，找「目标 → 源」的所有不同路径
// （限制长度以剪掉重复节点的绕路），取最长那条上的节点。最长路径正是这条
// 回边收口的那个环，不会被环外的旁路（例如 d→e→b 这种往下走的分支）污染。
func (idx *graphIndex) backEdgeSpans() []backEdgeSpan {
	var spans []backEdgeSpan
	for i := range idx.graph.Edges {
		e := &idx.graph.Edges[i]
		if !idx.isBackEdge(e) || e.From == e.To {
			if idx.isBackEdge(e) {
				spans = append(spans, backEdgeSpan{edge: e, nodes: map[string]bool{e.From: true}})
			}
			continue
		}
		span := map[string]bool{e.From: true, e.To: true}
		for _, id := range idx.longestPath(e.To, e.From, e.ID) {
			span[id] = true
		}
		spans = append(spans, backEdgeSpan{edge: e, nodes: span})
	}
	return spans
}

// longestPath 在删掉 skipEdge 的图上，找 from→to 的最长简单路径（节点数）。
//
// 图上规模 ≤ 50 节点 / 100 边，且只有回边调用它；用带回溯上限的 DFS，超过
// 上限就返回当前最长的。找不到路径返回 nil（正常不该发生：能称为回边就说明
// 目标能走回源）。
func (idx *graphIndex) longestPath(from, to, skipEdge string) []string {
	const maxVisits = 200000
	var best []string
	var path []string
	visits := 0
	inPath := map[string]bool{from: true}
	var dfs func(cur string)
	dfs = func(cur string) {
		visits++
		if visits > maxVisits {
			return
		}
		if cur == to {
			if len(path) > len(best) {
				best = append(best[:0], path...)
			}
			return
		}
		for _, e := range idx.out[cur] {
			if e.ID == skipEdge || inPath[e.To] {
				continue
			}
			inPath[e.To] = true
			path = append(path, e.To)
			dfs(e.To)
			path = path[:len(path)-1]
			delete(inPath, e.To)
		}
	}
	dfs(from)
	return best
}

// validateBackEdgeRanges 校验回边区间。
//
// 规格 8.7：回边必须指向上游（目标能走回源），否则拒绝；两条回边覆盖的节点
// 不能部分重叠（完全相同或包含可以，交叉不行）。
//
// 回边由 idx.isBackEdge（DFS 收口边）认定，它天然指向上游，所以这里只查区间。
func validateBackEdgeRanges(idx *graphIndex) []Issue {
	spans := idx.backEdgeSpans()
	var issues []Issue
	for a := range spans {
		for b := a + 1; b < len(spans); b++ {
			x, y := spans[a], spans[b]
			if !setsOverlapPartial(x.nodes, y.nodes) {
				continue
			}
			issues = append(issues, Issue{
				EdgeID:  y.edge.ID,
				Message: fmt.Sprintf("两条回边（%s 与 %s）覆盖的节点部分重叠，互相重置会让流程退不出去；改成完全包含或完全分开", x.edge.ID, y.edge.ID),
			})
		}
	}
	return issues
}

// setsOverlapPartial 报告两个集合是否「部分重叠」：有交集，但互不包含。
func setsOverlapPartial(a, b map[string]bool) bool {
	intersects := false
	aSubB, bSubA := true, true
	for k := range a {
		if b[k] {
			intersects = true
		} else {
			aSubB = false
		}
	}
	for k := range b {
		if !a[k] {
			bSubA = false
		}
	}
	if !intersects {
		return false
	}
	return !aSubB && !bSubA
}

// ---------------------------------------------------------------------------
// 边判定（规格 8.2）
// ---------------------------------------------------------------------------

// edgeSignal 是一次节点结束后用于判定出边的信号。
type edgeSignal struct {
	// routes 是源节点本轮提交的路由值集合（条件提示词按边 id 命中）。
	routes []string
}

// evaluateEdges 判定一个源节点的所有出边，返回**走了的**边（按图中顺序）。
//
// 规则（规格 8.2）：
//  1. condition：none 通过；prompt 要求源本轮提交了这条边的 id
//  2. default 边只在所有非 default 边都没命中时走
//
// 没有边命中且没有 default：返回空列表 + 一条 GraphError（调用方让节点落 paused
// 并写原因：让模型再选一次就能恢复）。
func evaluateEdges(idx *graphIndex, from string, sig edgeSignal) ([]*Edge, *GraphError) {
	out := idx.out[from]
	var matched []*Edge
	var defaults []*Edge
	for _, e := range out {
		if e.Default {
			defaults = append(defaults, e)
			continue
		}
		if edgeMatches(e, sig) {
			matched = append(matched, e)
		}
	}
	if len(matched) > 0 {
		return matched, nil
	}
	if len(defaults) > 0 {
		return defaults, nil
	}
	// 没命中任何出边。有带条件提示词的出边时把它们点出来（方便用户改图或让
	// 模型重新提交）。
	var promptEdges []string
	for _, e := range out {
		if e.Condition.Type == ConditionPrompt {
			promptEdges = append(promptEdges, e.ID)
		}
	}
	msg := fmt.Sprintf("「%s」没有命中任何出边", nodeDisplayName(idx, from))
	if len(promptEdges) > 0 {
		msg += "，带条件提示词的出边：" + strings.Join(promptEdges, ", ")
	}
	return nil, &GraphError{
		Status: 0, // 由调用方决定（引擎按节点暂停处理）
		Msg:    msg,
		Issues: []Issue{{NodeID: from, Message: msg}},
	}
}

// edgeMatches 判定一条**非 default**边是否命中。
func edgeMatches(e *Edge, sig edgeSignal) bool {
	switch e.Condition.Type {
	case ConditionNone, "":
		return true
	case ConditionPrompt:
		// 条件提示词在注入提示词时用边 id 作为隐藏标签值，模型命中即走这条边。
		return slices.Contains(sig.routes, e.ID)
	}
	return false
}

// nodeDisplayName 返回节点名（缺省用 id）。
func nodeDisplayName(idx *graphIndex, id string) string {
	if n, ok := idx.byID[id]; ok && n.Name != "" {
		return n.Name
	}
	return id
}

// ---------------------------------------------------------------------------
// 就绪 / 汇聚 / 跳过（规格 8.3）
// ---------------------------------------------------------------------------

// edgeVerdict 是一条边「已判定」的结果。
type edgeVerdict struct {
	taken bool
}

// readiness 是根据当前节点状态算出的就绪判定。
type readiness struct {
	// ready 为 true 表示该节点就绪（可以执行）。
	ready bool
	// skip 为 true 表示该节点应标 skipped（跳过不是终态，见 8.3 末段）。
	skip bool
	// activatedBy 是让节点就绪/跳过的入边（调试/消息用）。
	activatedBy []string
}

// nodeView 是就绪判定用的节点状态投影。
type nodeView struct {
	status NodeStatus
	// iteration 是该节点当前轮次（旧轮次的结束对本次判定无意义，见下）。
	iteration int
}

// readinessOf 判定节点是否就绪。
//
// 输入：
//   - idx：图索引
//   - node：要判定的节点
//   - view：各节点当前状态
//   - verdicts：已判定的边（edge id → 走了/没走）。只有源节点已结束时才有判定。
//   - currentIteration：node 本次判定对应的轮次（回边激活后轮次 +1）
//
// 规则（规格 8.3）：
//  1. 只看已经结束的源节点的入边；源还没跑的边不参与判断。
//  2. 环里的边不参与「等所有上游到齐」——有它没判定也不阻塞。
//  3. 环里的边仍然能激活节点。
//  4. 已判定的入边里至少一条走了 → 可能就绪。
//  5. 只要有一个已结束的上游是 skipped，这个节点也 skipped。
func readinessOf(idx *graphIndex, node string, view map[string]nodeView, verdicts map[string]edgeVerdict) readiness {
	in := idx.in[node]
	if len(in) == 0 {
		// 入口节点：永远就绪。
		return readiness{ready: true}
	}

	var takenCount int
	var takenEdges []string
	sawSkipped := false
	for _, e := range in {
		src := view[e.From]
		// 源节点尚未结束 → 这条边不参与判断。
		if !src.status.IsSettled() {
			continue
		}
		if src.status == NodeSkipped {
			// skipped 上游：所有出边都按「没走」记。跳过向下传播。
			sawSkipped = true
			continue
		}
		v, ok := verdicts[e.ID]
		if !ok {
			// 源结束了但没有判定（例如失败且没有失败出边）——按没走处理。
			continue
		}
		if v.taken {
			takenCount++
			takenEdges = append(takenEdges, e.ID)
		}
	}

	if takenCount == 0 {
		// 没有走了的入边：跳过（还没跑完的上游不算，但一旦全部结束且走了 0 条
		// 就确定跳过——由调用方在「没有任何待定入边」时使用）。
		return readiness{skip: true}
	}
	if sawSkipped {
		// 汇聚只有一种规则：全部到齐，且没有上游被跳过。
		return readiness{skip: true, activatedBy: takenEdges}
	}
	return readiness{ready: true, activatedBy: takenEdges}
}
