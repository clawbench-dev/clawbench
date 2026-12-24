package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	lanscanbroker "clawbench/internal/lanscan/broker"
)

// scanPushLog is the push record with its own mutex: the push hook runs on the
// broker's goroutine while the test reads it from Eventually — a plain slice
// there is a data race (the race detector flagged it).
type scanPushLog struct {
	mu   sync.Mutex
	cmds []lanscanbroker.Command
}

func (p *scanPushLog) add(ev lanscanbroker.Command) {
	p.mu.Lock()
	p.cmds = append(p.cmds, ev)
	p.mu.Unlock()
}

func (p *scanPushLog) snapshot() []lanscanbroker.Command {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]lanscanbroker.Command(nil), p.cmds...)
}

// withFakeScanBroker 把进程级扫描通道换成可控的测试版，返回它的「推送」记录。
func withFakeScanBroker(t *testing.T, clients ...string) *scanPushLog {
	t.Helper()
	orig := lanscanbroker.Default()
	b := lanscanbroker.NewBroker()
	lanscanbroker.SetDefaultForTest(b)
	t.Cleanup(func() { lanscanbroker.SetDefaultForTest(orig) })

	pushed := &scanPushLog{}
	clientsCopy := append([]string(nil), clients...)
	online := map[string]bool{}
	for _, c := range clientsCopy {
		online[c] = true
	}
	restore := b.SetHooksForTest(
		func() []string { return clientsCopy },
		func(id string) bool { return online[id] },
		func(_ string, ev lanscanbroker.Command) bool {
			pushed.add(ev)
			return true
		},
		2*time.Second,
	)
	t.Cleanup(restore)
	return pushed
}

func TestServeProxyLanScanRequiresPost(t *testing.T) {
	w := callHandler(ServeProxyLanScan, httptest.NewRequest(http.MethodGet, "/api/proxy/lan-scan", http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// TestServeProxyLanScanRejectsForeignSubnet 钉住「只允许扫本机网卡所在网段」。
func TestServeProxyLanScanRejectsForeignSubnet(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/proxy/lan-scan", strings.NewReader(`{"cidr":"8.8.8.0/24"}`))
	req.Header.Set("Content-Type", "application/json")
	w := callHandler(ServeProxyLanScan, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "8.8.8.0/24")
}

func TestServeProxyLanScanRejectsUnknownWhere(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/proxy/lan-scan", strings.NewReader(`{"where":"galaxy"}`))
	req.Header.Set("Content-Type", "application/json")
	w := callHandler(ServeProxyLanScan, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestServeProxyLanScanClientNoOnlineClient 钉住「没有在线客户端」是 409 + 一句能指导用户的话，
// 不是 403（403 会被模型读成「我没权限」，于是它不再试，用户也看不到该做的那一步）。
func TestServeProxyLanScanClientNoOnlineClient(t *testing.T) {
	withFakeScanBroker(t) // 一台在线客户端都没有

	req := httptest.NewRequest(http.MethodPost, "/api/proxy/lan-scan", strings.NewReader(`{"where":"client"}`))
	req.Header.Set("Content-Type", "application/json")
	w := callHandler(ServeProxyLanScan, req)
	assert.Equal(t, http.StatusConflict, w.Code)
	// 文案随语言走，钉住 msgKey（客户端据此/测试据此认这一种失败）。
	assert.Contains(t, w.Body.String(), "LanScanNoClient")
}

// TestServeProxyLanScanClientRoundTrip 走完一遍客户端代扫：推事件 → 客户端交回 → 200。
func TestServeProxyLanScanClientRoundTrip(t *testing.T) {
	pushed := withFakeScanBroker(t, "client-1")

	type resp struct {
		code int
		body string
	}
	done := make(chan resp, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/api/proxy/lan-scan", strings.NewReader(`{"where":"client","cidr":"192.168.1.0/24"}`))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(context.Background())
		w := callHandler(ServeProxyLanScan, req)
		done <- resp{code: w.Code, body: w.Body.String()}
	}()

	// 等事件推出来，拿到 id，再以客户端身份交回结果。
	var cmd lanscanbroker.Command
	require.Eventually(t, func() bool {
		got := pushed.snapshot()
		if len(got) == 0 {
			return false
		}
		cmd = got[0]
		return true
	}, time.Second, 5*time.Millisecond)
	assert.Equal(t, "192.168.1.0/24", cmd.CIDR)

	body := `{"id":"` + cmd.ID + `","ok":true,"result":{"subnet":"192.168.1.0/24","scanned":254,"truncated":false,"elapsed_ms":5,` +
		`"devices":[{"ip":"192.168.1.10","ports":[{"port":8080,"protocol":"http"}]}]}}`
	resReq := httptest.NewRequest(http.MethodPost, "/api/proxy/lan-scan-result", strings.NewReader(body))
	resReq.Header.Set("Content-Type", "application/json")
	resW := callHandler(ServeProxyLanScanResult, resReq)
	require.Equal(t, http.StatusOK, resW.Code)

	select {
	case r := <-done:
		assert.Equal(t, http.StatusOK, r.code, r.body)
		assert.Contains(t, r.body, "192.168.1.10")
	case <-time.After(2 * time.Second):
		t.Fatal("交回结果后 /api/proxy/lan-scan 还在等")
	}
}

// TestServeProxyLanScanResultUnknownID 钉住「重复交回 / 不存在的 id」都是 404。
func TestServeProxyLanScanResultUnknownID(t *testing.T) {
	withFakeScanBroker(t, "client-1")
	req := httptest.NewRequest(http.MethodPost, "/api/proxy/lan-scan-result", strings.NewReader(`{"id":"nope","ok":true}`))
	req.Header.Set("Content-Type", "application/json")
	w := callHandler(ServeProxyLanScanResult, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeProxyLanScanResultRequiresID(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/proxy/lan-scan-result", strings.NewReader(`{"ok":true}`))
	req.Header.Set("Content-Type", "application/json")
	w := callHandler(ServeProxyLanScanResult, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeProxyLanInterfaces(t *testing.T) {
	w := callHandler(ServeProxyLanInterfaces, httptest.NewRequest(http.MethodGet, "/api/proxy/lan-interfaces", http.NoBody))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"interfaces"`)
}
