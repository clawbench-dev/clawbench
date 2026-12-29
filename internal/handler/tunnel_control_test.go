package handler

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/portregistry"
	"clawbench/internal/tunnel"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------- harness ----------

// setupTunnelControlTest starts an h1+h2c server exposing both tunnel routes
// with the real auth middleware, and installs fresh bind/claim registries plus
// a ProxyRegistry so the whitelist has a source.
//
// model.ServerPort is pinned to 20000 so the guard's reserved ports match
// production (main 20000, SSH 20001) rather than the zero value.
func setupTunnelControlTest(t *testing.T) (string, func()) {
	t.Helper()
	env, teardown := setupTestEnv(t)
	_ = env

	origProxy := portregistry.ProxyService
	portregistry.ProxyService = portregistry.NewProxyRegistry(0) // default allowed_ports = 1024-65535

	origPort := model.ServerPort
	model.ServerPort = 20000
	t.Cleanup(func() { model.ServerPort = origPort })

	origBinds, origClaims := tunnelBinds, tunnelClaims
	tunnelBinds = tunnel.NewBindRegistry()
	tunnelClaims = tunnel.NewClaimRegistry()
	t.Cleanup(func() { tunnelBinds, tunnelClaims = origBinds, origClaims })

	mux := http.NewServeMux()
	mux.HandleFunc("/api/tunnel/stream", middleware.Auth(TunnelStream))
	mux.HandleFunc("/api/tunnel/control", middleware.Auth(TunnelControl))

	server := httptest.NewUnstartedServer(mux)
	server.Config.Protocols = new(http.Protocols)
	server.Config.Protocols.SetHTTP1(true)
	server.Config.Protocols.SetUnencryptedHTTP2(true)
	server.Start()

	cleanup := func() {
		// Drop in-flight connections BEFORE the graceful Close. Close waits for
		// active handlers to return, and a control handler parked on the request
		// body never returns while the test still holds the pipe writer — so a
		// single failing assertion (e.g. a bind that timed out) turned into a
		// 20-minute package timeout instead of a fast, readable failure.
		server.CloseClientConnections()
		server.Close()
		portregistry.ProxyService.Stop()
		portregistry.ProxyService = origProxy
		teardown()
	}
	return server.URL, cleanup
}

// openControlStream issues the long-lived duplex control request. The returned
// request body is left open; callers write NDJSON and read the response.
func openControlStream(t *testing.T, client *http.Client, base string) (*io.PipeWriter, *bufio.Reader, *http.Response) {
	t.Helper()
	pr, pw := io.Pipe()
	req, err := http.NewRequest(http.MethodPost, base+"/api/tunnel/control", pr)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/x-ndjson")

	resp, err := client.Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "control stream must be accepted")
	return pw, bufio.NewReader(resp.Body), resp
}

// sendControl writes one NDJSON message to the control stream.
func sendControl(t *testing.T, pw *io.PipeWriter, msg tunnel.ControlMessage) {
	t.Helper()
	_, err := pw.Write(tunnel.EncodeControl(msg))
	require.NoError(t, err)
}

// readControl reads one NDJSON message, failing the test on timeout rather than
// hanging forever.
func readControl(t *testing.T, r *bufio.Reader) tunnel.ControlMessage {
	t.Helper()
	type result struct {
		msg tunnel.ControlMessage
		err error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := r.ReadBytes('\n')
		if err != nil {
			ch <- result{err: err}
			return
		}
		m, err := tunnel.DecodeControl(line)
		ch <- result{msg: m, err: err}
	}()

	select {
	case got := <-ch:
		require.NoError(t, got.err)
		return got.msg
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a control message")
		return tunnel.ControlMessage{}
	}
}

// bindAndExpect issues a bind and returns the resulting message, which is
// either `bound` or `bind_err`.
func bindAndExpect(t *testing.T, pw *io.PipeWriter, r *bufio.Reader, port int) tunnel.ControlMessage {
	t.Helper()
	sendControl(t, pw, tunnel.ControlMessage{Type: tunnel.MsgBind, Port: port})
	msg := readControl(t, r)
	require.Contains(t, []string{tunnel.MsgBound, tunnel.MsgBindErr}, msg.Type,
		"bind must answer with bound or bind_err, got %q", msg.Type)
	return msg
}

// mustBind issues a bind that is expected to succeed and returns the actual
// server-side port.
func mustBind(t *testing.T, pw *io.PipeWriter, r *bufio.Reader, port int) int {
	t.Helper()
	msg := bindAndExpect(t, pw, r, port)
	require.Equal(t, tunnel.MsgBound, msg.Type, "bind(%d) must succeed, got %+v", port, msg)
	require.Greater(t, msg.Port, 0, "bound must carry the real port")
	return msg.Port
}

// waitPortFree polls until a loopback port can be bound again, proving it was
// released. Mirrors internal/ssh/server_test.go's waitPortFree.
func waitPortFree(t *testing.T, port int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			_ = ln.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("port %d was never released", port)
}

// freeLoopbackPort reserves and immediately releases a port so the test has a
// concrete number to ask for.
func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	return port
}

// isActive reports whether the registry has an Active reverse entry bound to
// serverPort. Mirrors internal/ssh/server_test.go's RegistryActiveLifecycle.
func isActive(serverPort int) bool {
	if portregistry.ProxyService == nil {
		return false
	}
	for _, p := range portregistry.ProxyService.ListPorts() {
		if p.LocalPort == serverPort {
			return p.Active
		}
	}
	return false
}

// ---------- method / auth / availability ----------

func TestTunnelControl_RequiresPost(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	resp, err := http.Get(base + "/api/tunnel/control")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode)
}

func TestTunnelControl_UnauthenticatedIsRejected(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	// setupTestEnv blanks the tokens (open access), so a real token must be
	// installed to exercise middleware.Auth's rejection path.
	model.SessionToken = "secret-token"
	model.CookieToken = "secret-cookie-token"
	defer func() {
		model.SessionToken = ""
		model.CookieToken = ""
	}()

	req, err := http.NewRequest(http.MethodPost, base+"/api/tunnel/control", bytes.NewReader(nil))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func TestTunnelControl_NilProxyServiceIsUnavailable(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	orig := portregistry.ProxyService
	portregistry.ProxyService = nil
	defer func() { portregistry.ProxyService = orig }()

	req, err := http.NewRequest(http.MethodPost, base+"/api/tunnel/control", bytes.NewReader(nil))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode,
		"without a registry there is no whitelist, so the control stream must be refused")
}

