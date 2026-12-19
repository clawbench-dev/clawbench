package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/portregistry"
	"clawbench/internal/ssh"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeSSHInfoFull_Disabled(t *testing.T) {
	// No SSH server reference set
	origSSH := sshServerRef
	sshServerRef = nil
	defer func() { sshServerRef = origSSH }()

	req := httptest.NewRequest(http.MethodGet, "/api/ssh/info/full", http.NoBody)
	w := httptest.NewRecorder()
	ServeSSHInfoFull(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d", w.Code)
	}

	var result map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to parse JSON: %v", err)
	}
	if result["enabled"] != false {
		t.Errorf("expected enabled=false, got %v", result["enabled"])
	}
}

func TestServeSSHInfoFull_Enabled(t *testing.T) {
	// Set up a ProxyService with a registered port
	origProxy := portregistry.ProxyService
	portregistry.ProxyService = portregistry.NewProxyRegistry(0)
	defer func() {
		portregistry.ProxyService.Stop()
		portregistry.ProxyService = origProxy
	}()
	_, _ = portregistry.ProxyService.RegisterPort(5173, "", "Vite Dev", "http", "")
	_, _ = portregistry.ProxyService.RegisterPort(8080, "", "API", "http", "")

	// Create and set an SSH server reference
	srv := ssh.NewServer(model.PortForwardConfig{Port: 20001}, 20000, "test-password", portregistry.ProxyService)
	if err := srv.InitHostKey(); err != nil {
		t.Fatalf("failed to init host key: %v", err)
	}
	origSSH := sshServerRef
	sshServerRef = srv
	defer func() { sshServerRef = origSSH }()

	req := httptest.NewRequest(http.MethodGet, "/api/ssh/info/full", http.NoBody)
	req.Host = "myserver.com:20000"
	w := httptest.NewRecorder()
	ServeSSHInfoFull(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d; body: %s", w.Code, w.Body.String())
	}

	var result map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to parse JSON: %v", err)
	}

	// Check basic fields
	if result["enabled"] != true {
		t.Errorf("expected enabled=true, got %v", result["enabled"])
	}
	if result["host"] != "myserver.com" {
		t.Errorf("expected host=myserver.com, got %v", result["host"])
	}
	if result["port"] != float64(20001) {
		t.Errorf("expected port=20001, got %v", result["port"])
	}
	if result["username"] != "clawbench" {
		t.Errorf("expected username=clawbench, got %v", result["username"])
	}

	// Check fingerprint is non-empty
	fingerprint, ok := result["fingerprint"].(string)
	if !ok || fingerprint == "" {
		t.Error("expected non-empty fingerprint")
	}

	// Check command contains both ports
	cmd, ok := result["command"].(string)
	if !ok {
		t.Fatalf("expected command to be string, got %v", result["command"])
	}
	if cmd == "" {
		t.Error("expected non-empty command")
	}
	// Command should contain both port forwards
	if !containsStr(cmd, "-L 5173:localhost:5173") {
		t.Errorf("command should contain -L 5173:localhost:5173, got: %s", cmd)
	}
	if !containsStr(cmd, "-L 8080:localhost:8080") {
		t.Errorf("command should contain -L 8080:localhost:8080, got: %s", cmd)
	}
	if !containsStr(cmd, "clawbench@myserver.com") {
		t.Errorf("command should contain clawbench@myserver.com, got: %s", cmd)
	}
	if !containsStr(cmd, "-p 20001") {
		t.Errorf("command should contain -p 20001, got: %s", cmd)
	}
	if !containsStr(cmd, "ssh -N ") {
		t.Errorf("command should start with 'ssh -N ', got: %s", cmd)
	}
}

