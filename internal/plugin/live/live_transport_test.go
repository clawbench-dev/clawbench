package live

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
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

	msg, err := joinedViewerMessage(room, viewer)
	require.NoError(t, err)
	assert.Equal(t, liveshare.TransportTCP, msg.Transport)
	assert.Equal(t, liveshare.PriorityQuality, msg.Priority)
	require.NotNil(t, msg.Turn)
	assert.Equal(t, port, msg.Turn.Port)
	assert.Equal(t, "meet.example.com", msg.Turn.Host)
	assert.Contains(t, msg.Turn.Username, room.Token())
	assert.NotEmpty(t, msg.Turn.Credential)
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
