package webdav

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"clawbench/internal/model"
)

// gateReader 在第一次被读时通知并阻塞，用来把 PUT 的请求体卡在传输中途。
type gateReader struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func newGateReader(t *testing.T) *gateReader {
	t.Helper()
	g := &gateReader{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { g.open() })
	return g
}

func (g *gateReader) Read([]byte) (int, error) {
	g.once.Do(func() { close(g.started) })
	<-g.release
	return 0, io.EOF
}

func (g *gateReader) open() {
	g.once.Do(func() { close(g.started) })
	select {
	case <-g.release:
	default:
		close(g.release)
	}
}

// 一个路径上的大文件上传不能挡住其它路径的写：锁必须按路径分，而不是进程级
// 一把。全局锁下这个用例会一直等到 gate 放开。
func TestWriteLock_DifferentPathsDoNotBlock(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))

	gate := newGateReader(t)
	slowDone := make(chan int, 1)
	slowExited := make(chan struct{})
	go func() {
		defer close(slowExited)
		req := httptest.NewRequest(http.MethodPut, "/dav/slow.bin", gate)
		req.SetBasicAuth(model.DefaultWebDAVUsername, "s3cret")
		rec := httptest.NewRecorder()
		handler(rec, req)
		slowDone <- rec.Code
	}()
	// 断言失败提前返回时也要让慢请求退出，否则临时目录会被它继续写。
	t.Cleanup(func() {
		gate.open()
		select {
		case <-slowExited:
		case <-time.After(5 * time.Second):
		}
	})

	select {
	case <-gate.started:
	case <-time.After(5 * time.Second):
		t.Fatal("slow PUT never reached the body copy")
	}

	fastDone := make(chan int, 1)
	go func() {
		rec := doDAVRequest(t, http.MethodPut, "/dav/fast.txt", "ok", nil)
		fastDone <- rec.Code
	}()
	select {
	case code := <-fastDone:
		if code != http.StatusCreated && code != http.StatusNoContent {
			t.Fatalf("fast PUT: got %d, want 201/204", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PUT 到另一个文件被大文件上传挡住了")
	}

	gate.open()
	select {
	case <-slowDone:
	case <-time.After(5 * time.Second):
		t.Fatal("slow PUT did not finish after the body was released")
	}
}

// 同一路径上的写仍然串行：If-None-Match: * 的并发创建只能成功一个。
func TestWriteLock_SamePathSerializes(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))

	const n = 8
	var wg sync.WaitGroup
	results := make([]int, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := doDAVRequest(t, http.MethodPut, "/dav/same.txt", "body", map[string]string{
				"If-None-Match": "*",
			})
			results[i] = rec.Code
		}(i)
	}
	wg.Wait()

	created := 0
	for _, code := range results {
		switch code {
		case http.StatusCreated, http.StatusNoContent:
			created++
		case http.StatusPreconditionFailed:
		default:
			t.Fatalf("unexpected status %d in %v", code, results)
		}
	}
	if created != 1 {
		t.Fatalf("created %d times, want exactly 1: %v", created, results)
	}
}

// 两个方向相反的 MOVE 各自要两条路径的锁，必须按同一顺序取，否则互相等死。
func TestPathWriteLocks_NoDeadlockOnReversedOrder(t *testing.T) {
	l := &pathWriteLocks{held: map[string]*pathWriteLock{}}
	var wg sync.WaitGroup
	for _, names := range [][]string{{"a", "b"}, {"b", "a"}} {
		wg.Add(1)
		go func(names []string) {
			defer wg.Done()
			release := l.acquire(names...)
			release()
		}(names)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("acquire deadlocked on reversed path order")
	}
}

// 重复的路径只取一次锁，释放后计数归零、条目被清掉。
func TestPathWriteLocks_DedupesAndCleansUp(t *testing.T) {
	l := &pathWriteLocks{held: map[string]*pathWriteLock{}}
	release := l.acquire("x", "x", "y")
	release()

	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.held) != 0 {
		t.Fatalf("held map not cleaned up: %v", l.held)
	}
}

// writeLockNames 只对会改文件的方返回目标，MOVE 还要带上 Destination。
func TestWriteLockNames(t *testing.T) {
	move := func(dst string) *http.Request {
		r := httptest.NewRequest("MOVE", "/dav/a.md", http.NoBody)
		if dst != "" {
			r.Header.Set("Destination", dst)
		}
		return r
	}
	cases := []struct {
		name string
		req  *http.Request
		want []string
	}{
		{"put", httptest.NewRequest(http.MethodPut, "/dav/a.md", http.NoBody), []string{"a.md"}},
		{"delete", httptest.NewRequest(http.MethodDelete, "/dav/a.md", http.NoBody), []string{"a.md"}},
		{"get", httptest.NewRequest(http.MethodGet, "/dav/a.md", http.NoBody), nil},
		{"propfind", httptest.NewRequest("PROPFIND", "/dav/a.md", http.NoBody), nil},
		{"move", move("http://example.com/dav/b.md"), []string{"a.md", "b.md"}},
		{"move without destination", move(""), []string{"a.md"}},
		{"move foreign host", move("http://other.example/dav/b.md"), []string{"a.md"}},
		{"move outside prefix", move("http://example.com/other/b.md"), []string{"a.md"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := writeLockNames(c.req, "a.md")
			if len(got) != len(c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("got %v, want %v", got, c.want)
				}
			}
		})
	}
}
