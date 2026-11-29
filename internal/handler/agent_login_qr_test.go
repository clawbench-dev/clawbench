package handler

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeBackendLoginQR_UnknownBackendIs404(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/backends/does-not-exist/login/qr", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeBackendLoginQR, req)

	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}

// A backend that declares no QRLoginCmd must refuse instead of starting some
// other command: the client only learns whether the flow exists from this
// answer.
func TestServeBackendLoginQR_BackendWithoutCommandIs400(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/backends/claude/login/qr", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeBackendLoginQR, req)

	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "QRLoginUnavailable")
}

func TestServeBackendLoginQR_GetBeforeStartIsIdle(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/backends/doubao/login/qr", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeBackendLoginQR, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"state":"idle"`)
}

func TestServeBackendLoginQR_RejectsOtherMethods(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPut, "/api/backends/doubao/login/qr", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeBackendLoginQR, req)

	assert.Equal(t, http.StatusMethodNotAllowed, w.Code, w.Body.String())
}

// The prefix has one registered handler, so it must route both subresources and
// keep answering 404 for anything else.
func TestServeBackendSubRoutes_DispatchesLoginQR(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/backends/doubao/login/qr", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeBackendSubRoutes, req)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())

	unknown := newRequest(t, http.MethodGet, "/api/backends/doubao/something-else", nil)
	withProjectCookie(unknown, env.ProjectDir)
	w = callHandler(ServeBackendSubRoutes, unknown)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}
