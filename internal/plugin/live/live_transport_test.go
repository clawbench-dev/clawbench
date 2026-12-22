package live

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/liveshare"
	"clawbench/internal/liveturn"
	"clawbench/internal/model"
)

type captureSink struct{ msgs []any }

func (c *captureSink) Send(msg any) error {
	c.msgs = append(c.msgs, msg)
	return nil
}

func TestLiveShareCreate_SavesTransportAndPriority(t *testing.T) {
	resetLiveRegistry(t)

	w := httptest.NewRecorder()
	ServeLiveShareManage(w, liveReq(t, http.MethodPost, "/api/live-share", projPath("/proj/tp"), map[string]string{
		"title":     "TCP 会",
		"transport": "udp",
		"priority":  "quality",
	}))
	require.Equal(t, http.StatusOK, w.Code)
	var resp liveShareManageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "udp", resp.Transport)
	assert.Equal(t, "quality", resp.Priority)

	room := LiveRegistry.Get(resp.Token)
	require.NotNil(t, room)
	assert.Equal(t, liveshare.TransportUDP, room.Transport())
	assert.Equal(t, liveshare.PriorityQuality, room.Priority())
}

func TestLiveShareCreate_TransportDefaultsAndInvalidValues(t *testing.T) {
	resetLiveRegistry(t)

	w := httptest.NewRecorder()
	ServeLiveShareManage(w, liveReq(t, http.MethodPost, "/api/live-share", projPath("/proj/def"), map[string]string{
		"transport": "sctp",
		"priority":  "ultra",
	}))
	require.Equal(t, http.StatusOK, w.Code)
	var resp liveShareManageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, liveshare.TransportTCP, resp.Transport)
	assert.Equal(t, liveshare.PriorityLatency, resp.Priority)
}

func TestJoinedViewerMessage_CarriesParamsAndTurn(t *testing.T) {
	resetLiveRegistry(t)
	t.Cleanup(liveturn.Stop)

	// Pick a free TCP port for the embedded relay.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	st := liveturn.Start(liveturn.Config{
		Host:       "127.0.0.1",
		Port:       port,
		PublicHost: "meet.example.com",
		ValidToken: func(tok string) bool { return LiveRegistry.Get(tok) != nil },
	})
	require.True(t, st.Running, st.Error)

	room, err := LiveRegistry.Create(projPath("/proj/join"), "Join test")
	require.NoError(t, err)
	require.True(t, room.SetTransport(liveshare.TransportTCP))
	require.True(t, room.SetPriority(liveshare.PriorityQuality))
	viewer, err := room.AddViewer("小明", &captureSink{})
	require.NoError(t, err)

	msg, err := joinedViewerMessage(room, viewer, "meet.example.com")
	require.NoError(t, err)
	assert.Equal(t, liveshare.TransportTCP, msg.Transport)
	assert.Equal(t, liveshare.PriorityQuality, msg.Priority)
	require.NotNil(t, msg.Turn)
	assert.Equal(t, port, msg.Turn.Port)
	assert.Equal(t, "meet.example.com", msg.Turn.Host)
	assert.Contains(t, msg.Turn.Username, room.Token())
	assert.NotEmpty(t, msg.Turn.Credential)
}

