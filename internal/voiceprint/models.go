package voiceprint

import (
	"archive/tar"
	"compress/bzip2"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/platform/source"
)

const (
	campplusFile = "campplus.onnx"
	pyannoteFile = "pyannote.onnx"
	helperFile   = "voiceprint-helper"
)

// Upstream release assets. The proxy is only a fallback for networks where
// github.com itself is slow; both URLs serve the same bytes.
const (
	ghProxy = "https://gh-proxy.com/"
	ghFast  = "https://ghfast.top/"
)

// The asset coordinates are variables rather than constants only so a test can
// point them at a local server; nothing in the server writes them.
var (
	campplusURL = "https://github.com/k2-fsa/sherpa-onnx/releases/download/speaker-recongition-models/3dspeaker_speech_campplus_sv_zh-cn_16k-common.onnx"
	pyannoteURL = "https://github.com/k2-fsa/sherpa-onnx/releases/download/speaker-segmentation-models/sherpa-onnx-pyannote-segmentation-3-0.tar.bz2"
	// Pinned sizes and digests. The campplus asset is 28,281,139 bytes
	// upstream; some third-party copies are one byte shorter and hash
	// differently.
	campplusSize int64 = 28281139
	campplusSHA        = "e6af4d4c444f3dab01d991bb9b7d5af98eb979e329f6c8880a19d5553561ed25"
	pyannoteSize int64 = 6958444
	pyannoteSHA        = "24615ee884c897d9d2ba09bb4d30da6bb1b15e685065962db5b02e76e4996488"
)

// Dir is where the models, helper binary and its shared libraries live.
func Dir() string {
	return filepath.Join(model.DataDir, "models", "voiceprint")
}

// LibDir holds the shared libraries shipped with the helper.
func LibDir() string { return filepath.Join(Dir(), "lib") }

// CampplusPath is the speaker embedding model.
func CampplusPath() string { return filepath.Join(Dir(), campplusFile) }

// PyannotePath is the segmentation model used only by diarization.
func PyannotePath() string { return filepath.Join(Dir(), pyannoteFile) }

// HelperPath returns the first helper binary found: an explicit environment
// override, the directory of the running server, then the data directory.
func HelperPath() string {
	if p := strings.TrimSpace(os.Getenv("CLAWBENCH_VOICEPRINT_HELPER")); p != "" {
		return p
	}
	if exe, err := osExecutable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), helperFile)
		if fileExists(p) {
			return p
		}
	}
	return filepath.Join(Dir(), helperFile)
}

// Status is what the settings page shows.
type Status struct {
	Helper bool `json:"helper"`
	// HelperState is one of missing / outdated / ready / unavailable. The page
	// shows a download button for missing and outdated, and the build-script
	// hint for unavailable (a build that was never published).
	HelperState   string `json:"helperState"`
	HelperVersion string `json:"helperVersion,omitempty"`
	Campplus      bool   `json:"campplus"`
	Pyannote      bool   `json:"pyannote"`
	InstallTarget string `json:"installTarget,omitempty"` // "helper" | "models"
	Downloading   bool   `json:"downloading"`
	Bytes         int64  `json:"bytes"`
	Total         int64  `json:"total"`
	Error         string `json:"error,omitempty"`
}

// Ready reports whether the voice-input gate can run.
func (s Status) Ready() bool { return s.Helper && s.Campplus }

// DiarizeReady reports whether meeting diarization can run.
func (s Status) DiarizeReady() bool { return s.Ready() && s.Pyannote }

var (
	dlMu      sync.Mutex
	dlRunning bool
	dlTarget  string
	dlBytes   int64
	dlTotal   int64
	dlErr     string
)

// CurrentStatus inspects the filesystem and the current download state.
func CurrentStatus() Status {
	dlMu.Lock()
	running, got, total, errText := dlRunning, dlBytes, dlTotal, dlErr
	dlMu.Unlock()

	dlMu.Lock()
	target := dlTarget
	dlMu.Unlock()

	st := Status{
		Helper:        fileExists(HelperPath()),
		HelperState:   helperState(),
		HelperVersion: helperRunning(),
		Campplus:      fileExists(CampplusPath()),
		Pyannote:      fileExists(PyannotePath()),
		InstallTarget: target,
		Downloading:   running,
		Bytes:         got,
		Total:         total,
		Error:         errText,
	}
	return st
}

