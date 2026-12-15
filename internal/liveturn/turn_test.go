package liveturn

import (
	"encoding/json"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/pion/turn/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	return port
}

func TestServerDisabledWhenPortZero(t *testing.T) {
	s := NewServer(Config{Port: 0})
	st := s.Start()
	assert.False(t, st.Enabled)
	assert.False(t, st.Running)
	_, ok := s.Issue("meeting")
	assert.False(t, ok)
}

func TestServerInvalidPortReportsError(t *testing.T) {
	s := NewServer(Config{Port: 70000})
	st := s.Start()
	assert.True(t, st.Enabled)
	assert.False(t, st.Running)
	assert.Contains(t, st.Error, "invalid tcp_port")
}

func TestServerStartIssueAndAuthenticate(t *testing.T) {
	port := freePort(t)
	s := NewServer(Config{
		Host:       "127.0.0.1",
		Port:       port,
		PublicHost: "meet.example.com",
		ValidToken: func(tok string) bool { return tok == "meeting-token" },
	})
	t.Cleanup(s.Stop)

	st := s.Start()
	require.True(t, st.Running, st.Error)
	assert.Equal(t, port, st.Port)
	assert.Equal(t, "meet.example.com", st.Host)

	cred, ok := s.Issue("meeting-token")
	require.True(t, ok)
	assert.Equal(t, "meet.example.com", cred.Host)
	assert.Equal(t, port, cred.Port)
	assert.Contains(t, cred.Username, ":meeting-token")
	assert.NotEmpty(t, cred.Credential)

	key, ok := s.authenticate(cred.Username, Realm)
	assert.True(t, ok)
	assert.NotEmpty(t, key)

	// An expired username is refused even with a valid signature.
	expired := strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10) + ":meeting-token"
	_, ok = s.authenticate(expired, Realm)
	assert.False(t, ok)

	// A meeting that no longer exists is refused.
	unknown := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10) + ":other-meeting"
	_, ok = s.authenticate(unknown, Realm)
	assert.False(t, ok)

	// Malformed usernames never authenticate.
	_, ok = s.authenticate("garbage", Realm)
	assert.False(t, ok)

	// Issuing without a token is refused.
	_, ok = s.Issue("")
	assert.False(t, ok)
}

func TestServerRejectsPortAlreadyInUse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	port := ln.Addr().(*net.TCPAddr).Port

	s := NewServer(Config{Host: "127.0.0.1", Port: port})
	st := s.Start()
	assert.True(t, st.Enabled)
	assert.False(t, st.Running)
	assert.NotEmpty(t, st.Error)
}

func TestServerAllocatesOverTCP(t *testing.T) {
	port := freePort(t)
	s := NewServer(Config{
		Host:       "127.0.0.1",
		Port:       port,
		PublicHost: "127.0.0.1",
		ValidToken: func(tok string) bool { return tok == "meeting-token" },
	})
	t.Cleanup(s.Stop)
	require.True(t, s.Start().Running)

	cred, ok := s.Issue("meeting-token")
	require.True(t, ok)

	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	client, err := turn.NewClient(&turn.ClientConfig{
		Conn:           turn.NewSTUNConn(conn),
		STUNServerAddr: addr,
		TURNServerAddr: addr,
		Username:       cred.Username,
		Password:       cred.Credential,
		Realm:          Realm,
	})
	require.NoError(t, err)
	require.NoError(t, client.Listen())
	defer client.Close()

	allocation, err := client.Allocate()
	require.NoError(t, err)
	assert.NotEmpty(t, allocation.LocalAddr().String())
	require.NoError(t, allocation.Close())
}

func TestStatusJSONShape(t *testing.T) {
	b, err := json.Marshal(Status{Enabled: true, Running: true, Port: 20010})
	require.NoError(t, err)
	assert.JSONEq(t, `{"enabled":true,"running":true,"port":20010}`, string(b))
}

