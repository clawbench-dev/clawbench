package handler

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"clawbench/internal/cardreq"
	"clawbench/internal/confirm"
	"clawbench/internal/dbschema"
	"clawbench/internal/deviceaccess"
	lanscanbroker "clawbench/internal/lanscan/broker"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/portregistry"
	"clawbench/internal/store"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// attachScriptedDevice attaches a fake live session on the process broker that
// answers commands synchronously from script. Returning ok=false makes the
// broker treat delivery as failed (ErrDeviceOffline).
func attachScriptedDevice(t *testing.T, deviceID string, script func(cmd deviceaccess.DeviceCommand) (deviceaccess.DeviceResult, bool)) func() {
	t.Helper()
	var sess interface {
		Resolve(deviceaccess.DeviceResult) bool
	}
	send := func(cmd deviceaccess.DeviceCommand) bool {
		res, ok := script(cmd)
		if !ok {
			return false
		}
		if sess != nil {
			sess.Resolve(res)
		}
		return true
	}
	live := deviceaccess.DefaultBroker().AttachWithStreamSender(deviceID, 1, send, nil)
	sess = live
	detach := func() { deviceaccess.DefaultBroker().Detach(live) }
	t.Cleanup(detach)
	return detach
}

// TestConnectionDeviceInterfacesAndListenPortsEdgeBranches covers the
// validation, lookup, dispatch-failure and empty-result branches of the two
// read-only device command endpoints.
func TestConnectionDeviceInterfacesAndListenPortsEdgeBranches(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	withCaps, _, err := deviceaccess.RegisterDeviceCredential("", "Desktop", "connector", "linux-amd64", []string{"lan_scan", "port_scan"})
	require.NoError(t, err)
	noCaps, _, err := deviceaccess.RegisterDeviceCredential("", "Phone", "native", "android", []string{"tcp_probe"})
	require.NoError(t, err)

	handlers := []struct {
		name    string
		handler http.HandlerFunc
		path    string
		capOK   string
	}{
		{"interfaces", ServeConnectionDeviceInterfaces, "/api/connections/devices/interfaces", "lan_scan"},
		{"listen-ports", ServeConnectionDeviceListenPorts, "/api/connections/devices/listen-ports", "port_scan"},
	}

	for _, h := range handlers {
		t.Run(h.name, func(t *testing.T) {
			// Wrong method.
			w := callHandler(h.handler, newRequest(t, http.MethodGet, h.path, nil))
			assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

			// Malformed JSON body.
			badReq := httptest.NewRequest(http.MethodPost, h.path, strings.NewReader("{not json"))
			badReq.Header.Set("Content-Type", "application/json")
			w = callHandler(h.handler, badReq)
			assert.Equal(t, http.StatusBadRequest, w.Code)

			// Missing device id.
			w = callHandler(h.handler, newRequest(t, http.MethodPost, h.path, map[string]any{}))
			assert.Equal(t, http.StatusBadRequest, w.Code)

			// Unknown device.
			w = callHandler(h.handler, newRequest(t, http.MethodPost, h.path, map[string]any{"device_id": "ghost"}))
			assert.Equal(t, http.StatusNotFound, w.Code)

			// Device lacks the capability.
			w = callHandler(h.handler, newRequest(t, http.MethodPost, h.path, map[string]any{"device_id": noCaps.ID}))
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "ConnectionDeviceLacksCapability")

			// Delivery fails: the broker reports offline and the endpoint still
			// answers 200 with ok=false + a localized error.
			detach := attachScriptedDevice(t, withCaps.ID, func(deviceaccess.DeviceCommand) (deviceaccess.DeviceResult, bool) {
				return deviceaccess.DeviceResult{}, false
			})
			w = callHandler(h.handler, newRequest(t, http.MethodPost, h.path, map[string]any{"device_id": withCaps.ID}))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), `"ok":false`)
			assert.Contains(t, w.Body.String(), withCaps.ID)
			detach()

			// Device answers ok=false with its own error text.
			detach = attachScriptedDevice(t, withCaps.ID, func(cmd deviceaccess.DeviceCommand) (deviceaccess.DeviceResult, bool) {
				return deviceaccess.DeviceResult{ID: cmd.ID, OK: false, Error: "device says no"}, true
			})
			w = callHandler(h.handler, newRequest(t, http.MethodPost, h.path, map[string]any{"device_id": withCaps.ID}))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), `"ok":false`)
			assert.Contains(t, w.Body.String(), "device says no")
			detach()

			// Device answers ok=true with an empty result: the handler turns
			// the empty payload into an empty JSON array.
			detach = attachScriptedDevice(t, withCaps.ID, func(cmd deviceaccess.DeviceCommand) (deviceaccess.DeviceResult, bool) {
				return deviceaccess.DeviceResult{ID: cmd.ID, OK: true}, true
			})
			w = callHandler(h.handler, newRequest(t, http.MethodPost, h.path, map[string]any{"device_id": withCaps.ID}))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), `"ok":true`)
			key := "interfaces"
			if h.capOK == "port_scan" {
				key = "ports"
			}
			assert.Contains(t, w.Body.String(), `"`+key+`":[]`)
			detach()
		})
	}

	// A failing device list surfaces as 500 (drop the table last so the
	// subtests above still have a working store).
	_, err = store.WriteExec("DROP TABLE connection_devices")
	require.NoError(t, err)
	for _, h := range handlers {
		w := callHandler(h.handler, newRequest(t, http.MethodPost, h.path, map[string]any{"device_id": withCaps.ID}))
		assert.Equal(t, http.StatusInternalServerError, w.Code, h.name)
	}
}