func TestServeSSHInfoFull_NonLocalhostTarget_UsesReverseProxyRoute(t *testing.T) {
	// When a non-localhost target has a reverse proxy, the SSH -L command should
	// route through the reverse proxy (127.0.0.1:{localPort}) instead of directly
	// to the remote host, so that the Host header is rewritten correctly.
	origProxy := portregistry.ProxyService
	portregistry.ProxyService = portregistry.NewProxyRegistry(0)
	defer func() {
		portregistry.ProxyService.Stop()
		portregistry.ProxyService = origProxy
	}()

	// Register a localhost port (direct connection)
	_, _ = portregistry.ProxyService.RegisterPort(5173, "", "Vite Dev", "http", "")
	// Register a non-localhost port (routed through reverse proxy)
	localPort, _ := portregistry.ProxyService.RegisterPort(8080, "192.168.100.1", "Remote Router", "http", "")

	// Check if reverse proxy started successfully — it may fail on some platforms
	// (e.g., Windows CI where the port might be in use by another service)
	if !portregistry.ProxyService.HasReverseProxy(localPort) {
		t.Skip("reverse proxy did not start (port likely in use), skipping reverse proxy assertions")
	}

	srv := ssh.NewServer(model.PortForwardConfig{Port: 20001}, 20000, "test-password", portregistry.ProxyService)
	if err := srv.InitHostKey(); err != nil {
		t.Fatalf("failed to init host key: %v", err)
	}
	origSSH := sshServerRef
	sshServerRef = srv
	defer func() { sshServerRef = origSSH }()

	req := httptest.NewRequest(http.MethodGet, "/api/ssh/info/full", http.NoBody)
	req.Host = "myserver.com:20000"
	w := httptest.NewRecorder()
	ServeSSHInfoFull(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d; body: %s", w.Code, w.Body.String())
	}

	var result map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to parse JSON: %v", err)
	}

	cmd, ok := result["command"].(string)
	if !ok {
		t.Fatalf("expected command to be string, got %v", result["command"])
	}

	// Localhost port should use direct connection: -L 5173:localhost:5173
	if !containsStr(cmd, "-L 5173:localhost:5173") {
		t.Errorf("command should contain -L 5173:localhost:5173 for localhost target, got: %s", cmd)
	}

	// Non-localhost port should route through reverse proxy: -L 8080:127.0.0.1:8080
	// (NOT -L 8080:192.168.100.1:8080 which would bypass the reverse proxy)
	if !containsStr(cmd, "-L 8080:127.0.0.1:8080") {
		t.Errorf("command should contain -L 8080:127.0.0.1:8080 for reverse proxy route, got: %s", cmd)
	}
	if containsStr(cmd, "192.168.100.1") {
		t.Errorf("command should NOT contain the remote host IP directly (should go through reverse proxy), got: %s", cmd)
	}
}

func TestServeSSHInfoFull_MethodNotAllowed(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/ssh/info/full", http.NoBody)
	w := httptest.NewRecorder()
	ServeSSHInfoFull(w, req)

	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected status 405, got %d", w.Code)
	}
}

func TestServeSSHInfoFull_AutoPort(t *testing.T) {
	// Test that port 0 auto-assigns to mainPort+1
	origProxy := portregistry.ProxyService
	portregistry.ProxyService = portregistry.NewProxyRegistry(0)
	defer func() {
		portregistry.ProxyService.Stop()
		portregistry.ProxyService = origProxy
	}()

	srv := ssh.NewServer(model.PortForwardConfig{Port: 0}, 30000, "test", portregistry.ProxyService)
	if err := srv.InitHostKey(); err != nil {
		t.Fatalf("failed to init host key: %v", err)
	}
	origSSH := sshServerRef
	sshServerRef = srv
	defer func() { sshServerRef = origSSH }()

	req := httptest.NewRequest(http.MethodGet, "/api/ssh/info/full", http.NoBody)
	req.Host = "server:30000"
	w := httptest.NewRecorder()
	ServeSSHInfoFull(w, req)

	var result map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to parse JSON: %v", err)
	}
	if result["port"] != float64(30001) {
		t.Errorf("expected auto-assigned port 30001, got %v", result["port"])
	}
}

