package proxy

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Protocol reports the scheme the proxy dials its target with, so callers can
// show/decide http vs https for the mapping.
func TestReverseProxy_Protocol(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	for _, scheme := range []string{"http", "https"} {
		rp, err := NewReverseProxy("127.0.0.1", 0, backend.Listener.Addr().String(), scheme)
		require.NoError(t, err)
		assert.Equal(t, scheme, rp.Protocol())
		rp.Close()
	}

	// An empty scheme defaults to http.
	rp, err := NewReverseProxy("127.0.0.1", 0, backend.Listener.Addr().String(), "")
	require.NoError(t, err)
	assert.Equal(t, schemeHTTP, rp.Protocol())
	rp.Close()
}
