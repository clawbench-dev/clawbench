// Package skill 的「出厂自带技能」机制。
//
// 出厂自带 = 随 ClawBench 二进制一起发布、安装即有的技能内容。目前**内容为空**
// （按方案：先只搭机制）。以后要加内容，把技能目录放进本包下的 shipped/ 目录
// （每个技能一个目录，里面是 SKILL.md），重新编译即可。
//
// 它跟「自我提升托管技能」是两回事：
//   - 托管技能在 {DataDir}/self-improve/skills/，由自我提升整理写入，可改可删；
//   - 出厂技能嵌在二进制里，启动时解到 {DataDir}/shipped-skills/，只读，
//     自我提升只能改托管目录，碰不到它。
//
// 注入上两者同属「ClawBench 自带」：默认勾上，能在智能体清单里取消。
package skill

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// shippedFS 是随包发布的技能内容。目前只有一个占位文件（go:embed 不能嵌空目录）。
//
//go:embed all:shipped
var shippedFS embed.FS

// shippedBaseDir 是出厂技能在数据目录下的目录名。
//
// 名字固定，**不带版本号**：每个技能的路径都会进系统提示词的技能表，而系统
// 提示词是每次请求的最前面。目录名带版本号时，升级一次就等于把整段前缀换掉，
// 提供方的提示缓存整轮作废（实测：重启换版本后的第一轮命中率 76.8%，稳态
// 99.6%）。内容变化仍然在启动时整体替换，见 ExtractShippedSkills。
const shippedBaseDir = "shipped-skills"

// shippedVersionFile records which build wrote the extracted tree. Diagnostic
// only — it is not part of any path, so it can change freely between builds.
const shippedVersionFile = ".version"

var (
	shippedMu  sync.RWMutex
	shippedDir string
)

// unsafeShippedVersion matches every character that may not appear in a single
// path element. 版本号来自 git/ldflags，可能带 "/"（分支名）、":" 或空格。
var unsafeShippedVersion = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func safeShippedVersion(v string) string {
	v = unsafeShippedVersion.ReplaceAllString(v, "_")
	v = strings.Trim(v, ".")
	if v == "" {
		return "unknown"
	}
	return v
}

// SetShippedSkillsDir overrides the extracted shipped-skills directory. Extract
// calls it in production; tests use it to point at a fixture.
func SetShippedSkillsDir(d string) {
	shippedMu.Lock()
	defer shippedMu.Unlock()
	shippedDir = d
}

// ShippedSkillsDir returns the extracted shipped-skills directory, or "" when
// extraction has not run or failed.
func ShippedSkillsDir() string {
	shippedMu.RLock()
	defer shippedMu.RUnlock()
	return shippedDir
}

// ExtractShippedSkills writes the embedded shipped skills to
// <dataDir>/shipped-skills/ and replaces whatever was there.
//
// The directory name is FIXED (no version in it) because every skill's path
// lands in the system prompt's skill table: a versioned directory made each
// upgrade change the whole prompt prefix and void the provider's prompt cache.
// What a build wrote is recorded in the tree's .version file instead, and the
// tree is swapped atomically so a reader never sees a half-written copy.
//
// 每次启动都解一遍（内容很小）。失败不致命：记一条日志，出厂技能这一来源为空，
// 其余技能照常工作。
func ExtractShippedSkills(dataDir, version string) (string, error) {
	if dataDir == "" {
		return "", fmt.Errorf("skill: empty data dir")
	}
	final := filepath.Join(dataDir, shippedBaseDir)
	want := safeShippedVersion(version)

	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return "", fmt.Errorf("skill: create %s: %w", dataDir, err)
	}
	// A run killed between staging and the swap leaves a staging dir behind.
	// Cleared on EVERY start — the fast path below returns without touching the
	// tree, so cleaning only the slow path let a crash loop pile them up.
	pruneStaleShippedStaging(dataDir)

	// Same build already extracted: leave the tree (and its mtime) alone, so a
	// restart does not make the skill scanner think the source changed. The
	// leftovers of an interrupted swap are still cleared: the tree itself is
	// verified good by the .version file, so a sibling .old is pure garbage.
	if have, err := os.ReadFile(filepath.Join(final, shippedVersionFile)); err == nil && strings.TrimSpace(string(have)) == want {
		_ = os.RemoveAll(final + ".old")
		SetShippedSkillsDir(final)
		return final, nil
	}

	tmp, err := os.MkdirTemp(dataDir, ".tmp-shipped-*")
	if err != nil {
		return "", fmt.Errorf("skill: temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	if err := writeShippedFiles(shippedFS, "shipped", tmp); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(tmp, shippedVersionFile), []byte(want+"\n"), 0o644); err != nil {
		return "", fmt.Errorf("skill: write version: %w", err)
	}

	// Swap the fresh tree into place. The old one is moved aside first and only
	// removed once the rename succeeded, so a failed rename cannot leave the
	// install with no shipped skills at all.
	//
	// This also migrates the older per-version layout: that one wrote
	// shipped-skills/<version>/, so the directory we replace is the parent and
	// the stale version subdirectories go with it.
	backup := final + ".old"
	_ = os.RemoveAll(backup)
	hadPrevious := false
	if _, statErr := os.Stat(final); statErr == nil {
		if err := os.Rename(final, backup); err != nil {
			return "", fmt.Errorf("skill: move aside old shipped skills: %w", err)
		}
		hadPrevious = true
	}
	if err := os.Rename(tmp, final); err != nil {
		if hadPrevious {
			_ = os.Rename(backup, final) // restore
		}
		return "", fmt.Errorf("skill: install shipped skills: %w", err)
	}
	_ = os.RemoveAll(backup)

	SetShippedSkillsDir(final)
	return final, nil
}

// pruneStaleShippedStaging removes staging directories left by an interrupted
// extract. Only our own prefix is touched, and only direct children of the data
// dir, so nothing a user put there can be deleted by it.
func pruneStaleShippedStaging(dataDir string) {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), ".tmp-shipped-") {
			continue
		}
		_ = os.RemoveAll(filepath.Join(dataDir, e.Name()))
	}
}

// writeShippedFiles copies the embedded tree under src into dst.
func writeShippedFiles(fsys embed.FS, src, dst string) error {
	return fs.WalkDir(fsys, src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(src, p)
		if relErr != nil {
			return relErr
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, readErr := fsys.ReadFile(p)
		if readErr != nil {
			return fmt.Errorf("skill: read %s: %w", p, readErr)
		}
		if mkErr := os.MkdirAll(filepath.Dir(target), 0o755); mkErr != nil {
			return mkErr
		}
		if writeErr := os.WriteFile(target, data, 0o644); writeErr != nil {
			return fmt.Errorf("skill: write %s: %w", target, writeErr)
		}
		return nil
	})
}
