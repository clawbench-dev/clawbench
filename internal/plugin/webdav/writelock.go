package webdav

import (
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
)

// writeLocks 按路径串行化「条件判定 + 落盘」。
//
// 两个并发的 If-None-Match: * 如果各自 Stat 到"不存在"再各自写入，就都通过
// 了——看起来实现了条件请求，实际上挡不住并发覆盖。所以判定与写入必须在同
// 一把锁里。锁按目标路径分，而不是整个进程一把：上传一个几百兆的文件时，只
// 有同一个文件上的写会排队，其它路径照常，否则整台共享会被一次同步卡死。
var writeLocks = &pathWriteLocks{held: map[string]*pathWriteLock{}}

type pathWriteLocks struct {
	mu   sync.Mutex
	held map[string]*pathWriteLock
}

type pathWriteLock struct {
	mu   sync.Mutex
	refs int
}

// acquire 为本次请求的写入目标加锁，返回解锁函数；这个方法不需要串行化时
// 返回 nil。
func acquireWriteLock(r *http.Request, rel string) func() {
	names := writeLockNames(r, rel)
	if len(names) == 0 {
		return nil
	}
	return writeLocks.acquire(names...)
}

// writeLockNames 列出必须与落盘同处一个临界区的路径。
//
// PUT / DELETE 是请求路径本身；MOVE 还会替换目标，所以两条路径都要锁。
// 目标解析失败时只锁源：内层 handler 在碰文件之前就会用同一个 Destination
// 头报错，不存在被绕过的情况。
func writeLockNames(r *http.Request, rel string) []string {
	switch r.Method {
	case http.MethodPut, http.MethodDelete:
		return []string{rel}
	case "MOVE":
		names := []string{rel}
		if dst, ok := moveDestinationPath(r); ok {
			names = append(names, dst)
		}
		return names
	}
	return nil
}

// moveDestinationPath 按 x/net handleCopyMove 的同一套口径解析目标路径。
func moveDestinationPath(r *http.Request) (string, bool) {
	hdr := r.Header.Get("Destination")
	if hdr == "" {
		return "", false
	}
	u, err := url.Parse(hdr)
	if err != nil {
		return "", false
	}
	if u.Host != "" && u.Host != r.Host {
		return "", false
	}
	if !strings.HasPrefix(u.Path, davPrefix) {
		return "", false
	}
	dst, ok := cleanRequestPath(strings.TrimPrefix(u.Path, davPrefix))
	if !ok || dst == "" {
		return "", false
	}
	return dst, true
}

// acquire 先排序去重再按顺序加锁：两个方向相反的 MOVE（A→B 与 B→A）如果各
// 自按请求顺序加锁会互相等死。
func (l *pathWriteLocks) acquire(names ...string) func() {
	sorted := make([]string, 0, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)

	locks := make([]*pathWriteLock, len(sorted))
	for i, name := range sorted {
		locks[i] = l.ref(name)
	}
	for _, lk := range locks {
		lk.mu.Lock()
	}
	return func() {
		for i := len(locks) - 1; i >= 0; i-- {
			locks[i].mu.Unlock()
			l.unref(sorted[i])
		}
	}
}

// ref 取一个路径的锁条目并计数。计数归零就删掉，否则共享目录用久了，这张表
// 会按访问过的文件名一直长。
func (l *pathWriteLocks) ref(name string) *pathWriteLock {
	l.mu.Lock()
	defer l.mu.Unlock()
	lk := l.held[name]
	if lk == nil {
		lk = &pathWriteLock{}
		l.held[name] = lk
	}
	lk.refs++
	return lk
}

func (l *pathWriteLocks) unref(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	lk := l.held[name]
	if lk == nil {
		return
	}
	lk.refs--
	if lk.refs == 0 {
		delete(l.held, name)
	}
}