// StartDownload installs whatever is missing in the background: the helper
// binary first (it is what runs the models), then the models themselves.
// Repeated calls while an install is running are no-ops.
//
// force reinstalls the helper even when it looks ready — the only way back from
// a binary that starts but misbehaves. Models are still skipped when present:
// they are large and re-downloading them cannot fix a broken tool.
func StartDownload(force bool) {
	dlMu.Lock()
	if dlRunning {
		dlMu.Unlock()
		return
	}
	dlRunning = true
	dlErr = ""
	dlBytes = 0
	dlTotal = 0
	dlTarget = "helper"
	dlMu.Unlock()

	go func() {
		err := downloadMissing(context.Background(), force)
		dlMu.Lock()
		dlRunning = false
		dlTarget = ""
		if err != nil {
			dlErr = err.Error()
		}
		dlMu.Unlock()
	}()
}

func downloadMissing(ctx context.Context, force bool) error {
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return err
	}
	state := helperState()
	if force || state == "missing" || state == "outdated" || state == "unavailable" {
		// "unavailable" (a dev build with no archive anywhere) still tries, so
		// the error names exactly what is missing instead of the button doing
		// nothing.

		if err := installHelper(); err != nil {
			return fmt.Errorf("helper: %w", err)
		}
	}
	dlMu.Lock()
	dlTarget = "models"
	dlBytes = 0
	dlTotal = 0
	dlMu.Unlock()
	if !fileExists(CampplusPath()) {
		if err := downloadFile(ctx, campplusURL, CampplusPath(), campplusSize, campplusSHA); err != nil {
			return fmt.Errorf("campplus: %w", err)
		}
	}
	if !fileExists(PyannotePath()) {
		if err := downloadPyannote(ctx); err != nil {
			return fmt.Errorf("pyannote: %w", err)
		}
	}
	return nil
}

func downloadPyannote(ctx context.Context) error {
	tmp := PyannotePath() + ".tar.bz2"
	if err := downloadFile(ctx, pyannoteURL, tmp, pyannoteSize, pyannoteSHA); err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp) }()
	return extractPyannote(tmp, PyannotePath())
}

// modelURLs orders the candidates for one upstream asset: the proxy first in
// mainland China (github.com is often unusably slow there), direct first
// elsewhere.
func modelURLs(url string) []string {
	if source.Region() {
		return []string{ghProxy + url, ghFast + url, url}
	}
	return []string{url, ghProxy + url, ghFast + url}
}

// downloadFile fetches url (or its proxy form) to dst and verifies size+sha.
func downloadFile(ctx context.Context, url, dst string, wantSize int64, wantSHA string) error {
	tmp := dst + ".part"
	var lastErr error
	for _, u := range modelURLs(url) {
		if err := fetch(ctx, u, tmp, wantSize); err != nil {
			lastErr = err
			continue
		}
		got, err := sha256File(tmp)
		if err != nil {
			lastErr = err
			continue
		}
		if got != wantSHA {
			lastErr = fmt.Errorf("checksum mismatch: got %s", got)
			_ = os.Remove(tmp)
			continue
		}
		if err := os.Rename(tmp, dst); err != nil {
			return err
		}
		return nil
	}
	_ = os.Remove(tmp)
	if lastErr == nil {
		lastErr = errors.New("download failed")
	}
	return lastErr
}

func fetch(ctx context.Context, url, dst string, wantSize int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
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
	dlTotal = wantSize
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
	if wantSize > 0 && written != wantSize {
		return fmt.Errorf("short download: %d of %d bytes", written, wantSize)
	}
	return f.Sync()
}

func extractPyannote(archive, dst string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return extractPyannoteStream(bzip2.NewReader(f), dst)
}

// extractPyannoteStream pulls model.onnx out of a decompressed tar stream.
// Split from extractPyannote so the entry matching can be tested without a
// bzip2 compressor (the standard library only decodes it).
func extractPyannoteStream(r io.Reader, dst string) error {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg || !strings.HasSuffix(h.Name, "/model.onnx") {
			continue
		}
		out, err := os.Create(dst + ".part")
		if err != nil {
			return err
		}
		//nolint:gosec // archive is SHA256-pinned; only model.onnx is written
		if _, err := io.Copy(out, tr); err != nil {
			_ = out.Close()
			return err
		}
		if err := out.Close(); err != nil {
			return err
		}
		return os.Rename(dst+".part", dst)
	}
	return errors.New("model.onnx not found in archive")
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

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}