func TestServeSSHInfoFull_HostFromHeader(t *testing.T) {
	// Test that host is correctly extracted from various Host header formats
	origProxy := portregistry.ProxyService
	portregistry.ProxyService = portregistry.NewProxyRegistry(0)
	defer func() {
		portregistry.ProxyService.Stop()
		portregistry.ProxyService = origProxy
	}()

	srv := ssh.NewServer(model.PortForwardConfig{Port: 20001}, 20000, "test", portregistry.ProxyService)
	origSSH := sshServerRef
	sshServerRef = srv
	defer func() { sshServerRef = origSSH }()

	tests := []struct {
		name     string
		host     string
		expected string
	}{
		{"host_with_port", "example.com:20000", "example.com"},
		{"host_without_port", "example.com", "example.com"},
		{"ip_with_port", "192.168.1.1:20000", "192.168.1.1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/ssh/info/full", http.NoBody)
			req.Host = tt.host
			w := httptest.NewRecorder()
			ServeSSHInfoFull(w, req)

			var result map[string]interface{}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatalf("failed to parse JSON: %v", err)
			}
			if result["host"] != tt.expected {
				t.Errorf("expected host=%s, got %v", tt.expected, result["host"])
			}
		})
	}
}

func TestServeSSHInfoFull_EmptyPortList(t *testing.T) {
	// When no ports are registered, command should be empty
	origProxy := portregistry.ProxyService
	portregistry.ProxyService = portregistry.NewProxyRegistry(0)
	defer func() {
		portregistry.ProxyService.Stop()
		portregistry.ProxyService = origProxy
	}()

	srv := ssh.NewServer(model.PortForwardConfig{Port: 20001}, 20000, "test", portregistry.ProxyService)
	origSSH := sshServerRef
	sshServerRef = srv
	defer func() { sshServerRef = origSSH }()

	req := httptest.NewRequest(http.MethodGet, "/api/ssh/info/full", http.NoBody)
	req.Host = "server:20000"
	w := httptest.NewRecorder()
	ServeSSHInfoFull(w, req)

	var result map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to parse JSON: %v", err)
	}
	if result["command"] != "" {
		t.Errorf("expected empty command when no ports registered, got: %v", result["command"])
	}
}

func TestServeSSHInfoFull_ConnectionStats_Disabled(t *testing.T) {
	// When SSH is disabled, connectionStats should be nil
	origSSH := sshServerRef
	sshServerRef = nil
	defer func() { sshServerRef = origSSH }()

	req := httptest.NewRequest(http.MethodGet, "/api/ssh/info/full", http.NoBody)
	w := httptest.NewRecorder()
	ServeSSHInfoFull(w, req)

	var result map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to parse JSON: %v", err)
	}
	if result["connectionStats"] != nil {
		t.Errorf("expected connectionStats=nil when SSH disabled, got %v", result["connectionStats"])
	}
}

func TestServeSSHInfoFull_ConnectionStats_Enabled(t *testing.T) {
	// When SSH is enabled but no clients connected, connectionStats should reflect that
	origProxy := portregistry.ProxyService
	portregistry.ProxyService = portregistry.NewProxyRegistry(0)
	defer func() {
		portregistry.ProxyService.Stop()
		portregistry.ProxyService = origProxy
	}()

	srv := ssh.NewServer(model.PortForwardConfig{Port: 20001}, 20000, "test", portregistry.ProxyService)
	if err := srv.InitHostKey(); err != nil {
		t.Fatalf("failed to init host key: %v", err)
	}
	origSSH := sshServerRef
	sshServerRef = srv
	defer func() { sshServerRef = origSSH }()

	req := httptest.NewRequest(http.MethodGet, "/api/ssh/info/full", http.NoBody)
	req.Host = "server:20000"
	w := httptest.NewRecorder()
	ServeSSHInfoFull(w, req)

	var result map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to parse JSON: %v", err)
	}

	stats, ok := result["connectionStats"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected connectionStats to be a map, got %v", result["connectionStats"])
	}
	if stats["connected"] != false {
		t.Errorf("expected connected=false, got %v", stats["connected"])
	}
	if stats["clientCount"] != float64(0) {
		t.Errorf("expected clientCount=0, got %v", stats["clientCount"])
	}
	if stats["activeChannels"] != float64(0) {
		t.Errorf("expected activeChannels=0, got %v", stats["activeChannels"])
	}
}

