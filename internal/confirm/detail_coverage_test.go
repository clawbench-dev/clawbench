package confirm

import (
	"net/http"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// describeStartChat 的退化分支：读不到请求体、请求体不是 JSON 时都返回空串
// （弹窗退回「方法 + 路径」），绝不能把危险动作的描述变成报错。
func TestDescribeStartChat_DegradesOnBadBody(t *testing.T) {
	rule, ok := Match(http.MethodPost, "/api/ai/sessions")
	require.True(t, ok)

	empty, err := http.NewRequest(http.MethodPost, "/api/ai/sessions", http.NoBody)
	require.NoError(t, err)
	assert.Empty(t, Describe(rule, empty), "空请求体 → 空说明")

	bad, err := http.NewRequest(http.MethodPost, "/api/ai/sessions", failingReader{})
	require.NoError(t, err)
	assert.Empty(t, Describe(rule, bad), "读不出请求体 → 空说明")

	invalid := jsonReq(http.MethodPost, "/api/ai/sessions", "{bad")
	assert.Empty(t, Describe(rule, invalid), "不是 JSON → 空说明")
}

// 指定的专家查得到名字时用专家名，查不到退回 id。
func TestDescribeStartChat_UsesAgentName(t *testing.T) {
	origMap, origList := model.Agents, model.AgentList
	t.Cleanup(func() { model.ReplaceAgents(origMap, origList) })
	model.ReplaceAgents(map[string]*model.Agent{
		"a1": {ID: "a1", Name: "写手"},
	}, []*model.Agent{{ID: "a1", Name: "写手"}})

	rule, ok := Match(http.MethodPost, "/api/ai/sessions")
	require.True(t, ok)
	desc := Describe(rule, jsonReq(http.MethodPost, "/api/ai/sessions", `{"title":"周报","agentId":"a1"}`))
	assert.Contains(t, desc, "会话「周报」")
	assert.Contains(t, desc, "专家「写手」", "查得到专家名时显示名字")

	desc = Describe(rule, jsonReq(http.MethodPost, "/api/ai/sessions", `{"title":"周报","agentId":"missing"}`))
	assert.Contains(t, desc, "专家「missing」", "查不到时退回 id")
}

// describeWorkflowRun：路径不是 .../run 时返回空串（不猜一个说明出来）；
// SetWorkflowNameLookup 传 nil 不覆盖已有注入。
func TestDescribeWorkflowRun_PathShapesAndLookupGuard(t *testing.T) {
	orig := workflowNameLookup
	t.Cleanup(func() { workflowNameLookup = orig })

	// 路径不是 /run：不产生说明。
	r, err := http.NewRequest(http.MethodPost, "/api/workflows/wf1", http.NoBody)
	require.NoError(t, err)
	assert.Empty(t, describeWorkflowRun(r))
	r, err = http.NewRequest(http.MethodPost, "/api/workflows//run", http.NoBody)
	require.NoError(t, err)
	assert.Empty(t, describeWorkflowRun(r), "id 为空也不产生说明")

	// SetWorkflowNameLookup(nil) 是空操作。
	workflowNameLookup = nil
	SetWorkflowNameLookup(nil)
	assert.Nil(t, workflowNameLookup)

	// 注入之后查不到名字时退回 id。
	SetWorkflowNameLookup(func(id string) (string, bool) { return "", false })
	r, err = http.NewRequest(http.MethodPost, "/api/workflows/wf2/run", http.NoBody)
	require.NoError(t, err)
	assert.Equal(t, "工作流 wf2", describeWorkflowRun(r))
}
