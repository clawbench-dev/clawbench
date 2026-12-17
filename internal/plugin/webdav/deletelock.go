package webdav

import (
	"strings"
	"sync"
	"time"

	"golang.org/x/net/webdav"
)

// deleteReleasingLS 让成功的 DELETE 顺带释放该路径上的锁。
//
// x/net 的 handleDelete 只确认锁、删文件，删完不管锁；而锁表是进程级内存、
// 客户端不带 Timeout 时锁永不过期。Windows 资源管理器的上传流程是
// PROPFIND → PUT 空文件 → LOCK → DELETE → PUT 真内容，且请求不带 If 令牌：
// DELETE 走的是 x/net 为本次请求建的临时锁（随请求释放），客户端先前 LOCK
// 出来的永久锁留在表里，之后每次 PUT 都被 423 挡掉，直到进程重启。
//
// 所以 DELETE 成功后按路径清掉挂在该资源及其后代上的锁。别的客户端持有、
// 仍在生效的锁会先拦在 Confirm 上，DELETE 拿不到成功状态，不会被误放。
//
// 账本维护一份 token → 锁根的反向索引：Unlock 是 O(1)，不需要每次遍历全部
// 锁根。x/net 在不带 If 头的写请求上也会 Create 一把临时锁并在请求结束
// Unlock——它和常驻锁一样记进索引（语义上「释放这个 DELETE 之前表里的
// 锁」本来就该连它一起放，重复 Unlock 只是 ErrNoSuchLock），区别只是
// Unlock 靠索引直接删，不会把每次 PUT/MKCOL/COPY 都变成一次全表扫描。
type deleteReleasingLS struct {
	webdav.LockSystem
	mu     sync.Mutex
	byRoot map[string]map[string]struct{}
	byTok  map[string]string // token → cleanLockRoot(root)
}

var _ webdav.LockSystem = (*deleteReleasingLS)(nil)

func newDeleteReleasingLS() *deleteReleasingLS {
	return &deleteReleasingLS{
		LockSystem: webdav.NewMemLS(),
		byRoot:     map[string]map[string]struct{}{},
		byTok:      map[string]string{},
	}
}

// Create 记下令牌 → 锁根，供 DELETE 后按路径清理，并记反向索引供 Unlock
// O(1) 删除。
func (ls *deleteReleasingLS) Create(now time.Time, details webdav.LockDetails) (string, error) {
	token, err := ls.LockSystem.Create(now, details)
	if err != nil {
		return "", err
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	root := cleanLockRoot(details.Root)
	if ls.byRoot[root] == nil {
		ls.byRoot[root] = map[string]struct{}{}
	}
	ls.byRoot[root][token] = struct{}{}
	ls.byTok[token] = root
	return token, nil
}

// Unlock 成功时顺手删掉账本里的记录，别让表只增不减。先取内层锁再取自己
// 的锁——内层可能因为 token 已过期返回 ErrNoSuchLock，只有成功才配动账本。
func (ls *deleteReleasingLS) Unlock(now time.Time, token string) error {
	if err := ls.LockSystem.Unlock(now, token); err != nil {
		return err
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	root, ok := ls.byTok[token]
	if !ok {
		return nil
	}
	delete(ls.byTok, token)
	if tokens := ls.byRoot[root]; tokens != nil {
		delete(tokens, token)
		if len(tokens) == 0 {
			delete(ls.byRoot, root)
		}
	}
	return nil
}

// releaseAfterDelete 在 DELETE 成功（2xx）后调用：清掉 path（x/net 口径，
// 相对 DAV 根）自身和后代上的所有锁。返回释放掉的令牌。
func (ls *deleteReleasingLS) releaseAfterDelete(now time.Time, path string) []string {
	path = cleanLockRoot(path)
	ls.mu.Lock()
	var tokens []string
	for root, set := range ls.byRoot {
		if !lockPathMatches(root, path) {
			continue
		}
		for token := range set {
			tokens = append(tokens, token)
		}
	}
	ls.mu.Unlock()
	released := tokens[:0]
	for _, token := range tokens {
		if ls.Unlock(now, token) == nil {
			released = append(released, token)
		}
	}
	return released
}

func cleanLockRoot(root string) string {
	root = strings.TrimSuffix(root, "/")
	if root == "" {
		root = "/"
	}
	if !strings.HasPrefix(root, "/") {
		root = "/" + root
	}
	return root
}

// lockPathMatches 判断锁根是否落在被删除的路径上：自身或其后代。
func lockPathMatches(root, path string) bool {
	root, path = cleanLockRoot(root), cleanLockRoot(path)
	if root == path || path == "/" {
		return true
	}
	return strings.HasPrefix(root, path+"/")
}