// helper
func containsStr(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || sub == "" ||
		(s != "" && sub != "" && findSubstr(s, sub)))
}

func findSubstr(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// --- SetSSHServer / GetSSHServer ---

func TestSetSSHServer_GetSSHServer(t *testing.T) {
	// Save and restore original state
	origRef := sshServerRef
	defer func() {
		sshServerMu.Lock()
		sshServerRef = origRef
		sshServerMu.Unlock()
	}()

	// Initially nil
	assert.Nil(t, GetSSHServer())

	// Set a server
	srv := ssh.NewServer(model.PortForwardConfig{Port: 20001}, 20000, "test", nil)
	SetSSHServer(srv)
	assert.Equal(t, srv, GetSSHServer())

	// Reset
	SetSSHServer(nil)
	assert.Nil(t, GetSSHServer())
}

// --- ServeSSHInfo with nil ProxyService ---

func TestServeSSHInfoFull_NilProxyService(t *testing.T) {
	origProxy := portregistry.ProxyService
	portregistry.ProxyService = nil
	defer func() { portregistry.ProxyService = origProxy }()

	srv := ssh.NewServer(model.PortForwardConfig{Port: 20001}, 20000, "test", nil)
	if err := srv.InitHostKey(); err != nil {
		t.Fatalf("failed to init host key: %v", err)
	}
	origSSH := sshServerRef
	sshServerRef = srv
	defer func() { sshServerRef = origSSH }()

	req := httptest.NewRequest(http.MethodGet, "/api/ssh/info/full", http.NoBody)
	req.Host = "server:20000"
	w := httptest.NewRecorder()
	ServeSSHInfoFull(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d", w.Code)
	}

	var result map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to parse JSON: %v", err)
	}
	assert.Equal(t, true, result["enabled"])
	// No ports → command should be empty
	if result["command"] != "" {
		t.Errorf("expected empty command with nil ProxyService, got: %v", result["command"])
	}
}

// --- ServeSSHInfo (public minimal) ---

// The public endpoint exists so Android can discover the tunnel port without a
// cookie. It must expose ONLY that, because anything else is reachable by
// anonymous callers.
func TestServeSSHInfo_MinimalPayloadOnly(t *testing.T) {
	origProxy := portregistry.ProxyService
	portregistry.ProxyService = portregistry.NewProxyRegistry(0)
	defer func() {
		portregistry.ProxyService.Stop()
		portregistry.ProxyService = origProxy
	}()
	_, _ = portregistry.ProxyService.RegisterPort(5173, "internal-db", "DB", "http", "")

	srv := ssh.NewServer(model.PortForwardConfig{Port: 20001}, 20000, "test-password", portregistry.ProxyService)
	if err := srv.InitHostKey(); err != nil {
		t.Fatalf("failed to init host key: %v", err)
	}
	origSSH := sshServerRef
	sshServerRef = srv
	defer func() { sshServerRef = origSSH }()

	req := httptest.NewRequest(http.MethodGet, "/api/ssh/info", http.NoBody)
	req.Host = "myserver.com:20000"
	w := httptest.NewRecorder()
	ServeSSHInfo(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))

	// What Android needs.
	assert.Equal(t, true, result["enabled"])
	assert.Equal(t, float64(20001), result["port"])

	// What must NOT leak: the tunnel command enumerates forwarded ports and
	// their internal target hosts; the fingerprint enables MITM identification;
	// the username and stats are unnecessary.
	for _, leaked := range []string{"command", "fingerprint", "username", "host", "connectionStats"} {
		_, present := result[leaked]
		assert.Falsef(t, present, "public /api/ssh/info must not expose %q", leaked)
	}

	// The internal target host must not appear anywhere in the body.
	assert.NotContains(t, w.Body.String(), "internal-db")
	assert.NotContains(t, w.Body.String(), "ssh -N")
}

