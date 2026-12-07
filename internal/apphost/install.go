package apphost

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// 安装的来源只有一个：用户上传的压缩包。
//
// 上限拦三件事：压缩包炸弹（解开远大于上传体积）、一个包里塞几万个文件、以及
// 一次误操作把整个家目录打进去。只限上传体积是不够的——真正的体积是解开之后
// 才出现的，而解压发生在服务端。

// MaxInstallArchiveBytes 是上传压缩包的大小上限。
const MaxInstallArchiveBytes = 50 << 20

const (
	// maxInstallFiles 是一个应用最多有多少个文件。
	maxInstallFiles = 5000
	// maxInstallTotalBytes 是解开之后的总字节上限。
	maxInstallTotalBytes = 200 << 20
	// stagingPrefix 让安装中的临时目录以点开头。Reload 跳过点开头的目录，
	// 于是"正在装"不会先以坏应用的样子出现在列表里。
	stagingPrefix = ".install-"
)

// ErrNotAnApp 表示给过来的东西不是一个可用的应用：不是压缩包、找不到清单、
// 清单不合法。安装拒绝时说清是哪一种，而不是笼统的"安装失败"。
var ErrNotAnApp = errors.New("not an app")

// Staged 是一次已经解开并校验过、但还没有落位的安装。
//
// 分两步是为了一条硬顺序：覆盖同名应用必须**先停进程再换目录**，而停进程需要
// id，id 又只有解析清单之后才知道。所以先解到临时目录拿到 id，让调用方停掉旧的，
// 再 Commit。中途任何一步失败都调 Cleanup——临时目录不会留在应用目录里。
type Staged struct {
	// ID 是清单里的应用 id，也是落位后的目录名。
	ID string
	// Name 是清单里的显示名（给"装好了"的提示用）。
	Name string
	// Kind 是应用形态，调用方据此决定要不要提示"带后台的需要启动"。
	Kind Kind
	// Replaced 表示这个 id 之前已经装过，这一次是覆盖（等于升级）。
	Replaced bool

	reg    *Registry
	appDir string
	stage  string
	backup string
}

// Cleanup 丢掉这次安装留下的临时目录。Commit 成功之后调用它只会清掉空壳。
func (s *Staged) Cleanup() {
	if s == nil {
		return
	}
	if s.stage != "" {
		_ = os.RemoveAll(s.stage)
	}
	if s.backup != "" {
		_ = os.RemoveAll(s.backup)
	}
}

// Commit 把暂存的应用换到正式目录，并重新扫盘。
//
// 覆盖时先把旧目录挪到一边再换新的：直接删旧的，一旦随后的 rename 失败（权限、
// 磁盘满、目录被占），用户的旧版本就没了。挪开还能还原。
func (s *Staged) Commit() error {
	dest := s.reg.Dir(s.ID)
	if _, err := os.Stat(dest); err == nil {
		s.backup = s.stage + "-old"
		_ = os.RemoveAll(s.backup)
		if err := os.Rename(dest, s.backup); err != nil {
			s.backup = ""
			return fmt.Errorf("move the installed copy aside: %w", err)
		}
	}
	if err := os.Rename(s.appDir, dest); err != nil {
		if s.backup != "" {
			_ = os.Rename(s.backup, dest)
		}
		return fmt.Errorf("move the new copy into place: %w", err)
	}
	// 目录已经搬出暂存区，删暂存与备份都不会碰到新装的那一份。这里就地清掉
	// 而不留给 Cleanup：安装成功是常态，调用方不该为了不留垃圾而必须记得再调一次。
	s.appDir = ""
	_ = os.RemoveAll(s.stage)
	_ = os.RemoveAll(s.backup)
	s.stage, s.backup = "", ""
	return s.reg.Reload()
}

// StageArchive 解开上传的压缩包，校验里面的应用，返回待落位的安装。
func (r *Registry) StageArchive(archivePath string) (*Staged, error) {
	stage, err := r.newStaging()
	if err != nil {
		return nil, err
	}
	if err := extractZipApp(archivePath, stage); err != nil {
		_ = os.RemoveAll(stage)
		return nil, err
	}
	return r.stageFrom(stage)
}

