package market

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	// fetchTimeout bounds one adapter request (list or detail).
	fetchTimeout = 15 * time.Second
	// maxListBytes caps a list response; maxDetailBytes caps a detail response.
	maxListBytes   = 5 << 20
	maxDetailBytes = 10 << 20
	// maxRedirects bounds redirect chains. A source that keeps redirecting is
	// misconfigured or hostile; either way we stop.
	maxRedirects = 5
	// downloadTimeout bounds a whole package download (apps can be 50MB).
	downloadTimeout = 5 * time.Minute
	// maxAppBytes is the hard download cap, matching apphost's 50MB install
	// limit (plus room for the index to overstate the size slightly).
	maxAppBytes = 60 << 20
)

// fetchClient is the shared HTTP client for market sources.
//
// Redirects are limited and a non-http(s) target is refused: the server fetches
// URLs the admin typed, so the protocol and hop count must be pinned even
// though internal addresses are allowed on purpose (a company market lives on
// the intranet).
var fetchClient = &http.Client{
	Timeout: fetchTimeout,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		if req.URL.Scheme != schemeHTTP && req.URL.Scheme != schemeHTTPS {
			return fmt.Errorf("refusing redirect to non-http(s) URL %q", req.URL.Scheme)
		}
		// The transport copies Authorization across redirects to another
		// host; a token for the private source must not follow a cross-host
		// redirect. Same-host redirects (path/port-less canonicalization)
		// keep it.
		if len(via) > 0 && !sameOriginURL(via[0].URL, req.URL) {
			req.Header.Del("Authorization")
		}
		return nil
	},
}

// sameOriginURL reports whether a and b share scheme, host and port.
func sameOriginURL(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return a.Scheme == b.Scheme && strings.EqualFold(a.Host, b.Host)
}

// loopbackTLSClient is used only for https URLs pointing at this machine.
// A locally hosted market often uses a self-signed certificate (including the
// Fleet platform's own certificate), and loopback traffic never leaves the
// host. Non-loopback sources still go through the normal certificate check.
var loopbackTLSClient = &http.Client{
	Timeout: fetchTimeout,
	Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	},
	CheckRedirect: fetchClient.CheckRedirect,
}

func marketClientFor(rawURL string, timeout time.Duration) *http.Client {
	if isLoopbackHTTPS(rawURL) {
		return &http.Client{Timeout: timeout, Transport: loopbackTLSClient.Transport, CheckRedirect: fetchClient.CheckRedirect}
	}
	return &http.Client{Timeout: timeout, CheckRedirect: fetchClient.CheckRedirect}
}

func isLoopbackHTTPS(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" {
		return false
	}
	host := u.Hostname()
	return host == loopbackIPv4 || host == "localhost" || host == "::1"
}

const loopbackIPv4 = "127.0.0.1"

// authAllowed reports whether url may receive src.Token. The token is a
// credential for the source itself: sending it to an arbitrary host (a
// package archive hosted on a CDN or a third-party domain an index points
// at) would leak it. Only same-origin requests — scheme, host and port all
// equal to the source URL — get the Authorization header. A hostname-only
// comparison is not enough: http://same:80 vs :8080 are different origins
// and a port change can point at another service (or a raw socket).
func authAllowed(src Source, rawURL string) bool {
	if src.Token == "" || src.URL == "" {
		return false
	}
	s, err := url.Parse(strings.TrimSpace(src.URL))
	if err != nil {
		return false
	}
	t, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	return sameOriginURL(s, t)
}

// getBytes fetches url with an optional bearer token and returns the body,
// capped at max bytes. A body larger than max is an error, not a truncation:
// a truncated JSON document would fail to parse with a misleading message.
func getBytes(src Source, rawURL string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return nil, newErr(ErrSource, src.ID, "bad URL %q: %v", rawURL, err)
	}
	req.Header.Set("Accept", "application/json")
	// A custom token authenticates against a private source. Built-ins carry
	// none: the official registries are public. Only the source's own origin
	// gets it — archives/redirects to another host must not see the token.
	if authAllowed(src, rawURL) {
		req.Header.Set("Authorization", "Bearer "+src.Token)
	}
	client := fetchClient
	if isLoopbackHTTPS(rawURL) {
		client = loopbackTLSClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, newErr(ErrSource, src.ID, "could not reach %s: %v", hostOf(rawURL), err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, newErr(ErrSource, src.ID, "%s returned HTTP %d", hostOf(rawURL), resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, newErr(ErrSource, src.ID, "reading %s: %v", hostOf(rawURL), err)
	}
	if int64(len(body)) > maxBytes {
		return nil, newErr(ErrSource, src.ID, "%s returned more than %d MiB", hostOf(rawURL), maxBytes>>20)
	}
	return body, nil
}

// joinURL appends a path (already escaped) to a base URL, tolerating a
// trailing slash on the base.
func joinURL(base, path string) string {
	return strings.TrimRight(base, "/") + path
}

// withQuery adds query parameters to a URL.
func withQuery(base string, params map[string]string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	q := u.Query()
	for k, v := range params {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// hostOf returns a short host label for error messages (path included so two
// endpoints on the same host are distinguishable).
func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return u.Host + u.Path
}

// escapePathSegments escapes each path segment but keeps the "/" separators,
// so an item id such as "owner/repo/slug" becomes two or three segments.
func escapePathSegments(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// downloadToFile streams url into path (created 0600 by the caller), returning
// the sha256 hex digest and the byte count. The body is capped at
// maxAppBytes; exceeding it aborts rather than truncating, because a
// truncated archive would fail sha256 anyway.
//
// The source token is only attached when url is on the same origin as
// src.URL (see authAllowed): an archive hosted on a third-party CDN must
// never receive the private source's credential.
func downloadToFile(src Source, rawURL, path string) (sum string, size int64, err error) {
	client := marketClientFor(rawURL, downloadTimeout)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return "", 0, newErr(ErrSource, src.ID, "bad archive url %q: %v", rawURL, err)
	}
	if authAllowed(src, rawURL) {
		req.Header.Set("Authorization", "Bearer "+src.Token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, newErr(ErrSource, src.ID, "could not download %s: %v", hostOf(rawURL), err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", 0, newErr(ErrSource, src.ID, "%s returned HTTP %d", hostOf(rawURL), resp.StatusCode)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", 0, newErr(ErrLocal, src.ID, "could not write the archive: %v", err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxAppBytes+1))
	if copyErr != nil {
		return "", 0, newErr(ErrSource, src.ID, "download %s failed: %v", hostOf(rawURL), copyErr)
	}
	if n > maxAppBytes {
		return "", 0, newErr(ErrSource, src.ID, "%s is larger than %d MiB", hostOf(rawURL), maxAppBytes>>20)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
