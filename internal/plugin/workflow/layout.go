package workflow

import (
	"net/http"
	"sort"

	"clawbench/internal/httpx"
)

// layout.go 是流程画布的竖向自动排版：输入一张图，输出每个节点的坐标。
//
// 规则：
//   - 入口在最上，每往下一层往下 140；同层左右并排（间距 260），整层以最宽
//     的一层为基准居中。
//   - 分层先按 DFS 剔掉回边，再按最长路径分层（与引擎的边判定同一口径，见
//     graphIndex.computeBackEdges），带循环的串行流程不会被压成一层。
//   - 跨层的长边在中间各层占一个虚拟位（通道），同层顺序按上下游的位置反复
//     调整、取交叉最少的一版——线不再穿过别的节点，分支也不再糊成一团。
//
// 只算坐标，不改结构。前端新建模板、「自动重排」按钮与 MCP 建流程都走这一份
// （保存时坐标全零自动排 + POST /api/workflow-layout）。

// 竖向排版的间距（flow 坐标）。节点高约 46、最宽 220。
const (
	layoutOriginX  = 60.0
	layoutOriginY  = 40.0
	layoutRowGap   = 260.0
	layoutLayerGap = 140.0
)

// layoutPoint 是节点在画布上的坐标。
type layoutPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// layoutSeg 是相邻两层之间的一段连线（长边拆开后的其中一段）。
type layoutSeg struct{ u, v string }

// layoutDummyPrefix 是跨层长边在中间层占的虚拟位的 id 前缀：真实节点 id 是
// 用户给的（不能是空串），带这个前缀的永远不会和它撞。
const layoutDummyPrefix = "\x00layout-dummy-"

// layoutLongEdgeWeight 是跨层长边（带虚拟通道的段）在横坐标对齐时的权重。
// 长边必须走成一条直线才不会压到中间层的节点；普通边让一让没关系。
const layoutLongEdgeWeight = 3.0

// isLayoutDummy 报告这个槽位是不是跨层长边的虚拟通道。
func isLayoutDummy(id string) bool {
	return len(id) >= len(layoutDummyPrefix) && id[:len(layoutDummyPrefix)] == layoutDummyPrefix
}

// layoutGraph 给每个节点算一个竖向坐标（id → 坐标）。空图返回空表。
func layoutGraph(g Graph) map[string]layoutPoint {
	out := make(map[string]layoutPoint, len(g.Nodes))
	if len(g.Nodes) == 0 {
		return out
	}
	back := layoutBackEdges(g.Nodes, g.Edges)
	layer := layoutLayers(g.Nodes, g.Edges, back)
	slots, nodeLayer, segs := buildLayoutSlots(g.Nodes, g.Edges, back, layer)

	// 层内顺序：上下反复扫，按邻居的平均位置排，取交叉最少的一版。
	slots = orderLayers(slots, segs, nodeLayer)
	xs := assignColumns(slots, segs)
	for l, layerSlots := range slots {
		for _, id := range layerSlots {
			if isLayoutDummy(id) {
				continue
			}
			out[id] = layoutPoint{
				X: xs[id],
				Y: layoutOriginY + float64(l)*layoutLayerGap,
			}
		}
	}
	return out
}

// layoutLayers 在剔掉回边与自环后的 DAG 上按最长路径分层（返回每个节点的层
// 号，与 nodes 下标对齐）。没有入边的节点在第 0 层。
func layoutLayers(nodes []Node, edges []Edge, back []bool) []int {
	index := make(map[string]int, len(nodes))
	for i, n := range nodes {
		index[n.ID] = i
	}
	fwd := make([][]int, len(nodes))
	indeg := make([]int, len(nodes))
	for i, e := range edges {
		if back[i] || e.From == e.To {
			continue
		}
		a, ok1 := index[e.From]
		b, ok2 := index[e.To]
		if !ok1 || !ok2 {
			continue
		}
		fwd[a] = append(fwd[a], b)
		indeg[b]++
	}
	layer := make([]int, len(nodes))
	queue := make([]int, 0, len(nodes))
	for i, d := range indeg {
		if d == 0 {
			queue = append(queue, i)
		}
	}
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		for _, v := range fwd[u] {
			if layer[u]+1 > layer[v] {
				layer[v] = layer[u] + 1
			}
			indeg[v]--
			if indeg[v] == 0 {
				queue = append(queue, v)
			}
		}
	}
	return layer
}

