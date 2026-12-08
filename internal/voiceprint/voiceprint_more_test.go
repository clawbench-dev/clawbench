package voiceprint

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/version"
)

// --- fixtures ---------------------------------------------------------------

// testDB installs a fresh in-memory database and returns it. The voiceprint
// tables are created here so every store test starts from the real schema.
func testDB(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	db.SetMaxOpenConns(1)
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
	})
	if err := EnsureSchema(); err != nil {
		t.Fatalf("ensure schema: %v", err)
	}
	_ = db
}

// tempDataDir points model.DataDir at a throwaway directory: every path helper
// in this package derives from it.
func tempDataDir(t *testing.T) {
	t.Helper()
	orig := model.DataDir
	dir := t.TempDir()
	model.DataDir = dir
	t.Cleanup(func() { model.DataDir = orig })
	_ = dir
}

// fakeHelper writes an executable shell script that stands in for the native
// helper and returns its path. The caller is responsible for the protocol.
func fakeHelper(t *testing.T, body string) string {
	t.Helper()
	// The fake helper is a POSIX shell script; Windows cannot execute one.
	if runtime.GOOS == "windows" {
		t.Skip("the fake voiceprint helper is a POSIX shell script")
	}
	// A live helper from an earlier call would keep serving the old script.
	StopHelper()
	dir := t.TempDir()
	path := filepath.Join(dir, helperFile)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatalf("write fake helper: %v", err)
	}
	orig := os.Getenv("CLAWBENCH_VOICEPRINT_HELPER")
	if err := os.Setenv("CLAWBENCH_VOICEPRINT_HELPER", path); err != nil {
		t.Fatalf("set helper env: %v", err)
	}
	t.Cleanup(func() {
		StopHelper()
		if orig == "" {
			_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")
			return
		}
		_ = os.Setenv("CLAWBENCH_VOICEPRINT_HELPER", orig)
	})
	return path
}

func resetDownloadState() {
	dlMu.Lock()
	dlRunning, dlTarget, dlBytes, dlTotal, dlErr = false, "", 0, 0, ""
	dlMu.Unlock()
}

func resetSettingsCache() {
	settingsCache.mu.Lock()
	settingsCache.loaded = false
	settingsCache.v = Settings{}
	settingsCache.mu.Unlock()
}

// --- store ------------------------------------------------------------------

func TestEnsureSchemaIsIdempotent(t *testing.T) {
	testDB(t)
	if err := EnsureSchema(); err != nil {
		t.Fatalf("second EnsureSchema must not fail: %v", err)
	}
}

