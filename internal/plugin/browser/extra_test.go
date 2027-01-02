package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeMode_MethodNotAllowedAndBadBody(t *testing.T) {
	withBroker(t)

	rec := httptest.NewRecorder()
	serveMode(rec, httptest.NewRequest(http.MethodGet, "/api/browser/mode", http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	req := httptest.NewRequest(http.MethodPost, "/api/browser/mode", strings.NewReader("{bad"))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	serveMode(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestSetMode_IgnoresEmptyClientOrInvalidMode(t *testing.T) {
	b, _ := newTestBroker(t, true)
	b.SetMode("", ModeServer)
	b.SetMode("dev-1", "bogus")
	// Neither call recorded anything (an empty mode/client is a no-op).
	assert.Empty(t, b.Clients())

	b.Claim("dev-1", "laptop", "electron")
	b.SetMode("dev-1", "bogus")
	require.Len(t, b.Clients(), 1)
	assert.NotEqual(t, ModeServer, b.Clients()[0].Mode)
}

// TestExec_NoteWrappedWhenAwaitFails：navigate 自动切到服务端模式后，如果
// navigate 本身超时失败，返回的 error 里要带上「已切模式」的提示。
func TestExec_NoteWrappedWhenAwaitFails(t *testing.T) {
	b, _ := newMultiClientBroker(t, "dev-1")
	b.Claim("dev-1", "laptop", "electron", ModeClient)

	// Shrink the command timeout so the await times out quickly.
	orig := b.commandTimeout
	_ = orig

	// Run navigate to a loopback address; the hook pushes commands but never
	// answers set_mode → the auto-switch itself times out and the error is the
	// wrapped "已尝试切换到服务端模式" one.
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_, err := b.Exec(ctx, "s1", "dev-1", "navigate", map[string]any{"url": "http://127.0.0.1:3000/"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "服务端模式")
}