// buildLayoutSlots 铺每层的槽位：真实节点按节点顺序进场，跨层的长边在中间
// 层各插一个虚拟位（并拆成相邻层之间的段，放进 segs）。
func buildLayoutSlots(nodes []Node, edges []Edge, back []bool, layer []int) ([][]string, map[string]int, []layoutSeg) {
	nLayers := 1
	for _, l := range layer {
		if l+1 > nLayers {
			nLayers = l + 1
		}
	}
	slots := make([][]string, nLayers)
	nodeLayer := make(map[string]int, len(nodes))
	for i, n := range nodes {
		slots[layer[i]] = append(slots[layer[i]], n.ID)
		nodeLayer[n.ID] = layer[i]
	}
	var segs []layoutSeg
	dummySeq := 0
	for i, e := range edges {
		if back[i] || e.From == e.To {
			continue
		}
		la, ok1 := nodeLayer[e.From]
		lb, ok2 := nodeLayer[e.To]
		if !ok1 || !ok2 || lb <= la {
			continue
		}
		prev := e.From
		for l := la + 1; l < lb; l++ {
			d := layoutDummyPrefix + itoa(dummySeq)
			dummySeq++
			slots[l] = append(slots[l], d)
			nodeLayer[d] = l
			segs = append(segs, layoutSeg{prev, d})
			prev = d
		}
		segs = append(segs, layoutSeg{prev, e.To})
	}
	return slots, nodeLayer, segs
}

// assignColumns 给每个槽位定横坐标（返回 id → x），最后整体平移到
// layoutOriginX 起。
//
// 不是简单的「每层居中排格子」：那样跨层长边在中间层占的通道会跟它的源/目标
// 错开，画出来的直线正好从别的节点身上穿过。这里先按「每层居中」给个初值，
// 再反复把每个槽位拉向它邻居（上游 + 下游，含虚拟通道）的平均横坐标，同时
// 保持同层相邻槽位至少隔 layoutRowGap（投影：把 x 减去槽位序号的间距后做单调
// 回归，再挪回来）。虚拟通道因此会跟它的源、目标对齐成一条竖线，长边不再压
// 节点。
func assignColumns(slots [][]string, segs []layoutSeg) map[string]float64 {
	widest := 0
	for _, layer := range slots {
		if len(layer) > widest {
			widest = len(layer)
		}
	}
	xs := make(map[string]float64)
	for _, layer := range slots {
		shift := float64(widest-len(layer)) * layoutRowGap / 2
		for i, id := range layer {
			xs[id] = shift + float64(i)*layoutRowGap
		}
	}
	neighbors := buildLayoutLinks(segs)
	for range 60 {
		for _, layer := range slots {
			relaxLayer(layer, neighbors, xs)
		}
	}
	// 整体平移到 layoutOriginX 起（最左的槽位贴在起点上）。
	minX := 0.0
	first := true
	for _, x := range xs {
		if first || x < minX {
			minX, first = x, false
		}
	}
	for id, x := range xs {
		xs[id] = layoutOriginX + x - minX
	}
	return xs
}

// layoutLink 是 assignColumns 里的一条相邻关系：到 to 的横坐标权重。
type layoutLink struct {
	to     string
	weight float64
}

// buildLayoutLinks 把段（segs）整理成无向邻接表。跨层长边（带虚拟通道的那几
// 段）加权：不加重的话长边会被当成普通边，源/目标各让一步，长边就斜着从别的
// 节点身上穿过去了。
func buildLayoutLinks(segs []layoutSeg) map[string][]layoutLink {
	neighbors := make(map[string][]layoutLink)
	for _, s := range segs {
		w := 1.0
		if isLayoutDummy(s.u) || isLayoutDummy(s.v) {
			w = layoutLongEdgeWeight
		}
		neighbors[s.u] = append(neighbors[s.u], layoutLink{s.v, w})
		neighbors[s.v] = append(neighbors[s.v], layoutLink{s.u, w})
	}
	return neighbors
}

