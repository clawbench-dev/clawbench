// Package bootmigrate 收拢「老版本留在磁盘上的数据 → 当前写法」的全部启动期转换。
//
// 每个转换都在启动时跑一次、当场改写磁盘，之后读数据的代码只认一种写法，
// 业务代码里不再有「旧格式」分数支。启动时按固定顺序发生三处，main 只调这里：
//
//  1. RunFiles     数据目录确定、实例锁拿到之后、读 config.yaml 之前：旧目录
//     布局搬移、主密钥文件（裸 32 字节 → JSON key set）归一、应用清单旧单张
//     card 写法改写成 cards 数组
//  2. CleanConfig  读到 config.yaml 之后：旧键搬迁与废弃键删除，规则在
//     internal/cfgmigrate
//  3. 数据库        service.InitDB：建表、列探针与具名数据迁移，规则在
//     internal/db（data_migrations.go 是唯一总清单）
//
// 新加一个向后兼容转换必须落在上面三处之一，不要散到业务代码里。
package bootmigrate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"clawbench/internal/cfgmigrate"
	"clawbench/internal/secretstore"
)

// appManifestFileName 是应用目录里清单的文件名（与 internal/apphost 的
// ManifestFileName 一致；这里不 import 那个包，免得为两个字符串常量把它整
// 棵依赖搬进来）。
const appManifestFileName = "manifest.json"

// RunFiles 执行文件级转换。moveLegacyLayout 为 false（用户显式 --data-dir）
// 时不碰旧目录布局——那是老安装的默认路径，用户已经指定了别处。
//
// 只有「主密钥文件转不动」会返回错误：那意味着全部凭证都读不出来，带着它
// 继续跑只会让每个凭证操作报一句看不出原因的解码错误。其余失败只记 warn，
// 下次启动会再试。
func RunFiles(binDir, dataDir string, moveLegacyLayout bool) error {
	if moveLegacyLayout && binDir != "" && dataDir != "" {
		migrateLegacyLayout(binDir, dataDir)
	}
	if dataDir == "" {
		return nil
	}
	if err := secretstore.MigrateKeyFile(); err != nil {
		return fmt.Errorf("master key file could not be converted to the current format: %w", err)
	}
	migrateAppManifests(dataDir)
	return nil
}

// CleanConfig 清洗一份解析出来的 config.yaml（旧键搬迁、废弃键删除），返回
// 是否做了修改；调用方负责把结果写回磁盘。空白项目（没有 config.yaml）走
// 空 map，什么也不做。
func CleanConfig(raw map[string]any) bool {
	return cfgmigrate.Clean(raw)
}

// migrateLegacyLayout 把旧版「数据目录跟着二进制走」的布局搬到现在的位置：
//
//	<binDir>/.clawbench/*  →  <dataDir>/
//	<binDir>/config        →  <dataDir>/config
//
// 只搬目标处没有同名条目的东西；撞上的保持原样并记一条 warn（不覆盖用户
// 数据，也不删旧目录）。旧目录搬空后会被删掉，还有剩余就留着。
func migrateLegacyLayout(binDir, dataDir string) {
	oldDataDir := filepath.Join(binDir, ".clawbench")
	if samePath(oldDataDir, dataDir) {
		return // 二进制就在家目录里：旧、新本来就是同一个目录
	}
	moved := moveChildren(oldDataDir, dataDir)

	oldConfigDir := filepath.Join(binDir, "config")
	newConfigDir := filepath.Join(dataDir, "config")
	if dirExists(oldConfigDir) {
		if exists(newConfigDir) {
			slog.Warn("config directory exists in both the old and the current data directory; leaving the old one in place",
				"old", oldConfigDir, "current", newConfigDir)
		} else if err := movePath(oldConfigDir, newConfigDir); err != nil {
			slog.Warn("could not move the old config directory", "from", oldConfigDir, "to", newConfigDir, "err", err)
		} else {
			moved = append(moved, oldConfigDir+" -> "+newConfigDir)
		}
	}

	if len(moved) > 0 {
		slog.Info("migrated legacy data layout into the data directory",
			"from", binDir, "to", dataDir, "moved", moved)
	}
}

