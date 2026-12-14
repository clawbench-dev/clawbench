package selfimprove

import (
	"context"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/summarize"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeSummarizer answers every one-shot question with a canned edit operation.
// It implements the same unexported interface AskAboutContext looks for, which
// is the point: the test exercises the real apply path, not a bypass.
type fakeSummarizer struct {
	reply   string
	err     error
	context string
	// systemPrompt records the brief that was actually sent, so the "user
	// override reaches the model" tests can assert on it. AskAboutContext
	// passes it as the `stable` argument; recording it here is the only way to
	// observe it from a test.
	systemPrompt string
	calls        int
}

func (f *fakeSummarizer) Summarize(context.Context, string, string) (string, error) { return "", nil }

func (f *fakeSummarizer) DoAskPass(_ context.Context, systemPrompt, contextBlock, _ string, _ int) (string, error) {
	f.calls++
	f.context = contextBlock
	f.systemPrompt = systemPrompt
	if f.err != nil {
		return "", f.err
	}
	return f.reply, nil
}

func TestApplyAgreed_WritesAndSnapshots(t *testing.T) {
	useTempDataDir(t)
	// Seed a managed skill and an agreed suggestion.
	if _, err := CreateManagedSkill(ScopeProject, 4, "dev", "开发约定", "# 开发约定\n\n## 测试\n\n- 跑测试前先评估成本\n"); err != nil {
		t.Fatal(err)
	}
	sg := Suggestion{
		ID: "sg-apply", ProjectID: 4, Scope: ScopeProject, Skill: "dev",
		Section: "测试", Problem: "没写测试文件放哪", Desired: "单元测试文件放在代码旁边",
		Evidence: "12/13 对话", Confidence: ConfidenceFact, Status: StatusAgreed,
		CreatedAt: time.Now(),
	}
	require.NoError(t, SaveSuggestion(sg))

	// Inject a fake model that returns one insert_after operation.
	withFakeSummarizer(t, `{"action":"insert_after","anchor":"- 跑测试前先评估成本","content":"- 单元测试文件放在代码旁边"}`)

	applied, failed := ApplyAgreed(context.Background(), 4)
	require.Empty(t, failed)
	assert.Equal(t, 1, applied)

	_, content, err := ReadManagedSkill(ScopeProject, 4, "dev")
	require.NoError(t, err)
	assert.Contains(t, content, "- 跑测试前先评估成本\n- 单元测试文件放在代码旁边")

	got, ok, err := GetSuggestion("sg-apply")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, StatusApplied, got.Status)
	assert.NotEmpty(t, got.VersionID)

	versions, err := ListVersions(ScopeProject, 4, "dev")
	require.NoError(t, err)
	assert.NotEmpty(t, versions)
	assert.Equal(t, "apply", versions[0].Kind)
}

func TestApplyAgreed_FailureKeepsAgreed(t *testing.T) {
	useTempDataDir(t)
	_, err := CreateManagedSkill(ScopeProject, 4, "dev", "开发约定", "# 开发约定\n\n- 旧规则\n")
	require.NoError(t, err)
	require.NoError(t, SaveSuggestion(Suggestion{
		ID: "sg-bad", ProjectID: 4, Scope: ScopeProject, Skill: "dev",
		Section: "测试", Problem: "x", Desired: "y", Evidence: "z",
		Status: StatusAgreed, CreatedAt: time.Now(),
	}))

	// The anchor does not exist -> the write must fail, the record must stay
	// agreed with a visible error, and the file must be untouched.
	withFakeSummarizer(t, `{"action":"insert_after","anchor":"不存在的锚点","content":"- 新规则"}`)
	applied, failed := ApplyAgreed(context.Background(), 4)
	assert.Equal(t, 0, applied)
	require.Len(t, failed, 1)

	got, ok, err := GetSuggestion("sg-bad")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, StatusAgreed, got.Status)
	assert.NotEmpty(t, got.Error)

	_, content, err := ReadManagedSkill(ScopeProject, 4, "dev")
	require.NoError(t, err)
	assert.NotContains(t, content, "- 新规则")
}

