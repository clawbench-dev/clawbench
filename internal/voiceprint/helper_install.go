// Voiceprint helper distribution.
//
// The helper is our own native binary (Go + cgo + ONNX Runtime), so unlike the
// models it cannot be fetched from an upstream project: it is published as a
// release asset next to the server build that uses it. The asset name carries
// the server version because the two are built together — a stale helper is
// more dangerous than a missing one, so the file name is what "is it up to
// date" is decided by.
package voiceprint

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"clawbench/internal/platform"
	"clawbench/internal/platform/source"
	"clawbench/internal/version"
)

// releaseRepo is the project whose releases carry the helper asset.
const releaseRepo = "clawbench-dev/clawbench"

// helperReleaseTag is the release the running server belongs to, or "" for a
// build that was never published (dev, commit-describe).
func helperReleaseTag() string { return version.ReleaseTag(version.Get()) }

// helperOverride is a developer escape hatch: a local archive path or an http
// URL. It makes the install button usable on a build that was never published
// (no release asset to point at), without weakening the released path.
func helperOverride() string {
	return strings.TrimSpace(os.Getenv("CLAWBENCH_VOICEPRINT_HELPER_URL"))
}

// helperSourceURLs lists where the archive can be fetched, in order. Empty
// means "this build has nothing to install".
func helperSourceURLs() []string {
	if v := helperOverride(); v != "" {
		if strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://") {
			return []string{v}
		}
		return []string{v} // a local path; installHelper handles it
	}
	tag := helperReleaseTag()
	if tag == "" {
		// A dev build has no release asset. If the developer ran
		// scripts/build-voiceprint-helper.sh, its archive sits next to the
		// server binary; use it so the install button still works locally.
		if p := localHelperArchive(); p != "" {
			return []string{p}
		}
		return nil
	}
	return source.ReleaseURLs(releaseRepo, tag, helperAssetName())
}

// helperAssetName is e.g. "voiceprint-helper-linux-amd64-v0.110.0.tar.gz".
func helperAssetName() string {
	return fmt.Sprintf("voiceprint-helper-%s-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH, helperReleaseTag())
}

// helperRunning returns the version stamped into the installed helper, so the
// settings page can tell "installed for this build" from "left over from the
// previous upgrade". The helper prints nothing else on `--version`.
//
// The answer is cached by file identity: the gate asks on every utterance, and
// spawning a process per utterance just to read a version would cost more than
// the embedding itself. Replacing the binary changes size/mtime and refreshes
// the cache.
func helperRunning() string {
	path := HelperPath()
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	helperVerCache.mu.Lock()
	if helperVerCache.path == path && helperVerCache.size == st.Size() &&
		helperVerCache.mod.Equal(st.ModTime()) {
		v := helperVerCache.version
		helperVerCache.mu.Unlock()
		return v
	}
	helperVerCache.mu.Unlock()

	cmd := exec.CommandContext(context.Background(), path, "--version")
	platform.HideWindow(cmd)
	out, err := cmd.Output()
	version := ""
	if err == nil {
		version = strings.TrimSpace(string(out))
	}
	helperVerCache.mu.Lock()
	helperVerCache.path = path
	helperVerCache.size = st.Size()
	helperVerCache.mod = st.ModTime()
	helperVerCache.version = version
	helperVerCache.mu.Unlock()
	return version
}

var helperVerCache struct {
	mu      sync.Mutex
	path    string
	size    int64
	mod     time.Time
	version string
}

// helperState: "missing" | "outdated" | "ready" | "unavailable".
//
// "unavailable" means the build was not published, so there is nothing to
// install; the page shows the build script hint instead of a download button.
func helperState() string {
	if !fileExists(HelperPath()) {
		if len(helperSourceURLs()) == 0 {
			return "unavailable"
		}
		return "missing"
	}
	running := helperRunning()
	if running == "" {
		// Installed by hand (build script, CLAWBENCH_VOICEPRINT_HELPER): accept
		// it, there is no manifest to compare.
		return "ready"
	}
	if tag := helperReleaseTag(); tag != "" &&
		strings.TrimPrefix(running, "v") != strings.TrimPrefix(tag, "v") {
		return "outdated"
	}
	return "ready"
}

// installHelper downloads and unpacks the release asset into Dir().
func installHelper() error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("no voiceprint helper asset for %s", runtime.GOOS)
	}
	urls := helperSourceURLs()
	if len(urls) == 0 {
		return errors.New("this build was not published; run scripts/build-voiceprint-helper.sh")
	}
	archive := filepath.Join(Dir(), "voiceprint-helper.tar.gz.part")
	var lastErr error
	for _, u := range urls {
		// A developer override may point at a file already on disk.
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			if err := unpackHelper(u); err != nil {
				lastErr = err
				continue
			}
			return nil
		}
		if err := fetchToFile(u, archive); err != nil {
			lastErr = err
			continue
		}
		if err := unpackHelper(archive); err != nil {
			lastErr = err
			_ = os.Remove(archive)
			continue
		}
		return os.Remove(archive)
	}
	_ = os.Remove(archive)
	if lastErr == nil {
		lastErr = errors.New("helper asset not found")
	}
	return lastErr
}