// TestTunnelControl_HTTP1IsRefusedWith426 pins M2: `-R` needs HTTP/2, and the
// handler must say so up front instead of letting the client discover it as a
// bare 403 at claim time.
//
// On h1 the control stream owns its TCP connection, so the claim request can
// never share Binding.ConnID (= RemoteAddr) and would be rejected as a foreign
// claim. 426 makes the actual reason explicit. The server is h1+h2c so this
// exercises the real protocol split rather than a synthetic request.
//
// The body is empty rather than a live io.Pipe: the 426 is decided from
// r.ProtoMajor before any body is read, and a never-ending h1 request body
// would wedge the server's post-handler drain (and with it httptest's Close).
func TestTunnelControl_HTTP1IsRefusedWith426(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	req, err := http.NewRequest(http.MethodPost, base+"/api/tunnel/control", http.NoBody)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/x-ndjson")

	resp, err := h1TunnelClient().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	require.Equal(t, 1, resp.ProtoMajor, "this case must exercise the HTTP/1.1 path")
	assert.Equal(t, http.StatusUpgradeRequired, resp.StatusCode,
		"an h1 control stream must be refused with 426, not accepted")
}

// ---------- bind guard parity ----------

func TestTunnelControl_RejectsReservedPorts(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()

	cases := []struct {
		name string
		port int
	}{
		{"main HTTP port", 20000},
		{"SSH port", 20001},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := bindAndExpect(t, pw, rd, tc.port)
			require.Equal(t, tunnel.MsgBindErr, msg.Type,
				"binding %s (%d) must be rejected", tc.name, tc.port)
			assert.Equal(t, tunnel.BindErrReservedOrTaken, msg.Code)
			assert.Equal(t, tc.port, msg.Port, "bind_err must echo the requested port")
		})
	}
}

func TestTunnelControl_RejectsPortOutsideAllowedRange(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	portregistry.ProxyService.SetAllowedPorts("3000-4000")

	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()

	msg := bindAndExpect(t, pw, rd, 9999)
	require.Equal(t, tunnel.MsgBindErr, msg.Type)
	assert.Equal(t, tunnel.BindErrNotAllowed, msg.Code)
}

// TestTunnelControl_BindZeroGetsOSAssignedPort covers the trap the guard
// exists for: isReservedPort's `port <= 0` branch would reject the legal
// bind(0) request. The returned port must be inside the whitelist.
func TestTunnelControl_BindZeroGetsOSAssignedPort(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()

	actual := mustBind(t, pw, rd, 0)
	assert.True(t, portregistry.ProxyService.IsPortAllowed(actual),
		"the OS-assigned port %d must satisfy the whitelist", actual)
	assert.False(t, portregistry.ProxyService.IsPortReserved(actual))
	assert.NotEqual(t, 20000, actual)
	assert.NotEqual(t, 20001, actual)

	// The port must really be listening.
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(actual)), 2*time.Second)
	require.NoError(t, err, "the bound port must accept connections")
	_ = conn.Close()
}

// TestTunnelControl_BindZeroRejectedWhenOSPortIsOutsideRange covers the
// post-listen half of the port-0 rule: the guard lets port 0 through (it is the
// legal "OS picks" request), but the port the OS actually hands out must still
// satisfy the whitelist. Ephemeral ports are ~32768+, so a 3000-4000 whitelist
// makes the OS-assigned port invalid and the bind must be rolled back.
func TestTunnelControl_BindZeroRejectedWhenOSPortIsOutsideRange(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	portregistry.ProxyService.SetAllowedPorts("3000-4000")

	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()

	msg := bindAndExpect(t, pw, rd, 0)
	require.Equal(t, tunnel.MsgBindErr, msg.Type,
		"the OS-assigned port must be rejected when it falls outside allowed_ports")
	assert.Equal(t, tunnel.BindErrNotAllowed, msg.Code)
	assert.Equal(t, 0, msg.Port, "a failed port-0 bind echoes the requested 0")
	assert.Equal(t, 0, tunnelBinds.Len(), "a rejected bind must not leave a reservation")
}

func TestTunnelControl_ExplicitPortIsHonored(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	want := freeLoopbackPort(t)

	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()

	got := mustBind(t, pw, rd, want)
	assert.Equal(t, want, got, "an explicit port must be honored when it is free")
}

func TestTunnelControl_DuplicateBindRejected(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	port := freeLoopbackPort(t)

	// First client binds the port.
	pw1, rd1, resp1 := openControlStream(t, h2cTunnelClient(), base)
	defer resp1.Body.Close()
	defer func() { _ = pw1.Close() }()
	require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw1, rd1, port).Type)

	// Second client asks for the same port and must lose.
	pw2, rd2, resp2 := openControlStream(t, h2cTunnelClient(), base)
	defer resp2.Body.Close()
	defer func() { _ = pw2.Close() }()

	msg := bindAndExpect(t, pw2, rd2, port)
	require.Equal(t, tunnel.MsgBindErr, msg.Type, "the second bind of the same port must fail")
	assert.Equal(t, tunnel.BindErrReservedOrTaken, msg.Code)
}

func TestTunnelControl_DuplicateBindOnSameStreamRejected(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	port := freeLoopbackPort(t)
	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()

	require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, port).Type)

	msg := bindAndExpect(t, pw, rd, port)
	require.Equal(t, tunnel.MsgBindErr, msg.Type, "re-binding on the same stream must fail")
	assert.Equal(t, tunnel.BindErrReservedOrTaken, msg.Code)
}

func TestTunnelControl_PortHeldByAnotherProcessIsRejected(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	held, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = held.Close() }()
	port := held.Addr().(*net.TCPAddr).Port

	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()

	msg := bindAndExpect(t, pw, rd, port)
	require.Equal(t, tunnel.MsgBindErr, msg.Type)
	assert.Equal(t, tunnel.BindErrListenFailed, msg.Code)
}

// ---------- unbind / disconnect release ----------

func TestTunnelControl_UnbindReleasesPort(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	port := freeLoopbackPort(t)
	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()

	require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, port).Type)

	sendControl(t, pw, tunnel.ControlMessage{Type: tunnel.MsgUnbind, Port: port})
	reply := readControl(t, rd)
	require.Equal(t, tunnel.MsgUnbound, reply.Type)
	assert.Equal(t, port, reply.Port)

	waitPortFree(t, port)
}

