package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"clawbench/internal/middleware"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
)

// AuthRequired() can be true because a password is set while CookieToken is
// still empty; IsAuthenticated must reject rather than compare against an
// empty token.
func TestIsAuthenticated_EmptyCookieTokenRejects(t *testing.T) {
	withSavedToken(func() {
		model.SessionToken = "password-hash"
		model.CookieToken = ""

		req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
		assert.False(t, middleware.IsAuthenticated(req))
	})
}
