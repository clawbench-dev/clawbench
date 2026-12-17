package main

import (
	"os"
	"path/filepath"
	"runtime"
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

// 源目录不存在时必须报错而不是悄悄生成一个空技能。
func TestGenerate_MissingSourceDir(t *testing.T) {
	_, err := generate(filepath.Join(t.TempDir(), "nope"), filepath.Join(t.TempDir(), "out"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "读取手册目录")
}

// 目录里只有 README.md 时也能生成（0 个章节），SKILL.md 仍然带 frontmatter。
func TestGenerate_IndexOnly(t *testing.T) {
	src := t.TempDir()
	out := filepath.Join(t.TempDir(), "out")
	require.NoError(t, os.WriteFile(filepath.Join(src, "README.md"), []byte("# 手册\n"), 0o644))

	n, err := generate(src, out)
	require.NoError(t, err)
	assert.Equal(t, 0, n)
	body, err := os.ReadFile(filepath.Join(out, "SKILL.md"))
	require.NoError(t, err)
	text := string(body)
	assert.Contains(t, text, "name: "+manualSkillName)
	assert.Contains(t, text, manualSkillDescription, "frontmatter 里的描述必须完整写入")
	assert.Contains(t, text, manualSkillTail, "尾部说明必须补上")
}

// README.md 是个目录（读不出来）时必须报错，而不是生成一个没有正文的技能。
func TestGenerate_IndexUnreadable(t *testing.T) {
	src := t.TempDir()
	out := filepath.Join(t.TempDir(), "out")
	require.NoError(t, os.Mkdir(filepath.Join(src, "README.md"), 0o755))

	_, err := generate(src, out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "README.md", "同名目录不算索引，要报「没有 README.md」")
}

// 章节排序固定（生成物字节稳定，才能让"有没有变"的检查有意义）。
func TestGenerate_SortsChapters(t *testing.T) {
	src := t.TempDir()
	out := filepath.Join(t.TempDir(), "out")
	require.NoError(t, os.WriteFile(filepath.Join(src, "README.md"), []byte("# 手册\n"), 0o644))
	for _, name := range []string{"z.md", "a.md", "m.md"} {
		require.NoError(t, os.WriteFile(filepath.Join(src, name), []byte("# "+name+"\n"), 0o644))
	}
	n, err := generate(src, out)
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	for _, name := range []string{"z.md", "a.md", "m.md"} {
		_, statErr := os.Stat(filepath.Join(out, name))
		assert.NoError(t, statErr, name)
	}
}

// 写不出文件（权限不足）时必须报错，而不是当成生成成功。
// 用 chmod 0500 把父目录锁成只读：非 root 下必然失败。
//
// 只在 POSIX 上跑：Windows 上 chmod 只改只读位，目录权限挡不住写文件，
// 这三条会全部「不报错」而假失败。
func TestGenerate_WriteFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 的 chmod 不阻止写目录（只改只读位）")
	}
	if os.Geteuid() == 0 {
		t.Skip("root 不受目录权限限制")
	}

	t.Run("父目录只读：建不出输出目录", func(t *testing.T) {
		src := t.TempDir()
		parent := filepath.Join(t.TempDir(), "ro")
		require.NoError(t, os.Mkdir(parent, 0o755))
		require.NoError(t, os.Chmod(parent, 0o500))
		t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })
		require.NoError(t, os.WriteFile(filepath.Join(src, "README.md"), []byte("# 手册\n"), 0o644))

		_, err := generate(src, filepath.Join(parent, "out"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "创建")
	})

	t.Run("父目录只读：清不掉旧输出目录", func(t *testing.T) {
		src := t.TempDir()
		parent := filepath.Join(t.TempDir(), "ro2")
		out := filepath.Join(parent, "out")
		require.NoError(t, os.MkdirAll(out, 0o755))
		require.NoError(t, os.Chmod(parent, 0o500))
		t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })
		require.NoError(t, os.WriteFile(filepath.Join(src, "README.md"), []byte("# 手册\n"), 0o644))

		_, err := generate(src, out)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "清理旧目录")
	})

	t.Run("章节读不到", func(t *testing.T) {
		src := t.TempDir()
		out := filepath.Join(t.TempDir(), "out")
		require.NoError(t, os.WriteFile(filepath.Join(src, "README.md"), []byte("# 手册\n"), 0o644))
		chapter := filepath.Join(src, "chat.md")
		require.NoError(t, os.WriteFile(chapter, []byte("# 对话\n"), 0o644))
		require.NoError(t, os.Chmod(chapter, 0o000))
		t.Cleanup(func() { _ = os.Chmod(chapter, 0o644) })

		_, err := generate(src, out)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "读取")
	})
}
