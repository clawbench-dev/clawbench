package handler

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"clawbench/internal/model"
	"clawbench/internal/platform/source"
	"clawbench/internal/version"
)

// connectorAsset describes one platform build available for download.
type connectorAsset struct {
	Platform string `json:"platform"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
}

// connectorPlatforms is the closed set of connector builds the server knows
// how to hand out. platform → filename, in the order the manifest lists them
// (the release build produces every entry; a missing file simply does not
// appear in the manifest, never as a fake link).
//
// The filename is fixed per platform — the download endpoint maps a platform
// name from this table to a path under two fixed locations, never a
// caller-supplied path.
var connectorPlatforms = []struct {
	Platform string
	Filename string
}{
	{"linux-amd64", "clawbench-bridge-linux-amd64"},
	{"linux-arm64", "clawbench-bridge-linux-arm64"},
	{"windows-amd64", "clawbench-bridge-windows-amd64.exe"},
	{"darwin-amd64", "clawbench-bridge-darwin-amd64"},
	{"darwin-arm64", "clawbench-bridge-darwin-arm64"},
}

// connectorDownloadFilename is the name the browser saves the downloaded
// bridge under. It is identical on every platform (only Windows needs the
// .exe suffix so the binary can be executed directly) — the one-click pairing
// command tells the user to run ./clawbench-bridge, so a per-platform name
// would force a rename first.
func connectorDownloadFilename(platform string) string {
	if strings.HasPrefix(platform, "windows-") {
		return "clawbench-bridge.exe"
	}
	return "clawbench-bridge"
}

// bridgeDownloadPageHTML is the embedded bridge download page template.
//
//go:embed assets/bridge_download.html
var bridgeDownloadPageHTML string

// connectorReleaseRepo is the GitHub repository whose releases carry the
// standalone bridge assets (see release.yml's build-bridges job).
const connectorReleaseRepo = "clawbench-dev/clawbench"

// connectorReleaseAssetName maps a local build filename to the published
// release asset name for a tag: the tag is inserted before the extension
// (clawbench-bridge-windows-amd64 + v1.2.3 → clawbench-bridge-windows-amd64-v1.2.3.exe).
func connectorReleaseAssetName(filename, tag string) string {
	if filename == "" || tag == "" {
		return ""
	}
	ext := filepath.Ext(filename)
	return strings.TrimSuffix(filename, ext) + "-" + tag + ext
}

// connectorRemoteURLs returns the candidate download URLs for a platform's
// published release asset (mirror-first in mainland China, direct GitHub
// elsewhere — the same policy as every other download). nil when the build
// matches no release tag (dev builds) or the platform is unknown.
func connectorRemoteURLs(platform, tag string) []string {
	filename, ok := connectorPlatformFiles()[platform]
	if !ok || tag == "" {
		return nil
	}
	asset := connectorReleaseAssetName(filename, tag)
	if asset == "" {
		return nil
	}
	return source.ReleaseURLs(connectorReleaseRepo, tag, asset)
}

// connectorPlatforms exposed for tests (kept as a helper so the table stays the
// single source of truth).
func connectorPlatformFiles() map[string]string {
	out := make(map[string]string, len(connectorPlatforms))
	for _, p := range connectorPlatforms {
		out[p.Platform] = p.Filename
	}
	return out
}

// connectorAssetPath returns where the bridge binary may live. Two fixed
// locations — never a user-supplied path:
//   - {data-dir}/bridge/ : an operator drops a build there for this server
//   - next to the server binary: what build.sh produces in the repo
func connectorAssetPath(platform string) string {
	filename, ok := connectorPlatformFiles()[platform]
	if !ok {
		return ""
	}
	candidates := []string{}
	if model.DataDir != "" {
		candidates = append(candidates, filepath.Join(model.DataDir, "bridge", filename))
	}
	if model.BinDir != "" {
		candidates = append(candidates, filepath.Join(model.BinDir, filename))
	}
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Size() > 0 {
			return p
		}
	}
	return ""
}

func connectorAssetFor(platform string) (connectorAsset, bool) {
	path := connectorAssetPath(platform)
	if path == "" {
		return connectorAsset{}, false
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() || fi.Size() == 0 {
		return connectorAsset{}, false
	}
	sum, err := sha256File(path)
	if err != nil {
		return connectorAsset{}, false
	}
	return connectorAsset{
		Platform: platform,
		Filename: connectorDownloadFilename(platform),
		Size:     fi.Size(),
		SHA256:   sum,
	}, true
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ServeConnectorRelease reports which connector builds this server can hand
// out. Public: it holds no user data and the download page needs it before
// login.
//
// A build present on this server is served locally (source=local, url points
// at the download endpoint). A platform without a local file falls back to the
// published GitHub release asset for this server's version (source=github,
// url is the first candidate — the mirror in mainland China, direct GitHub
// elsewhere); it is only omitted when the running version matches no release
// tag (dev builds), never as a 404 link.
func ServeConnectorRelease(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	tag := version.ReleaseTag(version.Get())
	assets := []map[string]any{}
	for _, p := range connectorPlatforms {
		if asset, ok := connectorAssetFor(p.Platform); ok {
			assets = append(assets, map[string]any{
				"platform":    asset.Platform,
				"filename":    asset.Filename,
				"size":        asset.Size,
				"sha256":      asset.SHA256,
				jsonKeySource: "local",
				jsonURL:       "/api/connections/bridge/download?platform=" + url.QueryEscape(asset.Platform),
			})
			continue
		}
		if urls := connectorRemoteURLs(p.Platform, tag); len(urls) > 0 {
			assets = append(assets, map[string]any{
				"platform":    p.Platform,
				"filename":    connectorReleaseAssetName(connectorPlatformFiles()[p.Platform], tag),
				jsonKeySource: "github",
				jsonURL:       urls[0],
				"urls":        urls,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"assets": assets})
}

// ServeConnectorDownload streams the connector binary for one platform. Public
// for the same reason as the release manifest; only files that exist under the
// fixed asset path are served (no request-supplied path).
func ServeConnectorDownload(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet, http.MethodHead) {
		return
	}
	platform := r.URL.Query().Get("platform")
	path := connectorAssetPath(platform)
	if path == "" {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	filename := connectorDownloadFilename(platform)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, filename, fi.ModTime(), f)
}

func connectorDownloadPageData(r *http.Request) map[string]any {
	t := func(key string) string { return T(r, key) }
	jsStrings, _ := json.Marshal(map[string]string{
		"noAsset":      t("ConnectionConnectorPageNoAsset"),
		"downloadLink": t("ConnectionConnectorPageDownloadLink"),
		"bytes":        t("ConnectionConnectorPageBytes"),
		"listFailed":   t("ConnectionConnectorPageListFailed"),
		"copy":         t("ConnectionConnectorPageCopy"),
		"copied":       t("ConnectionConnectorPageCopied"),
	})
	lang := "en"
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Accept-Language")), "zh") {
		lang = "zh-CN"
	}
	if c, err := r.Cookie(model.ScopedCookieName("clawbench-locale")); err == nil && strings.HasPrefix(strings.ToLower(c.Value), "zh") {
		lang = "zh-CN"
	}
	if x := strings.ToLower(r.Header.Get("X-Locale")); strings.HasPrefix(x, "zh") {
		lang = "zh-CN"
	}
	return map[string]any{
		"Lang":            lang,
		"Title":           t("ConnectionConnectorPageTitle"),
		"Kicker":          t("ConnectionConnectorPageKicker"),
		"Copy":            t("ConnectionConnectorPageCopy"),
		"Copied":          t("ConnectionConnectorPageCopied"),
		"Heading":         t("ConnectionConnectorPageHeading"),
		"Intro":           t("ConnectionConnectorPageIntro"),
		"DownloadHeading": t("ConnectionConnectorPageDownloadHeading"),
		"Checking":        t("ConnectionConnectorPageChecking"),
		"PairHeading":     t("ConnectionConnectorPagePairHeading"),
		"PairStep1":       t("ConnectionConnectorPagePairStep1"),
		"PairStep2":       t("ConnectionConnectorPagePairStep2"),
		"PairCommand":     t("ConnectionConnectorPagePairCommand"),
		"PairNote":        t("ConnectionConnectorPagePairNote"),
		"TlsHeading":      t("ConnectionConnectorPageTlsHeading"),
		"TlsIntro":        t("ConnectionConnectorPageTlsIntro"),
		"TlsCommand":      t("ConnectionConnectorPageTlsCommand"),
		"TlsNote":         t("ConnectionConnectorPageTlsNote"),
		"ClientHeading":   t("ConnectionConnectorPageClientHeading"),
		"ClientNote":      t("ConnectionConnectorPageClientNote"),
		"SecurityHeading": t("ConnectionConnectorPageSecurityHeading"),
		"SecurityNote":    t("ConnectionConnectorPageSecurityNote"),
		"JSStrings":       template.JS(jsStrings), //nolint:gosec // jsStrings is json.Marshal output of locale strings, which escapes <, >, and & by default
	}
}

// ServeConnectorDownloadPage serves a plain browser page describing the
// connector and linking to whatever builds this server actually has. No
// client app or login is required.
func ServeConnectorDownloadPage(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	var buf bytes.Buffer
	if err := connectorDownloadPageTmpl.Execute(&buf, connectorDownloadPageData(r)); err != nil {
		_, _ = io.WriteString(w, buf.String())
		return
	}
	_, _ = w.Write(buf.Bytes())
}

// connectorDownloadPageTmpl is parsed once at startup: the page is static
// apart from the locale strings filled in per request.
var connectorDownloadPageTmpl = template.Must(template.New("connector-download").Parse(bridgeDownloadPageHTML))
