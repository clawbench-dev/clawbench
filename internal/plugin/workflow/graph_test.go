package workflow

import (
	"context"
	"testing"
	"time"

	"clawbench/internal/db"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// graph_test.go 是图语义纯函数的表驱动测试（规格第 16 节「Go 纯函数」）：
// 结构校验、边判定、就绪/汇聚/跳过、回边识别、回边区间。

func node(id string) Node {
	return Node{ID: id, Type: NodeTypeAgent, Name: id, AgentID: "claude", Prompt: "do " + id}
}

func edge(id, from, to string) Edge {
	return Edge{ID: id, From: from, To: to}
}

func lineGraph(ids ...string) Graph {
	g := Graph{Version: 1}
	for _, id := range ids {
		g.Nodes = append(g.Nodes, node(id))
	}
	for i := 0; i+1 < len(ids); i++ {
		g.Edges = append(g.Edges, edge("e"+ids[i], ids[i], ids[i+1]))
	}
	return g
}

func TestValidateGraph_TableDriven(t *testing.T) {
	tests := []struct {
		name  string
		g     Graph
		check func(t *testing.T, issues []Issue)
	}{
		{
			name: "线性图合法",
			g:    lineGraph("a", "b", "c"),
			check: func(t *testing.T, issues []Issue) {
				assert.Empty(t, issues)
			},
		},
		{
			name: "重复节点 id",
			g:    Graph{Version: 1, Nodes: []Node{node("a"), node("a")}},
			check: func(t *testing.T, issues []Issue) {
				require.NotEmpty(t, issues)
				assert.Contains(t, issues[0].Message, "节点 id 重复")
			},
		},
		{
			name: "重复边 id",
			g: func() Graph {
				g := lineGraph("a", "b", "c")
				g.Edges[1].ID = g.Edges[0].ID
				return g
			}(),
			check: func(t *testing.T, issues []Issue) {
				assert.NotEmpty(t, issues)
			},
		},
		{
			name: "悬空边的终点不存在",
			g: Graph{
				Version: 1,
				Nodes:   []Node{node("a")},
				Edges:   []Edge{edge("e1", "a", "missing")},
			},
			check: func(t *testing.T, issues []Issue) {
				require.NotEmpty(t, issues)
				assert.Contains(t, issues[0].Message, "终点不存在")
			},
		},
		{
			name: "没有入口节点（成环）",
			// 两条边都是 a↔b 互指：加第三条 a→a 也只是自环……真正的「没有入口」
			// 需要一个所有节点都有入边的图：a→b、b→c、c→a。
			g: Graph{
				Version: 1,
				Nodes:   []Node{node("a"), node("b"), node("c")},
				Edges:   []Edge{edge("e1", "a", "b"), edge("e2", "b", "c"), edge("e3", "c", "a")},
			},
			check: func(t *testing.T, issues []Issue) {
				assert.Contains(t, msgs(issues), "至少需要一个入口节点")
			},
		},
		{
			// 入口节点必须恰好一个：两个入口会同时就绪、并行开跑，没有唯一起点。
			name: "多个入口节点",
			g: Graph{
				Version: 1,
				Nodes:   []Node{node("a"), node("b"), node("c")},
				Edges:   []Edge{edge("e1", "b", "c")},
			},
			check: func(t *testing.T, issues []Issue) {
				require.NotEmpty(t, issues)
				assert.Contains(t, msgs(issues), "只能有一个入口节点")
				assert.Contains(t, msgs(issues), "a、b")
			},
		},
		{
			name: "节点不可达",
			g: func() Graph {
				// 一条与入口不相连的环：island1↔island2 互指，都有入边但走不到。
				g := Graph{Version: 1}
				g.Nodes = append(g.Nodes, node("a"), node("island1"), node("island2"))
				g.Edges = append(g.Edges, edge("e_i", "island1", "island2"), edge("e_j", "island2", "island1"))
				return g
			}(),
			check: func(t *testing.T, issues []Issue) {
				require.NotEmpty(t, issues)
				assert.Contains(t, msgs(issues), "不可达")
			},
		},
		{
			name: "同源多条 default",
			g: func() Graph {
				g := lineGraph("a", "b", "c")
				g.Edges[0] = Edge{ID: "e1", From: "a", To: "b", Default: true}
				g.Edges = append(g.Edges, Edge{ID: "e3", From: "a", To: "c", Default: true})
				return g
			}(),
			check: func(t *testing.T, issues []Issue) {
				assert.Contains(t, msgs(issues), "最多一条默认边")
			},
		},
		{
			// 配置缺失不拦保存：模板先建节点、用户再逐个配。运行前的
			// checkGraphConfig 才报「未选智能体」（见 TestCheckGraphConfig）。
			name: "agent 节点缺智能体（保存允许）",
			g:    Graph{Version: 1, Nodes: []Node{{ID: "a", Type: NodeTypeAgent, Name: "a", Prompt: "x"}}},
			check: func(t *testing.T, issues []Issue) {
				assert.Empty(t, issues)
			},
		},
		{
			name: "maxLoops 越界",
			g: func() Graph {
				g := lineGraph("a", "b")
				g.Edges[0].MaxLoops = 21
				return g
			}(),
			check: func(t *testing.T, issues []Issue) {
				assert.Contains(t, msgs(issues), "循环上限")
			},
		},
		{
			name: "节点超上限",
			g: func() Graph {
				g := Graph{Version: 1}
				for i := range MaxNodesPerGraph + 1 {
					g.Nodes = append(g.Nodes, node(string(rune('A'+i%26))+string(rune('a'+i/26))))
				}
				// 只校验数量：没有边时其余节点不可达也会报，故只看是否含上限那条
				return g
			}(),
			check: func(t *testing.T, issues []Issue) {
				assert.Contains(t, msgs(issues), "节点数超过上限")
			},
		},
		{
			name: "两条回边部分重叠",
			g: func() Graph {
				// 两个环共享 b→c→d 这一段，但各有各的返回边：
				//   s→a→b→c→d→a   （回边 d→a，环 a→b→c→d→a）
				//   s→a→b→c→d→e→b （回边 e→b，环 b→c→d→e→b）
				// 覆盖集合是「回边圈住的最小环」：d→a 圈 {a,b,c,d}，e→b 圈
				// {b,c,d,e}。有交集但互不包含 ⇒ 交叉。
				g := Graph{Version: 1}
				for _, id := range []string{"s", "a", "b", "c", "d", "e"} {
					g.Nodes = append(g.Nodes, node(id))
				}
				g.Edges = []Edge{
					edge("st", "s", "a"),
					edge("e1", "a", "b"),
					edge("e2", "b", "c"),
					edge("e3", "c", "d"),
					edge("e4", "d", "a"), // 回边：环 a→b→c→d→a
					edge("e5", "d", "e"),
					edge("e6", "e", "b"), // 回边：环 b→c→d→e→b
				}
				return g
			}(),
			check: func(t *testing.T, issues []Issue) {
				assert.Contains(t, msgs(issues), "部分重叠")
			},
		},
		{
			name: "两条回边包含关系合法",
			g: func() Graph {
				g := Graph{Version: 1}
				for _, id := range []string{"s", "a", "b", "c", "d"} {
					g.Nodes = append(g.Nodes, node(id))
				}
				g.Edges = []Edge{
					edge("st", "s", "a"), // 入口边
					edge("e1", "a", "b"),
					edge("e2", "b", "c"),
					edge("e3", "c", "d"),
					edge("e4", "d", "a"), // 外环区间 {a,b,c,d}
					edge("e5", "c", "b"), // 内环区间 {b,c}，被外环包含
				}
				return g
			}(),
			check: func(t *testing.T, issues []Issue) {
				assert.Empty(t, issues)
			},
		},
		{
			name: "同一对节点之间同方向重复连线",
			g: func() Graph {
				g := lineGraph("a", "b", "c")
				g.Edges = append(g.Edges, edge("e_dup", "a", "b"))
				return g
			}(),
			check: func(t *testing.T, issues []Issue) {
				require.NotEmpty(t, issues)
				assert.Contains(t, issues[0].Message, "只能有一条同方向的线")
				assert.Equal(t, "e_dup", issues[0].EdgeID)
			},
		},
		{
			name: "来回两条边不算重复",
			g: func() Graph {
				g := lineGraph("s", "a", "b")
				g.Edges = append(g.Edges, edge("e_back", "b", "a"))
				return g
			}(),
			check: func(t *testing.T, issues []Issue) {
				assert.Empty(t, issues)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			issues := validateGraph(tt.g.normalized())
			tt.check(t, issues)
		})
	}
}

func TestCheckGraphConfig(t *testing.T) {
	g := Graph{Version: 1, Nodes: []Node{
		{ID: "a", Type: NodeTypeAgent, Name: "a", Prompt: "x"},
		{ID: "b", Type: NodeTypeAgent, Name: "b", AgentID: "claude", Prompt: "  "},
	}}
	issues := checkGraphConfig(g.normalized())
	// 报错要带节点名：会话选择器里起运行失败时，用户只看到这一句。
	assert.Contains(t, msgs(issues), "节点「a」还没有选择专家")
	assert.Contains(t, msgs(issues), "节点「b」的提示词是空的")

	// 老图里已删除的节点类型（script）：运行前就报出来，别跑到执行时才失败。
	old := Graph{Version: 1, Nodes: []Node{{ID: "s", Type: NodeType("script"), Name: "存"}}}
	assert.Contains(t, msgs(checkGraphConfig(old.normalized())), "未知的节点类型")
}

func msgs(issues []Issue) string {
	out := ""
	for _, i := range issues {
		out += i.Message + "\n"
	}
	return out
}

func TestParseGraph_RejectsUnknownFields(t *testing.T) {
	_, err := parseGraph([]byte(`{"version":1,"nodes":[{"id":"a","type":"agent","agentID":"typo"}],"edges":[]}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown field")

	// 边上的拼写错误（把 label 拼错）也必须被拒绝——与 Go 字段名大小写无关。
	misspelled := `{"version":1,"nodes":[{"id":"a","type":"agent"}],"edges":[{"id":"e1","from":"a","to":"a","` + "lab" + "le" + `":"x"}]}`
	_, err = parseGraph([]byte(misspelled))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown field")

	_, err = parseGraph([]byte(`{"version":1,"nodes":[{"id":"a","type":"agent"}],"edges":[],"extra":1}`))
	require.Error(t, err)
}

func TestParseGraph_AppliesDefaults(t *testing.T) {
	g, err := parseGraph([]byte(`{"version":1,"nodes":[{"id":"a","type":"agent","agentId":"claude","prompt":"x"}],"edges":[{"id":"e1","from":"a","to":"a"}]}`))
	require.NoError(t, err)
	// 节点超时与边循环上限不补默认值：0 = 跟随流程默认（effectiveTimeoutSec /
	// effectiveMaxLoops 运行时才按流程默认 → 1800 / 3 算）。
	assert.Equal(t, 0, g.Nodes[0].TimeoutSec)
	assert.Equal(t, ConditionNone, g.Edges[0].Condition.Type)
	assert.Equal(t, 0, g.Edges[0].MaxLoops)
	assert.Equal(t, DefaultTimeoutSec, g.effectiveTimeoutSec(g.Nodes[0]))
	assert.Equal(t, DefaultMaxLoops, g.effectiveMaxLoops(g.Edges[0]))
}

// 流程级默认值：节点 / 边没填时用它；填了用自己的。
func TestGraph_EffectiveFlowDefaults(t *testing.T) {
	g := Graph{DefaultTimeoutSec: 900, DefaultMaxLoops: 7}
	n := Node{ID: "a", Type: NodeTypeAgent, Name: "a"}
	e := Edge{ID: "e1", From: "a", To: "a"}
	assert.Equal(t, 900, g.effectiveTimeoutSec(n), "节点没填用流程默认")
	assert.Equal(t, 7, g.effectiveMaxLoops(e), "边没填用流程默认")
	n.TimeoutSec = 300
	e.MaxLoops = 2
	assert.Equal(t, 300, g.effectiveTimeoutSec(n), "节点填了用节点的")
	assert.Equal(t, 2, g.effectiveMaxLoops(e), "边填了用边的")
}

// 流程级配置要能随图 JSON 存下来（parseGraph 严格解码不拒这四个键），
// 也要校验取值范围。
func TestParseGraph_FlowSettings(t *testing.T) {
	raw := `{"version":1,"nodes":[{"id":"a","type":"agent","agentId":"claude","prompt":"x"}],"edges":[],` +
		`"autoApprove":true,"runTimeoutMin":240,"concurrency":5,"defaultTimeoutSec":900,"defaultMaxLoops":7}`
	g, err := parseGraph([]byte(raw))
	require.NoError(t, err)
	assert.True(t, g.AutoApprove)
	assert.Equal(t, 240, g.RunTimeoutMin)
	assert.Equal(t, 5, g.Concurrency)
	assert.Equal(t, 900, g.DefaultTimeoutSec)
	assert.Equal(t, 7, g.DefaultMaxLoops)
	// normalized 往返不丢这四个字段。
	rt := g.normalized()
	assert.Equal(t, g, rt)

	bad := Graph{
		Version: 1, Nodes: []Node{node("a")}, Edges: []Edge{},
		RunTimeoutMin: 1, Concurrency: 99, DefaultTimeoutSec: 10, DefaultMaxLoops: 50,
	}
	msgs := ""
	for _, is := range validateGraphLimits(bad) {
		msgs += is.Message + "|"
	}
	assert.Contains(t, msgs, "单次运行总时长")
	assert.Contains(t, msgs, "同时执行的步骤数")
	assert.Contains(t, msgs, "默认单步超时")
	assert.Contains(t, msgs, "默认循环上限")
	assert.Empty(t, validateGraphLimits(Graph{Version: 1, Nodes: []Node{node("a")}}), "全 0 = 跟随全局，合法")
}

// 流程级并发上限要盖过全局设置（留空时才用全局）。
func TestEffectiveConcurrency(t *testing.T) {
	restore := SetSettingsForTest(Settings{Concurrency: 3})
	defer restore()
	assert.Equal(t, 3, effectiveConcurrency(Graph{}))
	assert.Equal(t, 5, effectiveConcurrency(Graph{Concurrency: 5}))
}

// 流程级运行总时长上限要盖过全局设置。
func TestRunTimedOut_FlowRunTimeout(t *testing.T) {
	now := fixedClock(t)
	restore := SetSettingsForTest(Settings{Concurrency: 1, RunTimeout: 2 * time.Hour})
	defer restore()
	state := &RunState{}
	state.ensure()
	state.ActiveStartedAt = now.Format(time.RFC3339)
	state.ActiveSec = 30 * 60 // 已跑 30 分钟
	assert.False(t, runTimedOut(state, *now, &Graph{}), "全局 2 小时：没超")
	assert.True(t, runTimedOut(state, *now, &Graph{RunTimeoutMin: 20}), "流程级 20 分钟：超了")
	assert.False(t, runTimedOut(state, *now, &Graph{RunTimeoutMin: 60}), "流程级 60 分钟：没超")
}

// 流程级默认循环上限：回边没填 maxLoops 时按流程默认算。
func TestEngine_FlowDefaultMaxLoops(t *testing.T) {
	useFixtureDB(t)
	run := &Run{ID: "r1", WorkflowID: "wf", Snapshot: Graph{
		Version: 1, DefaultMaxLoops: 2,
		Nodes: []Node{node("s"), node("a"), node("b")},
		Edges: []Edge{edge("es", "s", "a"), edge("e1", "a", "b"), {ID: "e_back", From: "b", To: "a"}},
	}, Status: RunRunning}
	require.NoError(t, insertRun(run))
	e := newFakeEngine(t, run, &fakeExec{results: map[string]nodeOutcome{
		"a": handoffOutcome("a"), "b": handoffOutcome("b"),
	}})
	res := e.drive(context.Background(), run)
	require.Equal(t, RunPaused, res.status)
	require.Equal(t, withDetail(reasonLoopLimit, "e_back"), res.errMsg)
	// 回边没填 maxLoops 时按流程默认 2 次算：第 3 次走它才超限。
	require.Equal(t, 3, run.State.EdgeCounts["e_back"])
}

// ---------------------------------------------------------------------------
// 边判定
// ---------------------------------------------------------------------------

func TestEvaluateEdges_TableDriven(t *testing.T) {
	// 源 a 有三条出边：无条件→b、条件 x→d、默认→b。
	build := func(edges []Edge) *graphIndex {
		g := Graph{Version: 1, Nodes: []Node{node("a"), node("b"), node("c"), node("d")}}
		g.Edges = edges
		return newNodeIndex(g.normalized())
	}
	idx := build([]Edge{
		{ID: "ok", From: "a", To: "b"},
		{ID: "fail", From: "a", To: "c"},
		{ID: "routeX", From: "a", To: "d", Condition: Condition{Type: ConditionPrompt, Prompt: "选 x"}},
		{ID: "def", From: "a", To: "b", Default: true},
	})

	tests := []struct {
		name string
		sig  edgeSignal
		want []string
		gerr bool
	}{
		{name: "无条件边走", sig: edgeSignal{}, want: []string{"ok", "fail"}},
		{name: "命中 routeX 边一起走", sig: edgeSignal{routes: []string{"routeX"}}, want: []string{"ok", "fail", "routeX"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, gerr := evaluateEdges(idx, "a", tt.sig)
			require.Nil(t, gerr)
			var ids []string
			for _, e := range got {
				ids = append(ids, e.ID)
			}
			assert.ElementsMatch(t, tt.want, ids)
		})
	}
}

// 老图里的 when 字段已删除：严格解码遇到残留的 when 必须报错（说明迁移没跑）。
func TestParseGraph_RejectsLegacyWhenKey(t *testing.T) {
	_, err := parseGraph([]byte(`{"version":1,"nodes":[{"id":"a","type":"agent"}],"edges":[{"id":"e1","from":"a","to":"a","when":"failure"}]}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown field")

	// 老节点键（maxRetries / retryDelaySec / script / clarify）同样不再放行。
	_, err = parseGraph([]byte(`{"version":1,"nodes":[{"id":"a","type":"agent","maxRetries":2}],"edges":[]}`))
	require.Error(t, err)
	_, err = parseGraph([]byte(`{"version":1,"nodes":[{"id":"a","type":"agent","clarify":true}],"edges":[]}`))
	require.Error(t, err)
}

// 启动迁移（internal/db/workflow_graph_cleanup_migrate.go 的 CleanupWorkflowGraphJSON，
// 键清单见那里的 retiredWorkflowNodeKeys / 边的 when）洗过的老图必须能通过严格解码：
// 正向证明「迁移漏键 → 工作流列表 500」这条风险被堵住。两处的键清单要保持一致。
func TestParseGraph_AcceptsCleanedLegacyGraph(t *testing.T) {
	legacy := `{"version":1,"nodes":[
		{"id":"n1","type":"agent","name":"起草","x":1,"y":2,"agentId":"claude","prompt":"写",
		 "scriptLanguage":"python","script":"x=1","clarify":true,"confirm":true,"confirmBeforeNext":true,
		 "maxRetries":3,"retryDelaySec":5,"timeoutSec":60},
		{"id":"n2","type":"agent","name":"定稿","x":1,"y":4,"agentId":"claude","prompt":"改"}
	],"edges":[
		{"id":"e1","from":"n1","to":"n2","when":"failure","condition":{"type":"none"},"label":"改"},
		{"id":"e2","from":"n1","to":"n2","when":"always","condition":{"type":"none"},"default":true}
	]}`

	// 迁移前：严格解码拒绝。
	_, err := parseGraph([]byte(legacy))
	require.Error(t, err)

	cleaned, changed := db.CleanupWorkflowGraphJSON([]byte(legacy))
	require.True(t, changed)
	require.NotNil(t, cleaned)

	g, err := parseGraph(cleaned)
	require.NoError(t, err, "迁移洗过的图必须能严格解码")
	require.Len(t, g.Nodes, 2)
	assert.Equal(t, "写", g.Nodes[0].Prompt)
	assert.Equal(t, 60, g.Nodes[0].TimeoutSec)
	assert.Equal(t, "改", g.Nodes[1].Prompt)
	require.Len(t, g.Edges, 2)
	assert.Equal(t, "改", g.Edges[0].Label)
	assert.True(t, g.Edges[1].Default)
}

// 有带条件提示词的出边却没有默认边的节点：检查里给一条「只是提醒」的 hint，
// 不进 validateGraph（保存不拦）。
func TestGraphHints_PromptEdgesWithoutDefault(t *testing.T) {
	g := Graph{Version: 1, Nodes: []Node{node("a"), node("b"), node("c")}}
	g.Edges = []Edge{
		{ID: "e1", From: "a", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "通过时"}},
		{ID: "e2", From: "a", To: "c", Condition: Condition{Type: ConditionPrompt, Prompt: "不通过时"}},
	}
	g = g.normalized()
	require.Empty(t, validateGraph(g), "只是提醒，保存不拦")
	hints := graphHints(g)
	require.Len(t, hints, 1)
	assert.Equal(t, IssueKindHint, hints[0].Kind)
	assert.Equal(t, "a", hints[0].NodeID)
	assert.Contains(t, hints[0].Message, "没有默认边")

	// 有默认边时不提醒。
	g.Edges[1].Default = true
	require.Empty(t, graphHints(g.normalized()))
}

func TestEvaluateEdges_DefaultOnlyWhenNothingElse(t *testing.T) {
	g := Graph{Version: 1, Nodes: []Node{node("a"), node("b")}}
	g.Edges = []Edge{
		{ID: "x", From: "a", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "选 x"}},
		{ID: "d", From: "a", To: "b", Default: true},
	}
	idx := newNodeIndex(g.normalized())

	got, _ := evaluateEdges(idx, "a", edgeSignal{})
	require.Len(t, got, 1)
	assert.Equal(t, "d", got[0].ID, "no route hit -> default only")

	got, _ = evaluateEdges(idx, "a", edgeSignal{routes: []string{"x"}})
	require.Len(t, got, 1)
	assert.Equal(t, "x", got[0].ID, "route hit -> default not taken")
}

func TestEvaluateEdges_NoMatchFailsSourceWithRoutes(t *testing.T) {
	g := Graph{Version: 1, Nodes: []Node{node("a"), node("b")}}
	g.Edges = []Edge{
		{ID: "x", From: "a", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "选 small"}},
		{ID: "y", From: "a", To: "b", Condition: Condition{Type: ConditionPrompt, Prompt: "选 big"}},
	}
	idx := newNodeIndex(g.normalized())
	_, gerr := evaluateEdges(idx, "a", edgeSignal{routes: []string{"other"}})
	require.NotNil(t, gerr)
	assert.Contains(t, gerr.Msg, "带条件提示词的出边：x, y")
	assert.Equal(t, "a", gerr.Issues[0].NodeID)
}

