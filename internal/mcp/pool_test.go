package mcp

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// TestPool_ReusesConnection is the reason the pool exists: a second turn must
// not start a second process.
func TestPool_ReusesConnection(t *testing.T) {
	p := NewPool(time.Minute)
	ctx := testCtx(t)
	servers := []model.MCPServer{helperServer(t, "server")}

	first := p.Acquire(ctx, "agent-1", servers, DialOptions{})
	require.Len(t, first.Servers, 1)
	firstSession := first.Servers[0].Session
	first.Release()

	second := p.Acquire(ctx, "agent-1", servers, DialOptions{})
	require.Len(t, second.Servers, 1)
	assert.Same(t, firstSession, second.Servers[0].Session, "the cached connection must be reused")
	second.Release()

	p.CloseAll()
}

// TestPool_RedialsOnConfigChange pins the fingerprint: editing a server (an env
// var here) must not keep running the old process.
func TestPool_RedialsOnConfigChange(t *testing.T) {
	p := NewPool(time.Minute)
	ctx := testCtx(t)

	a := helperServer(t, "server")
	b := helperServer(t, "server")
	b.Env[helperEnvVar] = "server" // same command, different fingerprint below
	b.Args = []string{"--different"}

	first := p.Acquire(ctx, "agent-1", []model.MCPServer{a}, DialOptions{})
	require.Len(t, first.Servers, 1)
	firstSession := first.Servers[0].Session
	first.Release()

	second := p.Acquire(ctx, "agent-1", []model.MCPServer{b}, DialOptions{})
	require.Len(t, second.Servers, 1)
	assert.NotSame(t, firstSession, second.Servers[0].Session, "a config change must dial again")
	second.Release()

	// The old session must be closed, not merely forgotten.
	_, err := firstSession.ListTools(ctx)
	assert.Error(t, err)
	p.CloseAll()
}

// TestPool_PartialFailure keeps one broken server from taking the turn down.
func TestPool_PartialFailure(t *testing.T) {
	p := NewPool(time.Minute)
	ctx := testCtx(t)
	servers := []model.MCPServer{
		helperServer(t, "server"),
		{Name: "missing", Transport: model.MCPTransportStdio, Command: "clawbench-no-such-mcp-binary"},
	}

	bundle := p.Acquire(ctx, "agent-1", servers, DialOptions{})
	require.Len(t, bundle.Servers, 1, "the working server must still be attached")
	require.Len(t, bundle.Notes, 1)
	assert.Contains(t, bundle.Notes[0], "missing")
	assert.Contains(t, bundle.Notes[0], "not found in PATH")
	bundle.Release()

	p.CloseAll()
}

// TestPool_RefcountKeepsLiveConnections: an idle reap must not close a
// connection a turn is still using.
func TestPool_RefcountKeepsLiveConnections(t *testing.T) {
	p := NewPool(time.Minute)
	ctx := testCtx(t)
	servers := []model.MCPServer{helperServer(t, "server")}

	held := p.Acquire(ctx, "agent-1", servers, DialOptions{})
	require.Len(t, held.Servers, 1)
	session := held.Servers[0].Session

	p.reap(time.Now().Add(time.Hour))
	_, err := session.ListTools(ctx)
	require.NoError(t, err, "a held connection must survive the reaper")

	held.Release()
	p.reap(time.Now().Add(time.Hour))
	_, err = session.ListTools(ctx)
	assert.Error(t, err, "an idle connection must be closed")
}

// TestPool_RedialsDeadSessionKeepsServerOrder pins the slot rule: a reconnected
// server goes back where its dead predecessor sat, not at the end.
//
// The order matters beyond the pool: mcptools.Build derives the tool list from
// it, and that list is rendered into the system prompt's <tools> section. A
// reconnected server appended at the end rewrote that block — and voided the
// provider's prompt cache — every time a stdio server crashed and came back.
func TestPool_RedialsDeadSessionKeepsServerOrder(t *testing.T) {
	p := NewPool(time.Minute)
	ctx := testCtx(t)

	first := helperServer(t, "server")
	first.Name = "srv-a"
	second := helperServer(t, "server")
	second.Name = "srv-b"
	servers := []model.MCPServer{first, second}

	got := p.Acquire(ctx, "agent-order", servers, DialOptions{})
	require.Len(t, got.Servers, 2)
	require.Equal(t, []string{"srv-a", "srv-b"}, names(got.Servers))
	deadA := got.Servers[0].Session
	got.Release()

	// Kill ONLY the first server: its redial must land back at index 0.
	require.NoError(t, deadA.Close())
	require.False(t, deadA.Alive())

	again := p.Acquire(ctx, "agent-order", servers, DialOptions{})
	require.Len(t, again.Servers, 2)
	assert.Equal(t, []string{"srv-a", "srv-b"}, names(again.Servers),
		"the reconnected server must keep its slot, not move to the end")
	assert.NotSame(t, deadA, again.Servers[0].Session, "the dead session is replaced")
	again.Release()
	p.CloseAll()
}

