package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// selfSignedServer starts an HTTPS server with a fresh self-signed certificate
// and returns it together with the SHA-256 fingerprint the bridge should
// compute for it.
func selfSignedServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "clawbench-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("key pair: %v", err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, certFingerprint(leaf)
}

func TestNormalizeFingerprintAcceptsCommonForms(t *testing.T) {
	canonical := "AA:BB:CC"
	for _, form := range []string{"AA:BB:CC", "aa:bb:cc", "aabbcc", "aa bb cc", " AA-BB-CC ", "aAbBcC"} {
		if got := normalizeFingerprint(form); got != "aabbcc" {
			t.Fatalf("normalizeFingerprint(%q) = %q, want aabbcc", form, got)
		}
	}
	_ = canonical
}

func TestTLSClientForPinVerifiesExactCertificate(t *testing.T) {
	srv, fp := selfSignedServer(t)

	// Matching pin: the handshake succeeds even though the certificate is self-signed.
	resp, err := tlsClientFor(fp).Get(srv.URL)
	if err != nil {
		t.Fatalf("request with matching pin failed: %v", err)
	}
	_ = resp.Body.Close()

	// A different pin must be rejected with the fingerprint error, not a generic TLS error.
	wrong := "00:00:00:00"
	if _, err := tlsClientFor(wrong).Get(srv.URL); !errors.Is(err, errFingerprintMismatch) {
		t.Fatalf("want errFingerprintMismatch, got %v", err)
	}

	// Without a pin the default verification rejects the self-signed certificate.
	if _, err := tlsClientFor("").Get(srv.URL); err == nil {
		t.Fatal("an unpinned client must not accept a self-signed certificate")
	}
}

func TestFetchServerFingerprintMatchesPinnedClient(t *testing.T) {
	srv, fp := selfSignedServer(t)
	got, err := fetchServerFingerprint(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("fetchServerFingerprint: %v", err)
	}
	if normalizeFingerprint(got) != normalizeFingerprint(fp) {
		t.Fatalf("fingerprint mismatch: %s vs %s", got, fp)
	}
}

func TestFetchServerFingerprintRejectsNonHTTPS(t *testing.T) {
	if _, err := fetchServerFingerprint(context.Background(), "http://127.0.0.1:1"); err == nil {
		t.Fatal("plain HTTP has no certificate to fingerprint")
	}
}

func TestSaveLoadConfigRoundTripAndPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	t.Setenv("CLAWBENCH_BRIDGE_CONFIG", path)

	cfg := config{Server: "https://example.test", DeviceID: "dev-1", Credential: "cred", Name: "office", Fingerprint: "aabbcc"}
	if err := saveConfig(cfg); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("config permissions = %v, want 0600", info.Mode().Perm())
	}
	got, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if got != cfg {
		t.Fatalf("round trip mismatch: %+v vs %+v", got, cfg)
	}
}

func TestLoadConfigRejectsIncompleteFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	t.Setenv("CLAWBENCH_BRIDGE_CONFIG", path)
	if err := os.WriteFile(path, []byte(`{"server":"https://x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(); err == nil {
		t.Fatal("incomplete config must be rejected")
	}
}

func TestProbeTargetRejectsInvalidEndpoint(t *testing.T) {
	reply := probeTarget(context.Background(), wsCommand{ID: "1", Host: "", Port: 22})
	if reply.OK || reply.Error == "" {
		t.Fatalf("empty host must be rejected: %+v", reply)
	}
	reply = probeTarget(context.Background(), wsCommand{ID: "2", Host: "127.0.0.1", Port: 0})
	if reply.OK {
		t.Fatalf("port 0 must be rejected: %+v", reply)
	}
}

func TestProbeTargetReportsReachableAndUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	defer ln.Close()

	reply := probeTarget(context.Background(), wsCommand{ID: "ok", Host: "127.0.0.1", Port: port})
	if !reply.OK || !reply.Reachable {
		t.Fatalf("listening port must be reachable: %+v", reply)
	}

	ln.Close()
	reply = probeTarget(context.Background(), wsCommand{ID: "down", Host: "127.0.0.1", Port: port})
	if !reply.OK || reply.Reachable {
		t.Fatalf("closed port must report reachable=false: %+v", reply)
	}
}

func TestHandleCommandRejectsUnknownType(t *testing.T) {
	reply := handleCommand(context.Background(), wsCommand{ID: "x", Type: "shell"})
	if reply.OK || reply.Error != "unsupported command" {
		t.Fatalf("unknown command type must be rejected: %+v", reply)
	}
}

func TestCmdPairSavesConfigAgainstServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/connections/pair" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"device":{"id":"dev-1","name":"office"},"credential":"cred"}`))
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("CLAWBENCH_BRIDGE_CONFIG", path)

	if err := cmdPair([]string{"--server", srv.URL, "--code", "ABCD", "--name", "office"}); err != nil {
		t.Fatalf("cmdPair: %v", err)
	}
	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.DeviceID != "dev-1" || cfg.Credential != "cred" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