// ---------------------------------------------------------------------------
// 就绪 / 汇聚 / 跳过（规格 8.3 判定表）
// ---------------------------------------------------------------------------

func TestReadiness_TableDriven(t *testing.T) {
	// a → b ← c；d 是独立入口（不参与）。
	g := Graph{Version: 1, Nodes: []Node{node("a"), node("b"), node("c")}}
	g.Edges = []Edge{edge("ea", "a", "b"), edge("ec", "c", "b")}
	idx := newNodeIndex(g.normalized())

	tests := []struct {
		name      string
		view      map[string]nodeView
		verdicts  map[string]edgeVerdict
		wantReady bool
		wantSkip  bool
	}{
		{
			name:      "上游都没结束 → 不定",
			view:      map[string]nodeView{"a": {status: NodeRunning}, "c": {status: NodePending}},
			verdicts:  map[string]edgeVerdict{},
			wantReady: false, wantSkip: true, // 没有走了的入边 → skip（调用方结合 upstreamSettled 用）
		},
		{
			name:      "一条走了、另一条没走 → 就绪",
			view:      map[string]nodeView{"a": {status: NodeSucceeded}, "c": {status: NodeSucceeded}},
			verdicts:  map[string]edgeVerdict{"ea": {taken: true}, "ec": {taken: false}},
			wantReady: true,
		},
		{
			name:     "走了但有一个上游 skipped → skipped",
			view:     map[string]nodeView{"a": {status: NodeSucceeded}, "c": {status: NodeSkipped}},
			verdicts: map[string]edgeVerdict{"ea": {taken: true}},
			wantSkip: true,
		},
		{
			name:     "全部没走 → skipped",
			view:     map[string]nodeView{"a": {status: NodePaused}, "c": {status: NodeSucceeded}},
			verdicts: map[string]edgeVerdict{"ea": {taken: false}, "ec": {taken: false}},
			wantSkip: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := readinessOf(idx, "b", tt.view, tt.verdicts)
			assert.Equal(t, tt.wantReady, r.ready)
			assert.Equal(t, tt.wantSkip, r.skip)
		})
	}
}

