package webdav

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"golang.org/x/net/webdav"
)

// strongETag 返回 fi 的强 ETag。
//
// 与 x/net/webdav 未导出 findETag 的默认算法保持一致（修改时间的纳秒值与
// 文件大小的十六进制拼接）。ETager 接口让 PROPFIND 的 getetag 和 PUT 成功
// 响应的 ETag 都走这里，条件校验也用同一个函数——三处各算一次就会漂移，
// 表现为客户端拿 PROPFIND 拿到的 ETag 去 If-Match 永远 412。
func strongETag(fi os.FileInfo) string {
	if fi == nil {
		return ""
	}
	return fmt.Sprintf(`"%x%x"`, fi.ModTime().UnixNano(), fi.Size())
}

// taggedFileInfo 给 os.FileInfo 补上 x/net/webdav 的 ETager 接口，让它拿到
// 强 ETag 而不是自己按同样的规则再算一遍。
type taggedFileInfo struct{ os.FileInfo }

var _ webdav.ETager = taggedFileInfo{}

func (fi taggedFileInfo) ETag(context.Context) (string, error) {
	return strongETag(fi.FileInfo), nil
}

// splitETagHeader 拆开一个 If-Match / If-None-Match 头。
// 多个同名字段会被 http.Header.Values 合并，这里再按逗号拆。
func splitETagHeader(value string) (star bool, tags []string) {
	for _, item := range strings.Split(value, ",") {
		tag := strings.TrimSpace(item)
		switch {
		case tag == "*":
			star = true
		case tag != "":
			tags = append(tags, tag)
		}
	}
	return star, tags
}

func isWeak(tag string) bool {
	return strings.HasPrefix(tag, "W/") || strings.HasPrefix(tag, "w/")
}

// stripWeakPrefix 只去掉弱比较前缀；两侧都保留引号，比较的是完整 entity-tag。
func stripWeakPrefix(tag string) string {
	if isWeak(tag) {
		return tag[2:]
	}
	return tag
}

// ifMatchSatisfied 按 RFC 7232 §2.3.1 的强比较判定 If-Match。
// 目标不存在时，即使头里列了 ETag 也不成立（只有 * 能匹配任意现存资源）。
func ifMatchSatisfied(header string, exists bool, current string) bool {
	star, tags := splitETagHeader(header)
	if star {
		return exists
	}
	if !exists || current == "" {
		return false
	}
	for _, tag := range tags {
		// 强比较下 W/"x" 永不等于 "x"。
		if isWeak(tag) {
			continue
		}
		if tag == current {
			return true
		}
	}
	return false
}

// ifNoneMatchSatisfied 按 RFC 7232 §2.3.2 的弱比较判定 If-None-Match。
func ifNoneMatchSatisfied(header string, exists bool, current string) bool {
	star, tags := splitETagHeader(header)
	if star {
		return !exists
	}
	if !exists || current == "" {
		return true
	}
	for _, tag := range tags {
		if stripWeakPrefix(tag) == stripWeakPrefix(current) {
			return false
		}
	}
	return true
}

// checkWritePreconditions 在写方法落到文件系统之前校验条件头。
//
// x/net/webdav 的 handlePut / handleDelete 明确留着 If-Match、
// If-None-Match 的 TODO，所以服务端虽然宣称 DAV: 1, 2，客户端拿它做乐观
// 并发控制却永远不会被拒。这里在入口处补上：返回 false 表示已经写出 412，
// 调用方必须立即返回，绝不能让请求继续改文件。
//
// 注意认证、只读、路径与隐藏清单的判定都在调用方之前完成，匿名请求无法靠
// 412 与 404 的差别探测目标是否存在。
func checkWritePreconditions(w http.ResponseWriter, r *http.Request, fs *rootedFS, rel string) bool {
	// MOVE 的 If-Match 作用于源资源（VNote 会带上它做源版本校验）；目标
	// 的 ETag 条件在 If 头里，由 etagLockSystem 处理。
	switch r.Method {
	case http.MethodPut, http.MethodDelete, "MOVE":
	default:
		return true
	}
	ifMatch := strings.Join(r.Header.Values("If-Match"), ",")
	ifNoneMatch := strings.Join(r.Header.Values("If-None-Match"), ",")
	if ifMatch == "" && ifNoneMatch == "" {
		return true
	}

	fi, err := fs.Stat(r.Context(), "/"+rel)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		// 越界 / 权限等文件系统错误交给内层 handler，保持它原来的状态码。
		return true
	}
	current := ""
	if exists {
		current = strongETag(fi)
	}

	failed := (ifMatch != "" && !ifMatchSatisfied(ifMatch, exists, current)) ||
		(ifNoneMatch != "" && !ifNoneMatchSatisfied(ifNoneMatch, exists, current))
	if !failed {
		return true
	}
	// 把当前 ETag 回给客户端，它才能据此决定重试还是放弃；不存在时不要写
	// 一个空 ETag 头——空 ETag 既不是合法实体标签，也会被当成"有但不知道是啥"。
	if current != "" {
		w.Header().Set("ETag", current)
	}
	writeDAVError(w, http.StatusPreconditionFailed, "precondition failed")
	return false
}
