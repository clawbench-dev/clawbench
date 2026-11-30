package webdav

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"

	appi18n "clawbench/internal/i18n"

	goi18n "github.com/nicksnyder/go-i18n/v2/i18n"
)

// serveListing 在浏览器直接打开目录时给出一个可点的文件列表。
//
// 为什么需要它：WebDAV 协议里目录没有"网页"形态，x/net/webdav 对 GET 目录
// 固定回 405，于是把挂载地址贴进浏览器只会看到一行 Method Not Allowed——用户
// 会以为密码错了或服务坏了。这里只接管"GET + 目标是目录"这一种组合，其余
// 请求（PROPFIND、GET 文件、PUT……）一律交回协议层，挂载行为完全不变。
//
// 返回 true 表示响应已经写出；false 表示这不归本函数管。
func serveListing(w http.ResponseWriter, r *http.Request, fs *rootedFS, rel string) bool {
	if r.Method != http.MethodGet {
		return false
	}
	info, err := fs.Stat(r.Context(), "/"+rel)
	if err != nil || !info.IsDir() {
		// 不存在、越界或本身就是文件：交给协议层——它的 404 与文件响应
		// （含 ETag / Range）才是客户端要的。
		return false
	}

	segs := splitRelPath(rel)
	current := hrefFor(segs, true)
	// 目录地址统一带尾部斜杠：否则列表里的相对链接会落到上一级去。
	if !strings.HasSuffix(r.URL.Path, "/") {
		http.Redirect(w, r, current, http.StatusMovedPermanently)
		return true
	}

	f, err := fs.OpenFile(r.Context(), "/"+rel, os.O_RDONLY, 0)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	entries, err := f.Readdir(-1)
	if err != nil {
		writeDAVError(w, http.StatusInternalServerError, "cannot read directory")
		return true
	}
	sortEntries(entries)

	loc := appi18n.Localizer(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(renderListing(loc, segs, current, entries)))
	return true
}

// renderListing 拼出整页 HTML。所有来自文件系统的名字都要经过 html.EscapeString，
// 否则一个名叫 `<script>.txt` 的文件就能在这页里执行脚本（目录共享的往往是
// 别人的项目，文件名不可信）。
func renderListing(loc *goi18n.Localizer, segs []string, current string, entries []os.FileInfo) string {
	var b strings.Builder
	b.WriteString("<!doctype html>\n<html>\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width,initial-scale=1\">\n")
	fmt.Fprintf(&b, "<title>WebDAV %s</title>\n", html.EscapeString("/"+strings.Join(segs, "/")))
	b.WriteString(listingStyle)
	b.WriteString("</head>\n<body>\n<main>\n")

	// 标题兼面包屑：WebDAV / sub / inner。
	b.WriteString("<h1><a href=\"")
	b.WriteString(html.EscapeString(davPrefix))
	b.WriteString("\">WebDAV</a>")
	for i, seg := range segs {
		b.WriteString("<span class=\"sep\">/</span>")
		if i == len(segs)-1 {
			b.WriteString("<span>")
			b.WriteString(html.EscapeString(seg))
			b.WriteString("</span>")
			continue
		}
		b.WriteString("<a href=\"")
		b.WriteString(html.EscapeString(hrefFor(segs[:i+1], true)))
		b.WriteString("\">")
		b.WriteString(html.EscapeString(seg))
		b.WriteString("</a>")
	}
	b.WriteString("</h1>\n")
	fmt.Fprintf(&b, "<p class=\"hint\">%s</p>\n", html.EscapeString(appi18n.T(loc, "WebDAVListingHint")))

	if len(entries) == 0 {
		fmt.Fprintf(&b, "<p class=\"empty\">%s</p>\n", html.EscapeString(appi18n.T(loc, "WebDAVListingEmpty")))
	} else {
		b.WriteString("<table>\n<thead><tr><th>")
		b.WriteString(html.EscapeString(appi18n.T(loc, "WebDAVListingName")))
		b.WriteString("</th><th class=\"size\">")
		b.WriteString(html.EscapeString(appi18n.T(loc, "WebDAVListingSize")))
		b.WriteString("</th><th class=\"time\">")
		b.WriteString(html.EscapeString(appi18n.T(loc, "WebDAVListingModified")))
		b.WriteString("</th></tr></thead>\n<tbody>\n")

		if len(segs) > 0 {
			fmt.Fprintf(&b, "<tr><td colspan=\"3\"><a href=\"%s\">%s</a></td></tr>\n",
				html.EscapeString(hrefFor(segs[:len(segs)-1], true)),
				html.EscapeString(appi18n.T(loc, "WebDAVListingParent")))
		}
		for _, e := range entries {
			name := e.Name()
			href := current + url.PathEscape(name)
			display := name
			size := "—"
			if e.IsDir() {
				href += "/"
				display += "/"
			} else {
				size = humanSize(e.Size())
			}
			fmt.Fprintf(&b,
				"<tr><td class=\"name\"><a href=\"%s\">%s</a></td><td class=\"size\">%s</td><td class=\"time\">%s</td></tr>\n",
				html.EscapeString(href), html.EscapeString(display), size,
				e.ModTime().Format("2006-01-02 15:04"))
		}
		b.WriteString("</tbody>\n</table>\n")
	}

	b.WriteString("</main>\n</body>\n</html>\n")
	return b.String()
}