// TestCapabilityLabelCoversAllCapabilities exercises every mapped capability
// bit plus the unknown-value passthrough.
func TestCapabilityLabelCoversAllCapabilities(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	for _, capName := range []string{"tcp_probe", "lan_scan", "port_scan", "tcp_stream", "tcp_listen", "serial"} {
		got := capabilityLabel(req, capName)
		assert.NotEmpty(t, got)
		assert.NotEqual(t, capName, got, "known capability %q must be translated", capName)
	}
	assert.Equal(t, "future_capability", capabilityLabel(req, "future_capability"))
}

// TestHandleDeviceInboundOpenBranches covers every guard and error path of the
// device-initiated stream_open handler, including the success handoff to the
// registry (which then dials the mapped target in its own goroutine).
func TestHandleDeviceInboundOpenBranches(t *testing.T) {
	t.Run("invalid frames are ignored", func(t *testing.T) {
		var wrote []any
		write := func(v any) bool { wrote = append(wrote, v); return true }
		handleDeviceInboundOpen("dev", deviceWSStreamFrame{StreamID: "", Port: 22}, write)
		handleDeviceInboundOpen("dev", deviceWSStreamFrame{StreamID: "s1", Port: 0}, write)
		assert.Empty(t, wrote)
	})

	t.Run("nil registry answers with an error frame", func(t *testing.T) {
		orig := portregistry.ProxyService
		portregistry.ProxyService = nil
		defer func() { portregistry.ProxyService = orig }()

		var frames []deviceWSStreamFrame
		write := func(v any) bool {
			f, ok := v.(deviceWSStreamFrame)
			require.True(t, ok)
			frames = append(frames, f)
			return true
		}
		handleDeviceInboundOpen("dev", deviceWSStreamFrame{StreamID: "s1", Port: 22}, write)
		require.Len(t, frames, 1)
		assert.Equal(t, "stream_ready", frames[0].Type)
		assert.False(t, frames[0].OK)
		assert.Contains(t, frames[0].Error, "port registry unavailable")
	})

	t.Run("unknown mapping answers with the registry reason", func(t *testing.T) {
		teardown := setupProxyTest(t)
		defer teardown()

		var frames []deviceWSStreamFrame
		write := func(v any) bool {
			frames = append(frames, v.(deviceWSStreamFrame))
			return true
		}
		handleDeviceInboundOpen("dev", deviceWSStreamFrame{StreamID: "s2", Port: 12345}, write)
		require.Len(t, frames, 1)
		assert.Equal(t, "stream_ready", frames[0].Type)
		assert.False(t, frames[0].OK)
		assert.NotEmpty(t, frames[0].Error)
	})

	t.Run("known forward mapping is handed to the stream pump", func(t *testing.T) {
		teardown := setupProxyTest(t)
		defer teardown()
		restoreDevice := portregistry.SetDeviceLookupForTest(func(id string) (deviceaccess.Device, error) {
			return deviceaccess.Device{
				ID: id, Kind: "connector",
				Capabilities: []string{"tcp_listen", "tcp_stream", "tcp_probe"},
			}, nil
		})
		defer restoreDevice()

		// A broker session with a stream sender that accepts frames; command
		// delivery fails immediately so the async "listen" dispatch does not
		// block the test.
		live := deviceaccess.DefaultBroker().AttachWithStreamSender("dev-inbound", 1,
			func(deviceaccess.DeviceCommand) bool { return false },
			func(deviceaccess.StreamFrame) bool { return true },
		)
		defer deviceaccess.DefaultBroker().Detach(live)

		// A real target that holds the connection open so the stream stays
		// registered while we assert on it.
		target, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = target.Close() })
		go func() {
			for {
				c, aerr := target.Accept()
				if aerr != nil {
					return
				}
				go func(c net.Conn) {
					_, _ = io.Copy(io.Discard, c)
					_ = c.Close()
				}(c)
			}
		}()
		targetPort := target.Addr().(*net.TCPAddr).Port

		listenPort := freeTCPPort(t)
		_, err = portregistry.ProxyService.RegisterMapping(portregistry.MappingInput{
			Port:       targetPort,
			Host:       "127.0.0.1",
			Name:       "fwd",
			Protocol:   model.ProtoTCP,
			Direction:  model.DirectionForward,
			TargetKind: model.TargetKindBridge,
			DeviceID:   "dev-inbound",
			LocalPort:  listenPort,
		})
		require.NoError(t, err)

		var frames []deviceWSStreamFrame
		write := func(v any) bool {
			frames = append(frames, v.(deviceWSStreamFrame))
			return true
		}
		handleDeviceInboundOpen("dev-inbound", deviceWSStreamFrame{StreamID: "s-ok", Port: listenPort}, write)
		// The registry itself sent stream_ready(ok) on the device channel; the
		// handler wrote nothing (no failure frame).
		assert.Empty(t, frames)
		assert.Equal(t, 1, deviceaccess.DefaultBroker().ActiveStreams())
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

// TestServeProxyDetectServicesEdgeBranches covers method, missing-registry and
// malformed-body paths of ServeProxyDetectServices.
func TestServeProxyDetectServicesEdgeBranches(t *testing.T) {
	teardown := setupProxyTest(t)
	defer teardown()

	w := callHandler(ServeProxyDetectServices, newRequest(t, http.MethodGet, "/api/proxy/detect-services", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	bad := httptest.NewRequest(http.MethodPost, "/api/proxy/detect-services", strings.NewReader("{bad"))
	bad.Header.Set("Content-Type", "application/json")
	w = callHandler(ServeProxyDetectServices, bad)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	orig := portregistry.ProxyService
	portregistry.ProxyService = nil
	defer func() { portregistry.ProxyService = orig }()
	w = callHandler(ServeProxyDetectServices, newRequest(t, http.MethodPost, "/api/proxy/detect-services", map[string]any{}))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// TestRegisterPortMapsBridgeErrors pins the mapping-refusal wording: a bridge
// device that cannot serve the mapping gets the capability refusal (400 with
// the missing capability's label), an unknown device gets 404.
func TestRegisterPortMapsBridgeErrors(t *testing.T) {
	teardown := setupProxyTest(t)
	defer teardown()

	// No device DB in this fixture → the default lookup reports not-found.
	w := callHandler(ServeProxyPortAction, newRequest(t, http.MethodPost, "/api/proxy/ports", map[string]any{
		"port": 22, "host": "10.0.0.9", "name": "ssh", "protocol": "tcp",
		"direction": "reverse", "targetKind": "bridge", "deviceId": "ghost",
	}))
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "ConnectionDeviceNotFound")

	// Known device that lacks the required capability.
	restore := portregistry.SetDeviceLookupForTest(func(id string) (deviceaccess.Device, error) {
		return deviceaccess.Device{ID: id, Kind: "connector", Capabilities: []string{"tcp_probe"}}, nil
	})
	defer restore()
	w = callHandler(ServeProxyPortAction, newRequest(t, http.MethodPost, "/api/proxy/ports", map[string]any{
		"port": 22, "host": "10.0.0.9", "name": "ssh", "protocol": "tcp",
		"direction": "reverse", "targetKind": "bridge", "deviceId": "dev-1",
	}))
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "ConnectionDeviceLacksCapability")
}

// TestWriteLanScanErrorTimeoutAndShutdown pins the two remaining broker-error
// mappings (timeout / server shutting down) as 409 with their own message keys.
func TestWriteLanScanErrorTimeoutAndShutdown(t *testing.T) {
	cases := []struct {
		err    error
		msgKey string
	}{
		{lanscanbroker.ErrTimeout, "LanScanTimeout"},
		{lanscanbroker.ErrShuttingDown, "LanScanShuttingDown"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/proxy/lan-scan", http.NoBody)
		w := httptest.NewRecorder()
		writeLanScanError(w, req, tc.err)
		assert.Equal(t, http.StatusConflict, w.Code)
		assert.Contains(t, w.Body.String(), tc.msgKey)
	}
}

// TestConnectionDevicesRenameBadJSON covers the decode failure branch of the
// PUT rename handler.
func TestConnectionDevicesRenameBadJSON(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPut, "/api/connections/devices", strings.NewReader("{oops"))
	req.Header.Set("Content-Type", "application/json")
	w := callHandler(ServeConnectionDevices, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestConnectorHelpersEdgeCases covers the empty-argument guards of the release
// asset name/URL helpers.
func TestConnectorHelpersEdgeCases(t *testing.T) {
	assert.Equal(t, "", connectorReleaseAssetName("", "v1.2.3"))
	assert.Equal(t, "", connectorReleaseAssetName("clawbench-bridge-linux-amd64", ""))
	assert.Nil(t, connectorRemoteURLs("unknown-platform", "v1.2.3"))
	assert.Nil(t, connectorRemoteURLs("linux-amd64", ""))
}

// TestConnectionTestReverseBridgeMissingDeviceIs404: the reverse-bridge probe
// re-checks the device on every request; a deleted/revoked device is a 404.
func TestConnectionTestReverseBridgeMissingDeviceIs404(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	teardown := setupProxyTest(t)
	defer teardown()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	dev, _, err := deviceaccess.RegisterDeviceCredential("", "Connector", "connector", "linux-amd64", []string{"tcp_probe", "tcp_stream"})
	require.NoError(t, err)
	localPort := registerBridgeMapping(t, dev.ID, 22, model.ProtoTCP, "10.0.0.5", "SSH")

	// Revoke the device after the mapping exists.
	require.NoError(t, deviceaccess.RevokeDevice(dev.ID))

	rec := callHandler(ServeConnectionTest, newRequest(t, http.MethodPost, "/api/connections/test", map[string]any{
		"local_port": localPort,
	}))
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "ConnectionDeviceNotFound")
}

// TestSecretRequestUnattendedIsRefused: in an unattended session nobody can
// fill a credential card, so the request is refused 403 without opening one.
func TestSecretRequestUnattendedIsRefused(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()
	secretCardEnv(t, []string{"s1"}, []string{"s1"})
	confirm.SetSessionUnattendedLookup(func(id string) bool { return id == "s1" })
	t.Cleanup(func() { confirm.SetSessionUnattendedLookup(func(string) bool { return false }) })

	req := mcpRequest(t, http.MethodPost, "/api/secrets/tools/request", map[string]any{
		"name": "NEW_KEY", "description": "d", "reason": "r",
	})
	req.Header.Set(middleware.SessionIDHeader, "s1")
	w := callHandler(ServeSecretToolRequest, req)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	var body struct {
		Error string `json:"error"`
	}
	decodeRespJSON(t, w.Body, &body)
	assert.Contains(t, body.Error, "无人值守")
	assert.Zero(t, cardreq.Default().Count(), "unattended must not open a card")
}

// TestSecretToolInvalidArgumentsRejected: arguments that violate the tool's
// declared schema are refused before the tool runs.
func TestSecretToolInvalidArgumentsRejected(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()

	// secret_http requires "url"; send an object that omits it.
	req := mcpRequest(t, http.MethodPost, "/api/secrets/tools/http", map[string]any{"method": "GET"})
	w := callHandler(ServeSecretToolHTTP, req)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp secretToolResponse
	decodeRespJSON(t, w.Body, &resp)
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Text, "invalid arguments for secret_http")
}

// TestWorkflowRunSessionRewindRefused: a workflow run session cannot be
// rewound (its timeline aggregates node sessions) — 409 with the guard key.
func TestWorkflowRunSessionRewindRefused(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid := createWorkflowRunSession(t, env.ProjectDir)
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", map[string]any{
		"sessionId": sid, "beforeMessageId": 1,
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assertErrorMsgKey(t, w, "WorkflowRunNotAllowed")
}

// TestWorkflowRunSessionACPSyncRefused: ACP history sync is refused on a
// workflow run session because it would rewrite the aggregated timeline.
func TestWorkflowRunSessionACPSyncRefused(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid := createWorkflowRunSession(t, env.ProjectDir)
	req := newRequest(t, http.MethodPost, "/api/ai/session/acp-sync", map[string]any{
		"agentId": "claude", "sessionId": sid,
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeACPSyncSession, req)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assertErrorMsgKey(t, w, "WorkflowRunNotAllowed")
}

// TestWorkflowRunSessionQueueEnqueueRefused: a workflow run session does not
// accept queued chat messages.
func TestWorkflowRunSessionQueueEnqueueRefused(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid := createWorkflowRunSession(t, env.ProjectDir)
	req := newRequest(t, http.MethodPost, "/api/ai/queue?session_id="+sid, map[string]any{"message": "hello"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueHandler, req)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assertErrorMsgKey(t, w, "WorkflowRunNotAllowed")
}

// TestMoveWorkflowRunSessionWithRunningNodeRefused: moving a workflow run
// session is refused while one of its node sessions is still running, because
// the turn is registered under the hidden node session id.
func TestMoveWorkflowRunSessionWithRunningNodeRefused(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	target := moveTargetProject(t, env)
	sid := createWorkflowRunSession(t, env.ProjectDir)
	_, err := store.WriteExec(dbschema.WorkflowRunsDDL)
	require.NoError(t, err)
	_, err = store.WriteExec(dbschema.WorkflowRunNodesDDL)
	require.NoError(t, err)

	_, err = store.WriteExec(
		`INSERT INTO workflow_runs (id, workflow_id, snapshot_json, status, session_id) VALUES (?, ?, ?, ?, ?)`,
		"run-moving-1", "wf-1", "{}", "running", sid)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO workflow_run_nodes (id, run_id, node_id, status, session_id) VALUES (?, ?, ?, ?, ?)`,
		"node-exec-1", "run-moving-1", "n1", "running", "hidden-node-session-1")
	require.NoError(t, err)
	// The run's own id is not registered as running — only its hidden node
	// session is, which is exactly the case this guard exists for.
	stubSessionRunning(t, "hidden-node-session-1")

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id="+sid, map[string]any{
		"projectPath": target,
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAISessionUpdate, req)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assertErrorMsgKey(t, w, "SessionRunning")

	// The run session stayed in its original project.
	assert.Equal(t, store.NormalizeProjectPath(env.ProjectDir), store.NormalizeProjectPath(store.GetSessionProjectPath(sid)))
}

// TestDeviceWSStreamOpenFrameAnswersReady: a device sends a stream_open frame
// over its live channel (it accepted a connection on a forward bridge
// listener); the server answers stream_ready(ok) on the same channel and the
// stream is tracked. This also exercises the stream-frame writer (OK/Error
// fields) on the WS channel.
func TestDeviceWSStreamOpenFrameAnswersReady(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	teardownProxy := setupProxyTest(t)
	defer teardownProxy()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	device, credential, err := deviceaccess.RegisterDeviceCredential("", "Bridge", "connector", "linux-amd64", []string{"tcp_listen"})
	require.NoError(t, err)

	// Target the server dials once the stream is opened.
	target, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = target.Close() })
	go func() {
		for {
			c, aerr := target.Accept()
			if aerr != nil {
				return
			}
			go func(c net.Conn) {
				_, _ = io.Copy(io.Discard, c)
				_ = c.Close()
			}(c)
		}
	}()
	targetPort := target.Addr().(*net.TCPAddr).Port

	listenPort := freeTCPPort(t)
	_, err = portregistry.ProxyService.RegisterMapping(portregistry.MappingInput{
		Port: targetPort, Host: "127.0.0.1", Name: "fwd-ws",
		Protocol: model.ProtoTCP, Direction: model.DirectionForward,
		TargetKind: model.TargetKindBridge, DeviceID: device.ID, LocalPort: listenPort,
	})
	require.NoError(t, err)

	conn := dialDeviceWS(t, credential)
	deadline := time.Now().Add(2 * time.Second)
	for !deviceaccess.DefaultBroker().IsOnline(device.ID) {
		if time.Now().After(deadline) {
			t.Fatal("device session did not attach")
		}
		time.Sleep(5 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The device first receives the async "listen" command from registration;
	// then it announces it accepted a connection.
	_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"stream_open","stream_id":"ws-s1","port":`+strconv.Itoa(listenPort)+`}`))

	var ready struct {
		Type     string `json:"type"`
		StreamID string `json:"stream_id"`
		OK       bool   `json:"ok"`
		Error    string `json:"error"`
	}
	gotReady := false
	for i := 0; i < 5 && !gotReady; i++ {
		_, data, rErr := conn.Read(ctx)
		if rErr != nil {
			break
		}
		if json.Unmarshal(data, &ready) == nil && ready.Type == "stream_ready" {
			gotReady = true
		}
	}
	require.True(t, gotReady, "device must receive a stream_ready frame")
	assert.Equal(t, "ws-s1", ready.StreamID)
	assert.True(t, ready.OK, ready.Error)

	require.Eventually(t, func() bool {
		return deviceaccess.DefaultBroker().ActiveStreams() == 1
	}, 2*time.Second, 5*time.Millisecond)

	// Closing the channel tears the stream down.
	waitDeviceGone(t, device.ID, conn)
	require.Eventually(t, func() bool {
		return deviceaccess.DefaultBroker().ActiveStreams() == 0
	}, 2*time.Second, 5*time.Millisecond)
}