// relaxLayer 把一层里每个槽位的横坐标拉向它邻居（上游 + 下游，含虚拟通道）
// 的加权平均，再投影回「相邻至少隔 layoutRowGap」的约束上。
func relaxLayer(layer []string, neighbors map[string][]layoutLink, xs map[string]float64) {
	if len(layer) == 0 {
		return
	}
	desired := make([]float64, len(layer))
	for i, id := range layer {
		ns := neighbors[id]
		if len(ns) == 0 {
			desired[i] = xs[id]
			continue
		}
		sum, weight := 0.0, 0.0
		for _, n := range ns {
			sum += xs[n.to] * n.weight
			weight += n.weight
		}
		desired[i] = sum / weight
	}
	projectLayer(desired, layoutRowGap)
	for i, id := range layer {
		xs[id] = desired[i]
	}
}

// projectLayer 把一层的目标横坐标投影到「相邻至少隔 gap、保持先后次序」的
// 最近解上（先减去 i*gap 变成非递减约束，用 PAVA 合并违规的相邻块，再挪回）。
func projectLayer(xs []float64, gap float64) {
	n := len(xs)
	if n <= 1 {
		return
	}
	y := make([]float64, n)
	for i, x := range xs {
		y[i] = x - float64(i)*gap
	}
	// PAVA：非递减的最小二乘近似。
	type block struct {
		sum float64
		cnt int
	}
	blocks := make([]block, 0, n)
	for _, v := range y {
		blocks = append(blocks, block{v, 1})
		for len(blocks) >= 2 {
			a, b := blocks[len(blocks)-2], blocks[len(blocks)-1]
			if a.sum/float64(a.cnt) <= b.sum/float64(b.cnt) {
				break
			}
			blocks = blocks[:len(blocks)-2]
			blocks = append(blocks, block{a.sum + b.sum, a.cnt + b.cnt})
		}
	}
	idx := 0
	for _, b := range blocks {
		avg := b.sum / float64(b.cnt)
		for range b.cnt {
			y[idx] = avg
			idx++
		}
	}
	for i := range xs {
		xs[i] = y[i] + float64(i)*gap
	}
}

// itoa 只用于虚拟位编号，避免为这一处引 fmt。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// layoutBackEdges 按 DFS 标出回边（指回「当前递归路径上还在走」的节点，自环
// 也算），与 graphIndex.computeBackEdges 同一口径。返回与 edges 等长的表。
func layoutBackEdges(nodes []Node, edges []Edge) []bool {
	pos := make(map[string]int, len(nodes))
	for i, n := range nodes {
		pos[n.ID] = i
	}
	out := make([][]int, len(nodes))
	for i, e := range edges {
		a, ok1 := pos[e.From]
		_, ok2 := pos[e.To]
		if !ok1 || !ok2 {
			continue
		}
		out[a] = append(out[a], i)
	}
	back := make([]bool, len(edges))
	color := make([]int, len(nodes)) // 0 未访问 / 1 在栈上 / 2 已完成
	var visit func(u int)
	visit = func(u int) {
		color[u] = 1
		for _, ei := range out[u] {
			e := edges[ei]
			if e.From == e.To {
				back[ei] = true
				continue
			}
			v := pos[e.To]
			switch color[v] {
			case 1:
				back[ei] = true
			case 0:
				visit(v)
			}
		}
		color[u] = 2
	}
	for i := range nodes {
		if color[i] == 0 {
			visit(i)
		}
	}
	return back
}