func TestSaveSelfReplacesSlotAndReadsBack(t *testing.T) {
	testDB(t)
	if err := SaveSelf(1, []float32{1, 0, 0}, 1500); err != nil {
		t.Fatalf("save slot 1: %v", err)
	}
	if err := SaveSelf(2, []float32{0, 1, 0}, 900); err != nil {
		t.Fatalf("save slot 2: %v", err)
	}
	// Re-recording a slot replaces it instead of piling up a second sample.
	if err := SaveSelf(1, []float32{0, 0, 1}, 1200); err != nil {
		t.Fatalf("re-save slot 1: %v", err)
	}

	all, err := Samples()
	if err != nil {
		t.Fatalf("samples: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("samples = %d, want 2 (one per slot)", len(all))
	}
	if !all[0].IsSelf || all[0].Slot != 1 || all[0].DurationMS != 1200 {
		t.Fatalf("slot 1 = %+v, want the re-recorded passage", all[0])
	}
	if got := all[0].Vector; len(got) != 3 || got[2] != 1 {
		t.Fatalf("slot 1 vector = %v, want the replacement", got)
	}

	self, err := SelfSamples()
	if err != nil {
		t.Fatalf("self samples: %v", err)
	}
	if len(self) != 2 {
		t.Fatalf("self samples = %d, want 2", len(self))
	}
}

func TestSaveSelfRejectsBadInput(t *testing.T) {
	testDB(t)
	if err := SaveSelf(0, []float32{1}, 100); err == nil {
		t.Fatal("slot 0 must be refused")
	}
	if err := SaveSelf(1, nil, 100); err == nil {
		t.Fatal("an empty vector must be refused")
	}
}

func TestDeleteSelfSlotAndClear(t *testing.T) {
	testDB(t)
	for slot := 1; slot <= 3; slot++ {
		if err := SaveSelf(slot, []float32{1, float32(slot)}, 500); err != nil {
			t.Fatalf("save slot %d: %v", slot, err)
		}
	}
	if err := DeleteSelfSlot(2); err != nil {
		t.Fatalf("delete slot: %v", err)
	}
	all, err := Samples()
	if err != nil {
		t.Fatalf("samples: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("after delete: %d samples, want 2", len(all))
	}
	if err := Clear(); err != nil {
		t.Fatalf("clear: %v", err)
	}
	all, err = Samples()
	if err != nil {
		t.Fatalf("samples after clear: %v", err)
	}
	if len(all) != 0 {
		t.Fatalf("after clear: %d samples, want 0", len(all))
	}
}

func TestSamplesRequiresDatabase(t *testing.T) {
	cleanup := store.SetDBForTest(nil, nil)
	defer cleanup()
	if _, err := Samples(); err == nil {
		t.Fatal("Samples without a database must fail")
	}
	if _, err := SelfSamples(); err == nil {
		t.Fatal("SelfSamples without a database must fail")
	}
}

func TestDecodeVectorRejectsBadLength(t *testing.T) {
	if _, err := DecodeVector([]byte{1, 2, 3}); err == nil {
		t.Fatal("a 3-byte vector must be rejected")
	}
	round, err := DecodeVector(EncodeVector([]float32{1.5, -2}))
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if len(round) != 2 || round[0] != 1.5 || round[1] != -2 {
		t.Fatalf("round trip = %v", round)
	}
}

func TestSettingsDefaultAndRoundTrip(t *testing.T) {
	testDB(t)
	resetSettingsCache()
	t.Cleanup(resetSettingsCache)

	if got := LoadSettings(); got.Sensitivity != "standard" {
		t.Fatalf("default sensitivity = %q, want standard", got.Sensitivity)
	}
	if err := SaveSettings(Settings{Sensitivity: "strict"}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if got := Sensitivity(); got != "strict" {
		t.Fatalf("cached sensitivity = %q, want strict", got)
	}
	// An empty value falls back to the default rather than persisting "".
	if err := SaveSettings(Settings{}); err != nil {
		t.Fatalf("save empty settings: %v", err)
	}
	if got := LoadSettings().Sensitivity; got != "standard" {
		t.Fatalf("empty sensitivity = %q, want standard", got)
	}
}

func TestLoadSettingsWithoutDatabaseUsesDefault(t *testing.T) {
	cleanup := store.SetDBForTest(nil, nil)
	defer cleanup()
	resetSettingsCache()
	t.Cleanup(resetSettingsCache)
	if got := LoadSettings(); got.Sensitivity != "standard" {
		t.Fatalf("sensitivity = %q, want standard", got.Sensitivity)
	}
}

// --- models -----------------------------------------------------------------

func TestStatusReadyFlags(t *testing.T) {
	cases := []struct {
		st         Status
		ready      bool
		diarizable bool
	}{
		{Status{}, false, false},
		{Status{Helper: true}, false, false},
		{Status{Helper: true, Campplus: true}, true, false},
		{Status{Helper: true, Campplus: true, Pyannote: true}, true, true},
	}
	for _, c := range cases {
		if got := c.st.Ready(); got != c.ready {
			t.Errorf("Ready(%+v) = %v, want %v", c.st, got, c.ready)
		}
		if got := c.st.DiarizeReady(); got != c.diarizable {
			t.Errorf("DiarizeReady(%+v) = %v, want %v", c.st, got, c.diarizable)
		}
	}
}

func TestCurrentStatusReportsInstalledFiles(t *testing.T) {
	tempDataDir(t)
	resetDownloadState()
	helper := fakeHelper(t, "case \"$1\" in --version) echo v9.9.9;; esac\n")
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(CampplusPath(), []byte("model"), 0o644); err != nil {
		t.Fatalf("write model: %v", err)
	}

	st := CurrentStatus()
	if !st.Helper || HelperPath() != helper {
		t.Fatalf("status helper = %+v, want the override path", st)
	}
	if !st.Campplus {
		t.Fatal("campplus must be reported present")
	}
	if st.Pyannote {
		t.Fatal("pyannote is absent")
	}
	if st.HelperVersion != "v9.9.9" {
		t.Fatalf("helper version = %q", st.HelperVersion)
	}
	if !st.Ready() || st.DiarizeReady() {
		t.Fatalf("ready/diarizeReady = %v/%v, want true/false", st.Ready(), st.DiarizeReady())
	}
}

func TestHelperPathPrefersEnvironmentOverride(t *testing.T) {
	tempDataDir(t)
	orig := os.Getenv("CLAWBENCH_VOICEPRINT_HELPER")
	t.Cleanup(func() {
		if orig == "" {
			_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")
			return
		}
		_ = os.Setenv("CLAWBENCH_VOICEPRINT_HELPER", orig)
	})
	if err := os.Setenv("CLAWBENCH_VOICEPRINT_HELPER", "/opt/custom/helper"); err != nil {
		t.Fatalf("setenv: %v", err)
	}
	if got := HelperPath(); got != "/opt/custom/helper" {
		t.Fatalf("HelperPath = %q, want the override", got)
	}
	_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")
	if got := HelperPath(); got != filepath.Join(Dir(), helperFile) {
		t.Fatalf("HelperPath = %q, want the data-dir copy", got)
	}
}

func TestFetchWritesTheWholeBody(t *testing.T) {
	payload := bytes.Repeat([]byte("pcm"), 1000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "3000")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "out.bin")
	resetDownloadState()
	if err := fetch(context.Background(), srv.URL, dst, int64(len(payload))); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("file has %d bytes, want %d", len(got), len(payload))
	}
}

func TestFetchRejectsBadStatusAndShortBody(t *testing.T) {
	missing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer missing.Close()
	if err := fetch(context.Background(), missing.URL, filepath.Join(t.TempDir(), "x"), 0); err == nil {
		t.Fatal("a 404 must fail the fetch")
	}

	short := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("abc"))
	}))
	defer short.Close()
	err := fetch(context.Background(), short.URL, filepath.Join(t.TempDir(), "y"), 10)
	if err == nil || !strings.Contains(err.Error(), "short download") {
		t.Fatalf("err = %v, want a short-download error", err)
	}

	if err := fetch(context.Background(), "http://[::1]:namedport", filepath.Join(t.TempDir(), "z"), 0); err == nil {
		t.Fatal("an invalid URL must fail")
	}
}

