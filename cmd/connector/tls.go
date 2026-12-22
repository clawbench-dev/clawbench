package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// errFingerprintMismatch means the server presented a certificate whose
// SHA-256 fingerprint differs from the pinned one. The connector refuses to
// continue: a changed certificate is either a rotation the user must re-approve
// or an interception attempt.
var errFingerprintMismatch = errors.New("server certificate fingerprint does not match the pinned fingerprint")

// normalizeFingerprint reduces a fingerprint to lowercase hex without
// separators so "AA:BB", "aa bb" and "aabb" all compare equal.
func normalizeFingerprint(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	replacer := strings.NewReplacer(":", "", " ", "", "-", "")
	return replacer.Replace(s)
}

// certFingerprint formats a certificate's SHA-256 fingerprint as
// colon-separated uppercase hex — the same form the ClawBench UI shows.
func certFingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	hexStr := strings.ToUpper(hex.EncodeToString(sum[:]))
	parts := make([]string, 0, len(hexStr)/2)
	for i := 0; i+2 <= len(hexStr); i += 2 {
		parts = append(parts, hexStr[i:i+2])
	}
	return strings.Join(parts, ":")
}

// tlsClientFor returns an HTTP client that verifies the server normally, or —
// when a fingerprint is pinned — verifies the leaf certificate against that
// exact fingerprint instead of a CA chain (self-signed servers are the norm on
// a LAN, and the user approved this exact certificate out-of-band).
func tlsClientFor(pin string) *http.Client {
	if normalizeFingerprint(pin) == "" {
		return &http.Client{Timeout: 20 * time.Second}
	}
	want := normalizeFingerprint(pin)
	cfg := &tls.Config{
		// The pin IS the verification: chain/hostname checks cannot succeed for
		// a self-signed certificate. Every handshake is still checked below.
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("server presented no certificate")
			}
			leaf, err := x509.ParseCertificate(rawCerts[0])
			if err != nil {
				return fmt.Errorf("parse server certificate: %w", err)
			}
			if normalizeFingerprint(certFingerprint(leaf)) != want {
				return errFingerprintMismatch
			}
			return nil
		},
	}
	return &http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: cfg,
		},
	}
}

// wsDialOptions builds the WebSocket dial options carrying the device
// credential and, when set, the pinned certificate verification.
func wsDialOptions(pin, credential string) *websocket.DialOptions {
	opts := &websocket.DialOptions{
		HTTPHeader: map[string][]string{"Authorization": {"Bearer " + credential}},
	}
	if normalizeFingerprint(pin) != "" {
		opts.HTTPClient = tlsClientFor(pin)
	}
	return opts
}

// fetchServerFingerprint reads the leaf certificate the server presents at
// baseURL over TLS. This does not trust it — the user compares the printed
// value with the fingerprint shown in the ClawBench UI before pairing.
func fetchServerFingerprint(ctx context.Context, baseURL string) (string, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return "", fmt.Errorf("invalid server URL: %w", err)
	}
	if u.Scheme != "https" {
		return "", errors.New("server URL is not HTTPS; there is no certificate to fingerprint")
	}
	host := u.Host
	if _, _, splitErr := net.SplitHostPort(host); splitErr != nil {
		host = net.JoinHostPort(host, "443")
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	rawConn, err := dialer.DialContext(dctx, "tcp", host)
	if err != nil {
		return "", fmt.Errorf("cannot reach %s: %w", host, err)
	}
	defer rawConn.Close()
	conn := tls.Client(rawConn, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12})
	if err := conn.HandshakeContext(dctx); err != nil {
		return "", fmt.Errorf("TLS handshake failed: %w", err)
	}
	state := conn.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		return "", errors.New("server presented no certificate")
	}
	return certFingerprint(state.PeerCertificates[0]), nil
}
