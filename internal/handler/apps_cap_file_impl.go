//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"clawbench/internal/apphost"
)

const (
	// appUploadMaxBytes 是单张图片的上限。聊天框粘贴上传走的是通用上传口
	// （默认 10MB），这里收得更紧：应用只能传图片，2MB 足够放截图和图表，
	// 再大就该由应用自己压缩——把大图塞进会话只会白烧 token。
	appUploadMaxBytes = 2 << 20
	// appUploadMaxOverhead 是 multipart 头部与字段名的余量，避免正常请求因为
	// 边界字节被误判成超大。
	appUploadMaxOverhead = 512 << 10
	// appInjectMaxFiles 是一次 chat.inject 最多带几张图。与聊天框粘贴的量级
	// 对齐：再多用户也确认不过来，模型上下文也吃不消。
	appInjectMaxFiles = 4
	// appUploadsRelDir 是图片落盘的目录，与用户粘贴上传**同一个目录**。
	appUploadsRelDir = ".clawbench/uploads"
	// 扩展名集中定义：同一批字面量在 handler 包里已经出现多次，再散写会触发
	// goconst（它会在**最早出现**的那一行报，改这里也修不掉别人）。
	appExtPNG  = ".png"
	appExtJPG  = ".jpg"
	appExtGIF  = ".gif"
	appExtWEBP = ".webp"
)

// appUploadImageExts 是允许的图片类型（按内容嗅探，不看扩展名）。
//
// 只放图片：应用引用内容的场景是"让 AI 看这张图"，不是"往项目里塞文件"。
// 放开任意类型等于给应用一个往用户项目写文件的通道，那需要另一套权限模型。
var appUploadImageExts = map[string]string{
	"image/png":  appExtPNG,
	"image/jpeg": appExtJPG,
	"image/gif":  appExtGIF,
	"image/webp": appExtWEBP,
}

// appUploadNameRE 是平台分配的上传文件名：64 位内容哈希 + 图片扩展名。
//
// `chat.inject` 只认这种名字。uploads 目录里还有用户自己粘贴上传的文件
// （保留原名），不排除它们的话，应用只要声明了 chat.inject 就能把用户之前
// 粘过的图悄悄挂进待发送区——那已经不是"应用自己引用的内容"了。
var appUploadNameRE = regexp.MustCompile(`^[0-9a-f]{64}\.(?:png|jpg|gif|webp)$`)

// ServeAppUpload 处理 POST /api/apps/_upload：带后台的应用用它把图片传上来。
//
// 请求是 multipart，字段 `file` 放图片字节；应用身份只能来自令牌（`appId`
// 表单字段必须与之一致）。返回平台分配的相对路径，应用再把这个路径交给
// `chat.inject`。
//
// 为什么不让应用自己写项目目录：应用只能写自己的 workspace，写不到项目目录；
// 而由平台分配路径还能统一做类型校验、大小上限与按内容去重。
func ServeAppUpload(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w) {
		return
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	if !requireMultipart(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, appUploadMaxBytes+appUploadMaxOverhead)
	if err := r.ParseMultipartForm(appUploadMaxBytes); err != nil { //nolint:gosec // MaxBytesReader above bounds the body
		writeLocalizedErrorf(w, r, http.StatusRequestEntityTooLarge, "FileTooLargeOrInvalid")
		return
	}
	id := strings.TrimSpace(r.FormValue("appId"))
	c, ok := newBackendCall(w, r, id, apphost.CapabilityFileUpload)
	if !ok {
		return
	}
	c.Form = r.MultipartForm
	serveUploadedImage(c)
}

// ServeAppUploadByID 处理 POST /api/apps/<id>/_upload：应用页面在沙箱里通过
// 父页面的桥发过来（纯前端应用没有自己的进程，带后台的页面也可以直接用它）。
//
// 与 /api/apps/_upload 共用同一份校验与落盘逻辑，差别只在 appId 从路径来。
func ServeAppUploadByID(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w) {
		return
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	id := appIDFromPath(r, "/_upload")
	if id == "" {
		http.NotFound(w, r)
		return
	}
	if _, ok := appHost.Registry.Get(id); !ok {
		http.NotFound(w, r)
		return
	}
	if !requireMultipart(w, r) {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, appUploadMaxBytes+appUploadMaxOverhead)
	if err := r.ParseMultipartForm(appUploadMaxBytes); err != nil { //nolint:gosec // MaxBytesReader above bounds the body
		writeLocalizedErrorf(w, r, http.StatusRequestEntityTooLarge, "FileTooLargeOrInvalid")
		return
	}
	uploadImageForEntry(w, r, id)
}

// requireMultipart 把"不是 multipart"与"文件太大"分开报：前者是调用方写错了
// 请求，后者才是真的超限。混成 413 会让人以为自己的图太大。
func requireMultipart(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLargeOrInvalid")
		return false
	}
	return true
}

// serveAppUploadForID 做能力校验、读图、按内容哈希落盘。
//
// 调用前请求已经解析成 multipart。
// uploadImageForEntry 给上传的两个老入口（页面桥 /_upload 与带令牌 /_upload）
// 装配一份最小调用后交给唯一实现。
func uploadImageForEntry(w http.ResponseWriter, r *http.Request, id string) {
	m, ok := appHost.Registry.Get(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !m.HasCapability(apphost.CapabilityFileUpload) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "capability " + apphost.CapabilityFileUpload + " is not declared in the app manifest",
		})
		return
	}
	serveUploadedImage(&appCall{
		AppID: id, Manifest: m, Kind: appCallerApp,
		Capability:  mustCapability(apphost.CapabilityFileUpload),
		ProjectPath: projectOf(r), Form: r.MultipartForm, Query: r.URL.Query(),
		Response: w, Request: r,
	})
}

