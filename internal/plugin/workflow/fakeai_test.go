package workflow

import (
	"context"
	"sync"
	"testing"

	"clawbench/internal/ai"
	"clawbench/internal/model"
)

// fakeAIBackend 是本包运行类用例的假专家后端：不碰任何 CLI，回一句固定文本。
//
// 以前这些用例靠「全脚本节点图」跑通真实执行链路（不依赖 AI）；脚本节点
// 删掉后改用专家节点 + 这个进程内假后端，链路照样走真 RunTurn。
type fakeAIBackend struct{}

func (b *fakeAIBackend) Name() string { return fakeAIBackendName }

// fakeAIReply 是假后端的固定回复：正文 + 一张 handoff 交接卡（新引擎要求每个
// 节点交出交接卡才算做完这一步）。
const fakeAIReply = "ok\n\n```cb-card\n{\"card\":\"handoff\",\"data\":{\"handoff\":\"ok\"}}\n```"

func (b *fakeAIBackend) ExecuteStream(_ context.Context, _ ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: "content", Content: fakeAIReply}
	ch <- ai.StreamEvent{Type: "done"}
	close(ch)
	return ch, nil
}

const fakeAIBackendName = "wf-test-backend"

var registerFakeAIBackend = sync.OnceFunc(func() {
	ai.RegisterBackend(fakeAIBackendName, func() ai.AIBackend { return &fakeAIBackend{} })
})

// useFakeAgents 装上假后端与它的专家（node() 默认用 "claude" 这个 id）。
func useFakeAgents(t *testing.T) {
	t.Helper()
	registerFakeAIBackend()
	withTestAgents(t,
		&model.Agent{ID: "claude", Name: "假专家", Backend: fakeAIBackendName},
		&model.Agent{ID: "ag", Name: "假专家二", Backend: fakeAIBackendName},
		&model.Agent{ID: "ag-auto", Name: "自动审批", Backend: fakeAIBackendName, AutoApprove: true},
	)
}

// noHandoffBackend 是「永远不写交接卡」的假后端：用来验证无人值守下的催卡循环。
type noHandoffBackend struct{}

func (b *noHandoffBackend) Name() string { return noHandoffBackendName }

func (b *noHandoffBackend) ExecuteStream(_ context.Context, _ ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: "content", Content: "我还没聊完，先不给交接卡。"}
	ch <- ai.StreamEvent{Type: "done"}
	close(ch)
	return ch, nil
}

const noHandoffBackendName = "wf-no-handoff-backend"

var registerNoHandoffBackend = sync.OnceFunc(func() {
	ai.RegisterBackend(noHandoffBackendName, func() ai.AIBackend { return &noHandoffBackend{} })
})