// moveChildren moves every entry of src into dst, skipping entries dst already
// has. It returns a description of what it moved (for the log line).
func moveChildren(src, dst string) []string {
	entries, err := os.ReadDir(src)
	if err != nil {
		return nil // no legacy directory: nothing to do
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		slog.Warn("could not create the data directory for the legacy layout migration", "dir", dst, "err", err)
		return nil
	}
	var moved []string
	for _, e := range entries {
		from := filepath.Join(src, e.Name())
		to := filepath.Join(dst, e.Name())
		if exists(to) {
			slog.Warn("both the old and the current data directory hold this entry; leaving the old one in place",
				"name", e.Name(), "old", from, "current", to)
			continue
		}
		if err := movePath(from, to); err != nil {
			slog.Warn("could not move a legacy entry", "from", from, "to", to, "err", err)
			continue
		}
		moved = append(moved, from+" -> "+to)
	}
	// Only removes the directory when it is empty: anything left was skipped.
	_ = os.Remove(src)
	return moved
}

// movePath renames src to dst, falling back to a copy when rename fails (the
// binary and the home directory can sit on different filesystems).
//
// The copy lands under a temporary name next to dst and is renamed into place
// only when it is complete: moveChildren skips anything already present at dst,
// so a half-written copy left behind by a failed or interrupted copy would be
// treated as "already migrated" forever.
func movePath(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	tmp := dst + ".migrating"
	_ = os.RemoveAll(tmp)
	var copyErr error
	if info.IsDir() {
		copyErr = copyDir(src, tmp)
	} else {
		copyErr = copyFile(src, tmp, info.Mode().Perm())
	}
	if copyErr != nil {
		_ = os.RemoveAll(tmp)
		return copyErr
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	if info.IsDir() {
		return os.RemoveAll(src)
	}
	return os.Remove(src)
}

func copyDir(src, dst string) error {
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		from := filepath.Join(src, e.Name())
		to := filepath.Join(dst, e.Name())
		info, ierr := e.Info()
		if ierr != nil {
			return ierr
		}
		if e.IsDir() {
			if err := copyDir(from, to); err != nil {
				return err
			}
			continue
		}
		if err := copyFile(from, to, info.Mode().Perm()); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// migrateAppManifests 把已安装应用清单里旧的单张写法 `"card": {...}` 改写成
// 现在的 `"cards": [...]` 数组。
//
// 清单读取开着 DisallowUnknownFields，旧写法现在会当场解析失败——那些应用
// 会直接进「坏了」列表，从应用列表里消失。所以这一步在启动时把磁盘上的清单
// 改写成新写法，读端 afterwards 只认 cards。
//
// 同时写了 card 和 cards 的清单不动（本来就不合法，留给校验报错）；解析不了
// 的也不动。
func migrateAppManifests(dataDir string) {
	appsDir := filepath.Join(dataDir, "apps")
	entries, err := os.ReadDir(appsDir)
	if err != nil {
		return // no apps directory: nothing to convert
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(appsDir, e.Name(), appManifestFileName)
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		next, changed, convErr := rewriteManifestCard(raw)
		if convErr != nil {
			slog.Warn("could not read an app manifest; leaving it untouched", "path", path, "err", convErr)
			continue
		}
		if !changed {
			continue
		}
		if err := writeFileAtomic(path, next, 0o644); err != nil {
			slog.Warn("could not rewrite an app manifest to the cards array", "path", path, "err", err)
			continue
		}
		slog.Info("app manifest converted from the single card spelling to the cards array", "path", path)
	}
}

// errManifestNotObject marks a manifest that is not a JSON object at all.
var errManifestNotObject = errors.New("manifest is not a JSON object")

// rewriteManifestCard returns the rewritten manifest and whether it changed.
//
// The document is decoded into raw values so every other field round-trips
// untouched; only the card spelling is moved.
func rewriteManifestCard(raw []byte) ([]byte, bool, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		if !strings.HasPrefix(strings.TrimSpace(string(raw)), "{") {
			return nil, false, errManifestNotObject
		}
		return nil, false, err
	}
	card, hasCard := doc["card"]
	if !hasCard {
		return nil, false, nil
	}
	if _, hasCards := doc["cards"]; hasCards {
		// Both spellings: invalid on purpose, validate rejects it. Leave as is.
		return nil, false, nil
	}
	delete(doc, "card")
	if strings.TrimSpace(string(card)) != "null" {
		doc["cards"] = json.RawMessage("[" + strings.TrimSpace(string(card)) + "]")
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return append(out, '\n'), true, nil
}

// writeFileAtomic writes data to a temporary file next to path and renames it
// into place, so a crash never leaves a half-written file in the data
// directory.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// samePath reports whether two paths resolve to the same directory, following
// symlinks and cleaning relative/absolute differences.
func samePath(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		pa, pErrA := filepath.Abs(a)
		pb, pErrB := filepath.Abs(b)
		if pErrA != nil || pErrB != nil {
			return false
		}
		ra, rb = filepath.Clean(pa), filepath.Clean(pb)
	}
	return filepath.Clean(ra) == filepath.Clean(rb)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