func TestDownloadFileVerifiesChecksum(t *testing.T) {
	payload := []byte("model-bytes")
	sum := sha256.Sum256(payload)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dst := filepath.Join(dir, "model.onnx")
	resetDownloadState()
	if err := downloadFile(context.Background(), srv.URL, dst, int64(len(payload)), hex.EncodeToString(sum[:])); err != nil {
		t.Fatalf("download: %v", err)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("downloaded file missing: %v", err)
	}
	if _, err := os.Stat(dst + ".part"); !os.IsNotExist(err) {
		t.Fatalf("the partial file must be renamed away, got %v", err)
	}

	// A digest mismatch must not leave the file behind.
	bad := filepath.Join(dir, "bad.onnx")
	err := downloadFile(context.Background(), srv.URL, bad, int64(len(payload)), strings.Repeat("0", 64))
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("err = %v, want a checksum mismatch", err)
	}
	if _, statErr := os.Stat(bad); !os.IsNotExist(statErr) {
		t.Fatalf("a mismatched download must not be kept, got %v", statErr)
	}
}

func TestDownloadFileReportsWhenNothingCanBeFetched(t *testing.T) {
	dir := t.TempDir()
	// Port 1 on loopback: connection refused on every candidate.
	err := downloadFile(context.Background(), "http://127.0.0.1:1/x", filepath.Join(dir, "x"), 0, "")
	if err == nil {
		t.Fatal("an unreachable source must fail")
	}
}

func TestExtractPyannoteFindsTheModel(t *testing.T) {
	dir := t.TempDir()
	archive := writeTarGzBytes(t, map[string]string{
		"sherpa-onnx-pyannote-segmentation-3-0/README.md":  "not the model",
		"sherpa-onnx-pyannote-segmentation-3-0/model.onnx": "onnx-bytes",
	})
	dst := filepath.Join(dir, "pyannote.onnx")
	if err := extractPyannoteStream(gunzip(t, archive), dst); err != nil {
		t.Fatalf("extract: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read extracted model: %v", err)
	}
	if string(got) != "onnx-bytes" {
		t.Fatalf("model = %q", got)
	}
	if _, err := os.Stat(dst + ".part"); !os.IsNotExist(err) {
		t.Fatalf("the partial file must be renamed away, got %v", err)
	}
}

func TestExtractPyannoteWithoutModelFails(t *testing.T) {
	dir := t.TempDir()
	archive := writeTarGzBytes(t, map[string]string{"README.md": "nothing"})
	err := extractPyannoteStream(gunzip(t, archive), filepath.Join(dir, "out.onnx"))
	if err == nil || !strings.Contains(err.Error(), "model.onnx not found") {
		t.Fatalf("err = %v, want a missing-model error", err)
	}
	if err := extractPyannote(filepath.Join(dir, "absent.tar.bz2"), filepath.Join(dir, "o")); err == nil {
		t.Fatal("a missing archive must fail")
	}
}

func TestStartDownloadIsANoOpWhileRunning(t *testing.T) {
	resetDownloadState()
	dlMu.Lock()
	dlRunning = true
	dlMu.Unlock()
	t.Cleanup(resetDownloadState)

	StartDownload(false)
	dlMu.Lock()
	defer dlMu.Unlock()
	if !dlRunning || dlTarget != "" {
		t.Fatalf("a concurrent StartDownload must not touch the running install (running=%v target=%q)", dlRunning, dlTarget)
	}
}

func TestDownloadMissingCreatesDirAndNamesTheMissingSource(t *testing.T) {
	tempDataDir(t)
	resetDownloadState()
	origVersion := version.Version
	version.Version = ""
	t.Cleanup(func() { version.Version = origVersion })

	err := downloadMissing(context.Background(), false)
	if err == nil {
		t.Fatal("a dev build with no archive must report the helper as uninstallable")
	}
	if !strings.Contains(err.Error(), "helper") {
		t.Fatalf("err = %v, want it to name the helper step", err)
	}
	if st, statErr := os.Stat(Dir()); statErr != nil || !st.IsDir() {
		t.Fatalf("the model directory must exist even when the install fails: %v", statErr)
	}
}

// --- helper -----------------------------------------------------------------

func TestEmbedPCMRoundTrip(t *testing.T) {
	fakeHelper(t, `while read -r line; do echo '{"ok":true,"vector":[1,0,0]}'; done
`)
	vec, err := EmbedPCM([]byte{0, 0}, 16000)
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if len(vec) != 3 || vec[0] != 1 {
		t.Fatalf("vector = %v", vec)
	}
}

