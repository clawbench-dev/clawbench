package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 生成的 SKILL.md 必须能被技能扫描读出来：name 等于目录名、description 非空，
// 章节文件与索引里的链接一一对应。
func TestGenerate_ProducesScannableSkill(t *testing.T) {
	src := t.TempDir()
	out := filepath.Join(t.TempDir(), "clawbench-user-guide")

	write := func(dir, name, body string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	write(src, "README.md", "# 手册\n\n- [对话](chat.md)\n")
	write(src, "chat.md", "# 对话\n")
	write(src, "git.md", "# Git\n")
	write(src, "notes.txt", "不是 markdown，不拷")

	n, err := generate(src, out)
	require.NoError(t, err)
	assert.Equal(t, 2, n, "README 是索引，不算章节")

	skill, err := os.ReadFile(filepath.Join(out, "SKILL.md"))
	require.NoError(t, err)
	text := string(skill)
	assert.True(t, strings.HasPrefix(text, "---\n"), "必须有 YAML 头")
	assert.Contains(t, text, "name: "+manualSkillName)
	assert.Contains(t, text, "description: ")
	assert.Contains(t, text, "# 手册", "正文来自 README.md")
	assert.Contains(t, text, "chat.md", "索引里的链接原样保留")

	for _, name := range []string{"chat.md", "git.md"} {
		_, statErr := os.Stat(filepath.Join(out, name))
		assert.NoError(t, statErr, "%s 必须一起带上（索引里的链接指向它）", name)
	}
	_, txtErr := os.Stat(filepath.Join(out, "notes.txt"))
	assert.True(t, os.IsNotExist(txtErr), "非 markdown 不该进技能目录")
	_, readmeErr := os.Stat(filepath.Join(out, "README.md"))
	assert.True(t, os.IsNotExist(readmeErr), "README 已并入 SKILL.md，不再单独拷")
}

// 重新生成必须清掉上次的残留：改过名的章节不能留在技能目录里。
func TestGenerate_ReplacesStaleFiles(t *testing.T) {
	src := t.TempDir()
	out := filepath.Join(t.TempDir(), "clawbench-user-guide")

	require.NoError(t, os.WriteFile(filepath.Join(src, "README.md"), []byte("# 手册\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(src, "chat.md"), []byte("# 对话\n"), 0o644))
	_, err := generate(src, out)
	require.NoError(t, err)

	// 模拟上一轮留下的过期章节。
	require.NoError(t, os.WriteFile(filepath.Join(out, "stale.md"), []byte("# 旧的\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(src, "chat.md"), []byte("# 对话（改过）\n"), 0o644))

	_, err = generate(src, out)
	require.NoError(t, err)

	_, staleErr := os.Stat(filepath.Join(out, "stale.md"))
	assert.True(t, os.IsNotExist(staleErr), "旧文件必须被清掉")
	body, readErr := os.ReadFile(filepath.Join(out, "chat.md"))
	require.NoError(t, readErr)
	assert.Contains(t, string(body), "改过")
}

// 没有 README.md 时直接报错：SKILL.md 的正文就是它，缺了生成不出东西。
func TestGenerate_RequiresIndex(t *testing.T) {
	src := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(src, "chat.md"), []byte("# 对话\n"), 0o644))

	_, err := generate(src, filepath.Join(t.TempDir(), "out"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "README.md")
}