// A pair without --name reports this machine's hostname as the default name.
func TestCmdPairDefaultsToHostname(t *testing.T) {
	var sent struct {
		Name string `json:"name"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/connections/pair" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&sent)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"device":{"id":"dev-1","name":"host"},"credential":"cred"}`))
	}))
	defer srv.Close()
	t.Setenv("CLAWBENCH_BRIDGE_CONFIG", filepath.Join(t.TempDir(), "config.json"))

	if err := cmdPair([]string{"--server", srv.URL, "--code", "ABCD"}); err != nil {
		t.Fatalf("cmdPair: %v", err)
	}
	want := localHostname()
	if want == "" {
		t.Skip("this machine has no hostname to report")
	}
	if sent.Name != want {
		t.Fatalf("pair name = %q, want hostname %q", sent.Name, want)
	}
}

// A reconnect carries the hostname in the WS query so an existing bridge picks
// it up as its default name.
func TestRunWSURLCarriesHostname(t *testing.T) {
	want := localHostname()
	if want == "" {
		t.Skip("this machine has no hostname to report")
	}
	got := runWSURL(config{Server: "https://box.example:20000"})
	if !strings.Contains(got, "name="+url.QueryEscape(want)) {
		t.Fatalf("ws URL %q missing name=%s", got, want)
	}
	if !strings.HasPrefix(got, "wss://box.example:20000/api/connections/device/ws?") {
		t.Fatalf("unexpected ws URL %q", got)
	}
}

func TestCmdStatusAcceptsValidCredential(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer cred" {
			t.Errorf("Authorization = %q, want Bearer cred", got)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("CLAWBENCH_BRIDGE_CONFIG", path)
	if err := saveConfig(config{Server: srv.URL, DeviceID: "dev-1", Credential: "cred"}); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}

	if err := cmdStatus(nil); err != nil {
		t.Fatalf("cmdStatus: %v", err)
	}
}

func TestRunOnceDialsAndClosesResponseBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_ = c.Close(websocket.StatusNormalClosure, "done")
	}))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := runOnce(ctx, config{Server: srv.URL, DeviceID: "dev-1", Credential: "cred"}, wsURL); err == nil {
		t.Fatal("expected a read error after the server closed the connection")
	}
}

// list_interfaces is a read-only command: the server asks which NICs this
// machine has so the UI can let the user pick one before any scan.
func TestListInterfacesCommandReturnsThisMachinesNICs(t *testing.T) {
	reply := handleCommand(context.Background(), wsCommand{ID: "li", Type: "list_interfaces"})
	if !reply.OK {
		t.Fatalf("list_interfaces must succeed: %+v", reply)
	}
	var ifaces []map[string]any
	if err := json.Unmarshal(reply.Result, &ifaces); err != nil {
		t.Fatalf("result must be a JSON array of interfaces: %v (%s)", err, string(reply.Result))
	}
	for _, it := range ifaces {
		if _, ok := it["cidr"].(string); !ok {
			t.Fatalf("interface without cidr: %v", it)
		}
		if _, ok := it["name"].(string); !ok {
			t.Fatalf("interface without name: %v", it)
		}
	}
}

// listen_ports is a read-only command: the server asks this bridge which TCP
// ports are listening on ITS OWN machine (the same list /api/proxy/detect
// returns for the server host). The result is always a JSON array — empty on
// an OS whose socket table this build cannot read, never an error.
func TestListenPortsCommandReturnsOwnListeningPorts(t *testing.T) {
	reply := handleCommand(context.Background(), wsCommand{ID: "lp", Type: "listen_ports"})
	if !reply.OK {
		t.Fatalf("listen_ports must succeed: %+v", reply)
	}
	var ports []map[string]any
	if err := json.Unmarshal(reply.Result, &ports); err != nil {
		t.Fatalf("result must be a JSON array of ports: %v (%s)", err, string(reply.Result))
	}
	for _, p := range ports {
		if _, ok := p["port"].(float64); !ok {
			t.Fatalf("port entry without port number: %v", p)
		}
		if _, ok := p["protocol"].(string); !ok {
			t.Fatalf("port entry without protocol: %v", p)
		}
	}
}
