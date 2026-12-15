package market

import (
	"net/url"
	"path/filepath"
	"strings"

	"clawbench/internal/model"

	"golang.org/x/net/html"
)

// maxPathDepth bounds how deep a package may place files. Real skills are at
// most a few levels; a deeper tree is either a mistake or an attempt to blow
// up the filesystem.
const maxPathDepth = 16

// safeSegment reports whether s can be one directory name: non-empty, no
// separators, not "." or "..".
func safeSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	return !strings.ContainsAny(s, `/\`) && !strings.ContainsRune(s, 0)
}

// safeRelPath reports whether p is a relative path whose every segment is
// safe (no traversal, no absolute path, no drive letter).
func safeRelPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return false
	}
	if len(p) >= 2 && p[1] == ':' {
		return false // windows drive letter
	}
	segs := strings.Split(strings.ReplaceAll(p, `\`, "/"), "/")
	if len(segs) > maxPathDepth {
		return false
	}
	for _, s := range segs {
		if !safeSegment(s) {
			return false
		}
	}
	return true
}

// joinPath joins a root with safe segments using the OS separator.
func joinPath(root string, segs ...string) string {
	parts := append([]string{root}, segs...)
	return filepath.Join(parts...)
}

// hashesEqual compares two content hashes, accepting a prefixed form
// ("sha256:<hex>") from the service.
func hashesEqual(a, b string) bool {
	norm := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		s = strings.TrimPrefix(s, "sha256:")
		return s
	}
	return norm(a) == norm(b)
}

// truncateRunes cuts s to at most n runes, appending "…" when cut.
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// normalizeAppID mirrors apphost's id rule (lower-case letters, digits,
// hyphens) so a bad index entry is rejected before it reaches the registry.
func normalizeAppID(id string) string {
	id = strings.TrimSpace(id)
	for _, r := range id {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-'
		if !ok {
			return ""
		}
	}
	return id
}

// isLoopbackURL reports whether u points at the local machine. Plain http is
// allowed only for these (local development of an app index).
func isLoopbackURL(u *url.URL) bool {
	host := u.Hostname()
	return u.Scheme == schemeHTTP && (host == "127.0.0.1" || host == "localhost" || host == "::1")
}

// archiveURLAllowed reports whether a package download URL is acceptable:
// https anywhere, plain http on loopback, or plain http on the same origin as
// the source index (a company-hosted market on the intranet).
func archiveURLAllowed(rawURL, sourceURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme == "https" || isLoopbackURL(u) {
		return true
	}
	if u.Scheme != schemeHTTP {
		return false
	}
	s, err := url.Parse(strings.TrimSpace(sourceURL))
	if err != nil {
		return false
	}
	return s.Scheme == schemeHTTP && strings.EqualFold(s.Host, u.Host)
}

// attrValue returns an element's attribute value ("" when absent).
func attrValue(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

// textOf concatenates the text nodes under n.
func textOf(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// splitItemID splits an opaque id into its "/" segments.
func splitItemID(id string) []string {
	var out []string
	cur := ""
	for i := range len(id) {
		if id[i] == '/' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(id[i])
	}
	out = append(out, cur)
	return out
}

// skillMarketDir is the install directory for a market skill:
// {DataDir}/skills/market/<source>/<owner>/<repo>/<slug>. Every segment is
// validated as a single safe path segment before it is joined.
func skillMarketDir(sourceID, owner, repo, slug string) string {
	if model.DataDir == "" {
		return ""
	}
	segs := []string{"market", sourceID, owner, repo, slug}
	for _, s := range segs {
		if !safeSegment(s) {
			return ""
		}
	}
	return joinPath(model.DataDir, append([]string{"skills"}, segs...)...)
}
