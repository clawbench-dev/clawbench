package selfimprove

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sampleSkill = `---
name: clawbench-dev
description: 开发约定
---

# ClawBench 开发约定

## 构建

- 前端产物必须叫 .clawbench-web/

## 测试

- 跑全量测试前先评估成本
`

func TestApplyEditOp_InsertAfter(t *testing.T) {
	out, err := ApplyEditOp(sampleSkill, EditOp{
		Action:  "insert_after",
		Anchor:  "## 测试\n\n- 跑全量测试前先评估成本",
		Content: "- 单元测试文件放在代码旁边",
	})
	require.NoError(t, err)
	assert.Contains(t, out, "- 跑全量测试前先评估成本\n- 单元测试文件放在代码旁边")
	// Everything else is byte-identical.
	assert.True(t, strings.HasPrefix(out, strings.Split(sampleSkill, "## 测试")[0]))
}

func TestApplyEditOp_Replace(t *testing.T) {
	out, err := ApplyEditOp(sampleSkill, EditOp{
		Action:  "replace",
		Anchor:  "- 跑全量测试前先评估成本",
		Content: "- 跑全量测试前先评估成本，并避开并发 agent",
	})
	require.NoError(t, err)
	assert.Contains(t, out, "- 跑全量测试前先评估成本，并避开并发 agent")
	assert.NotContains(t, out, "- 跑全量测试前先评估成本\n")
}

func TestApplyEditOp_Append(t *testing.T) {
	out, err := ApplyEditOp(sampleSkill, EditOp{Action: "append", Content: "## 发布\n\n- 先跑 pre-push"})
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(out, "## 发布\n\n- 先跑 pre-push\n"))
}

func TestApplyEditOp_RejectsUnsafeEdits(t *testing.T) {
	cases := []struct {
		name string
		op   EditOp
	}{
		{"anchor missing", EditOp{Action: "insert_after", Anchor: "不存在的行", Content: "x"}},
		{"anchor ambiguous", EditOp{Action: "replace", Anchor: "- 跑全量测试前先评估成本", Content: "x"}},
		{"empty content", EditOp{Action: "append", Content: "  \n"}},
		{"unknown action", EditOp{Action: "rewrite", Content: "x"}},
	}
	// Make the ambiguous case real: the same line twice.
	dup := sampleSkill + "\n- 跑全量测试前先评估成本\n"
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := sampleSkill
			if tc.name == "anchor ambiguous" {
				in = dup
			}
			_, err := ApplyEditOp(in, tc.op)
			assert.Error(t, err)
		})
	}
}

func TestApplyEditOp_NoChangeIsAnError(t *testing.T) {
	_, err := ApplyEditOp(sampleSkill, EditOp{
		Action:  "replace",
		Anchor:  "- 跑全量测试前先评估成本",
		Content: "- 跑全量测试前先评估成本",
	})
	assert.Error(t, err)
}

func TestDiffLines_Direction(t *testing.T) {
	prev := "a\nb\nc"
	cur := "a\nB\nc\nd"
	lines := DiffLines(prev, cur)

	var adds, dels, ctxs []string
	for _, l := range lines {
		switch l.Type {
		case "add":
			adds = append(adds, l.Text)
		case "del":
			dels = append(dels, l.Text)
		default:
			ctxs = append(ctxs, l.Text)
		}
	}
	assert.Equal(t, []string{"B", "d"}, adds)
	assert.Equal(t, []string{"b"}, dels)
	assert.Contains(t, ctxs, "a")
}

func TestManagedSkill_CreateReadAndTraversal(t *testing.T) {
	useTempDataDir(t)

	if _, err := CreateManagedSkill(ScopeProject, 7, "dev-conventions", "开发约定", "## 测试\n\n- 放代码旁边"); err != nil {
		t.Fatalf("create: %v", err)
	}
	path, content, err := ReadManagedSkill(ScopeProject, 7, "dev-conventions")
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(path, "self-improve/skills/p7/dev-conventions/SKILL.md"))
	assert.Contains(t, content, "description: 开发约定")

	skills, err := ListManagedSkills(7)
	require.NoError(t, err)
	require.Len(t, skills, 1)
	assert.Equal(t, "dev-conventions", skills[0].Name)
	assert.Equal(t, ScopeProject, skills[0].Scope)

	// A different project must not see it.
	other, err := ListManagedSkills(8)
	require.NoError(t, err)
	assert.Empty(t, other)

	// Path traversal is refused before touching the filesystem.
	_, err = CreateManagedSkill(ScopeProject, 7, "../escape", "x", "y")
	assert.Error(t, err)
}