func TestDefaultServerLifecycle(t *testing.T) {
	t.Cleanup(Stop)
	port := freePort(t)
	st := Start(Config{
		Host:       "127.0.0.1",
		Port:       port,
		PublicHost: "127.0.0.1",
		ValidToken: func(string) bool { return true },
	})
	require.True(t, st.Running)
	assert.Equal(t, st, CurrentStatus())
	cred, ok := IssueForMeeting("m1")
	require.True(t, ok)
	assert.NotEmpty(t, cred.Username)

	Stop()
	assert.False(t, CurrentStatus().Running)
	_, ok = IssueForMeeting("m1")
	assert.False(t, ok)
}

func TestStopFreesPortForImmediateRebind(t *testing.T) {
	port := freePort(t)
	first := NewServer(Config{Host: "127.0.0.1", Port: port})
	require.True(t, first.Start().Running)
	first.Stop()

	second := NewServer(Config{Host: "127.0.0.1", Port: port})
	t.Cleanup(second.Stop)
	st := second.Start()
	require.True(t, st.Running, st.Error)
	assert.Equal(t, port, st.Port)
}

func TestServerRejectsWrongCredentialThroughTURNListener(t *testing.T) {
	port := freePort(t)
	s := NewServer(Config{
		Host:       "127.0.0.1",
		Port:       port,
		PublicHost: "127.0.0.1",
		ValidToken: func(tok string) bool { return tok == "meeting-token" },
	})
	t.Cleanup(s.Stop)
	require.True(t, s.Start().Running)

	cred, ok := s.Issue("meeting-token")
	require.True(t, ok)

	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	client, err := turn.NewClient(&turn.ClientConfig{
		Conn:           turn.NewSTUNConn(conn),
		STUNServerAddr: addr,
		TURNServerAddr: addr,
		Username:       cred.Username,
		Password:       "definitely-wrong",
		Realm:          Realm,
	})
	require.NoError(t, err)
	require.NoError(t, client.Listen())
	defer client.Close()

	_, err = client.Allocate()
	assert.Error(t, err, "a wrong password must not get a relay allocation")
}

func TestAuthenticateRejectsForeignRealm(t *testing.T) {
	port := freePort(t)
	s := NewServer(Config{
		Host:       "127.0.0.1",
		Port:       port,
		PublicHost: "meet.example.com",
		ValidToken: func(tok string) bool { return tok == "meeting-token" },
	})
	t.Cleanup(s.Stop)
	require.True(t, s.Start().Running)
	cred, ok := s.Issue("meeting-token")
	require.True(t, ok)

	if _, ok := s.authenticate(cred.Username, Realm); !ok {
		t.Fatalf("the configured realm must authenticate")
	}
	for _, bad := range []string{"", "evil", "ClawBench"} {
		if _, ok := s.authenticate(cred.Username, bad); ok {
			t.Fatalf("foreign realm %q must be rejected", bad)
		}
	}
}

// Two callers racing Ensure/Start/Stop must never leave the package pointing at
// a closed server while Status reports Running, and must not trip the race
// detector on the shared defaultServer pointer.
func TestEnsureStartStopConcurrentIsConsistent(t *testing.T) {
	t.Cleanup(Stop)
	port := freePort(t)
	cfg := Config{
		Host:       "127.0.0.1",
		Port:       port,
		ValidToken: func(string) bool { return true },
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				switch i % 3 {
				case 0:
					Ensure(cfg)
				case 1:
					Start(cfg)
				default:
					Stop()
				}
				_ = CurrentStatus()
				_, _ = IssueForMeeting("meeting")
			}
		}(i)
	}
	time.Sleep(150 * time.Millisecond)
	close(stop)
	wg.Wait()

	// Ensure alone must then start exactly one relay that signs credentials.
	st := Ensure(cfg)
	require.True(t, st.Running, st.Error)
	if _, ok := IssueForMeeting("meeting"); !ok {
		t.Fatal("Issue must succeed on a running relay")
	}
	// A second Ensure keeps the same listener (no rebind / address-in-use).
	st2 := Ensure(cfg)
	require.True(t, st2.Running, st2.Error)
	assert.Equal(t, st.Port, st2.Port)

	Stop()
	if st := CurrentStatus(); st.Running {
		t.Fatalf("relay still running after Stop: %+v", st)
	}
	if _, ok := IssueForMeeting("meeting"); ok {
		t.Fatal("Issue must fail after Stop")
	}
}
