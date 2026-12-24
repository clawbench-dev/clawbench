package portregistry

import (
	"context"
	"crypto/tls"
	"net"
	"strings"
	"time"
)

// What a mapping's target can be detected as speaking, and the two schemes a
// server-side reverse proxy can use to reach it.
//
// A mapping's stored Protocol is only "tcp" / "serial" (see
// model.NormalizeProtocol). Whether a tcp target actually speaks http, https or
// ssh is a property of the service behind it, not of the mapping: it is probed
// on demand (DetectService) and cached, and only drives the UI badge and which
// scheme is used to open the mapped port.
const (
	ServiceHTTP  = "http"
	ServiceHTTPS = "https"
	ServiceSSH   = "ssh"
)

// Detection budgets. They must stay short: one probe can dial three times (a
// banner read, a TLS handshake, an HTTP request) and a server that accepts TCP
// but never says anything burns the full read timeout of each.
const (
	detectDialTimeout   = 1200 * time.Millisecond
	detectReadTimeout   = 600 * time.Millisecond
	detectTLSHandshake  = 800 * time.Millisecond
	detectSchemeDial    = 400 * time.Millisecond
	detectSchemeHandsk  = 500 * time.Millisecond
	detectBannerMaxByte = 64
)

// DetectService probes addr (host:port) and reports what the target speaks, or
// "" when it cannot tell (the port does not answer, or it is some other
// protocol — the caller then treats it as a plain TCP endpoint).
//
// The order matters: a service that greets first (SSH) is recognized from its
// banner without sending anything; a quiet one is asked, TLS first because an
// https port answers a plain HTTP request with garbage.
func DetectService(ctx context.Context, addr string) string {
	if kind := readBanner(ctx, addr); kind != "" {
		return kind
	}
	if speaksTLS(ctx, addr, detectTLSHandshake) {
		return ServiceHTTPS
	}
	if speaksHTTP(ctx, addr) {
		return ServiceHTTP
	}
	return ""
}

// readBanner dials addr and reads whatever the peer says first, without
// sending anything. Only a banner that already names the service counts:
// "SSH-" (the SSH identification string) or "HTTP/" (a server that answers
// before being asked).
func readBanner(ctx context.Context, addr string) string {
	conn, err := (&net.Dialer{Timeout: detectDialTimeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return ""
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetReadDeadline(time.Now().Add(detectReadTimeout))
	buf := make([]byte, detectBannerMaxByte)
	n, _ := conn.Read(buf)
	if n <= 0 {
		return ""
	}
	got := string(buf[:n])
	switch {
	case strings.HasPrefix(got, "SSH-"):
		return ServiceSSH
	case strings.HasPrefix(got, "HTTP/"):
		return ServiceHTTP
	}
	return ""
}

// speaksTLS reports whether a TLS handshake with addr completes.
func speaksTLS(ctx context.Context, addr string, budget time.Duration) bool {
	conn, err := (&net.Dialer{Timeout: detectDialTimeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(budget))
	tlsConn := tls.Client(conn, &tls.Config{InsecureSkipVerify: true}) //nolint:gosec // 内网目标自签名证书，只判握手成不成
	return tlsConn.HandshakeContext(ctx) == nil
}

// speaksHTTP sends a minimal HEAD request and reports whether the answer is an
// HTTP status line.
func speaksHTTP(ctx context.Context, addr string) bool {
	conn, err := (&net.Dialer{Timeout: detectDialTimeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(detectReadTimeout))
	req := "HEAD / HTTP/1.0\r\nHost: " + addr + "\r\nConnection: close\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		return false
	}
	buf := make([]byte, detectBannerMaxByte)
	n, _ := conn.Read(buf)
	return n > 0 && strings.HasPrefix(string(buf[:n]), "HTTP/")
}

// serviceScheme maps a detected service to the scheme used to build a URL for
// it: only HTTPS needs TLS, everything else (including an unknown service) is
// reached as plain HTTP.
func serviceScheme(service string) string {
	if service == ServiceHTTPS {
		return ServiceHTTPS
	}
	return ServiceHTTP
}