// splitRelPath 把规范化后的相对路径拆成分量；根目录得到空切片。
func splitRelPath(rel string) []string {
	if rel == "" {
		return nil
	}
	return strings.Split(rel, "/")
}

// hrefFor 用已转义的分量拼出挂载点下的地址，目录带尾部斜杠。
//
// 必须逐段 url.PathEscape，不能直接拿 r.URL.Path 拼：路径里可能有空格、#、
// % 这些字符，未转义会让链接指向别处。
func hrefFor(segs []string, dir bool) string {
	var b strings.Builder
	b.WriteString(davPrefix)
	for _, seg := range segs {
		b.WriteString(url.PathEscape(seg))
		b.WriteString("/")
	}
	href := b.String()
	if !dir && len(segs) > 0 {
		href = strings.TrimSuffix(href, "/")
	}
	return href
}

// sortEntries 目录在前，其余按名字排序（不区分大小写，与隐藏清单的口径一致）。
func sortEntries(entries []os.FileInfo) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].IsDir() != entries[j].IsDir() {
			return entries[i].IsDir()
		}
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})
}

// humanSize 把字节数转成列表里好读的形态。
func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

// listingStyle 是这页的全部样式。刻意不引用前端资源：这个页面由服务端直接
// 吐出来，WebDAV 客户端拿到的仍是协议响应，两者互不影响。
const listingStyle = `<style>
:root{color-scheme:light dark}
*{box-sizing:border-box}
body{margin:0;padding:24px;font:15px/1.5 system-ui,-apple-system,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif;background:#fafafa;color:#1f2328}
main{max-width:900px;margin:0 auto}
h1{font-size:16px;font-weight:600;margin:0 0 6px;word-break:break-all}
h1 a{color:inherit;text-decoration:none;opacity:.6}
h1 a:hover{opacity:1;text-decoration:underline}
h1 .sep{opacity:.35;margin:0 6px}
.hint{margin:0 0 18px;font-size:13px;opacity:.55}
table{width:100%;border-collapse:collapse;background:#fff;border:1px solid #e3e6ea;border-radius:8px;overflow:hidden}
th,td{padding:10px 14px;text-align:left;border-bottom:1px solid #eceff2}
tr:last-child td{border-bottom:0}
th{font-size:12px;font-weight:500;opacity:.55}
td.size,th.size{text-align:right;white-space:nowrap;width:110px;font-variant-numeric:tabular-nums}
td.time,th.time{white-space:nowrap;width:150px;opacity:.6;font-size:13px}
a{color:#0969da;text-decoration:none}
a:hover{text-decoration:underline}
.name{word-break:break-all}
.empty{padding:28px;text-align:center;opacity:.5;font-size:14px}
@media (prefers-color-scheme:dark){body{background:#16181c;color:#e6edf3}table{background:#1c1f24;border-color:#2c3138}th,td{border-color:#262b31}a{color:#6cb6ff}}
@media (max-width:560px){body{padding:12px}td.time,th.time{display:none}td.size,th.size{width:84px}}
</style>
`
