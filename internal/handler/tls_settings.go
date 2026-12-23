// HTTPS certificate settings: status + one-click self-signed generation.
//
// The CLI (`clawbench --gen-cert`) came first because it was the shortest path
// to a working HTTPS listener. But the people who need it are the ones who
// never open a terminal — and the certificate has to be regenerated whenever
// the machine's address changes, which is exactly when nobody is at a shell.
// So the same generator is exposed here and driven from the settings panel.
package handler

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"clawbench/internal/model"
)

// servingTLSCert is the leaf certificate THIS process was started with. The
// files on disk can be replaced at any time (the settings panel generates a
// new pair that only takes effect after a restart), so anything that pins
// "the certificate this server presents" (the pairing command) must use what
// the listener actually serves, not whatever is on disk right now.
var servingTLSCert struct {
	fingerprint string
	selfSigned  bool
}

// SetServingTLSCert records the certificate file the HTTPS listener was
// started with. Called once at startup; "" (plain HTTP) clears it.
func SetServingTLSCert(certFile string) {
	leaf := parseLeaf(certFile)
	if leaf == nil {
		servingTLSCert = struct {
			fingerprint string
			selfSigned  bool
		}{}
		return
	}
	servingTLSCert.fingerprint = certFingerprint(leaf)
	servingTLSCert.selfSigned = isSelfSignedLeaf(leaf)
}

// tlsStatusResponse is what both endpoints return: enough for the panel to
// render the current state without a second round trip.
type tlsStatusResponse struct {
	// Active means a usable cert/key pair exists on disk (HTTPS is served on the
	// next start; the running process keeps whatever it started with).
	Active bool `json:"active"`
	// Serving is whether THIS request arrived over TLS.
	Serving bool `json:"serving"`
	// SelfSigned is true when the certificate signs itself, i.e. the browser
	// will show an "untrusted" warning until the user accepts it once.
	SelfSigned bool     `json:"selfSigned"`
	CertFile   string   `json:"certFile,omitempty"`
	KeyFile    string   `json:"keyFile,omitempty"`
	CertDir    string   `json:"certDir"`
	Hosts      []string `json:"hosts,omitempty"`
	NotAfter   string   `json:"notAfter,omitempty"`
	// Expired / NotYetValid / Unreadable describe a certificate that is present
	// but cannot be used. Active stays true for them on purpose: the listener
	// still starts HTTPS (Go does not check dates), browsers are the ones that
	// refuse it. Reporting "no certificate" there would be a lie, and the panel
	// could not tell the user why the page will not open.
	Expired     bool `json:"expired,omitempty"`
	NotYetValid bool `json:"notYetValid,omitempty"`
	Unreadable  bool `json:"unreadable,omitempty"`
	// HTTPSURL is the address this server would be reachable at over TLS,
	// derived from the current request. Empty when the port is unknown.
	HTTPSURL string `json:"httpsUrl,omitempty"`
	// RestartRequired is set by the generate endpoint: the listener is created
	// at startup, so a new certificate only takes effect after a restart.
	RestartRequired bool `json:"restartRequired,omitempty"`
	// Fingerprint is the SHA-256 fingerprint of the leaf certificate (uppercase
	// hex, colon-separated). A connector operator compares this with what the
	// connector prints on first pairing before pinning the certificate.
	Fingerprint string `json:"fingerprint,omitempty"`
}

// ServeTLSStatus handles GET /api/config/tls.
func ServeTLSStatus(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	writeJSON(w, http.StatusOK, buildTLSStatus(r))
}

// ServeTLSGenerateSelfSigned handles POST /api/config/tls/self-signed.
//
// Body (optional): {"hosts": ["10.0.0.5", "clawbench.local"], "force": false}
//
// The machine's current addresses are always included; `hosts` adds any that
// are not currently assigned (a fixed office IP, a DNS name). `force` is
// required to overwrite a certificate that is NOT self-signed — those come from
// a real CA, cannot be regenerated here, and losing them would take the site
// offline.
func ServeTLSGenerateSelfSigned(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		Hosts []string `json:"hosts"`
		Force bool     `json:"force"`
	}
	// An empty body is fine: it means "cover whatever this machine has now".
	if r.ContentLength > 0 && !decodeJSON(w, r, &body) {
		return
	}

	dir := tlsCertDir()
	if existing, ok := model.ResolveTLSCerts(dir); ok {
		if !isSelfSigned(existing.CertFile) && !body.Force {
			writeLocalizedErrorf(w, r, http.StatusConflict, "TLSCertNotSelfSigned")
			return
		}
	}

	ips, dnsNames := model.LocalTLSSANs()
	for _, raw := range body.Hosts {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if ip := net.ParseIP(raw); ip != nil {
			ips = append(ips, ip)
			continue
		}
		dnsNames = append(dnsNames, raw)
	}

	if _, err := model.GenerateSelfSignedCert(dir, ips, dnsNames); err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "TLSCertGenerateFailed",
			map[string]any{errDetailKey: err.Error()})
		return
	}

	status := buildTLSStatus(r)
	status.RestartRequired = true
	writeJSON(w, http.StatusOK, status)
}