func TestServeSSHInfo_DisabledMinimal(t *testing.T) {
	origSSH := sshServerRef
	sshServerRef = nil
	defer func() { sshServerRef = origSSH }()

	req := httptest.NewRequest(http.MethodGet, "/api/ssh/info", http.NoBody)
	w := httptest.NewRecorder()
	ServeSSHInfo(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, false, result["enabled"])
	assert.Equal(t, float64(0), result["port"])
}

// The public endpoint must always report the configured transport, including
// when enabled is false: that is how a native client learns to use h2 after the
// operator switched (with h2 nothing listens on the SSH port, so enabled=false
// alone would read as "port forwarding is broken").
func TestServeSSHInfo_ReportsConfiguredTransport(t *testing.T) {
	origCfg := model.ConfigInstance
	origSSH := sshServerRef
	defer func() {
		model.ConfigInstance = origCfg
		sshServerRef = origSSH
	}()

	srv := ssh.NewServer(model.PortForwardConfig{Port: 20001}, 20000, "pw", nil)

	cases := []struct {
		name      string
		transport string
		ref       *ssh.Server
	}{
		{"ssh with listener up", model.TransportSSH, srv},
		{"h2 with no listener", model.TransportH2, nil},
		{"ssh with bind failed", model.TransportSSH, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := model.Config{}
			cfg.PortForward.Transport = tc.transport
			model.ConfigInstance = cfg
			sshServerRef = tc.ref

			req := httptest.NewRequest(http.MethodGet, "/api/ssh/info", http.NoBody)
			w := httptest.NewRecorder()
			ServeSSHInfo(w, req)

			var result map[string]interface{}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
			assert.Equal(t, tc.transport, result["transport"])
			assert.Equal(t, tc.ref != nil, result["enabled"])
		})
	}
}

