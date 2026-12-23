package mcpserver

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/require"
)

// TestGatewayTrustsSelfSignedHTTPS：主进程用自签证书开 HTTPS 时，网关应能连通，
// 而不是 x509 "certificate signed by unknown authority"。
func TestGatewayTrustsSelfSignedHTTPS(t *testing.T) {
	dir := t.TempDir()
	certDir := filepath.Join(dir, "config", "tls")
	ips, dns := model.LocalTLSSANs()
	certs, err := model.GenerateSelfSignedCert(certDir, ips, dns)
	require.NoError(t, err)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"app": "clawbench"})
	}))
	// httptest 默认自签证书的 SAN 未必覆盖 127.0.0.1 的端口场景，这里用我们
	// 生成的那对（LocalTLSSANs 保证覆盖本机 IP）。
	pair, err := tls.LoadX509KeyPair(certs.CertFile, certs.KeyFile)
	require.NoError(t, err)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "mcp-gateway.json"),
		[]byte(`{"token":"t","base_url":"`+srv.URL+`"}`), 0o600))

	gw := NewGateway(srv.URL, dir, "", "")
	var out map[string]string
	require.NoError(t, gw.Get(context.Background(), "/api/health", &out), "应信任自签证书")
	require.Equal(t, "clawbench", out["app"])
}

// TestGatewayHTTPSWithoutTrustFails：证书目录不存在时不能悄悄放行——
// 没有 InsecureSkipVerify，连接必须失败。
func TestGatewayHTTPSWithoutTrustFails(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"app": "x"})
	}))
	t.Cleanup(srv.Close)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mcp-gateway.json"),
		[]byte(`{"token":"t","base_url":"`+srv.URL+`"}`), 0o600))

	gw := NewGateway(srv.URL, dir, "", "")
	var out map[string]string
	err := gw.Get(context.Background(), "/api/health", &out)
	require.Error(t, err, "没有可信任证书时必须拒绝，不能 InsecureSkipVerify")
}

// TestNewGatewayTransportHTTPIsDefault：http 时不需要自定义 TLS。
func TestGatewayHTTPTransportIsDefault(t *testing.T) {
	gw := NewGateway("http://127.0.0.1:1", t.TempDir(), "", "")
	require.NotNil(t, gw.client.Transport)
}

// TestGatewayHTTPSDomainCertOnLoopback：证书是域名证书（SAN 里没有 127.0.0.1）时，
// 网关仍然要能通过 127.0.0.1 回调成功。
//
// 这是线上真实故障：服务开着 HTTPS、证书是 xulongzhe.top，主进程把 base_url 写成
// https://127.0.0.1:20000，链能验过但名字对不上，报
// "certificate is valid for xulongzhe.top, not 127.0.0.1"，整套 MCP 工具全挂。
// 修法是连接照旧走回环，只把校验用的名字换成证书里的域名。
func TestGatewayHTTPSDomainCertOnLoopback(t *testing.T) {
	dir := t.TempDir()
	certDir := filepath.Join(dir, "config", "tls")
	// 只给域名，不给 IP —— 复现「证书不覆盖 127.0.0.1」。
	certs, err := model.GenerateSelfSignedCert(certDir, nil, []string{"clawbench.test"})
	require.NoError(t, err)

	pair, err := tls.LoadX509KeyPair(certs.CertFile, certs.KeyFile)
	require.NoError(t, err)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"app": "clawbench"})
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	// 把 httptest 的随机端口换成 127.0.0.1，模拟主进程写下的 base_url。
	_, port, splitErr := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
	require.NoError(t, splitErr)
	baseURL := "https://127.0.0.1:" + port

	require.NoError(t, os.WriteFile(filepath.Join(dir, "mcp-gateway.json"),
		[]byte(`{"token":"t","base_url":"`+baseURL+`"}`), 0o600))

	gw := NewGateway(baseURL, dir, "", "")
	var out map[string]string
	require.NoError(t, gw.Get(context.Background(), "/api/health", &out),
		"证书只写了域名时，回环地址也要能连通")
	require.Equal(t, "clawbench", out["app"])
}

// TestGatewayHTTPSLoopbackStillVerifies：换名字不等于放行——信任目录里没有
// 这张证书时仍然必须失败。
func TestGatewayHTTPSLoopbackStillVerifies(t *testing.T) {
	dir := t.TempDir()
	certDir := filepath.Join(dir, "config", "tls")
	certs, err := model.GenerateSelfSignedCert(certDir, nil, []string{"other.test"})
	require.NoError(t, err)

	pair, err := tls.LoadX509KeyPair(certs.CertFile, certs.KeyFile)
	require.NoError(t, err)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	// 换一个数据目录：网关的信任目录里没有这张证书。
	trustDir := t.TempDir()
	_, port, splitErr := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
	require.NoError(t, splitErr)
	baseURL := "https://127.0.0.1:" + port
	require.NoError(t, os.WriteFile(filepath.Join(trustDir, "mcp-gateway.json"),
		[]byte(`{"token":"t","base_url":"`+baseURL+`"}`), 0o600))

	gw := NewGateway(baseURL, trustDir, "", "")
	err = gw.Get(context.Background(), "/api/health", nil)
	require.Error(t, err, "信任目录里没有这张证书时必须拒绝")
}