func TestEmbedPCMRetriesAfterAGarbledLine(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "seen")
	fakeHelper(t, `if [ -f "`+marker+`" ]; then
  while read -r line; do echo '{"ok":true,"vector":[0.25]}'; done
else
  : > "`+marker+`"
  read -r line
  echo 'not json'
  while read -r line; do echo '{"ok":true,"vector":[0.25]}'; done
fi
`)
	vec, err := EmbedPCM([]byte{0, 0}, 16000)
	if err != nil {
		t.Fatalf("embed after retry: %v", err)
	}
	if len(vec) != 1 || vec[0] != 0.25 {
		t.Fatalf("vector = %v", vec)
	}
}

func TestEmbedPCMReportsAModelRefusal(t *testing.T) {
	fakeHelper(t, `while read -r line; do echo '{"ok":false,"error":"audio is too short"}'; done
`)
	_, err := EmbedPCM([]byte{0, 0}, 16000)
	if err == nil || err.Error() != "audio is too short" {
		t.Fatalf("err = %v, want the helper's own message", err)
	}
}

func TestEmbedPCMRequiresAnInstalledHelper(t *testing.T) {
	tempDataDir(t)
	orig := os.Getenv("CLAWBENCH_VOICEPRINT_HELPER")
	t.Cleanup(func() {
		if orig == "" {
			_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")
			return
		}
		_ = os.Setenv("CLAWBENCH_VOICEPRINT_HELPER", orig)
	})
	_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")
	StopHelper()

	_, err := EmbedPCM([]byte{0, 0}, 16000)
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("err = %v, want a not-installed error", err)
	}
}

func TestDiarizeParsesTheHelperOutput(t *testing.T) {
	fakeHelper(t, `echo '{"segments":[{"start":0,"end":1.5,"speaker":0},{"start":1.5,"end":3,"speaker":1}],"speakers":2}'
`)
	res, err := Diarize(context.Background(), "/tmp/a.wav", 2, 0.5)
	if err != nil {
		t.Fatalf("diarize: %v", err)
	}
	if res.Speakers != 2 || len(res.Segments) != 2 {
		t.Fatalf("result = %+v", res)
	}
	if res.Segments[1].Speaker != 1 || res.Segments[1].End != 3 {
		t.Fatalf("second segment = %+v", res.Segments[1])
	}
}

func TestDiarizeReportsTheHelpersStderr(t *testing.T) {
	fakeHelper(t, `echo "model file is corrupt" >&2
exit 3
`)
	_, err := Diarize(context.Background(), "/tmp/a.wav", 2, 0.5)
	if err == nil || !strings.Contains(err.Error(), "model file is corrupt") {
		t.Fatalf("err = %v, want the helper's stderr", err)
	}
}

func TestDiarizeRejectsNonJSONOutput(t *testing.T) {
	fakeHelper(t, `echo "segments: none"
`)
	_, err := Diarize(context.Background(), "/tmp/a.wav", 2, 0.5)
	if err == nil || !strings.Contains(err.Error(), "bad helper output") {
		t.Fatalf("err = %v, want a parse error", err)
	}
}