// orderLayers 调整每层里的槽位顺序，让相邻层之间的连线交叉最少。
//
// 做法是经典的「重心法」：往下一遍按上游槽位的平均位置排，往上一遍按下游的
// 平均位置排，反复几次；每一遍后数一次相邻层之间的交叉数，留下最少的那版
// （并列时保留先出现的，结果稳定）。
func orderLayers(slots [][]string, segs []layoutSeg, nodeLayer map[string]int) [][]string {
	nLayers := len(slots)
	pos := make(map[string]int)
	for _, layer := range slots {
		for i, id := range layer {
			pos[id] = i
		}
	}
	preds := make(map[string][]string)
	succs := make(map[string][]string)
	for _, s := range segs {
		preds[s.v] = append(preds[s.v], s.u)
		succs[s.u] = append(succs[s.u], s.v)
	}

	best := cloneSlots(slots)
	bestCross := countCrossings(slots, segs, nodeLayer)
	for iter := range 8 {
		down := iter%2 == 0
		if down {
			for l := 1; l < nLayers; l++ {
				sortByNeighbours(slots[l], preds, pos)
				for i, id := range slots[l] {
					pos[id] = i
				}
			}
		} else {
			for l := nLayers - 2; l >= 0; l-- {
				sortByNeighbours(slots[l], succs, pos)
				for i, id := range slots[l] {
					pos[id] = i
				}
			}
		}
		if c := countCrossings(slots, segs, nodeLayer); c < bestCross {
			bestCross = c
			best = cloneSlots(slots)
			if c == 0 {
				break
			}
		}
	}
	return best
}

// sortByNeighbours 按邻居（上游或下游）在当前层的平均位置给一层排序；
// 没有邻居的保持原位，位置相同按原来的先后，保证结果确定。
func sortByNeighbours(layer []string, neighbors map[string][]string, pos map[string]int) {
	key := make(map[string]float64, len(layer))
	for _, id := range layer {
		ns := neighbors[id]
		if len(ns) == 0 {
			key[id] = float64(pos[id])
			continue
		}
		sum := 0
		for _, n := range ns {
			sum += pos[n]
		}
		key[id] = float64(sum) / float64(len(ns))
	}
	order := make(map[string]int, len(layer))
	for i, id := range layer {
		order[id] = i
	}
	sort.SliceStable(layer, func(i, j int) bool {
		a, b := layer[i], layer[j]
		if key[a] != key[b] {
			return key[a] < key[b]
		}
		return order[a] < order[b]
	})
}

// countCrossings 数相邻层之间连线的交叉数。
func countCrossings(slots [][]string, segs []layoutSeg, nodeLayer map[string]int) int {
	type pair struct{ a, b int }
	byLayer := make([][]pair, len(slots))
	index := make(map[string]int)
	for _, layer := range slots {
		for i, id := range layer {
			index[id] = i
		}
	}
	for _, s := range segs {
		l := nodeLayer[s.u]
		if l+1 != nodeLayer[s.v] {
			continue
		}
		byLayer[l] = append(byLayer[l], pair{index[s.u], index[s.v]})
	}
	total := 0
	for _, pairs := range byLayer {
		for i := range pairs {
			for j := i + 1; j < len(pairs); j++ {
				if (pairs[i].a-pairs[j].a)*(pairs[i].b-pairs[j].b) < 0 {
					total++
				}
			}
		}
	}
	return total
}

func cloneSlots(slots [][]string) [][]string {
	out := make([][]string, len(slots))
	for i, layer := range slots {
		out[i] = append([]string(nil), layer...)
	}
	return out
}

// applyAutoLayoutIfBlank 在「所有节点都没给坐标」时按竖向排版填上坐标；只要
// 有一个节点带了坐标就原样保留（用户手动摆过的图不能被重排）。
func applyAutoLayoutIfBlank(g *Graph) {
	if g == nil || len(g.Nodes) == 0 {
		return
	}
	for _, n := range g.Nodes {
		if n.X != 0 || n.Y != 0 {
			return
		}
	}
	for id, p := range layoutGraph(*g) {
		for i := range g.Nodes {
			if g.Nodes[i].ID == id {
				g.Nodes[i].X = p.X
				g.Nodes[i].Y = p.Y
				break
			}
		}
	}
}

// relayoutWorkflowRoute 处理 POST /api/workflows/{id}/layout：请求体是画布
// 当前的图（可以是还没保存的修改），只算坐标、不落库，返回 id → 坐标。
func relayoutWorkflowRoute(w http.ResponseWriter, r *http.Request) {
	var in workflowInput
	if !httpx.DecodeJSON(w, r, &in) {
		return
	}
	if in.Graph == nil {
		writeWorkflowError(w, r, errInvalidGraph(Issue{Message: "缺少图"}))
		return
	}
	positions := layoutGraph(in.Graph.normalized())
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"positions": positions})
}
