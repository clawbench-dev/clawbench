package webdav

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/net/webdav"
)

// handler 是挂载到 /dav/ 上的入口。
//
// 顺序是硬性的，每一步都在挡一类越权：
//
//	开关 → 有没有配 root → 认证 → 只读方法过滤 → 路径规范化 → 隐藏清单 → 协议
//
// 认证必须在任何"这个路径存在不存在"的判断之前：否则匿名访客能靠 404 与
// 403 的差别探出目录结构。唯一的例外是 OPTIONS（见下面的注释）：它是能力
// 探测，不读文件，而 Windows 的客户端在它上面拿到 401 就直接放弃。
func handler(w http.ResponseWriter, r *http.Request) {
	// 声明 DAV 级别。x/net/webdav 只在 OPTIONS 里写它，这里前置一次让所有
	// 响应（包括条件写失败的 412）都带上能力声明。
	w.Header().Set("DAV", "1, 2")

	cfg := current()
	if !cfg.Enabled {
		writeDAVError(w, http.StatusForbidden, "webdav disabled")
		return
	}
	root := configuredRoot(cfg)
	if root == "" {
		writeDAVError(w, http.StatusForbidden, "webdav root not configured")
		return
	}
	// OPTIONS 不要求认证：Windows 的 WebDAV 客户端（资源管理器「映射网络驱动器」
	// 和「添加网络位置向导」）第一步就是匿名 OPTIONS，拿到 401 后不会带着凭据
	// 重试，直接报「输入的文件夹似乎无效」。放行它只暴露能力（Allow / DAV
	// 级别），不碰任何文件内容；真正的读写仍然要 Basic 认证。
	if r.Method != http.MethodOptions && !authorized(r, cfg) {
		// realm 不能省：没有它 Finder 不会弹出输入框，只报一次匿名失败。
		//
		// 不要加 charset="UTF-8"：RFC 7617 允许，但 Windows 的 WebDAV 客户端
		// 解析不了这个参数，会当成没有可用的认证方式而放弃（实测：匿名
		// OPTIONS 收到带 charset 的 401 后不再重试，向导报「文件夹无效」）。
		w.Header().Set("WWW-Authenticate", `Basic realm="ClawBench WebDAV"`)
		writeDAVError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if cfg.ReadOnly && !readOnlyAllowed(r.Method) {
		// 403 而不是 405：客户端要能分清"这台不让写"与"这个动作不存在"。
		writeDAVError(w, http.StatusForbidden, "webdav is read-only")
		return
	}

	reqPath := strings.TrimPrefix(r.URL.Path, davPrefix)
	if reqPath == "" {
		reqPath = "/"
	}
	rel, ok := cleanRequestPath(reqPath)
	if !ok {
		writeDAVError(w, http.StatusForbidden, "invalid path")
		return
	}
	hidden := hiddenNames(cfg)
	if isHiddenPath(rel, hidden) {
		writeDAVError(w, http.StatusNotFound, "not found")
		return
	}

	fs := &rootedFS{root: root, hidden: hidden}
	// OPTIONS 的能力声明由我们自己给，不用 x/net 那份固定清单。
	//
	// 客户端（尤其是 Windows 资源管理器）就是看 Allow 判断"这个盘能不能写"：
	// 目录上没报 PUT / MKCOL，整个盘会被当成只读——新建文件、新建文件夹、
	// 拖拽上传全部变灰，哪怕 read_only 已经关掉。x/net 对目录的清单恰好漏了
	// 这两个（见 webdav.handleOptions）。反方向也不对：只读模式下它照旧报
	// DELETE / MOVE / PROPPATCH，而我们随后会 403，客户端会一直重试。
	if r.Method == http.MethodOptions {
		serveOptions(w, r, fs, rel, cfg.ReadOnly)
		return
	}
	// 浏览器直接打开目录时给一个可点的列表；协议请求原样落到下面的
	// webdav.Handler（挂载行为不受影响）。
	if serveListing(w, r, fs, rel) {
		return
	}

	serveDAV(w, r, fs, rel)
}

// serveDAV 把请求交给 x/net 的 handler。
//
// 写方法先把「条件判定 + 落盘」圈进同一把路径锁：两个并发的
// If-None-Match: * 如果各自 Stat 到"不存在"再各自写入，就都通过了——看起来
// 实现了条件请求，实际上挡不住并发覆盖。锁按目标路径分（见 writelock.go），
// 读与其它方法不受影响。
func serveDAV(w http.ResponseWriter, r *http.Request, fs *rootedFS, rel string) {
	if release := acquireWriteLock(r, rel); release != nil {
		defer release()
	}
	if !checkWritePreconditions(w, r, fs, rel) {
		return
	}

	inner := &webdav.Handler{
		Prefix:     davPrefix,
		FileSystem: fs,
		// x/net 的 If 头只认锁令牌，VNote 的 MOVE 目标 ETag 条件靠它兜住。
		LockSystem: &etagLockSystem{LockSystem: lockSystem, fs: fs},
		// 协议层的异常（"invalid memory lock request" 这类）走 slog，与全项目
		// 的日志口径一致；裸 fmt 会让这些行绕过日志文件。
		//
		// 两个参数都可能是 nil：x/net 在成功路径上也会调 Logger(nil, nil)，
		// 直接解引用会让一个正常请求把进程打崩（这条是实测撞出来的）。
		Logger: func(req *http.Request, err error) {
			if err == nil {
				return
			}
			attrs := []slog.Attr{slog.String("err", err.Error())}
			if req != nil {
				attrs = append(attrs,
					slog.String("method", req.Method),
					slog.String("path", req.URL.Path))
			}
			slog.LogAttrs(context.Background(), slog.LevelWarn, "webdav: protocol error", attrs...)
		},
	}
	rec := &statusRecorder{ResponseWriter: w}
	inner.ServeHTTP(rec, r)
	// DELETE 成功后清掉该资源上的锁：x/net 只删文件不管锁，客户端不留
	// UNLOCK 时路径会被一把永不过期的锁卡死（Windows 资源管理器上传会
	// 先建空文件、加锁再删掉重写，随后每次 PUT 都 423）。只认 2xx——
	// 别的客户端持有的锁会在 Confirm 阶段就让 DELETE 失败。
	if r.Method == http.MethodDelete && rec.status >= 200 && rec.status < 300 {
		lockSystem.releaseAfterDelete(time.Now(), "/"+rel)
	}
}

// statusRecorder 记下内层 handler 写出的状态码。
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// serveOptions 按当前权限声明能力（Allow / DAV / MS-Author-Via）。
//
// 只读与可写报的是两套清单，且必须和真实行为一致：
//
//   - 只读：只报读方法。DELETE / MOVE / PROPPATCH 这些会被 403，报了等于骗
//     客户端去重试。
//   - 可写：目录也要报 PUT / MKCOL。少了它们，Windows 资源管理器会把整个
//     共享当成只读盘（不能新建文件、新建文件夹、拖拽上传）。
//   - 目标还不存在（新建前的能力探测）：报能创建它的那一组。
//
// DAV 级别与 MS-Author-Via 不能省：Windows 的 WebDAV 客户端拿不到它们就
// 不认这个地址是 WebDAV。
func serveOptions(w http.ResponseWriter, r *http.Request, fs *rootedFS, rel string, readOnly bool) {
	info, err := fs.Stat(r.Context(), "/"+rel)
	var allow string
	switch {
	case readOnly:
		allow = "OPTIONS, GET, HEAD, PROPFIND"
	case err != nil:
		// Stat 失败在 cleanRequestPath 与隐藏检查之后只剩"还不存在"这一种：
		// 这正是 PUT 新文件 / MKCOL 新目录之前的探测。
		allow = "OPTIONS, PUT, MKCOL, LOCK, UNLOCK"
	case info.IsDir():
		allow = "OPTIONS, GET, HEAD, PROPFIND, PUT, MKCOL, DELETE, PROPPATCH, COPY, MOVE, LOCK, UNLOCK"
	default:
		allow = "OPTIONS, GET, HEAD, POST, PROPFIND, PUT, DELETE, PROPPATCH, COPY, MOVE, LOCK, UNLOCK"
	}
	w.Header().Set("Allow", allow)
	// http://www.webdav.org/specs/rfc4918.html#dav.compliance.classes
	w.Header().Set("DAV", "1, 2")
	// http://msdn.microsoft.com/en-au/library/cc250217.aspx
	w.Header().Set("MS-Author-Via", "DAV")
	w.WriteHeader(http.StatusOK)
}

// davPrefix 是挂载点。用常量而不是字面量，是因为它同时出现在路由注册、
// TrimPrefix 和 webdav.Handler.Prefix 三处，任一处写错都表现为"挂上了但
// 所有请求 404"。
const davPrefix = "/dav/"

// rootedFS 把 webdav.FileSystem 钉在一个固定根目录上，并在每次访问时再过
// 一遍隐藏清单。
//
// 隐藏要判两层：handler 里那一层挡"客户端直接点进来"，这一层挡"目录列表
// 里点开它的子项"以及协议层内部的重定向——漏一处，隐藏就只是视觉上的。
// 符号链接单独处理：webdav.Dir 本身不阻止通过链接触达根外，这里照
// platform.IsPathUnderRoot 的口径先解链再比较。
type rootedFS struct {
	root   string
	hidden map[string]bool
}

// resolve 把 WebDAV 的相对路径翻成根下的真实路径。
//
// 它同时负责三件事：拒绝向上跳、拒绝隐藏项、拒绝经符号链接指到根外的目标。
// 任何一项不过都返回 os.ErrNotExist —— 对客户端而言"不存在"，不要用
// os.ErrPermission（403 等于确认了它在那儿）。
func (fs *rootedFS) resolve(name string) (string, error) {
	rel, ok := cleanRequestPath(name)
	if !ok {
		return "", os.ErrNotExist
	}
	if isHiddenPath(rel, fs.hidden) {
		return "", os.ErrNotExist
	}
	// 从**解过链接的根**拼路径：macOS 上 t.TempDir() 给的是 /var/...，而真实
	// 路径是 /private/var/...。若拿未解析的根拼、再与解析后的根比前缀，目标
	// 一不存在（PUT 新建 / MKCOL）就会被误判为越界。
	root := fs.cleanRoot()
	full := root
	if rel != "" {
		full = filepath.Join(root, filepath.FromSlash(rel))
	}
	// 解符号链接：os.Open 会跟随链接，不解链则一个指向 /etc 的链接就把整个
	// 共享变成了整机可见。
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		// 目标还不存在（PUT 新建、MKCOL）时没有链接可解，用原路径继续。
		if !os.IsNotExist(err) {
			return "", err
		}
		// 但"最后一段本身是悬空链接"不能放行：写入会顺着它落到根外，建出一个
		// 共享之外的路径。
		if fi, lerr := os.Lstat(full); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			return "", os.ErrNotExist
		}
		return fs.checkPrefix(full)
	}
	return fs.checkPrefix(resolved)
}