// unpackHelper extracts the helper and its shared libraries. Entries are
// matched by name only: the archive is ours, and paths inside it are ignored
// so a malformed archive cannot write outside Dir().
func unpackHelper(archive string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	libDir := LibDir()
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		return err
	}
	got := false
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		name := filepath.Base(h.Name)
		dst := ""
		mode := os.FileMode(0o644)
		switch {
		case name == helperFile:
			dst = filepath.Join(Dir(), helperFile)
			mode = 0o755
		case strings.HasSuffix(name, ".so"):
			dst = filepath.Join(libDir, name)
		default:
			continue
		}
		if err := writeEntry(dst, tr, mode); err != nil {
			return err
		}
		if dst == filepath.Join(Dir(), helperFile) {
			got = true
		}
	}
	if !got {
		return errors.New("archive does not contain the helper binary")
	}
	// The running copy (if any) holds the old binary; the next embed call
	// starts a fresh process from the new file.
	StopHelper()
	return nil
}

// fetchToFile streams url to dst. Size is unknown for release assets unless the
// server sends Content-Length, so the progress bar uses that when present.
func fetchToFile(url, dst string) error {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, http.NoBody)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 30 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("http %d", resp.StatusCode)
	}
	dlMu.Lock()
	dlTotal = resp.ContentLength
	dlBytes = 0
	dlMu.Unlock()

	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 128<<10)
	var written int64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			written += int64(n)
			dlMu.Lock()
			dlBytes = written
			dlMu.Unlock()
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	return f.Sync()
}

func writeEntry(dst string, r io.Reader, mode os.FileMode) error {
	tmp := dst + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// localHelperArchive returns the newest dev archive built next to the server
// binary (dist/voiceprint/voiceprint-helper-<os>-<arch>-*.tar.gz), or "".
// osExecutable is os.Executable, replaceable in tests.
var osExecutable = os.Executable

func localHelperArchive() string {
	exe, err := osExecutable()
	if err != nil {
		return ""
	}
	return localHelperArchiveIn(filepath.Dir(exe))
}

// localHelperArchiveIn returns the newest dev archive under base/dist/voiceprint.
func localHelperArchiveIn(base string) string {
	pattern := filepath.Join(base, "dist", "voiceprint",
		fmt.Sprintf("voiceprint-helper-%s-%s-*.tar.gz", runtime.GOOS, runtime.GOARCH))
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) == 0 {
		return ""
	}
	newest := matches[0]
	newestTime := time.Time{}
	for _, m := range matches {
		if st, err := os.Stat(m); err == nil && st.ModTime().After(newestTime) {
			newest, newestTime = m, st.ModTime()
		}
	}
	return newest
}