func TestHelperEnvAddsTheLibDir(t *testing.T) {
	tempDataDir(t)
	// No lib dir yet: the environment is left untouched.
	if got := helperEnv(); strings.Contains(strings.Join(got, "\n"), "LD_LIBRARY_PATH="+LibDir()) {
		t.Fatalf("env must not point at a missing lib dir: %v", got)
	}
	if err := os.MkdirAll(LibDir(), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	joined := strings.Join(helperEnv(), "\n")
	if !strings.Contains(joined, "LD_LIBRARY_PATH="+LibDir()+":") {
		t.Fatalf("env = %v, want the lib dir prepended", joined)
	}
}

func TestStopHelperIsIdempotent(t *testing.T) {
	StopHelper()
	StopHelper()
}

// --- helper install ---------------------------------------------------------

func TestHelperAssetNameCarriesThePlatform(t *testing.T) {
	origVersion := version.Version
	version.Version = "v0.110.0"
	t.Cleanup(func() { version.Version = origVersion })

	name := helperAssetName()
	want := "voiceprint-helper-" + runtime.GOOS + "-" + runtime.GOARCH + "-v0.110.0.tar.gz"
	if name != want {
		t.Fatalf("asset name = %q, want %q", name, want)
	}
}

func TestHelperRunningReadsTheVersionAndCachesIt(t *testing.T) {
	fakeHelper(t, `case "$1" in --version) echo " v1.2.3 ";; esac
`)
	if got := helperRunning(); got != "v1.2.3" {
		t.Fatalf("version = %q", got)
	}
	// Second call is served from the cache; the script would still answer the
	// same way, so this only pins that the cached branch does not crash.
	if got := helperRunning(); got != "v1.2.3" {
		t.Fatalf("cached version = %q", got)
	}
}

func TestHelperRunningWithoutABinary(t *testing.T) {
	tempDataDir(t)
	orig := os.Getenv("CLAWBENCH_VOICEPRINT_HELPER")
	t.Cleanup(func() {
		if orig == "" {
			_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")
			return
		}
		_ = os.Setenv("CLAWBENCH_VOICEPRINT_HELPER", orig)
	})
	_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")
	if got := helperRunning(); got != "" {
		t.Fatalf("version = %q, want empty for a missing helper", got)
	}
}

func TestHelperStateMatrix(t *testing.T) {
	tempDataDir(t)
	origVersion := version.Version
	version.Version = "v0.110.0"
	t.Cleanup(func() { version.Version = origVersion })
	origOverride := os.Getenv("CLAWBENCH_VOICEPRINT_HELPER_URL")
	origPath := os.Getenv("CLAWBENCH_VOICEPRINT_HELPER")
	t.Cleanup(func() {
		_ = os.Setenv("CLAWBENCH_VOICEPRINT_HELPER_URL", origOverride)
		if origPath == "" {
			_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")
			return
		}
		_ = os.Setenv("CLAWBENCH_VOICEPRINT_HELPER", origPath)
	})

	// A published build with nothing installed: there IS something to install.
	_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER_URL")
	_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")
	if got := helperState(); got != "missing" {
		t.Fatalf("state = %q, want missing", got)
	}

	// A build that was never published and no local archive: unavailable.
	version.Version = ""
	if got := helperState(); got != "unavailable" {
		t.Fatalf("state = %q, want unavailable", got)
	}

	// An installed helper that reports the running release: ready.
	version.Version = "v0.110.0"
	fakeHelper(t, `case "$1" in --version) echo v0.110.0;; esac
`)
	if got := helperState(); got != "ready" {
		t.Fatalf("state = %q, want ready", got)
	}

	// A helper from another release is outdated.
	fakeHelper(t, `case "$1" in --version) echo v0.109.0;; esac
`)
	if got := helperState(); got != "outdated" {
		t.Fatalf("state = %q, want outdated", got)
	}

	// A hand-built helper that answers nothing is accepted as ready.
	fakeHelper(t, `exit 0
`)
	if got := helperState(); got != "ready" {
		t.Fatalf("state = %q, want ready for a hand-installed helper", got)
	}
}

func TestInstallHelperFromALocalArchive(t *testing.T) {
	requireHelperInstallSupported(t)
	tempDataDir(t)
	resetDownloadState()
	archive := filepath.Join(t.TempDir(), "helper.tar.gz")
	writeTarGz(t, archive, map[string]string{
		"voiceprint-helper":     "binary",
		"lib/libonnxruntime.so": "shared-lib",
		"lib/notes.txt":         "ignored",
	})
	t.Setenv("CLAWBENCH_VOICEPRINT_HELPER_URL", archive)

	if err := installHelper(); err != nil {
		t.Fatalf("install: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(Dir(), helperFile))
	if err != nil {
		t.Fatalf("read helper: %v", err)
	}
	if string(got) != "binary" {
		t.Fatalf("helper = %q", got)
	}
	st, err := os.Stat(filepath.Join(Dir(), helperFile))
	if err != nil {
		t.Fatalf("stat helper: %v", err)
	}
	if st.Mode().Perm() != 0o755 {
		t.Fatalf("helper mode = %v, want 0755", st.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(LibDir(), "libonnxruntime.so")); err != nil {
		t.Fatalf("shared library missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(LibDir(), "notes.txt")); !os.IsNotExist(err) {
		t.Fatalf("non-library entries must be skipped, got %v", err)
	}
}

func TestInstallHelperFromAnHTTPArchive(t *testing.T) {
	requireHelperInstallSupported(t)
	tempDataDir(t)
	resetDownloadState()
	archive := filepath.Join(t.TempDir(), "helper.tar.gz")
	writeTarGz(t, archive, map[string]string{"voiceprint-helper": "binary"})
	body, err := os.ReadFile(archive)
	if err != nil {
		t.Fatalf("read archive: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	t.Setenv("CLAWBENCH_VOICEPRINT_HELPER_URL", srv.URL)
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	if err := installHelper(); err != nil {
		t.Fatalf("install: %v", err)
	}
	if _, err := os.Stat(filepath.Join(Dir(), helperFile)); err != nil {
		t.Fatalf("helper missing after HTTP install: %v", err)
	}
	if _, err := os.Stat(filepath.Join(Dir(), "voiceprint-helper.tar.gz.part")); !os.IsNotExist(err) {
		t.Fatalf("the downloaded archive must be cleaned up, got %v", err)
	}
}

func TestInstallHelperRejectsAnArchiveWithoutTheBinary(t *testing.T) {
	requireHelperInstallSupported(t)
	tempDataDir(t)
	archive := filepath.Join(t.TempDir(), "helper.tar.gz")
	writeTarGz(t, archive, map[string]string{"lib/libfoo.so": "x"})
	t.Setenv("CLAWBENCH_VOICEPRINT_HELPER_URL", archive)

	err := installHelper()
	if err == nil || !strings.Contains(err.Error(), "does not contain the helper binary") {
		t.Fatalf("err = %v, want a missing-binary error", err)
	}
}

func TestInstallHelperWithoutASource(t *testing.T) {
	requireHelperInstallSupported(t)
	tempDataDir(t)
	origVersion := version.Version
	version.Version = ""
	t.Cleanup(func() { version.Version = origVersion })
	_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER_URL")

	err := installHelper()
	if err == nil || !strings.Contains(err.Error(), "not published") {
		t.Fatalf("err = %v, want a not-published error", err)
	}
}

func TestFetchToFileReportsBadStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusBadGateway)
	}))
	defer srv.Close()
	err := fetchToFile(srv.URL, filepath.Join(t.TempDir(), "x"))
	if err == nil || !strings.Contains(err.Error(), "http 502") {
		t.Fatalf("err = %v, want an http status error", err)
	}
}

// --- gate -------------------------------------------------------------------

func TestCheckPCMTooShortPassesThrough(t *testing.T) {
	d := CheckPCM([]byte{1, 2, 3}, 16000)
	if !d.Allow || d.Reason != "too_short" {
		t.Fatalf("decision = %+v, want too_short allow", d)
	}
}

func TestCheckPCMWithoutEnrolmentPassesThrough(t *testing.T) {
	testDB(t)
	d := CheckPCM(make([]byte, 16000*3), 16000)
	if !d.Allow || d.Reason != "not_enrolled" {
		t.Fatalf("decision = %+v, want not_enrolled allow", d)
	}
}

func TestCheckPCMFailsOpenWhenTheHelperIsGone(t *testing.T) {
	testDB(t)
	tempDataDir(t)
	if err := SaveSelf(1, []float32{1, 0, 0}, 1000); err != nil {
		t.Fatalf("save: %v", err)
	}
	orig := os.Getenv("CLAWBENCH_VOICEPRINT_HELPER")
	t.Cleanup(func() {
		if orig == "" {
			_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")
			return
		}
		_ = os.Setenv("CLAWBENCH_VOICEPRINT_HELPER", orig)
	})
	_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")
	StopHelper()

	d := CheckPCM(make([]byte, 16000*3), 16000)
	if !d.Allow || d.Reason != "error" {
		t.Fatalf("decision = %+v, want a fail-open error", d)
	}
}

func TestCheckPCMScoresTheEnrolledVoice(t *testing.T) {
	testDB(t)
	if err := SaveSelf(1, []float32{1, 0, 0}, 1000); err != nil {
		t.Fatalf("save: %v", err)
	}
	pcm := make([]byte, 16000*3)

	fakeHelper(t, `while read -r line; do echo '{"ok":true,"vector":[1,0,0]}'; done
`)
	d := CheckPCM(pcm, 16000)
	if !d.Allow || d.Reason != "match" || d.Score < 0.99 {
		t.Fatalf("decision = %+v, want a match", d)
	}

	fakeHelper(t, `while read -r line; do echo '{"ok":true,"vector":[0,1,0]}'; done
`)
	d = CheckPCM(pcm, 16000)
	if d.Allow || d.Reason != "not_me" {
		t.Fatalf("decision = %+v, want not_me", d)
	}
}

func TestReadyRequiresFilesAndASample(t *testing.T) {
	testDB(t)
	tempDataDir(t)
	fakeHelper(t, `case "$1" in --version) echo v0.110.0;; esac
`)
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if Ready() {
		t.Fatal("Ready must be false without the model files")
	}
	if err := os.WriteFile(CampplusPath(), []byte("model"), 0o644); err != nil {
		t.Fatalf("write model: %v", err)
	}
	if Ready() {
		t.Fatal("Ready must be false without an enrolled sample")
	}
	if err := SaveSelf(1, []float32{1}, 1000); err != nil {
		t.Fatalf("save: %v", err)
	}
	if !Ready() {
		t.Fatal("Ready must be true with the helper, the model and a sample")
	}
	enrolled, err := Enrolled()
	if err != nil || len(enrolled) != 1 {
		t.Fatalf("Enrolled = %v, %v", enrolled, err)
	}
}

// --- archive helpers --------------------------------------------------------

// gunzip decompresses an archive built by writeTarGzBytes.
func gunzip(t *testing.T, data []byte) *bytes.Reader {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	return bytes.NewReader(raw)
}

// writeTarGzBytes builds a gzip-compressed tar with the given files.
func writeTarGzBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatalf("tar header: %v", err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatalf("tar body: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

// writeTarGz writes that archive to disk.
func writeTarGz(t *testing.T, path string, files map[string]string) {
	t.Helper()
	if err := os.WriteFile(path, writeTarGzBytes(t, files), 0o644); err != nil {
		t.Fatalf("write archive: %v", err)
	}
}

// --- end-to-end install -----------------------------------------------------

func TestStartDownloadInstallsTheHelperAndTheEmbeddingModel(t *testing.T) {
	requireHelperInstallSupported(t)
	tempDataDir(t)
	resetDownloadState()
	t.Cleanup(resetDownloadState)

	// The helper comes from a local archive (the developer override).
	archive := filepath.Join(t.TempDir(), "helper.tar.gz")
	writeTarGz(t, archive, map[string]string{helperFile: "binary"})
	t.Setenv("CLAWBENCH_VOICEPRINT_HELPER_URL", archive)

	payload := []byte("campplus-bytes")
	sum := sha256.Sum256(payload)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/pyannote" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	origURL, origSize, origSHA := campplusURL, campplusSize, campplusSHA
	origPyURL := pyannoteURL
	t.Cleanup(func() {
		campplusURL, campplusSize, campplusSHA = origURL, origSize, origSHA
		pyannoteURL = origPyURL
	})
	campplusURL = srv.URL + "/campplus"
	campplusSize = int64(len(payload))
	campplusSHA = hex.EncodeToString(sum[:])
	// The segmentation archive cannot be produced here (no bzip2 writer), so
	// this run ends at its download — which is exactly the failure the caller
	// must see reported instead of a half-installed state.
	pyannoteURL = srv.URL + "/pyannote"
	pyannoteSize = 1
	pyannoteSHA = strings.Repeat("0", 64)

	StartDownload(false)
	deadline := time.Now().Add(10 * time.Second)
	for {
		dlMu.Lock()
		running, errText := dlRunning, dlErr
		dlMu.Unlock()
		if !running {
			if !strings.Contains(errText, "pyannote") {
				t.Fatalf("download error = %q, want it to name the pyannote step", errText)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the background install never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}

	if _, err := os.Stat(filepath.Join(Dir(), helperFile)); err != nil {
		t.Fatalf("helper not installed: %v", err)
	}
	got, err := os.ReadFile(CampplusPath())
	if err != nil {
		t.Fatalf("campplus not downloaded: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("campplus = %q", got)
	}
	if st := CurrentStatus(); st.Downloading || st.InstallTarget != "" {
		t.Fatalf("status after install = %+v, want idle", st)
	}
}

func TestLocalHelperArchivePicksTheNewest(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "dist", "voiceprint")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if got := localHelperArchiveIn(base); got != "" {
		t.Fatalf("empty dir = %q, want empty", got)
	}
	older := filepath.Join(dir, "voiceprint-helper-"+runtime.GOOS+"-"+runtime.GOARCH+"-v1.tar.gz")
	newer := filepath.Join(dir, "voiceprint-helper-"+runtime.GOOS+"-"+runtime.GOARCH+"-v2.tar.gz")
	for _, p := range []string{older, newer} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(older, past, past); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	if got := localHelperArchiveIn(base); got != newer {
		t.Fatalf("archive = %q, want the newest (%q)", got, newer)
	}
}

func TestHelperSourceURLsUsesTheLocalArchiveOnADevBuild(t *testing.T) {
	tempDataDir(t)
	origVersion := version.Version
	version.Version = ""
	t.Cleanup(func() { version.Version = origVersion })
	_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER_URL")

	// A dev build with no archive has nothing to offer.
	if got := helperSourceURLs(); len(got) != 0 {
		t.Fatalf("urls = %v, want none", got)
	}

	// With a local archive the install button still works.
	base := t.TempDir()
	dir := filepath.Join(base, "dist", "voiceprint")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	archive := filepath.Join(dir, "voiceprint-helper-"+runtime.GOOS+"-"+runtime.GOARCH+"-dev.tar.gz")
	if err := os.WriteFile(archive, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	origExe := osExecutable
	osExecutable = func() (string, error) { return filepath.Join(base, "server"), nil }
	t.Cleanup(func() { osExecutable = origExe })

	got := helperSourceURLs()
	if len(got) != 1 || got[0] != archive {
		t.Fatalf("urls = %v, want the local archive %q", got, archive)
	}
}

// --- wav parsing ------------------------------------------------------------

// buildWAV assembles a RIFF/WAVE payload with one fmt chunk and one data chunk.
// extraFmtID overrides the format tag, so the "not PCM" branch can be reached.
func buildWAV(channels uint16, rate uint32, bits uint16, data []byte, format uint16) []byte {
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // patched below
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, format)
	_ = binary.Write(&buf, binary.LittleEndian, channels)
	_ = binary.Write(&buf, binary.LittleEndian, rate)
	_ = binary.Write(&buf, binary.LittleEndian, rate*uint32(channels)*uint32(bits)/8) // byte rate
	_ = binary.Write(&buf, binary.LittleEndian, channels*bits/8)                      // block align
	_ = binary.Write(&buf, binary.LittleEndian, bits)
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(data)))
	buf.Write(data)
	out := buf.Bytes()
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(out)-8))
	return out
}

func TestParseWAVAcceptsTheRecorderShape(t *testing.T) {
	pcm := bytes.Repeat([]byte{1, 2}, 2000)
	data, rate, err := ParseWAV(buildWAV(1, 16000, 16, pcm, 1))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if rate != 16000 || !bytes.Equal(data, pcm) {
		t.Fatalf("data/rate = %d bytes / %d", len(data), rate)
	}
}

func TestParseWAVRejectsEveryOtherShape(t *testing.T) {
	pcm := bytes.Repeat([]byte{1, 2}, 2000)
	cases := map[string][]byte{
		"not riff":       []byte("OggS00000000"),
		"too short":      []byte("RIFF"),
		"stereo":         buildWAV(2, 16000, 16, pcm, 1),
		"8 bit":          buildWAV(1, 16000, 8, pcm, 1),
		"44.1k":          buildWAV(1, 44100, 16, pcm, 1),
		"float samples":  buildWAV(1, 16000, 16, pcm, 3),
		"too little pcm": buildWAV(1, 16000, 16, bytes.Repeat([]byte{1, 2}, 100), 1),
	}
	for name, raw := range cases {
		if _, _, err := ParseWAV(raw); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestParseWAVSkipsOddSizedChunks(t *testing.T) {
	// A chunk with an odd length is padded to an even boundary; the parser must
	// step over the pad byte or it reads the next id from the wrong offset.
	base := buildWAV(1, 16000, 16, bytes.Repeat([]byte{7, 7}, 2000), 1)
	var buf bytes.Buffer
	buf.Write(base[:36])
	buf.WriteString("LIST")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	buf.Write([]byte("abc"))
	buf.WriteByte(0)
	buf.Write(base[36:])
	out := buf.Bytes()
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(out)-8))

	data, _, err := ParseWAV(out)
	if err != nil {
		t.Fatalf("parse with a padded chunk: %v", err)
	}
	if len(data) != 4000 {
		t.Fatalf("data = %d bytes, want 4000", len(data))
	}
}

func TestParseWAVRejectsAShortFmtChunk(t *testing.T) {
	raw := append([]byte("RIFF\x00\x00\x00\x00WAVEfmt \x08\x00\x00\x00"), make([]byte, 8)...)
	if _, _, err := ParseWAV(raw); err == nil {
		t.Fatal("an 8-byte fmt chunk must be rejected")
	}
}

// --- matching ---------------------------------------------------------------

func TestCosineHandlesDegenerateInput(t *testing.T) {
	if got := Cosine(nil, nil); got != 0 {
		t.Fatalf("empty = %v", got)
	}
	if got := Cosine([]float32{1, 0}, []float32{1}); got != 0 {
		t.Fatalf("length mismatch = %v", got)
	}
	if got := Cosine([]float32{0, 0}, []float32{1, 1}); got != 0 {
		t.Fatalf("zero norm = %v", got)
	}
	if got := Cosine([]float32{1, 0}, []float32{1, 0}); got != 1 {
		t.Fatalf("identical = %v", got)
	}
}

func TestScoreAveragesTheBestThree(t *testing.T) {
	if got := Score(nil, []Sample{{Vector: []float32{1}}}); got != 0 {
		t.Fatalf("empty vector = %v", got)
	}
	if got := Score([]float32{1}, nil); got != 0 {
		t.Fatalf("no samples = %v", got)
	}
	// Four samples: only the three closest count.
	samples := []Sample{
		{Vector: []float32{1, 0}},  // 1.0
		{Vector: []float32{0, 1}},  // 0.0
		{Vector: []float32{1, 1}},  // 0.707
		{Vector: []float32{-1, 0}}, // -1.0
	}
	got := Score([]float32{1, 0}, samples)
	want := (1.0 + 0.7071067811865476 + 0.0) / 3
	if diff := got - want; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("score = %v, want %v", got, want)
	}
}

// --- gate edges -------------------------------------------------------------

func TestCheckPCMDefaultsTheRateAndFailsOpenWithoutADatabase(t *testing.T) {
	// rate <= 0 falls back to 16 kHz, so a short clip is still "too short".
	if d := CheckPCM([]byte{1}, 0); !d.Allow || d.Reason != "too_short" {
		t.Fatalf("decision = %+v", d)
	}
	cleanup := store.SetDBForTest(nil, nil)
	defer cleanup()
	if d := CheckPCM(make([]byte, 16000*3), 16000); !d.Allow || d.Reason != "error" {
		t.Fatalf("decision without a database = %+v, want a fail-open error", d)
	}
}

func TestHelperPathFindsACopyNextToTheServer(t *testing.T) {
	tempDataDir(t)
	orig := os.Getenv("CLAWBENCH_VOICEPRINT_HELPER")
	t.Cleanup(func() {
		if orig == "" {
			_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")
			return
		}
		_ = os.Setenv("CLAWBENCH_VOICEPRINT_HELPER", orig)
	})
	_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")

	base := t.TempDir()
	beside := filepath.Join(base, helperFile)
	if err := os.WriteFile(beside, []byte("x"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	origExe := osExecutable
	osExecutable = func() (string, error) { return filepath.Join(base, "clawbench"), nil }
	t.Cleanup(func() { osExecutable = origExe })

	if got := HelperPath(); got != beside {
		t.Fatalf("HelperPath = %q, want the copy beside the server %q", got, beside)
	}
}

func TestParseWAVClampsATruncatedDataChunk(t *testing.T) {
	raw := buildWAV(1, 16000, 16, bytes.Repeat([]byte{1, 2}, 2000), 1)
	// Cut the tail: the header still claims the full data length.
	truncated := raw[:len(raw)-10]
	data, _, err := ParseWAV(truncated)
	if err != nil {
		t.Fatalf("a clamped chunk should still parse: %v", err)
	}
	if len(data) != 3990 {
		t.Fatalf("data = %d bytes, want the clamped 3990", len(data))
	}
}

func TestStoreReportsAMissingSchema(t *testing.T) {
	// A database with no voiceprint tables: every reader and writer must
	// surface the SQL error instead of returning empty data.
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	db.SetMaxOpenConns(1)
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
	})

	if _, err := Samples(); err == nil {
		t.Fatal("Samples must fail without the schema")
	}
	if err := SaveSelf(1, []float32{1}, 100); err == nil {
		t.Fatal("SaveSelf must fail without the schema")
	}
	if err := SaveSettings(Settings{Sensitivity: "strict"}); err == nil {
		t.Fatal("SaveSettings must fail without the schema")
	}
	if err := DeleteSelfSlot(1); err == nil {
		t.Fatal("DeleteSelfSlot must fail without the schema")
	}
	if err := Clear(); err == nil {
		t.Fatal("Clear must fail without the schema")
	}
}
