package portregistry

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// startTestServer runs handler on 127.0.0.1:<free port> and returns its addr.
func startTestServer(t *testing.T, handler func(net.Conn)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handler(conn)
		}
	}()
	return ln.Addr().String()
}

// bannerServer greets every connection with banner then closes (an SSH-like
// service: it speaks first, without being asked).
func bannerServer(t *testing.T, banner string) string {
	return startTestServer(t, func(c net.Conn) {
		_, _ = c.Write([]byte(banner))
		_ = c.Close()
	})
}

// httpServer answers any request with a minimal HTTP response.
func httpServer(t *testing.T) string {
	return startTestServer(t, func(c net.Conn) {
		br := bufio.NewReader(c)
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				_ = c.Close()
				return
			}
			if strings.TrimSpace(line) == "" {
				break
			}
		}
		_, _ = c.Write([]byte("HTTP/1.0 200 OK\r\nContent-Length: 0\r\n\r\n"))
		_ = c.Close()
	})
}

// silentServer accepts a connection and never answers (an unknown protocol).
func silentServer(t *testing.T) string {
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	return startTestServer(t, func(c net.Conn) {
		<-done
		_ = c.Close()
	})
}

// tlsServer completes a TLS handshake (an https-like service).
func tlsServer(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}}

	// Wrap the listener rather than the handler: the handshake has to complete
	// on the server side too, otherwise the client's handshake never finishes.
	raw := startTestServer(t, func(c net.Conn) {
		tc := tls.Server(c, cfg)
		_ = tc.SetDeadline(time.Now().Add(2 * time.Second))
		_ = tc.Handshake()
		_ = tc.Close()
	})
	return raw
}

func TestDetectService_SSHBanner(t *testing.T) {
	addr := bannerServer(t, "SSH-2.0-dropbear\r\n")
	assert.Equal(t, ServiceSSH, DetectService(context.Background(), addr))
	// The ssh decision must not wait on the TLS/HTTP probes.
	start := time.Now()
	assert.Equal(t, ServiceSSH, DetectService(context.Background(), addr))
	assert.Less(t, time.Since(start), time.Second)
}

func TestDetectService_HTTPAndHTTPSAndUnknown(t *testing.T) {
	assert.Equal(t, ServiceHTTP, DetectService(context.Background(), httpServer(t)))
	assert.Equal(t, ServiceHTTPS, DetectService(context.Background(), tlsServer(t)))
	assert.Equal(t, "", DetectService(context.Background(), silentServer(t)),
		"a server that says nothing is unknown — the caller shows it as plain TCP")
}

func TestDetectService_RefusedPortIsUnknown(t *testing.T) {
	// A port nobody listens on: the dial fails at once.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	_ = ln.Close()
	assert.Equal(t, "", DetectService(context.Background(), addr))
}

// serviceScheme is what the Host-rewriting reverse proxy uses as its backend
// scheme: only a probed https target needs TLS.
func TestServiceScheme(t *testing.T) {
	assert.Equal(t, "https", serviceScheme(ServiceHTTPS))
	assert.Equal(t, "http", serviceScheme(ServiceHTTP))
	assert.Equal(t, "http", serviceScheme(ServiceSSH))
	assert.Equal(t, "http", serviceScheme(""))
}

// probeAddr picks the server's own viewpoint of a mapping's target: a forward
// mapping's target lives on the server's side, a reverse mapping's does not —
// the server can only reach it through its own loopback listener.
func TestProbeAddr(t *testing.T) {
	fwd := &model.ForwardedPort{Port: 8080, LocalPort: 3000, Host: "10.0.0.5", Direction: model.DirectionForward}
	assert.Equal(t, "10.0.0.5:8080", probeAddr(fwd))

	fwdLocal := &model.ForwardedPort{Port: 8080, LocalPort: 3000, Host: "", Direction: model.DirectionForward}
	assert.Equal(t, "127.0.0.1:8080", probeAddr(fwdLocal))

	rev := &model.ForwardedPort{Port: 22, LocalPort: 2222, Host: "192.168.1.50", Direction: model.DirectionReverse}
	assert.Equal(t, "127.0.0.1:2222", probeAddr(rev))
}

