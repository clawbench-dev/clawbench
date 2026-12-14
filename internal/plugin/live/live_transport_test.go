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

func TestServeLiveTransportStatus(t *testing.T) {
	t.Cleanup(liveturn.Stop)
	liveturn.Stop()

	w := httptest.NewRecorder()
	ServeLiveTransportStatus(w, httptest.NewRequest(http.MethodGet, "/api/live-share/transport", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var off liveturn.Status
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &off))
	assert.False(t, off.Enabled)
	assert.False(t, off.Running)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	require.True(t, liveturn.Start(liveturn.Config{Host: "127.0.0.1", Port: port}).Running)

	w2 := httptest.NewRecorder()
	ServeLiveTransportStatus(w2, httptest.NewRequest(http.MethodGet, "/api/live-share/transport", nil))
	require.Equal(t, http.StatusOK, w2.Code)
	var on liveturn.Status
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &on))
	assert.True(t, on.Enabled)
	assert.True(t, on.Running)
	assert.Equal(t, port, on.Port)

	w3 := httptest.NewRecorder()
	ServeLiveTransportStatus(w3, httptest.NewRequest(http.MethodPost, "/api/live-share/transport", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, w3.Code)
}
