package service

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests drive a real child process. A shell script stands in for the
// vendor CLI so the wire contract (`QR_IMAGE=<path>` then block) is exercised
// without installing Doubao. Windows has no /bin/sh, so the process-level cases
// are skipped there; the state machine itself is platform independent.
func skipWithoutShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("no /bin/sh on Windows")
	}
}

func writeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "login.sh")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	return path
}

func resetQRLoginForTest(t *testing.T) {
	t.Helper()
	ShutdownAgentQRLogins()
	qrLoginMu.Lock()
	qrLoginRuns = map[string]*agentQRLoginRun{}
	qrLoginMu.Unlock()
	t.Cleanup(func() {
		ShutdownAgentQRLogins()
		qrLoginMu.Lock()
		qrLoginRuns = map[string]*agentQRLoginRun{}
		qrLoginMu.Unlock()
	})
}

func waitForState(t *testing.T, want ...string) AgentQRLoginStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		status, ok := GetAgentQRLogin("doubao")
		if ok {
			for _, w := range want {
				if status.State == w {
					return status
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	status, _ := GetAgentQRLogin("doubao")
	t.Fatalf("state never became %v (last: %+v)", want, status)
	return AgentQRLoginStatus{}
}

func TestStartAgentQRLogin_EmptyCommand(t *testing.T) {
	_, err := StartAgentQRLogin("doubao", "  ")
	assert.ErrorIs(t, err, ErrAgentQRLoginUnavailable)
}

func TestAgentQRLogin_ReadsQRImageAndWaits(t *testing.T) {
	skipWithoutShell(t)
	resetQRLoginForTest(t)

	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3}
	imgPath := filepath.Join(t.TempDir(), "qrcode.png")
	require.NoError(t, os.WriteFile(imgPath, png, 0o600))
	t.Setenv("QR_IMG", imgPath)

	script := writeScript(t, `printf 'QR_IMAGE=%s\n' "$QR_IMG"
sleep 30`)

	status, err := StartAgentQRLogin("doubao", script)
	require.NoError(t, err)
	assert.Equal(t, AgentQRLoginStarting, status.State)

	status = waitForState(t, AgentQRLoginWaiting)
	assert.Equal(t, "doubao", status.Backend)
	require.True(t, strings.HasPrefix(status.Image, "data:image/png;base64,"), status.Image)
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(status.Image, "data:image/png;base64,"))
	require.NoError(t, err)
	assert.Equal(t, png, raw)

	// A second start while waiting must not spawn another process; it reports
	// the same image.
	again, err := StartAgentQRLogin("doubao", script)
	require.NoError(t, err)
	assert.Equal(t, AgentQRLoginWaiting, again.State)
	assert.Equal(t, status.Image, again.Image)

	assert.True(t, CancelAgentQRLogin("doubao"))
	status = waitForState(t, AgentQRLoginCancelled)
	// The reason text is the client's (i18n), not the server's: this process
	// only reports the state.
	assert.Empty(t, status.Message)
}

func TestAgentQRLogin_NonZeroExitIsFailedWithOutput(t *testing.T) {
	skipWithoutShell(t)
	resetQRLoginForTest(t)

	script := writeScript(t, `echo "account store is locked" >&2
exit 3`)

	_, err := StartAgentQRLogin("doubao", script)
	require.NoError(t, err)

	status := waitForState(t, AgentQRLoginFailed)
	assert.Contains(t, status.Message, "account store is locked")
}

func TestAgentQRLogin_TimeoutExpires(t *testing.T) {
	skipWithoutShell(t)
	resetQRLoginForTest(t)

	prevTimeout := agentQRLoginTimeout
	agentQRLoginTimeout = 150 * time.Millisecond
	t.Cleanup(func() { agentQRLoginTimeout = prevTimeout })

	script := writeScript(t, `echo "no QR yet"
sleep 30`)

	_, err := StartAgentQRLogin("doubao", script)
	require.NoError(t, err)

	status := waitForState(t, AgentQRLoginExpired)
	// The wording is the client's; the server only reports the state, and the
	// pending QR image must be dropped with it.
	assert.Empty(t, status.Message)
	assert.Empty(t, status.Image)
}

func TestAgentQRLogin_SuccessWhenProcessExitsZero(t *testing.T) {
	skipWithoutShell(t)
	resetQRLoginForTest(t)

	script := writeScript(t, `echo "signed in"`)

	_, err := StartAgentQRLogin("doubao", script)
	require.NoError(t, err)

	status := waitForState(t, AgentQRLoginSuccess)
	assert.Empty(t, status.Message)
}

func TestGetAgentQRLogin_UnknownBackend(t *testing.T) {
	resetQRLoginForTest(t)
	_, ok := GetAgentQRLogin("never-started")
	assert.False(t, ok)
}

func TestCancelAgentQRLogin_NothingRunning(t *testing.T) {
	resetQRLoginForTest(t)
	assert.False(t, CancelAgentQRLogin("never-started"))
}