// TestTunnelControl_UnbindOnePortLeavesSessionAndSiblingAlive pins the
// server-side invariant behind the Android h2 client's removeReverse(): tearing
// down one reverse port must not end the control session or disturb a sibling
// reverse port. The registry-layer tests only check the released port's Active
// flag; this drives the real control stream and proves (a) the stream is still
// usable after an unbind (ping/pong), and (b) a sibling bound port still
// accepts and parks a connection that can be claimed.
func TestTunnelControl_UnbindOnePortLeavesSessionAndSiblingAlive(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	client := h2cTunnelClient()
	portA := freeLoopbackPort(t)
	portB := freeLoopbackPort(t)

	pw, rd, resp := openControlStream(t, client, base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()

	require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, portA).Type)
	require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, portB).Type)

	// Unbind only portA.
	sendControl(t, pw, tunnel.ControlMessage{Type: tunnel.MsgUnbind, Port: portA})
	reply := readControl(t, rd)
	require.Equal(t, tunnel.MsgUnbound, reply.Type)
	assert.Equal(t, portA, reply.Port)
	waitPortFree(t, portA)

	// The control stream must still be alive: a ping still gets a pong. If the
	// unbind had ended the session, this read would time out or fail.
	sendControl(t, pw, tunnel.ControlMessage{Type: tunnel.MsgPing})
	assert.Equal(t, tunnel.MsgPong, readControl(t, rd).Type,
		"unbinding one port must not end the control session")

	// The sibling port must still be bound and still serve: a connection is
	// accepted, parks, and its incoming token can be claimed.
	assert.True(t, tunnelBinds.IsBound(portB), "the sibling port must stay bound")
	visitor, incoming := dialBoundPort(t, rd, portB)
	defer visitor.Close()

	cpw, cresp := openClaimStream(t, client, base, incoming.Token)
	defer cresp.Body.Close()
	defer func() { _ = cpw.Close() }()
	assert.Equal(t, http.StatusOK, cresp.StatusCode,
		"a sibling reverse port must still be claimable after the other was unbound")
}

func TestTunnelControl_UnbindUnknownPortStillAnswers(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()

	sendControl(t, pw, tunnel.ControlMessage{Type: tunnel.MsgUnbind, Port: 45678})
	reply := readControl(t, rd)
	assert.Equal(t, tunnel.MsgUnbound, reply.Type,
		"an unbind for an unknown port must still be acknowledged")
}

func TestTunnelControl_DisconnectReleasesPort(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	port := freeLoopbackPort(t)
	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, port).Type)

	// Drop the whole control stream (not just an unbind).
	_ = pw.Close()
	_ = resp.Body.Close()

	waitPortFree(t, port)
}

func TestTunnelControl_DisconnectReleasesAllPorts(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	// freeLoopbackPort only proves the port was free a moment ago; another test
	// (the package runs its cases in one process) can take it before the bind
	// lands, and the server then answers bind_err. Retry with a fresh port
	// instead of failing on that race — the subject here is the scanner bound,
	// not which port got bound.
	bindPort := func() int {
		for range 5 {
			port := freeLoopbackPort(t)
			msg := bindAndExpect(t, pw, rd, port)
			require.Contains(t, []string{tunnel.MsgBound, tunnel.MsgBindErr}, msg.Type)
			if msg.Type == tunnel.MsgBound {
				return port
			}
		}
		t.Fatal("could not bind any loopback port after 5 attempts")
		return 0
	}
	portA := bindPort()
	portB := bindPort()

	_ = pw.Close()
	_ = resp.Body.Close()

	waitPortFree(t, portA)
	waitPortFree(t, portB)
}

// ---------- registry Active lifecycle ----------

func TestTunnelControl_RegistryActiveLifecycle(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	port := freeLoopbackPort(t)
	allocated, err := portregistry.ProxyService.RegisterPort(port, "", "local svc", "http", model.DirectionReverse)
	require.NoError(t, err)
	require.Equal(t, port, allocated, "the free port should be allocated as the server port")
	require.False(t, isActive(allocated), "a reverse mapping starts inactive")

	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	defer resp.Body.Close()

	require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, port).Type)
	assert.True(t, isActive(allocated), "the mapping must be Active once the client binds it")

	sendControl(t, pw, tunnel.ControlMessage{Type: tunnel.MsgUnbind, Port: port})
	require.Equal(t, tunnel.MsgUnbound, readControl(t, rd).Type)
	assert.False(t, isActive(allocated), "the mapping must be inactive after unbind")

	// Re-bind, then drop the stream: disconnect must also clear Active.
	require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, port).Type)
	assert.True(t, isActive(allocated))

	_ = pw.Close()
	_ = resp.Body.Close()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && isActive(allocated) {
		time.Sleep(20 * time.Millisecond)
	}
	assert.False(t, isActive(allocated), "disconnect must clear the Active flag")
}

// ---------- ping/pong ----------

func TestTunnelControl_PingPong(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()

	sendControl(t, pw, tunnel.ControlMessage{Type: tunnel.MsgPing})
	reply := readControl(t, rd)
	assert.Equal(t, tunnel.MsgPong, reply.Type)
}

func TestTunnelControl_MalformedLineDoesNotDropTheStream(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()

	_, err := pw.Write([]byte("this is not json\n"))
	require.NoError(t, err)
	_, err = pw.Write([]byte(`{"type":"unknown"}` + "\n"))
	require.NoError(t, err)

	// The stream must still work after the bad lines.
	port := freeLoopbackPort(t)
	assert.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, port).Type)
}

// ---------- incoming + claim ----------

// dialBoundPort connects to a server-side bound port and reads the incoming
// message the server pushes for it.
func dialBoundPort(t *testing.T, rd *bufio.Reader, port int) (net.Conn, tunnel.ControlMessage) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 2*time.Second)
	require.NoError(t, err)
	msg := readControl(t, rd)
	require.Equal(t, tunnel.MsgIncoming, msg.Type, "an accepted connection must produce incoming")
	require.Equal(t, port, msg.Port)
	require.NotEmpty(t, msg.Token, "incoming must carry a claim token")
	return conn, msg
}

// openClaimStream issues the claim data stream, mirroring the client's
// POST /api/tunnel/stream?claim=<token>.
func openClaimStream(t *testing.T, client *http.Client, base, token string) (*io.PipeWriter, *http.Response) {
	t.Helper()
	return openClaimStreamQuery(t, client, base, "claim="+token)
}

// openClaimStreamQuery is openClaimStream with an arbitrary raw query string, so
// a test can combine a claim token with stray host/port parameters and observe
// which branch wins.
func openClaimStreamQuery(t *testing.T, client *http.Client, base, rawQuery string) (*io.PipeWriter, *http.Response) {
	t.Helper()
	pr, pw := io.Pipe()
	req, err := http.NewRequest(http.MethodPost, base+"/api/tunnel/stream?"+rawQuery, pr)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/octet-stream")

	resp, err := client.Do(req)
	require.NoError(t, err)
	return pw, resp
}

func TestTunnelControl_ClaimTokenIsSingleUse(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	client := h2cTunnelClient()
	port := freeLoopbackPort(t)
	pw, rd, resp := openControlStream(t, client, base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()
	require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, port).Type)

	visitor, incoming := dialBoundPort(t, rd, port)
	defer visitor.Close()

	// First claim succeeds and holds the stream open.
	cpw1, cresp1 := openClaimStream(t, client, base, incoming.Token)
	defer cresp1.Body.Close()
	require.Equal(t, http.StatusOK, cresp1.StatusCode)

	// The same token must not be redeemable a second time.
	cpw2, cresp2 := openClaimStream(t, client, base, incoming.Token)
	defer cresp2.Body.Close()
	assert.Equal(t, http.StatusForbidden, cresp2.StatusCode, "a claim token must be single-use")

	_ = cpw1.Close()
	_ = cpw2.Close()
}