// cleanRoot 返回解过符号链接的根。
//
// 前缀比较与"根不可删/不可改名"都必须用同一个形态：一边解析、一边不解析，
// 在 /var → /private/var 这类系统链接上会得出"这个路径不在根里"或"这不是
// 根"的错误结论。
func (fs *rootedFS) cleanRoot() string {
	if resolved, err := filepath.EvalSymlinks(fs.root); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(fs.root)
}

// checkPrefix 确认 p 落在 root 之内。
//
// 比前缀字符串比较多做一步：解掉 root 自身的链接，否则 root 本身经过符号
// 链接时（比如 /home 是 /data/home 的链接）合法的子路径会被误判为越界。
func (fs *rootedFS) checkPrefix(p string) (string, error) {
	root := fs.cleanRoot()
	target := filepath.Clean(p)
	if target == root {
		return target, nil
	}
	if !strings.HasPrefix(target, root+string(filepath.Separator)) {
		return "", os.ErrNotExist
	}
	return target, nil
}

func (fs *rootedFS) Mkdir(_ context.Context, name string, perm os.FileMode) error {
	full, err := fs.resolve(name)
	if err != nil {
		return err
	}
	return os.Mkdir(full, perm)
}

func (fs *rootedFS) OpenFile(_ context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	full, err := fs.resolve(name)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(full, flag, perm)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if info.IsDir() {
		return &rootedDir{File: file, hidden: fs.hidden}, nil
	}
	return &rootedFile{File: file}, nil
}