func TestReadiness_EntryAlwaysReady(t *testing.T) {
	g := lineGraph("a", "b")
	idx := newNodeIndex(g.normalized())
	r := readinessOf(idx, "a", map[string]nodeView{}, nil)
	assert.True(t, r.ready)
	assert.Empty(t, idx.in["a"])
}

func TestBackEdgeDetection(t *testing.T) {
	// 无环链：没有一条边在环里。
	mid := lineGraph("a", "b", "c")
	idx := newNodeIndex(mid.normalized())
	for _, e := range mid.Edges {
		assert.False(t, idx.isBackEdge(&e), "无环图上的 %s→%s 不是环边", e.From, e.To)
		assert.False(t, idx.isCycleEdge(&e), "无环图上的 %s→%s 不在环里", e.From, e.To)
	}

	// a→b→c→a 的简单环：只有收口的那一条（c→a）是回边（DFS 回溯到的边）。
	// 三条边都在环里（isCycleEdge 为真）——那是就绪判定用的松口径。
	cycle := Graph{Version: 1, Nodes: mid.Nodes}
	cycle.Edges = []Edge{edge("e1", "a", "b"), edge("e2", "b", "c"), edge("e3", "c", "a")}
	idx2 := newNodeIndex(cycle.normalized())
	for _, e := range cycle.Edges {
		assert.True(t, idx2.isCycleEdge(&e), "环上的 %s→%s 在环里", e.From, e.To)
		if e.ID == "e3" {
			assert.True(t, idx2.isBackEdge(&e), "收口的那条 c→a 是回边")
		} else {
			assert.False(t, idx2.isBackEdge(&e), "环里的前行边 %s→%s 不是回边（否则它的 MaxLoops 会抢先撞上限）", e.From, e.To)
		}
	}

	// 二元互指 a⇄b：后走到的 b→a 是回边，a→b 不是。
	duo := Graph{Version: 1, Nodes: []Node{node("a"), node("b")}}
	duo.Edges = []Edge{edge("e1", "a", "b"), edge("e2", "b", "a")}
	idx3 := newNodeIndex(duo.normalized())
	assert.False(t, idx3.isBackEdge(&duo.Edges[0]), "a→b 是前行边")
	assert.True(t, idx3.isBackEdge(&duo.Edges[1]), "b→a 是回边")
}