func TestTunnelControl_UnknownClaimTokenIsForbidden(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	_, resp := openClaimStream(t, h2cTunnelClient(), base, "deadbeef")
	defer resp.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
}

// TestTunnelControl_ClaimTokenIsBoundToItsConnection is the cross-connection
// guard: another client that learned the token value must not be able to steal
// the parked connection.
func TestTunnelControl_ClaimTokenIsBoundToItsConnection(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	clientA := h2cTunnelClient()
	clientB := h2cTunnelClient()

	port := freeLoopbackPort(t)
	pw, rd, resp := openControlStream(t, clientA, base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()
	require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, port).Type)

	visitor, incoming := dialBoundPort(t, rd, port)
	defer visitor.Close()

	// Client B replays client A's token on its own connection.
	cpw, cresp := openClaimStream(t, clientB, base, incoming.Token)
	defer cresp.Body.Close()
	defer func() { _ = cpw.Close() }()
	assert.Equal(t, http.StatusForbidden, cresp.StatusCode,
		"a token must only be redeemable by the connection that minted it")
}

// TestTunnelControl_ParkedConnectionTimesOut: an accepted connection that is
// never claimed must be closed, and its token invalidated.
func TestTunnelControl_ParkedConnectionTimesOut(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	orig := tunnelClaimTimeout
	tunnelClaimTimeout = 100 * time.Millisecond
	t.Cleanup(func() { tunnelClaimTimeout = orig })

	client := h2cTunnelClient()
	port := freeLoopbackPort(t)
	pw, rd, resp := openControlStream(t, client, base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()
	require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, port).Type)

	visitor, incoming := dialBoundPort(t, rd, port)
	defer visitor.Close()

	// Do not claim. The server must close the parked connection.
	_ = visitor.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 1)
	_, err := visitor.Read(buf)
	require.Error(t, err, "the parked connection must be closed after the claim timeout")

	// The token is gone, so a late claim is refused.
	cpw, cresp := openClaimStream(t, client, base, incoming.Token)
	defer cresp.Body.Close()
	defer func() { _ = cpw.Close() }()
	assert.Equal(t, http.StatusForbidden, cresp.StatusCode, "an expired token must be rejected")
}

// TestTunnelControl_EndToEndReverseEcho is the full -R chain: server binds a
// port, an external visitor connects, the client is offered `incoming`, claims
// it, and relays to its own local target. Mirrors
// internal/ssh/server_test.go's TestSSHReverseForward_EndToEnd/assertReverseEcho.
func TestTunnelControl_EndToEndReverseEcho(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	echoPort := startTunnelEchoServer(t) // stands in for the client's local target

	client := h2cTunnelClient()
	pw, rd, resp := openControlStream(t, client, base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()

	serverPort := mustBind(t, pw, rd, 0)

	// The client loop: claim each incoming connection and relay it to the echo
	// target. This is what the Electron/Android client will do. Each relay runs
	// on its own goroutine (the real client uses one thread per stream), so the
	// loop can keep reading control lines. It runs off the test goroutine, so it
	// reports failures through a channel rather than calling require (t.Fatal
	// must not be called from another goroutine).
	clientErrs := make(chan error, 1)
	readerDone := make(chan struct{})
	var relays sync.WaitGroup
	go func() {
		defer close(readerDone)
		for {
			line, err := rd.ReadBytes('\n')
			if err != nil {
				return
			}
			msg, err := tunnel.DecodeControl(line)
			if err != nil || msg.Type != tunnel.MsgIncoming {
				continue
			}
			relays.Add(1)
			go func(token string) {
				defer relays.Done()
				if err := relayClaim(client, base, token, echoPort); err != nil {
					select {
					case clientErrs <- err:
					default:
					}
				}
			}(msg.Token)
		}
	}()

	assertReverseEcho(t, serverPort, "hello reverse")

	// Ending the control stream must unwind the client relay loop cleanly.
	_ = pw.Close()

	select {
	case err := <-clientErrs:
		t.Fatalf("client relay loop failed: %v", err)
	case <-readerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("client relay loop did not exit after the control stream closed")
	}
	relays.Wait()
}

// relayClaim performs one claim + relay cycle on its own goroutine and returns
// once the relay finishes.
func relayClaim(client *http.Client, base, token string, echoPort int) error {
	pr, cpw := io.Pipe()
	req, err := http.NewRequest(http.MethodPost, base+"/api/tunnel/stream?claim="+token, pr)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")

	cresp, err := client.Do(req)
	if err != nil {
		return err
	}
	if cresp.StatusCode != http.StatusOK {
		_ = cpw.Close()
		_ = cresp.Body.Close()
		return fmt.Errorf("claim returned %d", cresp.StatusCode)
	}

	upstream, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(echoPort)))
	if err != nil {
		_ = cpw.Close()
		_ = cresp.Body.Close()
		return err
	}

	go func() {
		_, _ = io.Copy(upstream, cresp.Body) // server -> client -> target
		_ = upstream.Close()
	}()
	_, _ = io.Copy(cpw, upstream) // target -> client -> server
	_ = cpw.Close()
	_ = cresp.Body.Close()
	return nil
}

// assertReverseEcho connects to the server-side bound port and verifies the
// echo round trip, proving the whole chain works.
func assertReverseEcho(t *testing.T, serverPort int, payload string) {
	t.Helper()
	var conn net.Conn
	var err error
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		conn, err = net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(serverPort)), 500*time.Millisecond)
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	require.NoError(t, err, "failed to reach server-side reverse port %d", serverPort)
	defer conn.Close()

	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	_, err = conn.Write([]byte(payload))
	require.NoError(t, err)

	buf := make([]byte, len(payload))
	_, err = io.ReadFull(conn, buf)
	require.NoError(t, err)
	assert.Equal(t, payload, string(buf))
}

// TestTunnelControl_ConcurrentBindsGetDistinctPorts exercises the registry
// under concurrency: two streams binding port 0 must not collide.
func TestTunnelControl_ConcurrentBindsGetDistinctPorts(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	const streams = 4
	ports := make(chan int, streams)
	var wg sync.WaitGroup
	errs := make(chan error, streams)

	for range streams {
		wg.Add(1)
		go func() {
			defer wg.Done()
			client := h2cTunnelClient()
			pw, rd, resp := openControlStream(t, client, base)
			defer resp.Body.Close()
			defer func() { _ = pw.Close() }()

			sendControl(t, pw, tunnel.ControlMessage{Type: tunnel.MsgBind, Port: 0})
			line, err := rd.ReadBytes('\n')
			if err != nil {
				errs <- fmt.Errorf("read: %w", err)
				return
			}
			msg, err := tunnel.DecodeControl(line)
			if err != nil {
				errs <- fmt.Errorf("decode: %w", err)
				return
			}
			if msg.Type != tunnel.MsgBound {
				errs <- fmt.Errorf("bind failed: %+v", msg)
				return
			}
			ports <- msg.Port
		}()
	}

	wg.Wait()
	close(errs)
	close(ports)
	for err := range errs {
		t.Error(err)
	}

	seen := map[int]bool{}
	for p := range ports {
		if seen[p] {
			t.Errorf("two streams were assigned the same port %d", p)
		}
		seen[p] = true
	}
	assert.Len(t, seen, streams, "every stream must get a distinct port")
}

