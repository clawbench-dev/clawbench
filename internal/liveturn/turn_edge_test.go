package liveturn

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Start is idempotent while a relay is up: the meeting plugin calls Ensure on
// every room open, and a second bind would fail with address-in-use and take
// the working relay down with it.
func TestServerStartIsIdempotentWhileRunning(t *testing.T) {
	s := NewServer(Config{
		Host:       "127.0.0.1",
		Port:       freePort(t),
		ValidToken: func(string) bool { return true },
	})
	t.Cleanup(s.Stop)

	first := s.Start()
	require.True(t, first.Running, first.Error)
	second := s.Start()
	require.True(t, second.Running, second.Error)
	assert.Equal(t, first.Port, second.Port, "the second Start must not rebind")
	assert.Empty(t, second.Error)

	// The credential signed after the no-op Start still authenticates: the
	// secret must not have been regenerated.
	cred, ok := s.Issue("meeting")
	require.True(t, ok)
	if _, ok := s.authenticate(cred.Username, Realm); !ok {
		t.Fatal("a credential issued after the no-op Start must still authenticate")
	}
}

// Stop is safe on a server that never started, and Issue answers "not running"
// rather than signing a credential nobody can use.
func TestStopBeforeStartIsSafe(t *testing.T) {
	s := NewServer(Config{Port: freePort(t)})
	assert.NotPanics(t, func() { s.Stop() })
	assert.False(t, s.Status().Running)
	if _, ok := s.Issue("meeting"); ok {
		t.Fatal("Issue must refuse before the relay is running")
	}
	// Stop twice is fine too — the plugin tears down on every meeting end.
	assert.NotPanics(t, func() { s.Stop() })
}

// Issue refuses an empty meeting token: a credential with no token would
// authenticate every meeting (ValidToken would never be asked).
func TestIssueRefusesEmptyToken(t *testing.T) {
	s := NewServer(Config{
		Host:       "127.0.0.1",
		Port:       freePort(t),
		ValidToken: func(string) bool { return true },
	})
	t.Cleanup(s.Stop)
	require.True(t, s.Start().Running)
	if _, ok := s.Issue(""); ok {
		t.Fatal("Issue must refuse an empty meeting token")
	}
}

// A bind failure is recorded in Status, not panicked: the meeting falls back to
// UDP instead of taking the process down.
func TestStartReportsBindFailureWithoutPanicking(t *testing.T) {
	port := freePort(t)
	first := NewServer(Config{Host: "127.0.0.1", Port: port, ValidToken: func(string) bool { return true }})
	t.Cleanup(first.Stop)
	require.True(t, first.Start().Running)

	second := NewServer(Config{Host: "127.0.0.1", Port: port, ValidToken: func(string) bool { return true }})
	t.Cleanup(second.Stop)
	st := second.Start()
	assert.False(t, st.Running)
	assert.True(t, st.Enabled, "a configured port that cannot bind is still an enabled relay")
	assert.Contains(t, st.Error, "listen")
}

// authenticate is the boundary a TURN client reaches: every malformed username
// must be refused rather than answered with a key.
func TestAuthenticateRefusesMalformedUsernames(t *testing.T) {
	s := NewServer(Config{
		Host:       "127.0.0.1",
		Port:       freePort(t),
		ValidToken: func(string) bool { return true },
	})
	t.Cleanup(s.Stop)
	require.True(t, s.Start().Running)

	for _, username := range []string{
		"",             // nothing at all
		"no-separator", // no "expiry:token" split
		"12345:",       // empty token
		":meeting",     // no expiry
		"notanumber:meeting",
		"1:meeting",     // expired long ago
		"99999999999:x", // expiry beyond the accepted window
	} {
		if _, ok := s.authenticate(username, Realm); ok {
			t.Errorf("username %q must be refused", username)
		}
	}
}

// ValidToken is the per-meeting gate: a token that is not the open meeting's
// must be refused even when the expiry and the signature are fine.
func TestAuthenticateHonoursValidTokenGate(t *testing.T) {
	s := NewServer(Config{
		Host:       "127.0.0.1",
		Port:       freePort(t),
		ValidToken: func(tok string) bool { return tok == "open-meeting" },
	})
	t.Cleanup(s.Stop)
	require.True(t, s.Start().Running)

	good, ok := s.Issue("open-meeting")
	require.True(t, ok)
	if _, ok := s.authenticate(good.Username, Realm); !ok {
		t.Fatal("the open meeting's credential must authenticate")
	}
	// Same expiry and signature shape, a token the gate does not accept.
	other, ok := s.Issue("closed-meeting")
	require.True(t, ok)
	if _, ok := s.authenticate(other.Username, Realm); ok {
		t.Fatal("a token the gate rejects must not authenticate")
	}
}