func TestBackEdgeSelfLoop(t *testing.T) {
	g := Graph{Version: 1, Nodes: []Node{node("a")}, Edges: []Edge{edge("e1", "a", "a")}}
	idx := newNodeIndex(g.normalized())
	assert.True(t, idx.isBackEdge(&g.Edges[0]))
}

func TestSkipPropagation(t *testing.T) {
	// a → b → c。a 成功但边没走（no match）→ b skipped → c skipped。
	g := Graph{Version: 1, Nodes: []Node{node("a"), node("b"), node("c")}}
	g.Edges = []Edge{edge("e1", "a", "b"), edge("e2", "b", "c")}
	idx := newNodeIndex(g.normalized())

	view := map[string]nodeView{"a": {status: NodeSucceeded}, "b": {status: NodeSkipped}, "c": {status: NodePending}}
	r := readinessOf(idx, "c", view, map[string]edgeVerdict{"e2": {taken: false}})
	assert.True(t, r.skip)

	// 反向：b 成功且 e2 走了 → c 就绪。
	view["b"] = nodeView{status: NodeSucceeded}
	r = readinessOf(idx, "c", view, map[string]edgeVerdict{"e2": {taken: true}})
	assert.True(t, r.ready)
}

func TestReachableFrom(t *testing.T) {
	g := Graph{Version: 1, Nodes: []Node{node("a"), node("b"), node("c")}}
	g.Edges = []Edge{edge("e1", "a", "b")}
	idx := newNodeIndex(g.normalized())
	reach := idx.reachableFrom("a")
	assert.True(t, reach["a"])
	assert.True(t, reach["b"])
	assert.False(t, reach["c"])
}