// A meeting opened at a loopback address must not be handed a loopback TURN
// address: Firefox refuses to contact a TURN server on a loopback address (the
// allocation fails with error 701 and it never opens the TCP connection), so
// the TCP attempt would silently die and the meeting would fall back to UDP.
// With no live.public_host configured the account carries no host at all and
// the browser fills in its own hostname — the fix substitutes the address the
// relay advertises to its own peers for that case, and only that one.
func TestTurnInfoForLoopbackPageUsesAdvertisedRelayAddress(t *testing.T) {
	resetLiveRegistry(t)
	t.Cleanup(liveturn.Stop)

	port := freeTCPPort(t)
	// PublicHost empty: the deployment has no public_host, so the account
	// normally carries no host and the page's own hostname is used.
	st := liveturn.Start(liveturn.Config{
		Host:       "127.0.0.1",
		Port:       port,
		PublicHost: "",
		ValidToken: func(tok string) bool { return LiveRegistry.Get(tok) != nil },
	})
	require.True(t, st.Running, st.Error)

	room, err := LiveRegistry.Create(projPath("/proj/loop"), "Loopback page")
	require.NoError(t, err)

	prev := relayFallbackHost
	relayFallbackHost = func() string { return "192.168.1.50" }
	t.Cleanup(func() { relayFallbackHost = prev })

	// Every form a browser (or a proxy) can put in Host that means "this
	// machine": IPv4, IPv6 with and without brackets, `localhost`, any
	// `*.localhost` name (RFC 6761), a trailing dot, upper case and a port.
	for _, page := range []string{
		"127.0.0.1", "127.0.0.1:20000", "127.1.2.3",
		"localhost", "localhost:20000", "LOCALHOST", "localhost.",
		"app.localhost", "app.localhost:20000",
		"::1", "[::1]", "[::1]:20000",
	} {
		info := turnInfoForRoom(room, page)
		require.NotNil(t, info, "page %q must still get an account", page)
		assert.Equal(t, "192.168.1.50", info.Host, "page %q must not be handed a loopback relay address", page)
		assert.Equal(t, port, info.Port)
	}

	// A real hostname keeps the existing behavior: no host, so the browser
	// uses the hostname the page was served from.
	for _, page := range []string{"meet.example.com", "192.168.1.50", "10.0.0.7:20000", ""} {
		info := turnInfoForRoom(room, page)
		require.NotNil(t, info)
		assert.Empty(t, info.Host, "page %q must fall back to its own hostname, not a server-chosen one", page)
	}

	// The same substitution has to reach the viewer's `joined` frame: it is the
	// other place a participant receives the account.
	viewer, err := room.AddViewer("小明", &captureSink{})
	require.NoError(t, err)
	msg, err := joinedViewerMessage(room, viewer, "localhost")
	require.NoError(t, err)
	require.NotNil(t, msg.Turn)
	assert.Equal(t, "192.168.1.50", msg.Turn.Host)
}

// A configured public_host always wins — including when it is a loopback
// address, which the substitution then replaces. Without this, a deployment
// that set public_host on purpose would silently get a different address.
func TestTurnInfoConfiguredPublicHostWins(t *testing.T) {
	resetLiveRegistry(t)
	t.Cleanup(liveturn.Stop)

	port := freeTCPPort(t)
	st := liveturn.Start(liveturn.Config{
		Host:       "127.0.0.1",
		Port:       port,
		PublicHost: "meet.example.com",
		ValidToken: func(tok string) bool { return LiveRegistry.Get(tok) != nil },
	})
	require.True(t, st.Running, st.Error)

	room, err := LiveRegistry.Create(projPath("/proj/pub"), "Public host")
	require.NoError(t, err)

	prev := relayFallbackHost
	relayFallbackHost = func() string { return "192.168.1.50" }
	t.Cleanup(func() { relayFallbackHost = prev })

	for _, page := range []string{"meet.example.com", "127.0.0.1", "localhost"} {
		info := turnInfoForRoom(room, page)
		require.NotNil(t, info)
		assert.Equal(t, "meet.example.com", info.Host, "page %q must keep the configured public_host", page)
	}

	// An explicitly configured loopback public_host is useless in Firefox, so
	// it is substituted too.
	st2 := liveturn.Start(liveturn.Config{
		Host:       "127.0.0.1",
		Port:       freeTCPPort(t),
		PublicHost: "127.0.0.1",
		ValidToken: func(tok string) bool { return LiveRegistry.Get(tok) != nil },
	})
	require.True(t, st2.Running, st2.Error)
	info := turnInfoForRoom(room, "meet.example.com")
	require.NotNil(t, info)
	assert.Equal(t, "192.168.1.50", info.Host, "a loopback public_host is as useless to Firefox as a loopback page host")
}