// relayIP picks what goes into relayed candidates. A literal IP in PublicHost
// wins; a hostname is resolved; without either, a local non-loopback address is
// used; and only when nothing is available does it fall back to loopback (never
// an empty IP, which would produce a malformed candidate).
func TestRelayIPResolutionOrder(t *testing.T) {
	t.Run("literal public host wins", func(t *testing.T) {
		s := NewServer(Config{PublicHost: "203.0.113.7", Host: "10.0.0.1"})
		assert.Equal(t, "203.0.113.7", s.relayIP().String())
	})

	t.Run("a specific bind address is the next hint", func(t *testing.T) {
		s := NewServer(Config{Host: "10.0.0.5"})
		assert.Equal(t, "10.0.0.5", s.relayIP().String())
	})

	t.Run("an unspecified bind address is not a hint", func(t *testing.T) {
		// 0.0.0.0 says nothing about which address peers can reach.
		s := NewServer(Config{Host: "0.0.0.0"})
		ip := s.relayIP()
		require.NotNil(t, ip)
		assert.False(t, ip.IsUnspecified(), "the answer must be a concrete address, got %v", ip)
	})

	t.Run("localhost resolves to a usable address", func(t *testing.T) {
		// The hostname path: resolution must answer something, and a loopback
		// answer is skipped in favour of a real local address when one exists.
		s := NewServer(Config{PublicHost: "localhost"})
		ip := s.relayIP()
		require.NotNil(t, ip)
		assert.True(t, ip.To4() != nil, "relayed candidates are IPv4, got %v", ip)
	})

	t.Run("always answers a v4 address", func(t *testing.T) {
		// Even on a host with no usable interface the answer must be a valid
		// IPv4 — an empty IP would build a candidate no client can parse.
		ip := NewServer(Config{}).relayIP()
		require.NotNil(t, ip)
		assert.NotNil(t, ip.To4(), "relayIP must answer an IPv4 address, got %v", ip)
		assert.False(t, ip.IsUnspecified())
	})
}

// firstLocalIPv4 must never hand back a loopback or IPv6 address: the relay
// advertises it to remote peers.
func TestFirstLocalIPv4SkipsLoopbackAndIPv6(t *testing.T) {
	if ip := firstLocalIPv4(); ip != nil {
		assert.NotNil(t, ip.To4(), "must be IPv4, got %v", ip)
		assert.False(t, ip.IsLoopback(), "must not advertise loopback, got %v", ip)
	}
}

// The REST password is a keyed hash of the username: same inputs, same answer,
// and it changes with the secret (otherwise a leaked credential outlives a
// restart).
func TestRestPasswordIsDeterministicAndKeyed(t *testing.T) {
	a, err := restPassword("secret-a", "1700000000:meeting")
	require.NoError(t, err)
	b, err := restPassword("secret-a", "1700000000:meeting")
	require.NoError(t, err)
	assert.Equal(t, a, b)

	c, err := restPassword("secret-b", "1700000000:meeting")
	require.NoError(t, err)
	assert.NotEqual(t, a, c, "the password must change with the relay secret")

	d, err := restPassword("secret-a", "1700000000:other")
	require.NoError(t, err)
	assert.NotEqual(t, a, d, "the password must change with the username")
}

// randomSecret must produce a fresh secret each time and never an empty one —
// an empty secret would make every REST password a fixed hash of the username.
func TestRandomSecretIsNonEmptyAndUnique(t *testing.T) {
	seen := map[string]bool{}
	for range 8 {
		s, err := randomSecret()
		require.NoError(t, err)
		assert.NotEmpty(t, s)
		assert.False(t, seen[s], "randomSecret returned a duplicate: %q", s)
		seen[s] = true
		// It is base64 of 32 bytes: no padding surprises, and it survives being
		// embedded in the username field of a TURN credential.
		assert.NotContains(t, s, ":", "a ':' would break the username split")
		assert.Equal(t, strings.TrimSpace(s), s)
	}
}
