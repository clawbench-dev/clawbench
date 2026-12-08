package voiceprint

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"clawbench/internal/model"
)

// requireHelperInstallSupported skips tests that drive installHelper.
//
// The helper is a native build against the sherpa-onnx/ONNX Runtime Linux
// libraries, so installHelper refuses every other OS with "no voiceprint
// helper asset for <os>" — there is no asset to install. Those tests describe
// the Linux install path; on macOS/Windows there is nothing to exercise.
func requireHelperInstallSupported(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skipf("voiceprint helper is Linux-only (runtime.GOOS=%s)", runtime.GOOS)
	}
}

func writeArchive(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for name, body := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestUnpackHelperInstallsBinaryAndLibraries(t *testing.T) {
	prev := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = prev })
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(Dir(), "a.tar.gz")
	writeArchive(t, archive, map[string]string{
		"voiceprint-helper":           "#!/bin/sh\necho 0.1.0\n",
		"lib/libsherpa-onnx-c-api.so": "so",
		"lib/libonnxruntime.so":       "so",
		"extra/README.md":             "ignored",
	})
	if err := unpackHelper(archive); err != nil {
		t.Fatal(err)
	}
	if !fileExists(HelperPath()) {
		t.Fatal("helper not installed")
	}
	st, err := os.Stat(HelperPath())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm()&0o100 == 0 {
		// Windows has no executable bit; os.Stat reports 0666 there.
		t.Fatalf("helper is not executable: %v", st.Mode())
	}
	if !fileExists(filepath.Join(LibDir(), "libonnxruntime.so")) {
		t.Fatal("shared library not installed")
	}
	if fileExists(filepath.Join(Dir(), "extra", "README.md")) {
		t.Fatal("archive wrote a path outside the install layout")
	}
}

func TestUnpackHelperRejectsArchiveWithoutBinary(t *testing.T) {
	prev := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = prev })
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(Dir(), "b.tar.gz")
	writeArchive(t, archive, map[string]string{"lib/libonnxruntime.so": "so"})
	if err := unpackHelper(archive); err == nil {
		t.Fatal("expected an error for an archive without the helper")
	}
}

func TestHelperStateUnpublishedBuild(t *testing.T) {
	prevDir := model.DataDir
	prevHelper := os.Getenv("CLAWBENCH_VOICEPRINT_HELPER")
	model.DataDir = t.TempDir()
	os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")
	t.Cleanup(func() {
		model.DataDir = prevDir
		if prevHelper != "" {
			_ = os.Setenv("CLAWBENCH_VOICEPRINT_HELPER", prevHelper)
		}
	})
	// "dev" is not a release tag, so there is no asset to download: the page
	// must report "unavailable" (build-script hint) rather than "missing".
	if helperReleaseTag() != "" {
		t.Skipf("this test build reports release tag %q", helperReleaseTag())
	}
	if got := helperState(); got != "unavailable" {
		t.Fatalf("helperState = %q, want unavailable", got)
	}
}

func TestHelperOverrideInstallsFromLocalArchive(t *testing.T) {
	requireHelperInstallSupported(t)
	prevDir := model.DataDir
	prevHelper := os.Getenv("CLAWBENCH_VOICEPRINT_HELPER")
	model.DataDir = t.TempDir()
	os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")
	t.Cleanup(func() {
		model.DataDir = prevDir
		_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER_URL")
		if prevHelper != "" {
			_ = os.Setenv("CLAWBENCH_VOICEPRINT_HELPER", prevHelper)
		}
	})

	archive := filepath.Join(t.TempDir(), "helper.tar.gz")
	writeArchive(t, archive, map[string]string{
		"voiceprint-helper":           "#!/bin/sh\necho dev\n",
		"lib/libsherpa-onnx-c-api.so": "so",
	})
	t.Setenv("CLAWBENCH_VOICEPRINT_HELPER_URL", archive)

	if got := helperState(); got != "missing" {
		t.Fatalf("helperState = %q, want missing", got)
	}
	if err := installHelper(); err != nil {
		t.Fatal(err)
	}
	if !fileExists(HelperPath()) {
		t.Fatal("helper not installed from the override")
	}
}