// When the relay has no address of its own to offer — it is bound to loopback
// (a documented single-machine setup) or the machine has no usable interface —
// the account stays empty. Chrome connects to the page's own loopback hostname
// fine, and inventing an address would break a configuration that works today.
func TestTurnInfoForLoopbackPageWithoutUsableRelayAddressStaysEmpty(t *testing.T) {
	resetLiveRegistry(t)
	t.Cleanup(liveturn.Stop)

	port := freeTCPPort(t)
	// Bound to loopback: relayIP() answers 127.0.0.1, which advertisedRelayHost
	// rejects, so the real (unpinned) relayFallbackHost answers "".
	st := liveturn.Start(liveturn.Config{
		Host:       "127.0.0.1",
		Port:       port,
		PublicHost: "",
		ValidToken: func(tok string) bool { return LiveRegistry.Get(tok) != nil },
	})
	require.True(t, st.Running, st.Error)

	room, err := LiveRegistry.Create(projPath("/proj/loop2"), "Loopback page, no LAN")
	require.NoError(t, err)

	info := turnInfoForRoom(room, "127.0.0.1")
	require.NotNil(t, info)
	assert.Empty(t, info.Host, "a loopback-bound relay must not advertise a LAN address nothing listens on")
	assert.Equal(t, port, info.Port)
}

// advertisedRelayHost is the guard on the substituted address: only a concrete,
// reachable address may be handed to a browser.
func TestAdvertisedRelayHost(t *testing.T) {
	assert.Equal(t, "192.168.1.50", advertisedRelayHost("192.168.1.50"))
	assert.Equal(t, "192.168.1.50", advertisedRelayHost(" 192.168.1.50 "))
	assert.Equal(t, "2001:db8::1", advertisedRelayHost("2001:db8::1"))
	assert.Equal(t, "", advertisedRelayHost("127.0.0.1"), "loopback is the case being fixed")
	assert.Equal(t, "", advertisedRelayHost("::1"))
	assert.Equal(t, "", advertisedRelayHost("0.0.0.0"), "unspecified is not an address a browser can dial")
	assert.Equal(t, "", advertisedRelayHost("::"))
	assert.Equal(t, "", advertisedRelayHost(""))
	assert.Equal(t, "", advertisedRelayHost("not-an-ip"))
}

func TestRequestPageHostStripsPortAndBrackets(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:20000/api/live-share", http.NoBody)
	assert.Equal(t, "127.0.0.1", requestPageHost(req))
	req.Host = "localhost:20000"
	assert.Equal(t, "localhost", requestPageHost(req))
	req.Host = "[::1]:20000"
	assert.Equal(t, "::1", requestPageHost(req))
	req.Host = "meet.example.com"
	assert.Equal(t, "meet.example.com", requestPageHost(req))
	assert.Equal(t, "", requestPageHost(nil))
}

// A reverse proxy that rewrites Host to its own upstream address would make
// every remote participant look like a loopback page, and they would be handed
// a LAN address of the server they cannot reach. X-Forwarded-Host says where the
// page really is.
func TestRequestPageHostPrefersForwardedHost(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:20000/api/live-share", http.NoBody)
	req.Host = "127.0.0.1:20000"
	req.Header.Set("X-Forwarded-Host", "meet.example.com")
	assert.Equal(t, "meet.example.com", requestPageHost(req))

	// A proxy chain appends: the first entry is the client's own host.
	req.Header.Set("X-Forwarded-Host", "meet.example.com, proxy.internal:8443")
	assert.Equal(t, "meet.example.com", requestPageHost(req))

	// A blank header falls back to Host rather than answering empty.
	req.Header.Set("X-Forwarded-Host", "   ")
	assert.Equal(t, "127.0.0.1", requestPageHost(req))
}

