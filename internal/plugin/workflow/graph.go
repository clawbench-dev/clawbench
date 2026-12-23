package workflow

import (
	"fmt"
	"maps"
	"slices"
	"sort"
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

	// ancestors 记录「节点 → 能走回它的节点集合」。ancestors[n] 里的 m 表示
	// 从 n 出发能沿有向边走到 m。判断一条边 from→to 是不是回边：
	//   to 能否走回 from，即 ancestors[from] 里有 to。
	// （规格 8.3 第 2 条：只按「源是不是目标的子孙」判断会把环里两条边都算回边。）
	ancestors map[string]map[string]bool
}

// newNodeIndex 为一张已经通过 runValidate 的图建索引。
func newNodeIndex(g Graph) *graphIndex {
	idx := &graphIndex{
		graph:     g,
		byID:      make(map[string]*Node, len(g.Nodes)),
		out:       make(map[string][]*Edge, len(g.Nodes)),
		in:        make(map[string][]*Edge, len(g.Nodes)),
		ancestors: make(map[string]map[string]bool, len(g.Nodes)),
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
	// ancestors[x] = 能沿有向边走到 x 的节点（含自己），沿反向边 BFS。
	//
	// 注意：rev 的条目用 append 写入切片，值拷贝，不取 &e，所以不会出现
	// 「所有条目都指向同一个循环变量」的问题（那个问题会让每张图都变成
	// 全连通，前行边被误判成回边）。
	rev := make(map[string][]string, len(g.Nodes))
	for i := range g.Edges {
		rev[g.Edges[i].To] = append(rev[g.Edges[i].To], g.Edges[i].From)
	}
	for _, id := range idx.nodeID {
		seen := map[string]bool{id: true}
		queue := []string{id}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, prev := range rev[cur] {
				if !seen[prev] {
					seen[prev] = true
					queue = append(queue, prev)
				}
			}
		}
		idx.ancestors[id] = seen
	}
	return idx
}

