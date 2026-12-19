package apphost

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"clawbench/internal/cardkit"
)

// ManifestFileName 是应用目录里清单的文件名。
const ManifestFileName = "manifest.json"

// Registry 是"这台机器上有哪些应用"的唯一来源。
//
// 它只读盘，不管运行态——运行态在 State（见 state.go），那是另一个归属。
// 分开的理由：清单是慢变的文件，运行态是快变的内存，混在一起会让"列表"这个
// 只读操作也要拿运行态的锁。
type Registry struct {
	root string

	mu   sync.RWMutex
	apps map[string]*Manifest
	// broken 记住哪些目录的清单读不起来。不隐藏它们：用户最需要知道的恰恰是
	// "我装了一个应用但它坏了、坏在哪"，而不是它从列表里静静消失。
	broken map[string]error
}

// NewRegistry 以 appsDir 为根建立注册表。目录不存在不是错误——第一次运行本来
// 就没有应用。
func NewRegistry(appsDir string) *Registry {
	return &Registry{
		root:   appsDir,
		apps:   make(map[string]*Manifest),
		broken: make(map[string]error),
	}
}

// Root 返回应用根目录。
func (r *Registry) Root() string { return r.root }

// Dir 返回某个应用的目录。
func (r *Registry) Dir(id string) string { return filepath.Join(r.root, id) }

// Reload 重新扫描根目录下的所有应用。
//
// 单个应用出错**不会**让整个扫描失败：坏的那个进 broken，好的照常可用。这跟
// "一个应用不能拖垮整台服务器"是同一条原则。
func (r *Registry) Reload() error {
	entries, err := os.ReadDir(r.root)
	if err != nil {
		if os.IsNotExist(err) {
			r.mu.Lock()
			r.apps = make(map[string]*Manifest)
			r.broken = make(map[string]error)
			r.mu.Unlock()
			_ = cardkit.Set(nil)
			return nil
		}
		return fmt.Errorf("read apps dir: %w", err)
	}

	apps := make(map[string]*Manifest, len(entries))
	broken := make(map[string]error)

	for _, e := range entries {
		// 只认目录。根目录里可能有人放了 README，忽略它而不是报错。
		if !e.IsDir() {
			continue
		}
		// 点开头的是平台自己的东西：安装过程中的暂存目录（.install-*）和
		// .builtin-seeded 这类标记。应用 id 不允许以点开头（见 idPattern），
		// 所以跳过它们不会漏掉任何真实应用——而被当成坏应用列出来就会在
		// 用户装到一半时先弹一条"装得不对"。
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		id := e.Name()
		m, err := LoadManifest(filepath.Join(r.root, id, ManifestFileName))
		if err != nil {
			broken[id] = err
			continue
		}
		// 目录名与清单 id 不一致：以目录名为准会让人改不清，以清单为准会让
		// 目录名变成谎言。直接判错，要求两者一致——id 本来就是目录名。
		if m.ID != id {
			broken[id] = fmt.Errorf("%s: id %q does not match directory name %q", ManifestFileName, m.ID, id)
			continue
		}
		// 声明期检查在注册表入口再走一次（清单校验里也调过一次）：两边问的
		// 是同一个 canDeclare。越权的声明整份清单判坏，不挂进注册表。
		if err := m.checkDeclarations(); err != nil {
			broken[id] = err
			continue
		}
		apps[id] = m
	}

	r.mu.Lock()
	r.apps = apps
	r.broken = broken
	r.mu.Unlock()

	for id, err := range broken {
		slog.Warn("app manifest is unusable", "app", id, "error", err)
	}

	// The card registry is derived from the manifests, so it is refreshed
	// here rather than at each call site. Installing or deleting an app then
	// takes effect without a restart, and the two registries cannot drift.
	if err := cardkit.Set(r.CardSpecs()); err != nil {
		slog.Warn("card registry rejected app declarations", "err", err.Error())
	}
	return nil
}

// Get 返回一个可用应用的清单。
func (r *Registry) Get(id string) (*Manifest, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	m, ok := r.apps[id]
	return m, ok
}

// CardSpecs returns every card declaration among the installed apps.
//
// Broken apps contribute nothing: their manifest could not be read, so there
// is no trustworthy declaration to act on.
func (r *Registry) CardSpecs() []cardkit.Spec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]cardkit.Spec, 0)
	for _, m := range r.apps {
		// 一个应用可以声明多张卡片（见 Manifest.Cards）。这里必须遍历全部，
		// 只取第一张会让同一份清单里的其它标签在聊天里永远渲染不出来。
		for _, spec := range m.CardSpecs() {
			if info, err := os.Stat(filepath.Join(r.Dir(m.ID), spec.EntryFile())); err == nil {
				spec.Version = strconv.FormatInt(info.ModTime().UnixNano(), 10)
			}
			out = append(out, spec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tag < out[j].Tag })
	return out
}

// ToolRendererEntry 是一条已装应用声明的工具渲染，已展开成单个绑定。
type ToolRendererEntry struct {
	// App 是声明它的应用 id。
	App string
	// Kind 是应用形态（hosted / frontend）。
	Kind Kind
	// Server 是清单 mcp[] 里的服务名。
	Server string
	// Tool 是工具名；"*" 表示该服务下的所有工具。
	Tool string
	// Entry 是相对应用目录的模块路径（缺省 tool.js 已填上）。
	Entry string
	// Presentation 已补缺省值 expand（与卡片缺省 inline 相反）。
	Presentation string
	// Version 是模块文件的修改时间；文件不存在时留空——与卡片一样，缺一个
	// 模块文件不把整个应用判坏，前端退回兜底渲染。
	Version string
}

