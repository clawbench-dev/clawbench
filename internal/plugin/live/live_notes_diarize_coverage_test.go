package live

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/voiceprint"
)

// requirePosixShell skips tests whose fake helper or fake ffmpeg is a POSIX
// shell script: Windows cannot execute one.
func requirePosixShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake helper is a POSIX shell script")
	}
}

// installFakeHelper points the voiceprint client at a shell script that answers
// every embed request with the same vector. The helper protocol is a long-lived
// process reading one JSON request per line, so the script loops on stdin.
func installFakeHelper(t *testing.T, vector string) {
	t.Helper()
	helper := filepath.Join(t.TempDir(), "voiceprint-helper")
	script := `#!/bin/sh
case "$1" in
  --version) echo v0.110.0; exit 0;;
esac
while read -r line; do
  echo '{"ok":true,"vector":` + vector + `}'
done
`
	require.NoError(t, os.WriteFile(helper, []byte(script), 0o755))
	voiceprint.StopHelper()
	t.Setenv("CLAWBENCH_VOICEPRINT_HELPER", helper)
	t.Cleanup(voiceprint.StopHelper)
}

// One voice means every window embeds to (nearly) the same vector; the pass must
// not pay for a full diarization run.
func TestLikelyMultipleSpeakersRejectsASingleVoice(t *testing.T) {
	requirePosixShell(t)
	installFakeHelper(t, "[1,0]")

	// 8 seconds: enough for the precheck's eight windows.
	multi, err := likelyMultipleSpeakers(make([]byte, diarizeSampleRate*2*8))
	require.NoError(t, err)
	assert.False(t, multi, "identical embeddings are one speaker")
}

// Too little audio cannot be judged; the caller treats it as a single voice.
func TestLikelyMultipleSpeakersRejectsAShortClip(t *testing.T) {
	multi, err := likelyMultipleSpeakers(make([]byte, diarizeSampleRate))
	require.NoError(t, err)
	assert.False(t, multi)
}

func TestReadWavPCMReportsAMissingFile(t *testing.T) {
	_, err := readWavPCM(filepath.Join(t.TempDir(), "absent.wav"))
	require.Error(t, err)
}

// Without ffmpeg the pass must fail with its own message instead of running a
// command that cannot exist.
func TestConvertToWavRequiresFFmpeg(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, cleanup, err := convertToWav(context.Background(), "in.webm")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ffmpeg is not installed")
	cleanup()
}
