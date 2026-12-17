// Package skill 的「出厂自带技能」机制。
//
// 出厂自带 = 随 ClawBench 二进制一起发布、安装即有的技能内容。目前**内容为空**
// （按方案：先只搭机制）。以后要加内容，把技能目录放进本包下的 shipped/ 目录
// （每个技能一个目录，里面是 SKILL.md），重新编译即可。
//
// 它跟「自我提升托管技能」是两回事：
//   - 托管技能在 {DataDir}/self-improve/skills/，由自我提升整理写入，可改可删；
//   - 出厂技能嵌在二进制里，启动时解到 {DataDir}/shipped-skills/<版本>/，只读，
//     自我提升只能改托管目录，碰不到它。
//
// 注入上两者同属「ClawBench 自带」：默认勾上，能在智能体清单里取消。
package skill

import (
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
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

// shippedBaseDir 是出厂技能在数据目录下的父目录。
const shippedBaseDir = "shipped-skills"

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
// <dataDir>/shipped-skills/<version>/ and removes every other version directory.
//
// 与用户手册的 Extract 同一套做法：每次启动都解一遍（内容很小），版本目录名
// 带版本号，升级后旧目录被清掉。失败不致命：记一条日志，出厂技能这一来源为空，
// 其余技能照常工作。
func ExtractShippedSkills(dataDir, version string) (string, error) {
	if dataDir == "" {
		return "", fmt.Errorf("skill: empty data dir")
	}
	parent := filepath.Join(dataDir, shippedBaseDir)
	final := filepath.Join(parent, safeShippedVersion(version))

	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", fmt.Errorf("skill: create %s: %w", parent, err)
	}

	tmp, err := os.MkdirTemp(parent, ".tmp-*")
	if err != nil {
		return "", fmt.Errorf("skill: temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	if err := writeShippedFiles(shippedFS, "shipped", tmp); err != nil {
		return "", err
	}

	// Re-extracting the same version (a rebuilt dev binary) must replace the
	// existing copy: os.Rename onto a non-empty directory fails, so clear it
	// first.
	if err := os.RemoveAll(final); err != nil {
		return "", fmt.Errorf("skill: clear %s: %w", final, err)
	}
	if err := os.Rename(tmp, final); err != nil {
		return "", fmt.Errorf("skill: rename into %s: %w", final, err)
	}

	pruneShippedVersions(parent, safeShippedVersion(version))
	SetShippedSkillsDir(final)
	return final, nil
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

// pruneShippedVersions removes every sibling of keep under parent.
func pruneShippedVersions(parent, keep string) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == keep || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if rmErr := os.RemoveAll(filepath.Join(parent, e.Name())); rmErr != nil {
			slog.Warn("skill: could not prune old shipped skills", "dir", e.Name(), "error", rmErr)
		}
	}
}

// ShippedSkillsRootForTest exposes the parent directory name for tests.
func ShippedSkillsRootForTest(dataDir string) string {
	return filepath.Join(dataDir, shippedBaseDir)
}