// ToolRenderers 返回已装应用声明的全部工具渲染：一条清单声明按 tools 展开
// 成单个绑定（通配是一条 <server>/*），按 binding 排序，保证每次响应稳定。
func (r *Registry) ToolRenderers() []ToolRendererEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ToolRendererEntry, 0)
	for _, m := range r.apps {
		for _, tr := range m.ToolRenderers {
			entry := tr.EntryFile()
			version := ""
			if info, err := os.Stat(filepath.Join(r.Dir(m.ID), entry)); err == nil {
				version = strconv.FormatInt(info.ModTime().UnixNano(), 10)
			}
			for _, tool := range tr.toolNames() {
				out = append(out, ToolRendererEntry{
					App:          m.ID,
					Kind:         m.Kind,
					Server:       tr.Server,
					Tool:         tool,
					Entry:        entry,
					Presentation: normalizePresentation(tr.Presentation, PresentationExpand),
					Version:      version,
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return ToolBinding(out[i].Server, out[i].Tool) < ToolBinding(out[j].Server, out[j].Tool)
	})
	return out
}

// maxIconBytes 是允许内联的图标上限。图标是给左栏小按钮用的，不需要大图；
// 设上限是为了不让一份几百 KB 的图把整个应用列表的响应撑大。
const maxIconBytes = 64 << 10

// iconContentTypes 只认浏览器能直接当图片显示的几种。
//
// 不收 .ico/.bmp：它们要么不被 <img> 接受，要么体积大而收益低。未知扩展名
// 一律当"没有图标"——猜一个类型比不显示更糟（浏览器会按嗅探规则处理，可能
// 把一段 HTML 当图片解析）。
var iconContentTypes = map[string]string{
	".svg":  "image/svg+xml",
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".gif":  "image/gif",
}

// IconDataURL 返回应用图标的 data URL；没有图标、路径越界、格式不认或太大时
// 返回空串（调用方退回默认图标）。
//
// 用 data URL 而不是给图标单开一个 HTTP 端点：应用页面跑在 opaque origin 的
// 沙箱里，图片请求的 cookie 行为不可靠；而应用列表本来就是登录后才拿得到的，
// 把图标随列表一起下发，前端不需要再发一次可能被拦的请求。
func (r *Registry) IconDataURL(id string) string {
	m, ok := r.Get(id)
	if !ok || m.Icon == "" {
		return ""
	}
	path, err := ResolveExistingPath(r.Dir(id), m.Icon)
	if err != nil {
		return ""
	}
	ct, ok := iconContentTypes[strings.ToLower(filepath.Ext(path))]
	if !ok {
		return ""
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() > maxIconBytes {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return "data:" + ct + ";base64," + base64.StdEncoding.EncodeToString(raw)
}

// Broken 返回读不起来的应用，键是目录名。
func (r *Registry) Broken() map[string]error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]error, len(r.broken))
	for id, err := range r.broken {
		out[id] = err
	}
	return out
}

// List 返回全部可用应用，按显示名排序（同名按 id，保证顺序稳定）。
func (r *Registry) List() []*Manifest {
	r.mu.RLock()
	out := make([]*Manifest, 0, len(r.apps))
	for _, m := range r.apps {
		out = append(out, m)
	}
	r.mu.RUnlock()

	// map 遍历顺序随机，不排序会让"应用列表"每次刷新都换位置。
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Remove 删掉一个应用的目录。
//
// 调用方**必须**先把它的进程停掉：这里只动磁盘。先删目录再停进程会让进程继续
// 跑着、占着端口，而平台再也找不到它——这正是"孤儿进程"的成因，所以不在这里
// 顺手替调用方停，而是要求它显式做过一次。
//
// 只删自己根目录下的那一层：id 已经在 LoadManifest 时被限制成安全字符集，
// 这里再确认一次解析结果确实落在根目录里——用户可以在清单里写任意 id 之前，
// 就已经有目录名来自文件系统。
func (r *Registry) Remove(id string) error {
	if !idPattern.MatchString(id) {
		return fmt.Errorf("invalid app id %q", id)
	}
	dir := r.Dir(id)
	rel, err := filepath.Rel(r.root, dir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("refusing to remove %q: outside the apps root", id)
	}
	if err := removeAllWithRetry(dir); err != nil {
		return fmt.Errorf("remove app dir: %w", err)
	}
	return r.Reload()
}

// removeAllWithRetry deletes a directory tree, retrying while a file is still
// held open.
//
// The caller has already stopped the process, but that does not make its files
// releasable at once: Windows keeps a handle alive until the last reference is
// dropped, and an exited child's handles are released by the kernel on its own
// schedule (and by antivirus scans that hold the log file for a moment after
// close). The result is a spurious "The process cannot access the file because
// it is being used by another process" on a delete that should succeed. POSIX
// deletes the directory entry immediately, so there the first attempt wins and
// the retry costs nothing.
// removeRetries/removeRetryInterval bound the wait: 10 x 50ms is enough for a
// child's handles to be reaped after exit, and short enough that a genuinely
// stuck file still fails the delete instead of hanging it.
const (
	removeRetries       = 10
	removeRetryInterval = 50 * time.Millisecond
)

func removeAllWithRetry(dir string) error {
	var err error
	for range removeRetries {
		if err = removeAllFunc(dir); err == nil {
			return nil
		}
		time.Sleep(removeRetryInterval)
	}
	return err
}

// removeAllFunc is the seam the retry loop calls. It exists so the "still held
// open" retry can be exercised without a filesystem that actually refuses a
// delete: that behavior is Windows-only, and faking it from a path shape is not
// portable (os.RemoveAll reports "under a regular file" as already-gone there).
var removeAllFunc = os.RemoveAll