func withFakeSummarizer(t *testing.T, reply string) {
	t.Helper()
	old := summarizerFactory
	summarizerFactory = func() (summarize.Summarizer, string) {
		return &fakeSummarizer{reply: reply}, "fake-model"
	}
	t.Cleanup(func() { summarizerFactory = old })
}

// The fake must also satisfy what AskAboutContext needs; the compile-time check
// lives here so a signature drift is caught by `go test`, not at runtime.
var _ interface {
	DoAskPass(context.Context, string, string, string, int) (string, error)
} = (*fakeSummarizer)(nil)

func TestProduceSkillContent_NewSkillGatingAndEdit(t *testing.T) {
	useTempDataDir(t)
	origCfg := model.ConfigInstance.SelfImprove
	t.Cleanup(func() { model.ConfigInstance.SelfImprove = origCfg })
	model.ConfigInstance.SelfImprove.AllowCreateSkill = false

	sg := Suggestion{Scope: ScopeProject, ProjectID: 1, Skill: "new-skill", Section: "A", Desired: "do x", NewSkill: true, NewSkillDescription: "desc"}
	// Creating is refused unless the setting allows it.
	_, _, err := produceSkillContent(context.Background(), nil, model.ConfigInstance.SelfImprove, sg, "", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "不允许新建技能")

	// Allowed: the new file is created and returned.
	model.ConfigInstance.SelfImprove.AllowCreateSkill = true
	path, content, err := produceSkillContent(context.Background(), nil, model.ConfigInstance.SelfImprove, sg, "", "")
	require.NoError(t, err)
	assert.NotEmpty(t, path)
	assert.Contains(t, content, "## A")
	assert.Contains(t, content, "- do x")

	// An edit with no model is refused.
	sg.NewSkill = false
	_, _, err = produceSkillContent(context.Background(), nil, model.ConfigInstance.SelfImprove, sg, path, content)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "没有可用的模型")

	// An edit that the model says is already applied fails loudly.
	f := &fakeSummarizer{reply: `{"action":"insert_after","anchor":"## A","content":"  "}`}
	_, _, err = produceSkillContent(context.Background(), f, model.ConfigInstance.SelfImprove, sg, path, content)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "未做改动")
}

// TestWriterSystemPromptOf_UserOverride: the skill-writing brief honors the
// self_improve.write_prompt override, but the built-in text is KEPT after it.
// The edit-op JSON contract is what makes the reply parseable and safe to
// apply; overriding the reasoning must not be able to break that.
//
// The analysis brief is a separate field: an analyze_prompt must NOT leak into
// the writing call, and vice versa.
func TestWriterSystemPromptOf_UserOverride(t *testing.T) {
	builtIn := writerSystemPromptOf(model.SelfImproveConfig{})
	assert.Equal(t, writerSystemPrompt, builtIn)

	custom := writerSystemPromptOf(model.SelfImproveConfig{WritePrompt: "改技能时少动别的段落。"})
	assert.Contains(t, custom, "改技能时少动别的段落。")
	assert.Contains(t, custom, `{"action":"insert_after"`, "the op contract stays")
	assert.Contains(t, custom, "anchor 必须逐字出现在当前文件中")

	blank := writerSystemPromptOf(model.SelfImproveConfig{WritePrompt: " \n "})
	assert.Equal(t, writerSystemPrompt, blank, "whitespace-only is not an override")

	// Set on the OTHER field only: the writing brief must stay untouched.
	other := writerSystemPromptOf(model.SelfImproveConfig{AnalyzePrompt: "只在读对话时说的话。"})
	assert.Equal(t, writerSystemPrompt, other, "analyze_prompt does not reach the writing call")
}