func (fs *rootedFS) RemoveAll(_ context.Context, name string) error {
	full, err := fs.resolve(name)
	if err != nil {
		return err
	}
	// 根目录本身不可删：删掉它整个共享指向一个不存在的路径，之后每个请求
	// 都是 500，而不是一句清楚的"目录没了"。
	if full == fs.cleanRoot() {
		return os.ErrPermission
	}
	return os.RemoveAll(full)
}

func (fs *rootedFS) Rename(_ context.Context, oldName, newName string) error {
	oldFull, err := fs.resolve(oldName)
	if err != nil {
		return err
	}
	newFull, err := fs.resolve(newName)
	if err != nil {
		return err
	}
	if oldFull == fs.cleanRoot() || newFull == fs.cleanRoot() {
		return os.ErrPermission
	}
	return os.Rename(oldFull, newFull)
}

func (fs *rootedFS) Stat(_ context.Context, name string) (os.FileInfo, error) {
	full, err := fs.resolve(name)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return nil, err
	}
	return taggedFileInfo{info}, nil
}

// rootedDir 在 Readdir 里滤掉隐藏项，否则客户端只要列一次目录就看见它们。
type rootedDir struct {
	*os.File
	hidden map[string]bool
}

// Stat 给目录的 FileInfo 也补上 ETag：DELETE 一个目录时条件头用的是同一个
// 标签来源。
func (d *rootedDir) Stat() (os.FileInfo, error) {
	info, err := d.File.Stat()
	if err != nil {
		return nil, err
	}
	return taggedFileInfo{info}, nil
}