// TestTunnelControl_ClientDisconnectClosesParkedConnections guards the leak
// fix: when the control stream dies, parked (unclaimed) connections must be
// closed too, not left dangling until their claim timeout.
func TestTunnelControl_ClientDisconnectClosesParkedConnections(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	// A long claim timeout proves the close is driven by the disconnect, not
	// by expiry.
	orig := tunnelClaimTimeout
	tunnelClaimTimeout = time.Minute
	t.Cleanup(func() { tunnelClaimTimeout = orig })

	client := h2cTunnelClient()
	port := freeLoopbackPort(t)
	pw, rd, resp := openControlStream(t, client, base)
	require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, port).Type)

	visitor, _ := dialBoundPort(t, rd, port)
	defer visitor.Close()

	_ = pw.Close()
	_ = resp.Body.Close()

	_ = visitor.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, err := visitor.Read(make([]byte, 1))
	assert.Error(t, err, "a parked connection must be closed when its control stream ends")
}

// waitClaimsEmpty polls until the claim registry holds no parked connections,
// proving a session's ReleaseBinding has run. The release is driven by context
// cancellation on the server, so it is not synchronous with the client dropping
// its stream.
func waitClaimsEmpty(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if tunnelClaims.Len() == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("claim registry still holds %d parked connections", tunnelClaims.Len())
}

// TestTunnelControl_LateClaimAfterDisconnectIsForbidden pins the security
// consequence of Close's ReleaseBinding (claim.go:185): once the control stream
// that minted a token is gone, the token must be dead. The existing disconnect
// test only checks the visitor socket closes; it does not check that the token
// is unusable, which is what stops a leaked token from being redeemed after its
// owner left.
func TestTunnelControl_LateClaimAfterDisconnectIsForbidden(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	// A long claim timeout proves the rejection is driven by the disconnect,
	// not by token expiry.
	orig := tunnelClaimTimeout
	tunnelClaimTimeout = time.Minute
	t.Cleanup(func() { tunnelClaimTimeout = orig })

	client := h2cTunnelClient()
	port := freeLoopbackPort(t)
	pw, rd, resp := openControlStream(t, client, base)
	require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, port).Type)

	visitor, incoming := dialBoundPort(t, rd, port)
	defer visitor.Close()

	// Drop the control stream, which releases the parked connection and its
	// token.
	_ = pw.Close()
	_ = resp.Body.Close()
	waitClaimsEmpty(t)

	cpw, cresp := openClaimStream(t, client, base, incoming.Token)
	defer cresp.Body.Close()
	defer func() { _ = cpw.Close() }()
	assert.Equal(t, http.StatusForbidden, cresp.StatusCode,
		"a token whose control stream has disconnected must be rejected")
}

// TestTunnelControl_LateClaimAfterUnbindIsForbidden covers the per-port half of
// the same guarantee: unbind calls tunnelClaims.ReleasePort
// (tunnel_control.go:209), so a token minted before the unbind must not survive
// it — the port is no longer exposed, so its parked socket must be unreachable.
func TestTunnelControl_LateClaimAfterUnbindIsForbidden(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	orig := tunnelClaimTimeout
	tunnelClaimTimeout = time.Minute
	t.Cleanup(func() { tunnelClaimTimeout = orig })

	client := h2cTunnelClient()
	port := freeLoopbackPort(t)
	pw, rd, resp := openControlStream(t, client, base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()
	require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, port).Type)

	visitor, incoming := dialBoundPort(t, rd, port)
	defer visitor.Close()

	sendControl(t, pw, tunnel.ControlMessage{Type: tunnel.MsgUnbind, Port: port})
	require.Equal(t, tunnel.MsgUnbound, readControl(t, rd).Type)

	cpw, cresp := openClaimStream(t, client, base, incoming.Token)
	defer cresp.Body.Close()
	defer func() { _ = cpw.Close() }()
	assert.Equal(t, http.StatusForbidden, cresp.StatusCode,
		"a token for a port that has been unbound must be rejected")
}

// TestTunnelControl_OverlongControlLineDropsStream documents the buffer
// bound at tunnel_control.go:337 (64 KiB). A line longer than that makes
// Scan() fail with bufio.ErrTooLong, which ends readControlLoop — and because
// the loop returning tears the session down, EVERY reverse port the client had
// bound is released, not just the offending one. The Android client has its own
// MAX_CONTROL_LINE = 64*1024, so this is a real client/server bound-mismatch
// surface. The test pins the current behavior rather than asserting it is
// desirable.
func TestTunnelControl_OverlongControlLineDropsStream(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	// freeLoopbackPort only proves the port was free a moment ago; another test
	// (the package runs its cases in one process) can take it before the bind
	// lands, and the server then answers bind_err. Retry with a fresh port
	// instead of failing on that race — the subject here is the scanner bound,
	// not which port got bound.
	bindPort := func() int {
		for range 5 {
			port := freeLoopbackPort(t)
			msg := bindAndExpect(t, pw, rd, port)
			require.Contains(t, []string{tunnel.MsgBound, tunnel.MsgBindErr}, msg.Type)
			if msg.Type == tunnel.MsgBound {
				return port
			}
		}
		t.Fatal("could not bind any loopback port after 5 attempts")
		return 0
	}
	portA := bindPort()
	portB := bindPort()

	// One line past the scanner's 64 KiB ceiling. The `{"type":"bind",...}`
	// prefix keeps it well-formed up to the truncation point, so the failure is
	// the buffer bound, not a JSON parse error. Written off the test goroutine:
	// the scanner stops reading at its limit, so the tail of the write may only
	// complete (or fail) once the server tears the stream down.
	overlong := make([]byte, 65*1024)
	copy(overlong, `{"type":"bind","port":`)
	for i := len(`{"type":"bind","port":`); i < len(overlong)-1; i++ {
		overlong[i] = '0'
	}
	overlong[len(overlong)-1] = '\n'
	writeErr := make(chan error, 1)
	go func() {
		_, err := pw.Write(overlong)
		writeErr <- err
	}()

	// Both bound ports must be released: the loop returned, which unwinds the
	// whole session.
	waitPortFree(t, portA)
	waitPortFree(t, portB)

	// The stream itself ends; the write must not remain blocked forever.
	select {
	case <-writeErr:
	case <-time.After(3 * time.Second):
		t.Fatal("the overlong write never completed after the server dropped the stream")
	}
	_ = resp.Body.Close()
}