// ServeTLSDelete handles DELETE /api/config/tls/delete.
//
// Deleting the certificate is how a user goes back to HTTP (the certificate was
// issued for an address they no longer use, or a CA cert must be swapped out).
// The listener is created at startup, so the response carries restartRequired
// exactly like generation does.
func ServeTLSDelete(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodDelete) {
		return
	}
	if err := model.RemoveTLSCerts(tlsCertDir()); err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "TLSCertDeleteFailed",
			map[string]any{errDetailKey: err.Error()})
		return
	}
	status := buildTLSStatus(r)
	status.RestartRequired = true
	writeJSON(w, http.StatusOK, status)
}

// tlsCertDir resolves the configured certificate directory, falling back to the
// default under the data directory.
func tlsCertDir() string {
	if dir := model.ConfigInstance.TLS.CertDir; dir != "" {
		return dir
	}
	return model.DefaultTLSCertDir()
}

// buildTLSStatus inspects the certificate on disk.
func buildTLSStatus(r *http.Request) tlsStatusResponse {
	dir := tlsCertDir()
	resp := tlsStatusResponse{
		CertDir:  dir,
		Serving:  r.TLS != nil,
		HTTPSURL: httpsURLFor(r),
	}
	certs, ok := model.ResolveTLSCerts(dir)
	if !ok {
		return resp
	}
	resp.Active = true
	resp.CertFile = certs.CertFile
	resp.KeyFile = certs.KeyFile
	leaf := parseLeaf(certs.CertFile)
	if leaf == nil {
		// A truncated write or an unrelated file in the directory: the pair
		// exists, so HTTPS will still be attempted, but nothing can be read.
		resp.Unreadable = true
		return resp
	}
	resp.SelfSigned = isSelfSignedLeaf(leaf)
	now := time.Now()
	resp.Expired = now.After(leaf.NotAfter)
	resp.NotYetValid = now.Before(leaf.NotBefore)
	resp.NotAfter = leaf.NotAfter.Format(time.RFC3339)
	resp.Fingerprint = certFingerprint(leaf)
	for _, ip := range leaf.IPAddresses {
		resp.Hosts = append(resp.Hosts, ip.String())
	}
	resp.Hosts = append(resp.Hosts, leaf.DNSNames...)
	return resp
}

// certFingerprint formats the SHA-256 fingerprint of a leaf certificate as
// colon-separated uppercase hex (the conventional form users compare).
func certFingerprint(leaf *x509.Certificate) string {
	if leaf == nil {
		return ""
	}
	sum := sha256.Sum256(leaf.Raw)
	hexStr := strings.ToUpper(hex.EncodeToString(sum[:]))
	parts := make([]string, 0, len(hexStr)/2)
	for i := 0; i+2 <= len(hexStr); i += 2 {
		parts = append(parts, hexStr[i:i+2])
	}
	return strings.Join(parts, ":")
}

// httpsURLFor builds the TLS address of this server from the request.
//
// The port is reused verbatim: the server serves HTTP and HTTPS on the same
// listener (whichever the certificate enables), so switching does not move it.
func httpsURLFor(r *http.Request) string {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if host == "" {
		return ""
	}
	return "https://" + net.JoinHostPort(host, portOf(r.Host))
}

// defaultHTTPSPort is the port the server listens on when the request carries
// no explicit one (the app serves HTTP and HTTPS on the same listener).
const defaultHTTPSPort = "20000"

// portOf returns the port part of hostport, or the default when there is none.
func portOf(hostport string) string {
	if _, p, err := net.SplitHostPort(hostport); err == nil && p != "" {
		return p
	}
	return defaultHTTPSPort
}

// isSelfSigned reports whether the certificate is its own issuer.
func isSelfSigned(certFile string) bool {
	leaf := parseLeaf(certFile)
	if leaf == nil {
		return false
	}
	return isSelfSignedLeaf(leaf)
}

// isSelfSignedLeaf is the parsed-certificate form, so callers that already have
// a leaf (the status builder) do not read and parse the file twice.
func isSelfSignedLeaf(leaf *x509.Certificate) bool {
	return leaf.Issuer.String() == leaf.Subject.String()
}

// parseLeaf reads the first certificate in a PEM file.
func parseLeaf(certFile string) *x509.Certificate {
	raw, err := os.ReadFile(filepath.Clean(certFile))
	if err != nil {
		return nil
	}
	for {
		var block *pem.Block
		block, raw = pem.Decode(raw)
		if block == nil {
			return nil
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil
		}
		return cert
	}
}