func TestViewerTransportFrameIsStoredAndForwarded(t *testing.T) {
	room, err := LiveRegistry.Create(projPath("/proj/tr"), "Transport test")
	require.NoError(t, err)
	pub := &captureSink{}
	room.SetPublisher(pub)
	viewer, err := room.AddViewer("小红", &captureSink{})
	require.NoError(t, err)

	handleViewerControl(room, viewer, liveshare.ViewerControl{
		Type:      liveshare.CtrlTransport,
		Transport: "tcp",
		Relayed:   true,
		Fallback:  true,
	})

	mode, relayed, fallback := viewer.TransportInfo()
	assert.Equal(t, "tcp", mode)
	assert.True(t, relayed)
	assert.True(t, fallback)
	require.Len(t, pub.msgs, 1)
	fwd, ok := pub.msgs[0].(liveshare.PublisherMessage)
	require.True(t, ok)
	assert.Equal(t, liveshare.MsgViewerTransport, fwd.Type)
	assert.Equal(t, viewer.ID, fwd.ViewerID)
	assert.Equal(t, "tcp", fwd.Transport)
	assert.True(t, fwd.Relayed)
	assert.True(t, fwd.Fallback)

	// Invalid transport values are ignored and not forwarded.
	handleViewerControl(room, viewer, liveshare.ViewerControl{
		Type:      liveshare.CtrlTransport,
		Transport: "quic",
	})
	assert.Len(t, pub.msgs, 1)
}

func setLiveTCPPortForTest(t *testing.T, port int) {
	t.Helper()
	prev := model.ConfigInstance
	model.ConfigInstance.Live.TCPPort = port
	model.ConfigInstance.Live.TCPHost = "127.0.0.1"
	t.Cleanup(func() {
		model.ConfigInstance = prev
		liveturn.Stop()
	})
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	return port
}

func TestMeetingLifecycleStartsAndStopsTCPRelay(t *testing.T) {
	resetLiveRegistry(t)
	t.Cleanup(liveturn.Stop)
	port := freeTCPPort(t)
	setLiveTCPPortForTest(t, port)

	// Creating a meeting starts the relay and hands the publisher an account.
	w := httptest.NewRecorder()
	ServeLiveShareManage(w, liveReq(t, http.MethodPost, "/api/live-share", projPath("/proj/relay-life"), map[string]string{
		"title": "Relay lifecycle",
	}))
	require.Equal(t, http.StatusOK, w.Code)
	var resp liveShareManageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.NotNil(t, resp.Turn, "meeting start must hand out a relay account")
	st := liveturn.CurrentStatus()
	assert.True(t, st.Running)
	assert.Equal(t, port, st.Port)

	// Ending the only meeting closes the listener again.
	w2 := httptest.NewRecorder()
	req := liveReq(t, http.MethodDelete, "/api/live-share?token="+resp.Token, projPath("/proj/relay-life"), nil)
	ServeLiveShareManage(w2, req)
	require.Equal(t, http.StatusOK, w2.Code)
	assert.False(t, liveturn.CurrentStatus().Running, "the port must be released after the last meeting ends")
}

func TestMeetingStartsEvenWhenRelayPortIsBusy(t *testing.T) {
	resetLiveRegistry(t)
	t.Cleanup(liveturn.Stop)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	busyPort := ln.Addr().(*net.TCPAddr).Port
	setLiveTCPPortForTest(t, busyPort)

	w := httptest.NewRecorder()
	ServeLiveShareManage(w, liveReq(t, http.MethodPost, "/api/live-share", projPath("/proj/busy"), map[string]string{
		"title": "Busy port",
	}))
	require.Equal(t, http.StatusOK, w.Code, "a busy relay port must not block the meeting")
	var resp liveShareManageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Nil(t, resp.Turn, "no relay account when the port could not be bound")
	st := liveturn.CurrentStatus()
	assert.False(t, st.Running)
	assert.NotEmpty(t, st.Error)
}