func names(servers []*ConnectedServer) []string {
	out := make([]string, 0, len(servers))
	for _, s := range servers {
		out = append(out, s.Name)
	}
	return out
}

// replaceNotes must REPLACE a redialed server's old failure line, not append
// another one: the notes are rendered into the system prompt's <unavailable>
// section, so a server that crashes every few turns would otherwise make that
// block grow forever (and the cached prompt prefix drift with it).
func TestReplaceNotes_ReplacesRatherThanAppends(t *testing.T) {
	old := []string{"srv-a: connection closed", "srv-b: dial tcp: timeout"}
	redialed := []model.MCPServer{{Name: "srv-a"}}

	got := replaceNotes(old, redialed, nil) // srv-a came back cleanly
	assert.Equal(t, []string{"srv-b: dial tcp: timeout"}, got,
		"srv-a's old failure line is dropped once it reconnects; srv-b's stays")

	got = replaceNotes(old, redialed, []string{"srv-a: still broken"})
	assert.Equal(t, []string{"srv-b: dial tcp: timeout", "srv-a: still broken"}, got,
		"a fresh failure replaces the old one instead of piling up")

	// A server whose name merely STARTS with another's must not be caught by the
	// prefix match (srv-a: vs srv-ab:).
	other := []string{"srv-ab: dial tcp: refused"}
	assert.Equal(t, other, replaceNotes(other, redialed, nil),
		"the match is on the '<name>:' prefix, not a bare name prefix")

	// Nothing redialed: notes are untouched.
	assert.Equal(t, old, replaceNotes(old, nil, nil))
}

// TestPool_RedialsDeadSession is the recovery path: a server that crashed
// between turns must be replaced on the next Acquire, not handed out forever.
func TestPool_RedialsDeadSession(t *testing.T) {
	p := NewPool(time.Minute)
	ctx := testCtx(t)
	servers := []model.MCPServer{helperServer(t, "server")}

	first := p.Acquire(ctx, "agent-1", servers, DialOptions{})
	require.Len(t, first.Servers, 1)
	dead := first.Servers[0].Session
	first.Release()

	// Simulate the server process dying while the entry is cached.
	require.NoError(t, dead.Close())
	require.False(t, dead.Alive())

	second := p.Acquire(ctx, "agent-1", servers, DialOptions{})
	require.Len(t, second.Servers, 1, "a dead connection must be replaced")
	assert.NotSame(t, dead, second.Servers[0].Session)
	assert.True(t, second.Servers[0].Session.Alive())
	second.Release()
	p.CloseAll()
}

// TestPool_IdleReapReconnects covers the other half: after a reap, the next turn
// dials again instead of using a dead session.
func TestPool_IdleReapReconnects(t *testing.T) {
	p := NewPool(time.Minute)
	ctx := testCtx(t)
	servers := []model.MCPServer{helperServer(t, "server")}

	first := p.Acquire(ctx, "agent-1", servers, DialOptions{})
	require.Len(t, first.Servers, 1)
	firstSession := first.Servers[0].Session
	first.Release()

	p.reap(time.Now().Add(time.Hour))

	second := p.Acquire(ctx, "agent-1", servers, DialOptions{})
	require.Len(t, second.Servers, 1)
	assert.NotSame(t, firstSession, second.Servers[0].Session)
	second.Release()
	p.CloseAll()
}

// TestPool_CloseAllRefusesNewWork pins the shutdown path: after CloseAll a turn
// must not spawn a new server.
func TestPool_CloseAllRefusesNewWork(t *testing.T) {
	p := NewPool(time.Minute)
	ctx := testCtx(t)

	p.CloseAll()
	bundle := p.Acquire(ctx, "agent-1", []model.MCPServer{helperServer(t, "server")}, DialOptions{})
	assert.Empty(t, bundle.Servers)
	require.Len(t, bundle.Notes, 1)
	assert.Contains(t, bundle.Notes[0], "shutting down")
}

// TestServersFingerprint pins the two properties the cache depends on:
// identical config hashes the same, and map ordering cannot change the hash.
func TestServersFingerprint(t *testing.T) {
	a := []model.MCPServer{{
		Name: "x", Transport: "stdio", Command: "run",
		Env: map[string]string{"A": "1", "B": "2"},
	}}
	b := []model.MCPServer{{
		Name: "x", Transport: "stdio", Command: "run",
		Env: map[string]string{"B": "2", "A": "1"},
	}}
	assert.Equal(t, serversFingerprint(a), serversFingerprint(b))

	c := []model.MCPServer{{
		Name: "x", Transport: "stdio", Command: "run",
		Env: map[string]string{"A": "1", "B": "3"},
	}}
	assert.NotEqual(t, serversFingerprint(a), serversFingerprint(c))

	// Slice order is part of the identity: the same servers in another order
	// produce another list, and the pool is keyed by that list.
	d := []model.MCPServer{a[0], {Name: "y", Transport: "stdio", Command: "run"}}
	e := []model.MCPServer{{Name: "y", Transport: "stdio", Command: "run"}, a[0]}
	assert.NotEqual(t, serversFingerprint(d), serversFingerprint(e))
}