// DetectProtocols probes every enabled TCP mapping, caches the answer (so a
// second pass dials nothing) and never probes a serial or disabled mapping.
func TestDetectProtocols_ProbesCachesAndSkipsSerial(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	var probed []string
	restore := SetServiceDetectorForTest(func(_ context.Context, addr string) string {
		probed = append(probed, addr)
		return ServiceHTTP
	})
	defer restore()

	fwdPort := getFreePort(t)
	localPort, err := r.RegisterMapping(MappingInput{
		Port: fwdPort, Host: "10.0.0.5", Name: "api", Protocol: "tcp",
		Direction: model.DirectionForward,
	})
	require.NoError(t, err)

	got := r.DetectProtocols(context.Background(), false)
	assert.Equal(t, ServiceHTTP, got[localPort])
	assert.Equal(t, []string{net.JoinHostPort("10.0.0.5", strconv.Itoa(fwdPort))}, probed)

	// The answer is cached: the list shows it and a second pass does not dial.
	listed := r.ListPorts()
	var found *model.ForwardedPort
	for i := range listed {
		if listed[i].LocalPort == localPort {
			found = &listed[i]
		}
	}
	require.NotNil(t, found)
	assert.Equal(t, ServiceHTTP, found.DetectedProtocol)

	probed = nil
	r.DetectProtocols(context.Background(), false)
	assert.Empty(t, probed, "an already-probed target must be reused, not re-dialed")

	// force=true probes again.
	r.DetectProtocols(context.Background(), true)
	assert.Len(t, probed, 1)
}

func TestDetectProtocols_SkipsSerialAndDisabled(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	var probed []string
	restore := SetServiceDetectorForTest(func(_ context.Context, addr string) string {
		probed = append(probed, addr)
		return ServiceSSH
	})
	defer restore()

	serialPort := registerSerialBridge(t, r, "dev-1", 60)
	disabledPort, err := r.RegisterMapping(MappingInput{
		Port: getFreePort(t), Host: "10.0.0.6", Name: "off", Protocol: "tcp",
		Direction: model.DirectionForward,
	})
	require.NoError(t, err)
	require.NoError(t, r.SetPortEnabled(disabledPort, false))

	got := r.DetectProtocols(context.Background(), false)
	assert.Empty(t, probed, "a serial mapping has no TCP target and a disabled one is not dialed")
	assert.Empty(t, got)

	// Neither shows a detected protocol on the list either.
	for _, p := range r.ListPorts() {
		if p.LocalPort == serialPort || p.LocalPort == disabledPort {
			assert.Empty(t, p.DetectedProtocol)
		}
	}
}

// A forward non-localhost mapping gets its Host-rewriting reverse proxy started
// against the probed scheme: plain http until the probe says https, then
// resynced onto https.
func TestDetectProtocols_ResyncsReverseProxyScheme(t *testing.T) {
	r := newTestRegistry(t)
	defer r.Stop()

	kind := ServiceHTTP
	restore := SetServiceDetectorForTest(func(_ context.Context, _ string) string { return kind })
	defer restore()

	// Target host must be non-localhost for the proxy to exist at all.
	localPort, err := r.RegisterMapping(MappingInput{
		Port: getFreePort(t), Host: "10.0.0.7", Name: "web", Protocol: "tcp",
		Direction: model.DirectionForward,
	})
	require.NoError(t, err)
	require.True(t, r.HasReverseProxy(localPort))

	r.mu.RLock()
	first := r.proxies[localPort].Protocol()
	r.mu.RUnlock()
	assert.Equal(t, "http", first)

	// The target turns out to speak TLS: the next detection pass flips the
	// proxy onto https (so the Host header is rewritten over TLS, not plain).
	kind = ServiceHTTPS
	r.DetectProtocols(context.Background(), false)

	r.mu.RLock()
	second := r.proxies[localPort]
	r.mu.RUnlock()
	require.NotNil(t, second)
	assert.Equal(t, "https", second.Protocol())

	// An ssh target is still reached over plain http by the Host proxy.
	kind = ServiceSSH
	r.DetectProtocols(context.Background(), true)
	r.mu.RLock()
	third := r.proxies[localPort]
	r.mu.RUnlock()
	require.NotNil(t, third)
	assert.Equal(t, "http", third.Protocol())
}