// TestTunnelControl_IgnoresServerToClientTypes sends each server -> client type
// from the client. dispatchControl (tunnel_control.go:366-369) must ignore them
// rather than trust their payload, and the stream must stay usable.
func TestTunnelControl_IgnoresServerToClientTypes(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()

	for _, typ := range []string{
		tunnel.MsgBound, tunnel.MsgBindErr, tunnel.MsgIncoming, tunnel.MsgUnbound, tunnel.MsgPong,
	} {
		sendControl(t, pw, tunnel.ControlMessage{Type: typ, Port: 8080, Token: "forged", Code: 9})
	}

	// The stream must still work: ping gets a pong, and a bind succeeds.
	sendControl(t, pw, tunnel.ControlMessage{Type: tunnel.MsgPing})
	require.Equal(t, tunnel.MsgPong, readControl(t, rd).Type,
		"ignored server-to-client messages must not desynchronize the stream")

	port := freeLoopbackPort(t)
	assert.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, port).Type,
		"the stream must remain usable after ignoring protocol-violating messages")
}

// TestTunnelControl_RejectsNegativeAndOutOfRangeBind pins the range guard at
// guard.go:69-71. Both values must come back as a bind_err with code 2, not a
// dropped stream: the client's bookkeeping depends on the answer.
func TestTunnelControl_RejectsNegativeAndOutOfRangeBind(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	pw, rd, resp := openControlStream(t, h2cTunnelClient(), base)
	defer resp.Body.Close()
	defer func() { _ = pw.Close() }()

	for _, port := range []int{-1, 65536} {
		msg := bindAndExpect(t, pw, rd, port)
		require.Equal(t, tunnel.MsgBindErr, msg.Type, "bind(%d) must be rejected", port)
		assert.Equal(t, tunnel.BindErrNotAllowed, msg.Code,
			"bind(%d) must use the range guard's code 2", port)
		assert.Equal(t, port, msg.Port, "bind_err must echo the requested port")
	}

	// The stream survived both rejections.
	sendControl(t, pw, tunnel.ControlMessage{Type: tunnel.MsgPing})
	assert.Equal(t, tunnel.MsgPong, readControl(t, rd).Type)
}

// TestTunnelControl_UnbindForeignPortIsRejected is the cross-stream guard for
// unbind: a second control stream must not be able to release a port the first
// stream owns (bind.go:78-92 rejects a foreign owner, and tunnel_control.go:142
// only logs it). The first stream's bind must stay live.
func TestTunnelControl_UnbindForeignPortIsRejected(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	port := freeLoopbackPort(t)

	pw1, rd1, resp1 := openControlStream(t, h2cTunnelClient(), base)
	defer resp1.Body.Close()
	defer func() { _ = pw1.Close() }()
	require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw1, rd1, port).Type)

	pw2, rd2, resp2 := openControlStream(t, h2cTunnelClient(), base)
	defer resp2.Body.Close()
	defer func() { _ = pw2.Close() }()

	// The second stream tries to unbind the first stream's port.
	sendControl(t, pw2, tunnel.ControlMessage{Type: tunnel.MsgUnbind, Port: port})
	assert.Equal(t, tunnel.MsgUnbound, readControl(t, rd2).Type,
		"a foreign unbind is still acknowledged so the client's bookkeeping completes")

	// The port must still be bound and listening: the foreign unbind was a
	// no-op.
	assert.True(t, tunnelBinds.IsBound(port), "a foreign unbind must not release the port")
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 2*time.Second)
	require.NoError(t, err, "the first stream's port must still be listening")
	_ = conn.Close()
	// Dialing produced an `incoming` line on the first stream; drain it so the
	// unbound reply below is the next line.
	require.Equal(t, tunnel.MsgIncoming, readControl(t, rd1).Type)

	// The real owner can still release it.
	sendControl(t, pw1, tunnel.ControlMessage{Type: tunnel.MsgUnbind, Port: port})
	require.Equal(t, tunnel.MsgUnbound, readControl(t, rd1).Type)
	waitPortFree(t, port)
}

// TestTunnelGuard_ReservesMainPortPlusOneNotCustomSSHPort pins a known product
// decision rather than fixing it: tunnelGuard() hardcodes SSHPort =
// model.ServerPort+1 (tunnel_control.go:254-264) instead of the configured SSH
// port. With the default configuration the two coincide, so this is only
// observable when port_forward.port is customized — and then mainPort+1 stays
// denied even though nothing listens there, while the real custom SSH port is
// denied only because reserveSSHPorts put it in the registry's reserved set.
//
// Do not "fix" this by reading the configured port: the h2 guard mirrors the
// SSH server's own mainPort+1 default, and the registry's reserved set is the
// shared source of truth for a non-default port.
func TestTunnelGuard_ReservesMainPortPlusOneNotCustomSSHPort(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	// setupTunnelControlTest pins model.ServerPort = 20000.
	require.Equal(t, 20000, model.ServerPort)
	require.Equal(t, 20001, model.ServerPort+1)

	g := tunnelGuard()
	assert.Equal(t, 20000, g.MainPort)
	assert.Equal(t, 20001, g.SSHPort,
		"the guard must reserve mainPort+1, mirroring the SSH server's default")

	// mainPort+1 is denied by the hardcode even if nothing listens there.
	assert.ErrorIs(t, g.ReverseBindDenied(20001), tunnel.ErrBindReservedOrTaken)

	// A custom SSH port is not known to the hardcode; it is denied only once the
	// registry is told to reserve it (as reserveSSHPorts does).
	const customSSHPort = 2222
	assert.NoError(t, g.ReverseBindDenied(customSSHPort),
		"a custom SSH port is outside the guard's hardcoded knowledge")

	portregistry.ProxyService.SetReservedPorts(customSSHPort)
	g = tunnelGuard()
	assert.ErrorIs(t, g.ReverseBindDenied(customSSHPort), tunnel.ErrBindReservedOrTaken,
		"the registry's reserved set is what protects a custom SSH port")

	_ = base
}

// TestControlSession_CloseRacesBindWithoutWaitGroupMisuse is the regression
// guard for the sync.WaitGroup misuse that -race reported on wg.sema: a bind
// running on the handler goroutine calls wg.Add while Close runs wg.Wait on the
// context-cancellation goroutine. WaitGroup documents Add-concurrent-with-Wait
// as misuse, and an Add after Wait returned would leave an accept loop the
// teardown never joined.
//
// The test drives many bind/close cycles through the real session so the race
// detector has a chance to observe the pair; under -race it fails on the
// unfixed code. It also asserts no port is left reserved after Close, which is
// the leak the mutual exclusion prevents.
func TestControlSession_CloseRacesBindWithoutWaitGroupMisuse(t *testing.T) {
	_, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	for i := range 50 {
		binding := tunnel.Binding{AuthID: "a", ConnID: fmt.Sprintf("conn-%d", i)}
		session := newControlSession(binding, io.Discard, nil)

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			session.handleBind(0)
		}()
		go func() {
			defer wg.Done()
			session.Close()
		}()
		wg.Wait()
		session.Close() // idempotent

		// Whatever the interleaving, Close must have released every reservation
		// this binding owned.
		released := tunnelBinds.ReleaseBinding(binding)
		assert.Empty(t, released,
			"Close must have already released every port the session bound (iteration %d)", i)
	}
}