// TestPool_ConnectedServerAccessors covers the small surface the adapter uses.
func TestPool_ConnectedServerAccessors(t *testing.T) {
	p := NewPool(time.Minute)
	ctx := testCtx(t)

	bundle := p.Acquire(ctx, "agent-1", []model.MCPServer{helperServer(t, "server")}, DialOptions{})
	require.Len(t, bundle.Servers, 1)
	cs := bundle.Servers[0]

	assert.Equal(t, "probe-test", cs.ServerName())
	assert.Len(t, cs.Tools(), 2)

	res, err := cs.Call(ctx, "alpha", nil)
	require.NoError(t, err)
	assert.Contains(t, res.Text, "alpha:")

	bundle.Release()
	p.CloseAll()
}

// TestPool_RefreshesListChangedTools exercises the refresh path: a server that
// advertises listChanged is re-listed on the next turn, one that does not is
// left alone.
func TestPool_RefreshesListChangedTools(t *testing.T) {
	p := NewPool(time.Minute)
	// The throttle is what makes this testable without a 30s sleep.
	p.listRefreshInterval = 0
	ctx := testCtx(t)

	bundle := p.Acquire(ctx, "agent-1", []model.MCPServer{helperServer(t, "listchanged")}, DialOptions{})
	require.Len(t, bundle.Servers, 1)
	assert.Len(t, bundle.Servers[0].Tools(), 2)
	bundle.Release()

	again := p.Acquire(ctx, "agent-1", []model.MCPServer{helperServer(t, "listchanged")}, DialOptions{})
	require.Len(t, again.Servers, 1)
	assert.Len(t, again.Servers[0].Tools(), 3, "the server's new tool must be visible after a refresh")
	again.Release()

	p.CloseAll()
}

// TestCloseAllSessionsIsIdempotent covers the shutdown entry point. It runs in
// its own test binary and nothing else in this package uses the default pool,
// so closing it here cannot affect another test.
func TestCloseAllSessionsIsIdempotent(t *testing.T) {
	assert.NotNil(t, DefaultPool())
	CloseAllSessions()
	CloseAllSessions()
}

// TestPool_CachesFailedDials: when every server fails, the failure itself is
// cached. Without this a permanently broken config re-runs the connect timeout
// on every turn.
func TestPool_CachesFailedDials(t *testing.T) {
	countFile := filepath.Join(t.TempDir(), "starts")
	srv := helperServer(t, "die")
	srv.Env["MCP_PROBE_TEST_COUNT_FILE"] = countFile

	p := NewPool(time.Minute)
	ctx := testCtx(t)

	first := p.Acquire(ctx, "agent-1", []model.MCPServer{srv}, DialOptions{})
	require.Len(t, first.Notes, 1)
	first.Release()

	second := p.Acquire(ctx, "agent-1", []model.MCPServer{srv}, DialOptions{})
	require.Len(t, second.Notes, 1, "the failure must be remembered, not retried silently")
	second.Release()

	starts, err := os.ReadFile(countFile)
	require.NoError(t, err)
	assert.Len(t, string(starts), 1, "the server must be started exactly once")
	p.CloseAll()
}

// TestPool_RetiresOldConnectionsUntilReleased pins the lifecycle rule: a config
// change while a turn is still running must not kill the connection that turn
// is using. Retired connections close only when the last reference is gone.
func TestPool_RetiresOldConnectionsUntilReleased(t *testing.T) {
	p := NewPool(time.Minute)
	ctx := testCtx(t)

	a := helperServer(t, "server")
	b := helperServer(t, "server")
	b.Args = []string{"--changed"}

	held := p.Acquire(ctx, "agent-1", []model.MCPServer{a}, DialOptions{})
	require.Len(t, held.Servers, 1)
	old := held.Servers[0].Session

	// A different fingerprint redials while `held` is still outstanding.
	fresh := p.Acquire(ctx, "agent-1", []model.MCPServer{b}, DialOptions{})
	require.Len(t, fresh.Servers, 1)
	assert.NotSame(t, old, fresh.Servers[0].Session)

	_, err := old.ListTools(ctx)
	require.NoError(t, err, "a retired connection must keep working while its turn holds it")

	held.Release()
	_, err = old.ListTools(ctx)
	require.NoError(t, err, "the new turn still holds a reference")

	fresh.Release()
	_, err = old.ListTools(ctx)
	assert.Error(t, err, "the last release must close retired connections")

	p.CloseAll()
}
