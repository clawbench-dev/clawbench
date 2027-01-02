package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// skill_doc_test.go 钉住「工作流技能文档 ↔ 实现」不漂移。
//
// 出厂技能 internal/skill/shipped/workflow-authoring/SKILL.md 是 AI 用
// create_workflow 建流程时的唯一说明书：图字段、边语义、检查规则改了而它没跟上，
// AI 就会按旧口径建出跑不对的流程（真实事故：文档还写着「留一条无条件边兜底」，
// 而默认边早删了、无条件边是每次都走，建出来变成并行）。
//
// 这里只校验能从代码里机械读出来的事实（字段名、条件类型、变量、常量），
// 不管措辞——措辞要人读，改了自然有人审。字段表一变，这个测试就红。
func TestShippedSkillDocMatchesGraphModel(t *testing.T) {
	path := filepath.Join("..", "..", "skill", "shipped", "workflow-authoring", "SKILL.md")
	raw, err := os.ReadFile(path)
	require.NoError(t, err, "出厂技能 workflow-authoring 必须存在（AI 建流程的唯一说明书）")
	doc := string(raw)

	// 图里认的每一个字段都要在文档里出现：AI 只读文档，不会读 Go 结构体。
	for _, k := range append(append(append([]string{}, nodeKeys...), edgeKeys...), conditionKeys...) {
		assert.Contains(t, doc, k, "字段 %q 在图里认得，技能文档必须说明它", k)
	}
	// 两种条件类型与各自的语义。
	for _, v := range []string{string(ConditionNone), string(ConditionPrompt)} {
		assert.Contains(t, doc, v, "条件类型 %q 必须在文档里写明", v)
	}
	// 提示词变量。
	for _, v := range []string{"{{input}}", "{{prev}}", "{{step:", "{{now}}", "{{round}}", "{{trigger}}", "{{project.path}}"} {
		assert.Contains(t, doc, v, "变量 %s 必须在文档里写明", v)
	}
	// 数值边界（改了要同步文档）。
	for _, v := range []string{"60–7200", "1–20", "≤ 50", "≤ 100"} {
		assert.Contains(t, doc, v, "上限 %s 改了要同步技能文档", v)
	}
	// 已删的机制不许再被当成建议写进去。
	for _, banned := range []string{"留一条无条件边", "留一条无条件兜底边", "默认边兜底"} {
		assert.NotContains(t, doc, banned, "已删的默认边语义不能留在文档里（会教 AI 建出并行分支）")
	}
	// 无条件边「每次都走」这条语义必须在（本次事故的根）。
	assert.Contains(t, doc, "每次都走")
	assert.True(t, strings.Contains(doc, "条件边"), "分支写法必须说明每条出边都写成条件边")
}