func TestMeetingLifecycle_DisabledPortStopsRunningRelay(t *testing.T) {
	resetLiveRegistry(t)
	t.Cleanup(liveturn.Stop)
	port := freeTCPPort(t)
	setLiveTCPPortForTest(t, port)

	w := httptest.NewRecorder()
	ServeLiveShareManage(w, liveReq(t, http.MethodPost, "/api/live-share", projPath("/proj/relay-off"), map[string]string{
		"title": "Relay off",
	}))
	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, liveturn.CurrentStatus().Running)

	// The user disables the relay (tcp_port 0) while the meeting is running;
	// the hot-reload reconfigure hook must stop the listener so the port is
	// not kept exposed.
	model.ConfigInstance.Live.TCPPort = 0
	ReconcileLiveTransport()
	assert.False(t, liveturn.CurrentStatus().Running, "disabling tcp_port must stop the running relay")

	// A new meeting created afterwards gets no relay account and does not
	// restart the listener.
	w2 := httptest.NewRecorder()
	ServeLiveShareManage(w2, liveReq(t, http.MethodPost, "/api/live-share", projPath("/proj/relay-off2"), map[string]string{
		"title": "Relay off 2",
	}))
	require.Equal(t, http.StatusOK, w2.Code)
	var resp2 liveShareManageResponse
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &resp2))
	assert.Nil(t, resp2.Turn)
	assert.False(t, liveturn.CurrentStatus().Running)
}

// Meeting A ending must not close the relay a meeting B concurrently started:
// both paths share liveTransportMu, so Len()==0 → Stop can never interleave
// with Ensure for the new room.
func TestMeetingLifecycle_EndAndCreateRaceKeepsRelay(t *testing.T) {
	resetLiveRegistry(t)
	t.Cleanup(liveturn.Stop)
	port := freeTCPPort(t)
	setLiveTCPPortForTest(t, port)

	// Create meeting A through the handler so the relay is running.
	w := httptest.NewRecorder()
	ServeLiveShareManage(w, liveReq(t, http.MethodPost, "/api/live-share", projPath("/proj/race-a"), map[string]string{
		"title": "A",
	}))
	require.Equal(t, http.StatusOK, w.Code)
	var a liveShareManageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &a))
	require.True(t, liveturn.CurrentStatus().Running)

	var wg sync.WaitGroup
	for range 16 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			LiveRegistry.Delete(a.Token)
			stopLiveTransportIfIdle()
		}()
		go func() {
			defer wg.Done()
			_, _ = LiveRegistry.Create(projPath("/proj/race-b"), "B")
			ensureLiveTransport()
		}()
	}
	wg.Wait()

	// Whichever order won, a room still exists, so the relay must be up and
	// able to sign a credential for it (the exact failure was a Running=false
	// relay with a room present, leaving every later Turn nil).
	room, err := LiveRegistry.Create(projPath("/proj/race-final"), "final")
	require.NoError(t, err)
	ensureLiveTransport()
	assert.True(t, liveturn.CurrentStatus().Running, "relay must be running while rooms exist")
	assert.NotNil(t, turnInfoForRoom(room, "meet.example.com"), "rooms must receive relay credentials after the race")

	// Once everything is gone the relay closes again. 用同一个 projPath() 算
	// 键：它走 NormalizeProjectPath，Windows 上会把 "/proj/race-b" 变成
	// `C:\proj\race-b`，拿字面量去查就找不到房间，清理漏掉一个。
	for _, p := range []string{"/proj/race-b", "/proj/race-final"} {
		if r := LiveRegistry.FindByProject(projPath(p)); r != nil {
			LiveRegistry.Delete(r.Token())
		}
	}
	stopLiveTransportIfIdle()
	assert.False(t, liveturn.CurrentStatus().Running, "relay must stop once the last room is gone")
}