func (d *rootedDir) Readdir(count int) ([]os.FileInfo, error) {
	// 不能直接把 count 透传下去：滤掉隐藏项后返回的条数会少于 count，客户端
	// 会误以为读完了。count <= 0 表示"全都要"，那一种照原样透传。
	if count > 0 && len(d.hidden) > 0 {
		count = 0
	}
	infos, err := d.File.Readdir(count)
	for i, info := range infos {
		infos[i] = taggedFileInfo{info}
	}
	if len(d.hidden) == 0 {
		return infos, err
	}
	kept := infos[:0]
	for _, info := range infos {
		if !d.hidden[strings.ToLower(info.Name())] {
			kept = append(kept, info)
		}
	}
	return kept, err
}

// rootedFile 是普通文件，隐藏项在 open 之前就挡掉了。
type rootedFile struct {
	*os.File
}

// Stat 让 PUT 成功响应里的 ETag 走与 PROPFIND、条件校验相同的强标签。
func (f *rootedFile) Stat() (os.FileInfo, error) {
	info, err := f.File.Stat()
	if err != nil {
		return nil, err
	}
	return taggedFileInfo{info}, nil
}

// lockSystem 只建一次：锁表是跨请求状态，每次请求新建等于让客户端刚办的锁
// 立刻失效，Windows 资源管理器会因此反复重连。
var lockSystem = newDeleteReleasingLS()