// TestControlSession_ParkUsesCapturedClaimTimeout is the regression guard for
// the tunnelClaimTimeout data race: park() runs on the accept-loop goroutine,
// which outlives the request, so reading the reassignable package global there
// races with anything that swaps it (setupTunnelControlTest.Cleanup restores it
// exactly like a test writer would). The fix captures the value into
// controlSession at construction, next to binds/claims/proxy.
//
// Two assertions, because a race alone is only observable under -race:
//
//   - Deterministic (no -race needed): a session constructed while the global
//     is long keeps using that long value after the global is shortened, so a
//     parked connection survives well past the new short timeout. A park that
//     read the global would expire it.
//   - -race-sensitive: a goroutine hammers the global while the accept loop
//     parks connections. Under -race the unfixed global read is reported as a
//     data race on tunnelClaimTimeout; with the capture there is no shared
//     read at all. Run this test with `-race` to exercise that half.
func TestControlSession_ParkUsesCapturedClaimTimeout(t *testing.T) {
	_, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	orig := tunnelClaimTimeout
	t.Cleanup(func() { tunnelClaimTimeout = orig })

	// Long value at construction: the session must keep it even after the
	// global is shortened below.
	tunnelClaimTimeout = time.Minute

	binding := tunnel.Binding{AuthID: "a", ConnID: "capture"}
	s := newControlSession(binding, io.Discard, nil)
	ln, port, err := tunnel.ListenReverse(tunnelGuard(), s.binds, tunnel.BindRequest{
		Port: 0, Binding: binding,
	})
	require.NoError(t, err)
	require.True(t, s.startAcceptLoop(ln, port), "the accept loop must start")
	defer s.Close()

	// Shorten the global AFTER construction. A park that reads the global would
	// now use 1ms and discard the connection almost immediately; the captured
	// value keeps it parked.
	tunnelClaimTimeout = time.Millisecond

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	require.NoError(t, err)
	defer conn.Close()

	require.Eventually(t, func() bool { return tunnelClaims.Len() == 1 }, 2*time.Second, 10*time.Millisecond,
		"the accepted connection must be parked")
	// Intentional negative-observation window: the shortened global (1ms) would
	// have discarded the claim by now if the park read the global instead of the
	// value captured at construction.
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, 1, tunnelClaims.Len(),
		"park must use the claim timeout captured at construction, not the shortened global")

	// -race half: hammer the global while the accept loop parks more
	// connections, so the race detector can observe a read of the global if the
	// capture regressed.
	stop := make(chan struct{})
	var writer sync.WaitGroup
	writer.Add(1)
	go func() {
		defer writer.Done()
		for {
			select {
			case <-stop:
				return
			default:
				tunnelClaimTimeout = 50 * time.Millisecond
			}
		}
	}()

	for range 200 {
		c, derr := net.DialTimeout("tcp", addr, 2*time.Second)
		if derr == nil {
			_ = c.Close()
		}
	}
	close(stop)
	writer.Wait()
}

// blockingCloseConn is a net.Conn whose Close blocks until release is closed.
// It lets a test hold controlSession.Close inside a chosen window.
type blockingCloseConn struct {
	closeStarted chan struct{}
	release      chan struct{}
	once         sync.Once
}

func newBlockingCloseConn() *blockingCloseConn {
	return &blockingCloseConn{
		closeStarted: make(chan struct{}),
		release:      make(chan struct{}),
	}
}

type blockingCloseAddr struct{}

func (blockingCloseAddr) Network() string { return "blocking" }
func (blockingCloseAddr) String() string  { return "blocking" }

func (c *blockingCloseConn) Read([]byte) (int, error)         { select {} }
func (c *blockingCloseConn) Write(b []byte) (int, error)      { return len(b), nil }
func (c *blockingCloseConn) LocalAddr() net.Addr              { return blockingCloseAddr{} }
func (c *blockingCloseConn) RemoteAddr() net.Addr             { return blockingCloseAddr{} }
func (c *blockingCloseConn) SetDeadline(time.Time) error      { return nil }
func (c *blockingCloseConn) SetReadDeadline(time.Time) error  { return nil }
func (c *blockingCloseConn) SetWriteDeadline(time.Time) error { return nil }
func (c *blockingCloseConn) Close() error {
	c.once.Do(func() {
		close(c.closeStarted)
		<-c.release
	})
	return nil
}

// TestControlSession_CloseDoesNotHangOnReservationInScanWindow is the
// deterministic regression guard for the permanent-hang window the WaitGroup
// fix left open.
//
// ListenReverse reserves a port outside wgMu (bind.go:197-202), while the
// wg.Add that makes the reservation reachable by wg.Wait happens under wgMu in
// startAcceptLoop. On the unfixed code the release scan ran BEFORE wgMu was
// taken, so a handleBind whose reservation landed after the scan but whose Add
// landed before the closing flip was counted by wg.Wait but invisible to the
// scan — nothing closed its listener, so wg.Wait hung forever.
//
// The test holds Close inside exactly that scan->flip window with a parked
// connection whose Close blocks, then runs a handleBind while Close is parked
// there. On the fixed code the scan and the flip are one critical section, so
// handleBind either completes before the scan (its reservation is seen) or
// serializes behind wgMu and starts no loop after the flip. Either way Close
// returns and the reservation is released.
func TestControlSession_CloseDoesNotHangOnReservationInScanWindow(t *testing.T) {
	_, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	binding := tunnel.Binding{AuthID: "a", ConnID: "scan-window"}
	s := newControlSession(binding, io.Discard, nil)

	// Park a connection whose Close blocks. Close's claims.ReleaseBinding runs
	// it between the bind scan and the closing flip, holding Close in the
	// scan->flip window.
	blocker := newBlockingCloseConn()
	if _, err := s.claims.Park(binding, 1, blocker, time.Minute); err != nil {
		t.Fatalf("Park: %v", err)
	}

	closed := make(chan struct{})
	go func() {
		s.Close()
		close(closed)
	}()
	<-blocker.closeStarted // Close is now inside the window

	// Run a bind while Close is parked in the window.
	port := freeLoopbackPort(t)
	handleDone := make(chan struct{})
	go func() {
		s.handleBind(port)
		close(handleDone)
	}()

	// Wait until the bind has reserved the port, so it is genuinely in the
	// window (reservation made, accept loop not yet joined) before Close is
	// allowed to proceed.
	require.Eventually(t, func() bool { return tunnelBinds.IsBound(port) }, 2*time.Second, 10*time.Millisecond,
		"the in-window bind must have reserved its port")

	close(blocker.release)

	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Errorf("Close hung: a reservation made in the scan window was counted by wg.Wait but never released")
		return
	}
	select {
	case <-handleDone:
	case <-time.After(3 * time.Second):
		t.Errorf("handleBind hung after Close")
		return
	}

	assert.False(t, tunnelBinds.IsBound(port), "the in-window bind must have been released, not leaked")
	waitPortFree(t, port)
}

