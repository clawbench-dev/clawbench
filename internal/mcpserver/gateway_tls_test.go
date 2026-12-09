package mcpserver

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

	gw := NewGateway(srv.URL, dir)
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

	gw := NewGateway(srv.URL, dir)
	var out map[string]string
	err := gw.Get(context.Background(), "/api/health", &out)
	require.Error(t, err, "没有可信任证书时必须拒绝，不能 InsecureSkipVerify")
}

// TestNewGatewayTransportHTTPIsDefault：http 时不需要自定义 TLS。
func TestGatewayHTTPTransportIsDefault(t *testing.T) {
	gw := NewGateway("http://127.0.0.1:1", t.TempDir())
	require.NotNil(t, gw.client.Transport)
}
