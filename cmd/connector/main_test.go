package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// selfSignedServer starts an HTTPS server with a fresh self-signed certificate
// and returns it together with the SHA-256 fingerprint the connector should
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
	t.Setenv("CLAWBENCH_CONNECTOR_CONFIG", path)

	cfg := config{Server: "https://example.test", DeviceID: "dev-1", Credential: "cred", Name: "office", Fingerprint: "aabbcc"}
	if err := saveConfig(cfg); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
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
	t.Setenv("CLAWBENCH_CONNECTOR_CONFIG", path)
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