// TestControlSession_CloseDuringBindLeavesNoActiveFlag is the regression guard
// for the Active-flag leak that survived the WaitGroup fix.
//
// A bind reserves its port in ListenReverse (outside wgMu) and only later arms
// the registry's Active flag. On the unfixed code that arm happened OUTSIDE
// wgMu, so a Close landing in the window could scan the reservation, clear
// Active and flip `closing` — and the bind would then run
// SetReverseBound(port, true) against a reservation that no longer existed. Its
// own releaseReverseBind then saw binds.Release return false and returned
// early, so nothing ever cleared the flag: Active stayed true for a port with
// no listener. Reverse mappings are never dial-probed
// (service/proxy.go checkAllPorts), so Active is the UI's only signal and a
// stranded true is permanent — the panel shows a green port that does not
// exist.
//
// The test parks a bind inside exactly that window with tunnelBindReservedHook
// (after the reservation, before the Active arm), runs Close to completion,
// then lets the bind resume. On the fixed code startAcceptLoop observes
// `closing` under wgMu and never arms the flag; on the unfixed code the arm
// runs unconditionally and the final assertion fails.
func TestControlSession_CloseDuringBindLeavesNoActiveFlag(t *testing.T) {
	_, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	// Register a reverse mapping so SetReverseBound has a port to flag. The
	// bind will request the exact free port the registry allocated, so the
	// mapping's server-side port is the one under test.
	port := freeLoopbackPort(t)
	allocated, err := portregistry.ProxyService.RegisterPort(port, "", "race", "http", model.DirectionReverse)
	require.NoError(t, err)
	require.Equal(t, port, allocated, "the free port must be allocated as-is")
	require.False(t, isActive(allocated), "a reverse mapping starts inactive")

	binding := tunnel.Binding{AuthID: "a", ConnID: "active-race"}
	s := newControlSession(binding, io.Discard, nil)

	// Park handleBind after ListenReverse reserved the port and before
	// startAcceptLoop arms Active: the exact window the bug lived in.
	reserved := make(chan struct{})
	proceed := make(chan struct{})
	origHook := tunnelBindReservedHook
	tunnelBindReservedHook = func() {
		close(reserved)
		<-proceed
	}
	t.Cleanup(func() { tunnelBindReservedHook = origHook })

	handleDone := make(chan struct{})
	go func() {
		s.handleBind(port)
		close(handleDone)
	}()

	// The port being reserved proves the bind is genuinely inside the window
	// (reservation made, Active not yet armed).
	require.Eventually(t, func() bool { return tunnelBinds.IsBound(port) }, 2*time.Second, 10*time.Millisecond,
		"the bind must have reserved its port")
	<-reserved

	// Close to completion while the bind is parked: its scan sees the
	// reservation and flips `closing`.
	closed := make(chan struct{})
	go func() {
		s.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("Close hung while a bind was parked in the reservation window")
	}

	// Let the bind resume. Teardown has begun, so it must not arm Active.
	close(proceed)
	select {
	case <-handleDone:
	case <-time.After(3 * time.Second):
		t.Fatal("handleBind hung after Close")
	}

	assert.False(t, isActive(allocated),
		"a bind torn down mid-flight must not leave the reverse mapping Active=true")
	assert.False(t, tunnelBinds.IsBound(port), "the reservation must not leak")
	waitPortFree(t, port)
}

// TestTunnelStream_ClaimIgnoresHostAndPort pins the branch precedence at
// tunnel_stream.go:67-70: a present `claim` parameter short-circuits the
// host/port dial path entirely. The cases below pair the claim with a
// *dialable* host/port, so a reversed precedence would dial the stray target
// and answer 502 instead of the claim branch's 403 — the failure mode the old
// (host/port-less) version of this test could not detect.
func TestTunnelStream_ClaimIgnoresHostAndPort(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	// A live, whitelisted target: if host/port were consulted, the server would
	// dial it and answer 200, never the claim branch's 403.
	echoPort := startTunnelEchoServer(t)
	require.True(t, portregistry.ProxyService.IsPortAllowed(echoPort),
		"the stray port must be forwardable, otherwise this test proves nothing")

	t.Run("bad token with a dialable target is refused by the claim branch", func(t *testing.T) {
		pw, resp := openClaimStreamQuery(t, h2cTunnelClient(), base,
			fmt.Sprintf("claim=deadbeef&host=127.0.0.1&port=%d", echoPort))
		defer resp.Body.Close()
		defer func() { _ = pw.Close() }()

		assert.Equal(t, http.StatusForbidden, resp.StatusCode,
			"an unknown claim token must be refused by the claim branch, not dial the stray target")
	})

	t.Run("good token relays the claimed socket, not the query target", func(t *testing.T) {
		client := h2cTunnelClient()
		port := freeLoopbackPort(t)
		pw, rd, resp := openControlStream(t, client, base)
		defer resp.Body.Close()
		defer func() { _ = pw.Close() }()
		require.Equal(t, tunnel.MsgBound, bindAndExpect(t, pw, rd, port).Type)

		visitor, incoming := dialBoundPort(t, rd, port)
		defer visitor.Close()

		// Point host/port at the echo server (which would echo the payload) while
		// the token names the parked visitor socket (which receives it instead).
		// Relaying to the query target would make the visitor see nothing.
		cpw, cresp := openClaimStreamQuery(t, client, base,
			fmt.Sprintf("claim=%s&host=127.0.0.1&port=%d", incoming.Token, echoPort))
		defer cresp.Body.Close()
		require.Equal(t, http.StatusOK, cresp.StatusCode,
			"a good token must win over the stray host/port")

		payload := []byte("claim-wins-over-query")
		_, err := cpw.Write(payload)
		require.NoError(t, err)

		buf := make([]byte, len(payload))
		require.NoError(t, visitor.SetReadDeadline(time.Now().Add(3*time.Second)))
		_, err = io.ReadFull(visitor, buf)
		require.NoError(t, err, "the claimed socket must receive the bytes")
		assert.Equal(t, payload, buf,
			"bytes must relay to the claimed socket, not the host/port in the query")

		_ = cpw.Close()
	})
}

// TestTunnelStream_NoClaimNoPortIsBadRequest keeps the T2 behavior intact.
func TestTunnelStream_NoClaimNoPortIsBadRequest(t *testing.T) {
	base, cleanup := setupTunnelControlTest(t)
	defer cleanup()

	req, err := http.NewRequest(http.MethodPost, base+"/api/tunnel/stream", bytes.NewReader(nil))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
}