func TestServeSSHInfo_MethodNotAllowed(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/ssh/info", http.NoBody)
	w := httptest.NewRecorder()
	ServeSSHInfo(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeSSHInfoFull_IncludesReverseCommand(t *testing.T) {
	origProxy := portregistry.ProxyService
	portregistry.ProxyService = portregistry.NewProxyRegistry(0)
	defer func() {
		portregistry.ProxyService.Stop()
		portregistry.ProxyService = origProxy
	}()

	// A reverse mapping: expose the client's port 3000 on the server's 9000.
	serverPort, err := portregistry.ProxyService.RegisterPort(3000, "", "local svc", "http", model.DirectionReverse)
	require.NoError(t, err)

	srv := ssh.NewServer(model.PortForwardConfig{Port: 20001}, 20000, "test-password", portregistry.ProxyService)
	require.NoError(t, srv.InitHostKey())
	origSSH := sshServerRef
	sshServerRef = srv
	defer func() { sshServerRef = origSSH }()

	req := httptest.NewRequest(http.MethodGet, "/api/ssh/info/full", http.NoBody)
	req.Host = "myserver.com:20000"
	w := httptest.NewRecorder()
	ServeSSHInfoFull(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	cmd, _ := result["command"].(string)

	assert.Contains(t, cmd, fmt.Sprintf("-R %d:localhost:3000", serverPort),
		"reverse mapping must render as -R serverPort:targetHost:clientPort")
	assert.NotContains(t, cmd, fmt.Sprintf("-L %d", serverPort),
		"reverse mapping must not render as a local forward")
}

func TestServeSSHInfoFull_MixedDirectionsRenderBothFlags(t *testing.T) {
	origProxy := portregistry.ProxyService
	portregistry.ProxyService = portregistry.NewProxyRegistry(0)
	defer func() {
		portregistry.ProxyService.Stop()
		portregistry.ProxyService = origProxy
	}()

	fwdPort, err := portregistry.ProxyService.RegisterPort(5173, "", "vite", "http", model.DirectionForward)
	require.NoError(t, err)
	revPort, err := portregistry.ProxyService.RegisterPort(3000, "", "local svc", "http", model.DirectionReverse)
	require.NoError(t, err)

	srv := ssh.NewServer(model.PortForwardConfig{Port: 20001}, 20000, "test-password", portregistry.ProxyService)
	require.NoError(t, srv.InitHostKey())
	origSSH := sshServerRef
	sshServerRef = srv
	defer func() { sshServerRef = origSSH }()

	req := httptest.NewRequest(http.MethodGet, "/api/ssh/info/full", http.NoBody)
	req.Host = "myserver.com:20000"
	w := httptest.NewRecorder()
	ServeSSHInfoFull(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	cmd, _ := result["command"].(string)

	assert.Contains(t, cmd, fmt.Sprintf("-L %d:localhost:5173", fwdPort))
	assert.Contains(t, cmd, fmt.Sprintf("-R %d:localhost:3000", revPort))
}

// --- ClearSSHServer tests ---

func TestClearSSHServer_ClearsMatchingReference(t *testing.T) {
	origSSH := sshServerRef
	defer func() { sshServerRef = origSSH }()

	srv := ssh.NewServer(model.PortForwardConfig{Port: 20001}, 20000, "pw", nil)
	SetSSHServer(srv)

	ClearSSHServer(srv)

	assert.Nil(t, GetSSHServer(), "the published server should have been cleared")
}

func TestClearSSHServer_LeavesSuccessorUntouched(t *testing.T) {
	// The bind failure that clears the reference runs asynchronously. If a
	// hot-reload installed a successor in the meantime, the late failure must
	// not unpublish the healthy server — otherwise /api/ssh/info reports
	// "disabled" while the tunnel actually works.
	origSSH := sshServerRef
	defer func() { sshServerRef = origSSH }()

	failed := ssh.NewServer(model.PortForwardConfig{Port: 20001}, 20000, "pw", nil)
	successor := ssh.NewServer(model.PortForwardConfig{Port: 20002}, 20000, "pw", nil)

	SetSSHServer(successor)
	ClearSSHServer(failed) // the late failure of the *previous* server

	assert.Same(t, successor, GetSSHServer(), "a late failure must not unpublish its successor")
}

func TestClearSSHServer_NilReferenceIsNoop(t *testing.T) {
	origSSH := sshServerRef
	defer func() { sshServerRef = origSSH }()

	SetSSHServer(nil)
	srv := ssh.NewServer(model.PortForwardConfig{Port: 20001}, 20000, "pw", nil)

	ClearSSHServer(srv) // must not panic

	assert.Nil(t, GetSSHServer())
}

// TestServeSSHInfo_ReportsDisabledAfterBindFailure pins the user-visible
// symptom: a server whose listener never bound must not be published, or
// /api/ssh/info advertises a port nothing is listening on and the port-forward
// connectivity test dials a dead port.
func TestServeSSHInfo_ReportsDisabledAfterBindFailure(t *testing.T) {
	origSSH := sshServerRef
	defer func() { sshServerRef = origSSH }()

	srv := ssh.NewServer(model.PortForwardConfig{Port: 20001}, 20000, "pw", nil)
	SetSSHServer(srv)
	ClearSSHServer(srv)

	req := httptest.NewRequest(http.MethodGet, "/api/ssh/info", http.NoBody)
	w := httptest.NewRecorder()
	ServeSSHInfo(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, false, result["enabled"], "a server that failed to bind must not be advertised")
}
