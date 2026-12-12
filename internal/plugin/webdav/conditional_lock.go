package webdav

import (
	"context"
	"os"
	"time"

	"golang.org/x/net/webdav"
)

// etagLockSystem 在 x/net 的锁系统上补上 RFC 4918 §10.4 的 ETag 条件。
//
// x/net 能完整解析 `If: <target> (["etag"])`，但 memLS.lookup 的 TODO
// 让它只看锁令牌（见 lock.go:193）：带 ETag 的条件要么被当成"没有匹配的
// 锁"而回 412，要么被静默忽略。VNote 的同步客户端正是用这个头给 MOVE
// 做目标版本校验——它先写入能力探测文件，再要求「ETag 不匹配必须 412、
// 匹配必须成功」。不补这一层，ClawBench 会被 VNote 判定为不支持同步。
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
		// 带资源标签时 name0 就是标签指向的资源（VNote 的 MOVE 里是目标）；
		// 不带标签时按 RFC 作用于请求 URI，也就是 name0，退化情形用 name1。
		name := name0
		if name == "" {
			name = name1
		}
		fi, err := ls.fs.Stat(context.Background(), name)
		if err != nil {
			// 只有"真的不存在"才有 RFC 4918 §10.4 的语义：普通条件不成立、
			// Not 条件成立。ENOTDIR、权限、越界这些错误说明条件根本没法判定，
			// 一律按失败处理——把它们当成"不存在"会让 Not 条件静默放行。
			if os.IsNotExist(err) && c.Not {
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