// mustCapability 返回表里的能力；名字来自常量，查不到就是代码写错了。
func mustCapability(name string) apphost.CapabilitySpec {
	spec, _ := capabilityName(name)
	return spec
}

func serveUploadedImage(c *appCall) {
	w, r := c.Response, c.Request
	projectPath, ok := requireCallProject(c)
	if !ok {
		return
	}

	file, header, err := multipartFileOf(c)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NoFileProvided")
		return
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, appUploadMaxBytes+1))
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLargeOrInvalid")
		return
	}
	if len(data) > appUploadMaxBytes {
		writeLocalizedErrorf(w, r, http.StatusRequestEntityTooLarge, "FileTooLargeOrInvalid")
		return
	}

	// 按内容判类型，不信扩展名：一个 .png 里装的是 HTML，照样会被这里拦下。
	ext, ok := appUploadImageExts[http.DetectContentType(data)]
	if !ok {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLargeOrInvalid")
		return
	}

	// 按内容哈希命名：同一张图传两次只落一个文件，应用重复引用也不会在项目里
	// 堆出一串副本。扩展名跟着嗅探结果走，不跟应用给的文件名走。
	sum := sha256.Sum256(data)
	name := hex.EncodeToString(sum[:]) + ext
	dir := filepath.Join(projectPath, ".clawbench", "uploads")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "UploadSaveFailed", map[string]any{"Error": err.Error()})
		return
	}
	dst := filepath.Join(dir, name)
	deduped := false
	// Lstat，不是 Stat：同名的符号链接不能算"已有同名内容"。按名字跳过会留下
	// 一个指向别处的链接，而 rename 会替换链接本身——后者才是我们想要的结果。
	if st, statErr := os.Lstat(dst); statErr == nil && st.Mode().IsRegular() {
		deduped = true
	} else if err := writeUploadFile(dir, name, data); err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "UploadSaveFailed", map[string]any{"Error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"path":    appUploadsRelDir + "/" + name,
		"name":    header.Filename,
		"size":    len(data),
		"deduped": deduped,
	})
}

// multipartFileOf 从已经解析好的表单里取 file 字段。
//
// 用 appCall.Form 而不是 r.FormFile：r.FormFile 会自己再解析一遍请求体；
// 已经 ParseMultipartForm 过的请求上第二次解析会失败，表现为"没传文件"。
func multipartFileOf(c *appCall) (multipart.File, *multipart.FileHeader, error) {
	if c.Form == nil || len(c.Form.File["file"]) == 0 {
		return nil, nil, http.ErrMissingFile
	}
	fh := c.Form.File["file"][0]
	f, err := fh.Open()
	return f, fh, err
}

// writeUploadFile 先写临时文件再改名，避免并发上传同名内容时读到半个文件。
func writeUploadFile(dir, name string, data []byte) error {
	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// 0600：上传的图只给平台进程自己读，不需要对其他用户可见。
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return err
	}
	return os.Rename(tmpName, filepath.Join(dir, name))
}

// appInjectFile 是 chat.inject 里 files 的一项。
type appInjectFile struct {
	Path string `json:"path"`
}

// normalizeInjectedFiles 校验 chat.inject 带进来的附件路径。
//
// 只接受平台自己分配的路径：位于 `.clawbench/uploads/` 下、是图片、文件真实
// 存在。应用不能自己指定路径——否则它能引用用户项目里的任意文件（比如私钥），
// 用户只看到一条"应用要发消息"，看不到里面夹了什么。
//
// 返回规范化后的相对路径（去重、保持顺序）。失败时已经写好响应。
func normalizeInjectedFilesFor(c *appCall, files []appInjectFile) ([]string, bool) {
	w, r := c.Response, c.Request
	if len(files) == 0 {
		return []string{}, true
	}
	if len(files) > appInjectMaxFiles {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLargeOrInvalid")
		return nil, false
	}
	projectPath := strings.TrimSpace(c.ProjectPath)
	if projectPath == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "AccessDenied")
		return nil, false
	}
	root := filepath.Join(projectPath, ".clawbench", "uploads")

	out := make([]string, 0, len(files))
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		clean, ok := normalizeInjectedPath(w, r, root, f.Path)
		if !ok {
			return nil, false
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out, true
}

// normalizeInjectedPath 校验一条路径，返回规范化的相对路径。
//
// 失败时已经写好响应。
func normalizeInjectedPath(w http.ResponseWriter, r *http.Request, root, raw string) (string, bool) {
	p := strings.TrimSpace(raw)
	if p == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingPath")
		return "", false
	}
	// 只收平台给的那种形态：相对路径、正斜杠、没有点段。
	if strings.Contains(p, "\\") || strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
		writeLocalizedErrorf(w, r, http.StatusForbidden, "AccessDenied")
		return "", false
	}
	clean := path.Clean(p)
	if clean != p || !strings.HasPrefix(clean, appUploadsRelDir+"/") {
		writeLocalizedErrorf(w, r, http.StatusForbidden, "AccessDenied")
		return "", false
	}
	if !appUploadNameRE.MatchString(path.Base(clean)) {
		writeLocalizedErrorf(w, r, http.StatusForbidden, "AccessDenied")
		return "", false
	}
	// 解析真实路径：uploads 目录里可能有指向外面的符号链接。
	abs, err := apphost.ResolveExistingPath(root, strings.TrimPrefix(clean, appUploadsRelDir+"/"))
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusForbidden, "AccessDenied")
		return "", false
	}
	st, err := os.Stat(abs)
	if err != nil || !st.Mode().IsRegular() {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NoFileProvided")
		return "", false
	}
	return clean, true
}
