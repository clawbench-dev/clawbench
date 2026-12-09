package webdav

import (
	"context"
	"time"

	"golang.org/x/net/webdav"
)

// etagLockSystem 在 x/net 的锁系统上补上 RFC 4918 §10.4 的 ETag 条件。
//
// x/net 能完整解析 `If: <target> (["etag"])`，但 memLS.lookup 的 TODO
// 让它只看锁令牌（见 lock.go:193）：带 ETag 的条件要么被当成"没有匹配的
// 锁"而回 412，要么被静默忽略。RFC 4918 §10.4 允许客户端用资源标签做
// 乐观并发校验（MOVE 的目标版本检查是典型用法）：不匹配必须 412、
// 匹配必须成功。不补这一层，带标签的条件请求得不到正确结果。
//
// 锁令牌条件原样交给内层，ETag 条件在这里按当前文件状态判定。
type etagLockSystem struct {
	webdav.LockSystem
	fs *rootedFS
}

var _ webdav.LockSystem = (*etagLockSystem)(nil)

func (ls *etagLockSystem) Confirm(now time.Time, name0, name1 string, conditions ...webdav.Condition) (func(), error) {
	var tokens []webdav.Condition
	for _, c := range conditions {
		if c.ETag == "" {
			tokens = append(tokens, c)
			continue
		}
		// 带资源标签时 name0 就是标签指向的资源（x/net 的 confirmLocks
		// 把它解成 name0）；不带标签时按 RFC 作用于请求 URI，
		// 也就是 name0，退化情形用 name1。
		name := name0
		if name == "" {
			name = name1
		}
		fi, err := ls.fs.Stat(context.Background(), name)
		if err != nil {
			// Not 条件在"资源不存在"时成立；普通条件则不成立。
			if c.Not {
				continue
			}
			return nil, webdav.ErrConfirmationFailed
		}
		// If 头里的 ETag 用弱比较（RFC 4918 §10.4 / RFC 7232 §2.3.2）。
		matched := stripWeakPrefix(c.ETag) == stripWeakPrefix(strongETag(fi))
		if c.Not {
			matched = !matched
		}
		if !matched {
			return nil, webdav.ErrConfirmationFailed
		}
	}

	// 只有 ETag 条件时没有锁可确认：返回空 release，让请求继续。
	if len(tokens) == 0 {
		return func() {}, nil
	}
	return ls.LockSystem.Confirm(now, name0, name1, tokens...)
}