// newStaging 在应用目录里建一个临时目录（同一个文件系统，落位才能 rename）。
func (r *Registry) newStaging() (string, error) {
	if err := ensureDir(r.root); err != nil {
		return "", err
	}
	return os.MkdirTemp(r.root, stagingPrefix+"*")
}

// stageFrom 校验暂存目录里的应用，并填好 Staged。
func (r *Registry) stageFrom(stage string) (*Staged, error) {
	appDir, err := appRootIn(stage)
	if err != nil {
		_ = os.RemoveAll(stage)
		return nil, err
	}
	m, err := LoadManifest(filepath.Join(appDir, ManifestFileName))
	if err != nil {
		_ = os.RemoveAll(stage)
		return nil, fmt.Errorf("%w: %v", ErrNotAnApp, err)
	}
	s := &Staged{ID: m.ID, Name: m.Name, Kind: m.Kind, reg: r, appDir: appDir, stage: stage}
	if _, statErr := os.Stat(r.Dir(m.ID)); statErr == nil {
		s.Replaced = true
	}
	return s, nil
}

// appRootIn 找出暂存目录里真正的应用根。
//
// 打包工具几乎都会在外面套一层目录（hello/manifest.json），GitHub 下的压缩包
// 还多套一层（repo-main/）。用户不该为这个多学一条规矩：清单在根上就用根，
// 否则往里找那唯一一个子目录。多个子目录又没有清单，说明这东西不是一个应用——
// 报错，而不是猜一个。
func appRootIn(dir string) (string, error) {
	if isFile(filepath.Join(dir, ManifestFileName)) {
		return dir, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var subdirs []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		// 点开头的是暂存/系统目录，__MACOSX 是 macOS 打包塞的垃圾资源。
		if strings.HasPrefix(name, ".") || name == "__MACOSX" {
			continue
		}
		subdirs = append(subdirs, filepath.Join(dir, name))
	}
	if len(subdirs) != 1 {
		return "", fmt.Errorf("%w: no %s at the top level", ErrNotAnApp, ManifestFileName)
	}
	return appRootIn(subdirs[0])
}

// extractZipApp 把一个应用的压缩包解开到 dest。
func extractZipApp(archivePath, dest string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("%w: it is not a readable zip (%v)", ErrNotAnApp, err)
	}
	defer func() { _ = zr.Close() }()

	if len(zr.File) > maxInstallFiles {
		return fmt.Errorf("%w: the archive holds %d entries, more than the %d allowed", ErrNotAnApp, len(zr.File), maxInstallFiles)
	}
	var total int64
	for _, f := range zr.File {
		rel, ok := safeArchiveName(f.Name)
		if !ok {
			return fmt.Errorf("%w: archive entry %q points outside the app directory", ErrNotAnApp, f.Name)
		}
		if rel == "" || strings.HasPrefix(rel, "__MACOSX/") {
			continue
		}
		target := filepath.Join(dest, rel)
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		n, err := extractZipEntry(f, target, maxInstallTotalBytes-total)
		if err != nil {
			return err
		}
		total += n
		if total > maxInstallTotalBytes {
			return fmt.Errorf("%w: the archive expands past %d MB", ErrNotAnApp, maxInstallTotalBytes>>20)
		}
	}
	return nil
}

// safeArchiveName 把条目名规范成相对路径；越界返回 false。
//
// 归档来自用户，名字完全不可信：一条 "../../.ssh/authorized_keys" 就能用服务的
// 权限写到应用目录外面去。盘符写法（C:/…）也一并拒掉——在 Windows 上
// filepath.Join 会把它当成另一块盘。
func safeArchiveName(name string) (string, bool) {
	clean := path.Clean(strings.ReplaceAll(name, "\\", "/"))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", false
	}
	if len(clean) >= 2 && clean[1] == ':' {
		return "", false
	}
	return clean, true
}

// extractZipEntry 写出一个条目，最多 remaining 字节。
func extractZipEntry(f *zip.File, target string, remaining int64) (int64, error) {
	rc, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer func() { _ = rc.Close() }()

	// 0644：这些是平台要读出来发给浏览器的应用资产，不含密钥。
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644) //nolint:gosec // app assets the server serves back
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(out, io.LimitReader(rc, remaining+1))
	closeErr := out.Close()
	if copyErr != nil {
		return n, copyErr
	}
	return n, closeErr
}

// isFile 报告 path 是不是一个普通文件。
func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}
