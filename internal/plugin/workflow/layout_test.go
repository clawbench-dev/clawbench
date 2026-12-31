package workflow

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

// layout_test.go 钉住竖向自动排版的行为：分层、居中、回边不参与分层、
// 跨层长边不穿过别的节点、分支顺序不打结。

// nodeAt 造一个带名字的专家节点（坐标留 0，等排版填）。
func nodeAt(id, name string) Node {
	return Node{ID: id, Type: NodeTypeAgent, Name: name, AgentID: "ag", Prompt: "p"}
}

func edgeAt(id, from, to string) Edge {
	return Edge{ID: id, From: from, To: to}
}

func TestLayoutGraph_LinearChain(t *testing.T) {
	g := Graph{
		Version: 1,
		Nodes:   []Node{nodeAt("a", "A"), nodeAt("b", "B"), nodeAt("c", "C")},
		Edges:   []Edge{edgeAt("e1", "a", "b"), edgeAt("e2", "b", "c")},
	}
	pos := layoutGraph(g)
	require.Equal(t, layoutPoint{X: layoutOriginX, Y: layoutOriginY}, pos["a"])
	require.Equal(t, layoutPoint{X: layoutOriginX, Y: layoutOriginY + layoutLayerGap}, pos["b"])
	require.Equal(t, layoutPoint{X: layoutOriginX, Y: layoutOriginY + layoutLayerGap*2}, pos["c"])
}

func TestLayoutGraph_ParallelBranchesSideBySideAndCentered(t *testing.T) {
	// a → b/c → d：b、c 同一行，a 与 d 居中对齐这一行的中点。
	g := Graph{
		Version: 1,
		Nodes:   []Node{nodeAt("a", "A"), nodeAt("b", "B"), nodeAt("c", "C"), nodeAt("d", "D")},
		Edges: []Edge{
			edgeAt("e1", "a", "b"), edgeAt("e2", "a", "c"),
			edgeAt("e3", "b", "d"), edgeAt("e4", "c", "d"),
		},
	}
	pos := layoutGraph(g)
	require.Equal(t, pos["b"].Y, pos["c"].Y)
	require.Equal(t, layoutRowGap, math.Abs(pos["b"].X-pos["c"].X))
	require.Greater(t, pos["a"].X, math.Min(pos["b"].X, pos["c"].X))
	require.Less(t, pos["a"].X, math.Max(pos["b"].X, pos["c"].X))
	require.Equal(t, pos["a"].X, pos["d"].X)
	require.Equal(t, pos["a"].Y+layoutLayerGap*2, pos["d"].Y)
}

func TestLayoutGraph_BackEdgeDoesNotCollapseTheChain(t *testing.T) {
	// a → b → c → a（循环）：c→a 是回边，不参与分层，三节点仍是三层。
	g := Graph{
		Version: 1,
		Nodes:   []Node{nodeAt("a", "A"), nodeAt("b", "B"), nodeAt("c", "C")},
		Edges:   []Edge{edgeAt("e1", "a", "b"), edgeAt("e2", "b", "c"), edgeAt("e3", "c", "a")},
	}
	pos := layoutGraph(g)
	require.Less(t, pos["a"].Y, pos["b"].Y)
	require.Less(t, pos["b"].Y, pos["c"].Y)
}

func TestLayoutGraph_LongEdgeGetsOwnChannelAndDoesNotCrossANode(t *testing.T) {
	// a 同时连 b（短边）和 d（跨两层的长边），b→c→d：
	// d 不能和 b/c 挤在一列，长边 a→d 要在中间层占一个通道，不穿过 b/c。
	g := Graph{
		Version: 1,
		Nodes:   []Node{nodeAt("a", "A"), nodeAt("b", "B"), nodeAt("c", "C"), nodeAt("d", "D")},
		Edges: []Edge{
			edgeAt("e1", "a", "b"), edgeAt("e2", "b", "c"), edgeAt("e3", "c", "d"),
			edgeAt("e4", "a", "d"),
		},
	}
	pos := layoutGraph(g)
	// 三层：a 第 0 层、b 第 1 层、c 第 2 层、d 第 3 层。
	require.Equal(t, layoutOriginY+layoutLayerGap, pos["b"].Y)
	require.Equal(t, layoutOriginY+layoutLayerGap*2, pos["c"].Y)
	require.Equal(t, layoutOriginY+layoutLayerGap*3, pos["d"].Y)
	// 长边从空通道下来，不穿过 b、c（没有通道时四层都只有一列，长边会正穿过 b 和 c）。
	require.False(t, segmentHitsNode(pos["a"], pos["d"], pos["b"]))
	require.False(t, segmentHitsNode(pos["a"], pos["d"], pos["c"]))
}

func TestLayoutGraph_BranchOrderFollowsParentsNotCreationOrder(t *testing.T) {
	// 两个上游 x、y 各自连到下游 m、n（交叉连接）：排完序不能交叉。
	g := Graph{
		Version: 1,
		Nodes:   []Node{nodeAt("x", "X"), nodeAt("y", "Y"), nodeAt("m", "M"), nodeAt("n", "N")},
		Edges: []Edge{
			edgeAt("e1", "x", "n"), edgeAt("e2", "y", "m"),
		},
	}
	pos := layoutGraph(g)
	// 同一层里谁左谁右不限，但连线不能交叉：x、y 的相对次序要和 n、m 相反。
	cross := (pos["x"].X-pos["y"].X)*(pos["n"].X-pos["m"].X) < 0
	require.False(t, cross, "连线交叉了：x=%v y=%v n=%v m=%v", pos["x"], pos["y"], pos["n"], pos["m"])
}

func TestLayoutGraph_EmptyGraph(t *testing.T) {
	require.Empty(t, layoutGraph(Graph{}))
}

func TestApplyAutoLayoutIfBlank_OnlyFillsWhenAllBlank(t *testing.T) {
	// 全零 → 填上坐标。
	g := lineGraph("a", "b")
	applyAutoLayoutIfBlank(&g)
	require.Equal(t, layoutOriginY, g.Nodes[0].Y)
	require.Equal(t, layoutOriginY+layoutLayerGap, g.Nodes[1].Y)

	// 有一个节点带了坐标 → 一个都不动（用户手动摆过的图）。
	moved := Graph{
		Version: 1,
		Nodes:   []Node{nodeAt("a", "A"), nodeAt("b", "B")},
		Edges:   []Edge{edgeAt("e1", "a", "b")},
	}
	moved.Nodes[1].X, moved.Nodes[1].Y = 500, 700
	applyAutoLayoutIfBlank(&moved)
	require.Equal(t, float64(0), moved.Nodes[0].X)
	require.Equal(t, float64(0), moved.Nodes[0].Y)
	require.Equal(t, float64(500), moved.Nodes[1].X)
}

// segmentHitsNode 报告从 a 到 b 的直线段是否穿过节点 n 的方框（约 220×46）。
func segmentHitsNode(a, b, n layoutPoint) bool {
	const w, h = 220.0, 46.0
	ax, ay := a.X+w/2, a.Y+h
	bx, by := b.X+w/2, b.Y
	for k := 1; k < 40; k++ {
		f := float64(k) / 40
		px := ax + (bx-ax)*f
		py := ay + (by-ay)*f
		if px > n.X && px < n.X+w && py > n.Y && py < n.Y+h {
			return true
		}
	}
	return false
}
