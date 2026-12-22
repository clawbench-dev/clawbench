package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMCPSessionID_RequiresValidToken(t *testing.T) {
	SetMCPToken("tok-1")
	t.Cleanup(func() { SetMCPToken("") })

	mkReq := func(remote, token, session string) *http.Request {
		r := httptest.NewRequest("GET", "/api/kb/search", http.NoBody)
		r.RemoteAddr = remote
		if token != "" {
			r.Header.Set(MCPTokenHeader, token)
		}
		if session != "" {
			r.Header.Set(SessionIDHeader, session)
		}
		return r
	}

	t.Run("valid token + header returns session", func(t *testing.T) {
		id, ok := MCPSessionID(mkReq("127.0.0.1:1234", "tok-1", "sess-1"))
		assert.True(t, ok)
		assert.Equal(t, "sess-1", id)
	})
	t.Run("no token header is ignored", func(t *testing.T) {
		_, ok := MCPSessionID(mkReq("127.0.0.1:1234", "", "sess-1"))
		assert.False(t, ok)
	})
	t.Run("wrong token is ignored", func(t *testing.T) {
		_, ok := MCPSessionID(mkReq("127.0.0.1:1234", "wrong", "sess-1"))
		assert.False(t, ok)
	})
	t.Run("valid token but missing header", func(t *testing.T) {
		_, ok := MCPSessionID(mkReq("127.0.0.1:1234", "tok-1", ""))
		assert.False(t, ok)
	})
	t.Run("remote caller is ignored", func(t *testing.T) {
		_, ok := MCPSessionID(mkReq("10.0.0.9:1234", "tok-1", "sess-1"))
		assert.False(t, ok)
	})
	t.Run("nil request is ignored", func(t *testing.T) {
		_, ok := MCPSessionID(nil)
		assert.False(t, ok)
	})
}