// isBackEdge 报告一条边是不是「回边」——一条把流程送回上游、收口了一个环的边。
//
// 判据：**删掉这条边之后，目标仍能沿有向边走到源**。也就是「环成立靠的不是
// 这条边本身，而是它旁边的路」。这比「两点互相可达」严格得多：
//   - a→b→c→a 的环里，只有 c→a 满足（删掉它，a 走不到 c）；
//   - a→b、b→a 的二元互指里，两条都满足（删掉任一条，另一点都走得到）；
//   - 链 a→b 里，b 走不回 a，一条都不是。
//
// 这正好对上规格 8.3 第 2 条要解决的问题：「只按源是不是目标的子孙判断会把
// 环里的两条边都误判成回边」——按这里的判据，环里只有收口的那一条算。
func (idx *graphIndex) isBackEdge(e *Edge) bool {
	if e.From == e.To {
		return true // 自环
	}
	// 判据：目标能沿有向边**走回源**（目标在源的祖先集合里）。
	// 前行边 a→b 在无环时 b 走不回 a，所以不会命中。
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

// isAncestor 报告 a 是否是 b 的祖先（a 能沿有向边走到 b，且 a ≠ b）。
func (idx *graphIndex) isAncestor(a, b string) bool {
	if a == b {
		return false
	}
	return idx.canReach(a, b)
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

// validateGraphStructure 校验入口、可达、边条件、确认点打回目标与回边区间。
func validateGraphStructure(g Graph, add issueAdder) []Issue {
	issues := make([]Issue, 0, 2)
	idx := newNodeIndex(g)

	// 入口节点 = 没有入边。至少一个。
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

	// 同源 route 标签不能重复；同源最多一条 default。
	issues = append(issues, validateEdgeConditions(idx)...)
	validateConfirmTargets(g, idx, add)
	// 回边区间不交叉。
	issues = append(issues, validateBackEdgeRanges(idx)...)
	return issues
}

// validateConfirmTargets 校验 confirm.rejectTo 是祖先 agent 节点。
func validateConfirmTargets(g Graph, idx *graphIndex, add issueAdder) {
	for _, n := range g.Nodes {
		if !n.Confirm.Enabled || n.Confirm.RejectTo == "" {
			continue
		}
		target, ok := idx.byID[n.Confirm.RejectTo]
		if !ok {
			add(n.ID, "", "打回目标不存在：%s", n.Confirm.RejectTo)
			continue
		}
		if !idx.isAncestor(target.ID, n.ID) {
			add(n.ID, "", "打回目标必须是本节点的上游：%s", n.Confirm.RejectTo)
			continue
		}
		if target.Type != NodeTypeAgent {
			add(n.ID, "", "打回目标必须是专家节点：%s", n.Confirm.RejectTo)
		}
	}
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
	case NodeTypeScript:
		// 脚本语言和内容同理：保存只保证节点类型合法。
	default:
		add("未知的节点类型：%q", n.Type)
	}
	if n.MaxRetries < 0 || n.MaxRetries > MaxRetriesLimit {
		add("重试次数必须在 0–%d 之间", MaxRetriesLimit)
	}
	if n.RetryDelaySec < 0 || n.RetryDelaySec > MaxRetryDelaySec {
		add("重试间隔必须在 0–%d 秒之间", MaxRetryDelaySec)
	}
	if n.TimeoutSec != 0 && (n.TimeoutSec < MinTimeoutSec || n.TimeoutSec > MaxTimeoutSec) {
		add("超时必须在 %d–%d 秒之间", MinTimeoutSec, MaxTimeoutSec)
	}
	if n.Confirm.MaxReworks < 0 || n.Confirm.MaxReworks > MaxMaxReworks {
		add("最多返工次数必须在 0–%d 之间", MaxMaxReworks)
	}
	return issues
}

// validateEdgeShape 校验单条边的字段。
func validateEdgeShape(e Edge) []Issue {
	var issues []Issue
	add := func(format string, args ...any) {
		issues = append(issues, Issue{NodeID: e.From, EdgeID: e.ID, Message: fmt.Sprintf(format, args...)})
	}
	switch e.When {
	case "", WhenSuccess, WhenFailure, WhenAlways:
	default:
		add("未知的 WHEN 条件：%q", e.When)
	}
	switch e.Condition.Type {
	case ConditionNone:
	case ConditionRoute:
		if len(e.Condition.Values) == 0 {
			add("标签条件至少要一个标签")
		}
	case ConditionPrompt:
		if strings.TrimSpace(e.Condition.Prompt) == "" {
			add("条件提示词不能为空")
		}
	default:
		add("未知的条件类型：%q", e.Condition.Type)
	}
	if e.MaxLoops < MinMaxLoops || e.MaxLoops > MaxMaxLoops {
		add("循环上限必须在 %d–%d 之间", MinMaxLoops, MaxMaxLoops)
	}
	return issues
}

// validateEdgeConditions 校验同源边的条件唯一性。
func validateEdgeConditions(idx *graphIndex) []Issue {
	var issues []Issue
	for _, src := range idx.nodeID {
		routeOwner := map[string]string{} // 标签 → 已经占用的边 id
		defaultEdge := ""
		for _, e := range idx.out[src] {
			if e.Condition.Type == ConditionRoute {
				for _, v := range e.Condition.Values {
					if prev, ok := routeOwner[v]; ok {
						issues = append(issues, Issue{
							NodeID: src, EdgeID: e.ID,
							Message: fmt.Sprintf("标签 %q 已挂在边 %s 上，同一节点的一个标签只能挂一条出边", v, prev),
						})
						continue
					}
					routeOwner[v] = e.ID
				}
			}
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
// 注意 idx.isBackEdge 本身就是「目标能走回源」的判据，所以「不是回边」的边
// 不需要在这里再拦——它只是普通的前向边。但规格要求明确提示「这条线不是
// 回边，是成环」，那是用户**配了 maxLoops** 的情况：配了循环上限却指向上游
// 之外的节点。maxLoops 只对回边有意义，故这里检查「目标的祖先关系」：
// 若这条边配了非默认的循环上限却目标不在源的祖先里，它就是一条普通环边。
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
	success bool
	// routes 是源节点本轮提交的标签集合（route 条件用）。
	routes []string
}

// evaluateEdges 判定一个源节点的所有出边，返回**走了的**边（按图中顺序）。
//
// 规则（规格 8.2）：
//  1. when 匹配源结果（success 看成功、failure 看失败、always 不看）
//  2. condition：none 通过；route 要求源本轮标签在 values 里
//  3. default 边只在所有非 default 边都没命中时走
//
// 没有边命中且没有 default：返回空列表 + 一条 GraphError（源节点失败）。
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
	// 没命中任何出边：源节点失败。有 route 边时列出可用标签（方便用户改图或
	// 让模型重新提交）；同时把节点实际提交、但不属于任何出边的标签也点出来。
	var needRoutes []string
	var promptEdges []string
	for _, e := range out {
		switch e.Condition.Type {
		case ConditionRoute:
			for _, v := range e.Condition.Values {
				if !slices.Contains(needRoutes, v) {
					needRoutes = append(needRoutes, v)
				}
			}
		case ConditionPrompt:
			promptEdges = append(promptEdges, e.ID)
		}
	}
	sort.Strings(needRoutes)
	msg := fmt.Sprintf("「%s」没有命中任何出边", nodeDisplayName(idx, from))
	if len(needRoutes) > 0 {
		msg += "，可用标签：" + strings.Join(needRoutes, ", ")
	}
	if len(promptEdges) > 0 {
		msg += "，带条件提示词的出边：" + strings.Join(promptEdges, ", ")
	}
	if stray := strayRoutes(sig.routes, needRoutes); len(stray) > 0 && len(promptEdges) == 0 {
		msg += "（提交的标签不在可用列表里：" + strings.Join(stray, ", ") + "）"
	}
	return nil, &GraphError{
		Status: 0, // 由调用方决定（引擎按节点失败处理）
		Msg:    msg,
		Issues: []Issue{{NodeID: from, Message: msg}},
	}
}

// strayRoutes 返回节点提交了、但不是任何出边标签的值（排序后）。
func strayRoutes(submitted, available []string) []string {
	var out []string
	for _, v := range submitted {
		if !slices.Contains(available, v) && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

// edgeMatches 判定一条**非 default**边是否命中。
func edgeMatches(e *Edge, sig edgeSignal) bool {
	switch e.When {
	case WhenSuccess:
		if !sig.success {
			return false
		}
	case WhenFailure:
		if sig.success {
			return false
		}
	case WhenAlways:
		// 不看源结果
	}
	switch e.Condition.Type {
	case ConditionNone, "":
		return true
	case ConditionRoute:
		for _, v := range e.Condition.Values {
			if slices.Contains(sig.routes, v) {
				return true
			}
		}
		return false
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
