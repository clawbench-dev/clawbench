package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clawbench/internal/dbschema"
	"clawbench/internal/deviceaccess"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConnectorReleaseAndDownloadReflectRealAssetOnly(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	defer func() { model.DataDir = origDataDir }()

	// No asset on disk yet: the manifest must be empty and the download 404.
	rec := callHandler(ServeConnectorRelease, newRequest(t, http.MethodGet, "/api/connections/connector/release", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var manifest struct {
		Assets []map[string]any `json:"assets"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &manifest))
	assert.Empty(t, manifest.Assets)

	missing := callHandler(ServeConnectorDownload, newRequest(t, http.MethodGet, "/api/connections/connector/download?platform=linux-amd64", nil))
	assert.Equal(t, http.StatusNotFound, missing.Code)

	// Place the asset: manifest reports it with a real SHA256, download serves it.
	dir := filepath.Join(model.DataDir, "connector")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "clawbench-connector-linux-amd64"), []byte("connector-binary"), 0o755))

	rec = callHandler(ServeConnectorRelease, newRequest(t, http.MethodGet, "/api/connections/connector/release", nil))
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &manifest))
	require.Len(t, manifest.Assets, 1)
	assert.Equal(t, "linux-amd64", manifest.Assets[0]["platform"])
	assert.Equal(t, float64(len("connector-binary")), manifest.Assets[0]["size"])
	assert.Len(t, manifest.Assets[0]["sha256"], 64)

	dl := callHandler(ServeConnectorDownload, newRequest(t, http.MethodGet, "/api/connections/connector/download?platform=linux-amd64", nil))
	require.Equal(t, http.StatusOK, dl.Code)
	assert.Equal(t, "connector-binary", dl.Body.String())
	assert.Contains(t, dl.Header().Get("Content-Disposition"), "attachment")

	other := callHandler(ServeConnectorDownload, newRequest(t, http.MethodGet, "/api/connections/connector/download?platform=windows-amd64", nil))
	assert.Equal(t, http.StatusNotFound, other.Code)
}

func TestConnectorDownloadPageIsPlainHTML(t *testing.T) {
	req := newRequest(t, http.MethodGet, "/connector/", nil)
	req.Header.Set("X-Locale", "zh")
	rec := callHandler(ServeConnectorDownloadPage, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/html")
	body := rec.Body.String()
	assert.Contains(t, body, "连接器")
	assert.Contains(t, body, "/api/connections/connector/release")

	// The same page in English: the locale must switch the copy, not just the
	// Chinese strings leak through to an English reader.
	enReq := newRequest(t, http.MethodGet, "/connector/", nil)
	enReq.Header.Set("X-Locale", "en")
	enRec := callHandler(ServeConnectorDownloadPage, enReq)
	require.Equal(t, http.StatusOK, enRec.Code)
	enBody := enRec.Body.String()
	assert.Contains(t, enBody, "Connector")
	assert.NotContains(t, enBody, "连接器")
}

func TestConnectionPairConsumesCodeAndRejectsReuse(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	resetPairLimiterForTest()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	code, _, err := deviceaccess.CreatePairing(network.ID)
	require.NoError(t, err)

	first := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": code, "name": "office-pc", "platform": "linux-amd64",
	}))
	require.Equal(t, http.StatusCreated, first.Code, first.Body.String())
	var out struct {
		Device struct {
			ID string `json:"id"`
		} `json:"device"`
		Credential string `json:"credential"`
	}
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &out))
	assert.NotEmpty(t, out.Device.ID)
	assert.Len(t, out.Credential, 64)

	// The credential authenticates the device, and the code cannot be reused.
	dev, err := deviceaccess.AuthenticateDevice(out.Credential)
	require.NoError(t, err)
	assert.Equal(t, out.Device.ID, dev.ID)
	assert.Equal(t, "connector", dev.Kind)
	second := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{"code": code}))
	assert.Equal(t, http.StatusUnauthorized, second.Code)
	bad := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{"code": "AAAA-BBBB"}))
	assert.Equal(t, http.StatusUnauthorized, bad.Code)
}

// TestConnectionPairKeepsDeclaredKind: a desktop/phone client redeems a code
// with kind=native and must be recorded as a client device, not a connector.
func TestConnectionPairKeepsDeclaredKind(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	resetPairLimiterForTest()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)

	codeNative, _, err := deviceaccess.CreatePairing(network.ID)
	require.NoError(t, err)
	nativeResp := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": codeNative, "name": "办公室电脑", "platform": "electron-linux-x64", "kind": "native",
	}))
	require.Equal(t, http.StatusCreated, nativeResp.Code, nativeResp.Body.String())
	var nativeOut struct {
		Device deviceaccess.Device `json:"device"`
	}
	require.NoError(t, json.Unmarshal(nativeResp.Body.Bytes(), &nativeOut))
	assert.Equal(t, "native", nativeOut.Device.Kind)
	assert.Equal(t, "办公室电脑", nativeOut.Device.Name)

	// No kind (the standalone connector) stays "connector".
	codeConn, _, err := deviceaccess.CreatePairing(network.ID)
	require.NoError(t, err)
	connResp := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": codeConn, "platform": "linux-amd64",
	}))
	require.Equal(t, http.StatusCreated, connResp.Code, connResp.Body.String())
	var connOut struct {
		Device deviceaccess.Device `json:"device"`
	}
	require.NoError(t, json.Unmarshal(connResp.Body.Bytes(), &connOut))
	assert.Equal(t, "connector", connOut.Device.Kind)

	// An unknown kind is not trusted: it falls back to connector.
	codeWeird, _, err := deviceaccess.CreatePairing(network.ID)
	require.NoError(t, err)
	weird := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": codeWeird, "kind": "root-shell",
	}))
	require.Equal(t, http.StatusCreated, weird.Code)
	require.NoError(t, json.Unmarshal(weird.Body.Bytes(), &nativeOut))
	assert.Equal(t, "connector", nativeOut.Device.Kind)
}

func TestConnectionScanRequiresExplicitOnlineDeviceAndNeverSubstitutes(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	withScan, credential, err := deviceaccess.RegisterDeviceCredential(network.ID, "Connector", "connector", "linux-amd64", []string{"lan_scan", "tcp_probe"})
	require.NoError(t, err)
	noScan, _, err := deviceaccess.RegisterDeviceCredential(network.ID, "Laptop", "native", "linux", []string{"tcp_probe"})
	require.NoError(t, err)

	// Offline device: refused, no substitution.
	offline := callHandler(ServeConnectionScan, newRequest(t, http.MethodPost, "/api/connections/scan", map[string]any{"device_id": withScan.ID}))
	assert.Equal(t, http.StatusConflict, offline.Code)

	// Capability gate: a device without lan_scan is refused.
	capReq := callHandler(ServeConnectionScan, newRequest(t, http.MethodPost, "/api/connections/scan", map[string]any{"device_id": noScan.ID}))
	assert.Equal(t, http.StatusBadRequest, capReq.Code)

	// Online device: the command is dispatched to that exact device and its
	// answer is returned (the test plays the device over its WS channel).
	conn := dialDeviceWS(t, credential)
	deadline := timeNowPlusSeconds(2)
	for !deviceaccess.DefaultBroker().IsOnline(withScan.ID) {
		if timeNowAfter(deadline) {
			t.Fatal("device session did not attach")
		}
		sleepMillis(5)
	}
	go answerOneScan(t, conn)

	res := callHandler(ServeConnectionScan, newRequest(t, http.MethodPost, "/api/connections/scan", map[string]any{"device_id": withScan.ID}))
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	assert.Contains(t, res.Body.String(), `"ok":true`)
	assert.Contains(t, res.Body.String(), "192.168.1.10")
	assert.True(t, strings.Contains(res.Body.String(), withScan.ID))
	waitDeviceGone(t, withScan.ID, conn)
}

// TestConnectionScanRefusesWhileOneIsRunning pins the global/per-device scan
// gate: a second scan request while one is in flight gets 409 instead of
// stacking another 256-probe sweep.
func TestConnectionScanRefusesWhileOneIsRunning(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	dev, credential, err := deviceaccess.RegisterDeviceCredential(network.ID, "Connector", "connector", "linux-amd64", []string{"lan_scan"})
	require.NoError(t, err)
	conn := dialDeviceWS(t, credential)
	deadline := timeNowPlusSeconds(2)
	for !deviceaccess.DefaultBroker().IsOnline(dev.ID) {
		if timeNowAfter(deadline) {
			t.Fatal("device session did not attach")
		}
		sleepMillis(5)
	}

	// Hold the gate as if a scan were running, then ask for another one.
	release, gateErr := deviceaccess.DefaultScanGate().Acquire(dev.ID)
	require.NoError(t, gateErr)
	busy := callHandler(ServeConnectionScan, newRequest(t, http.MethodPost, "/api/connections/scan", map[string]any{"device_id": dev.ID}))
	assert.Equal(t, http.StatusConflict, busy.Code)
	release()

	// With the gate free the same request is dispatched to the device again.
	go answerOneScan(t, conn)
	ok := callHandler(ServeConnectionScan, newRequest(t, http.MethodPost, "/api/connections/scan", map[string]any{"device_id": dev.ID}))
	require.Equal(t, http.StatusOK, ok.Code, ok.Body.String())
	assert.Contains(t, ok.Body.String(), `"ok":true`)
	waitDeviceGone(t, dev.ID, conn)
}

// TestConnectorReleaseListsEveryPlatformThatHasAFile: the manifest is table
// driven — each platform in connectorPlatforms that has a real file appears,
// and one without stays out (never a fake link). A platform name not in the
// table is 404 regardless of what is on disk.
func TestConnectorReleaseListsEveryPlatformThatHasAFile(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	defer func() { model.DataDir = origDataDir }()

	dir := filepath.Join(model.DataDir, "connector")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	// Drop two of the known platforms; the other three stay absent.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "clawbench-connector-linux-amd64"), []byte("linux-bin"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "clawbench-connector-darwin-arm64"), []byte("darwin-bin"), 0o755))

	rec := callHandler(ServeConnectorRelease, newRequest(t, http.MethodGet, "/api/connections/connector/release", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var manifest struct {
		Assets []struct {
			Platform string `json:"platform"`
			Filename string `json:"filename"`
		} `json:"assets"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &manifest))
	require.Len(t, manifest.Assets, 2)
	platforms := []string{manifest.Assets[0].Platform, manifest.Assets[1].Platform}
	assert.ElementsMatch(t, []string{"linux-amd64", "darwin-arm64"}, platforms)

	// Download by each listed platform works and names its own filename.
	darwin := callHandler(ServeConnectorDownload, newRequest(t, http.MethodGet, "/api/connections/connector/download?platform=darwin-arm64", nil))
	require.Equal(t, http.StatusOK, darwin.Code)
	assert.Equal(t, "darwin-bin", darwin.Body.String())
	assert.Contains(t, darwin.Header().Get("Content-Disposition"), "clawbench-connector-darwin-arm64")

	// A platform absent on disk is still 404 (no fake link), and an unknown
	// platform name is 404 too.
	assert.Equal(t, http.StatusNotFound, callHandler(ServeConnectorDownload, newRequest(t, http.MethodGet, "/api/connections/connector/download?platform=windows-amd64", nil)).Code)
	assert.Equal(t, http.StatusNotFound, callHandler(ServeConnectorDownload, newRequest(t, http.MethodGet, "/api/connections/connector/download?platform=../../etc/passwd", nil)).Code)
}

// TestConnectionPairGrantsStreamOnlyToConnectors: the pairing endpoint hands
// tcp_stream to a connector (the device type that implements stream frames)
// and not to a native client, whose channel does not handle stream_open yet.
func TestConnectionPairGrantsStreamOnlyToConnectors(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	resetPairLimiterForTest()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)

	connCode, _, err := deviceaccess.CreatePairing(network.ID)
	require.NoError(t, err)
	connResp := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": connCode, "name": "office-gateway",
	}))
	require.Equal(t, http.StatusCreated, connResp.Code, connResp.Body.String())
	var connOut struct {
		Device deviceaccess.Device `json:"device"`
	}
	require.NoError(t, json.Unmarshal(connResp.Body.Bytes(), &connOut))
	assert.True(t, connOut.Device.HasCapability("tcp_stream"), "a connector must be able to serve streams")
	assert.True(t, connOut.Device.HasCapability("tcp_probe"))

	nativeCode, _, err := deviceaccess.CreatePairing(network.ID)
	require.NoError(t, err)
	nativeResp := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": nativeCode, "name": "laptop", "kind": "native",
	}))
	require.Equal(t, http.StatusCreated, nativeResp.Code, nativeResp.Body.String())
	var nativeOut struct {
		Device deviceaccess.Device `json:"device"`
	}
	require.NoError(t, json.Unmarshal(nativeResp.Body.Bytes(), &nativeOut))
	assert.False(t, nativeOut.Device.HasCapability("tcp_stream"), "a native client has no stream frames yet")
	assert.True(t, nativeOut.Device.HasCapability("lan_scan"))
}

// TestConnectionScanLocalizesDeviceError: the device reports scan errors in
// neutral English (lanscan's own error text); the endpoint must not show that
// raw to a Chinese user — it maps the known ones to the locale table.
func TestConnectionScanLocalizesDeviceError(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	network, err := deviceaccess.CreateNetwork("Office")
	require.NoError(t, err)
	dev, credential, err := deviceaccess.RegisterDeviceCredential(network.ID, "Connector", "connector", "linux-amd64", []string{"lan_scan"})
	require.NoError(t, err)
	conn := dialDeviceWS(t, credential)
	deadline := timeNowPlusSeconds(2)
	for !deviceaccess.DefaultBroker().IsOnline(dev.ID) {
		if timeNowAfter(deadline) {
			t.Fatal("device session did not attach")
		}
		sleepMillis(5)
	}
	// Answer the scan with a foreign-subnet error (the connector's own wording).
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, data, rErr := conn.Read(ctx)
		if rErr != nil {
			return
		}
		var cmd struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(data, &cmd) != nil || cmd.ID == "" {
			return
		}
		reply, _ := json.Marshal(map[string]any{
			"id": cmd.ID, "ok": false,
			"error": "subnet 10.9.9.0/24 is not one of this machine's interface subnets",
		})
		_ = conn.Write(ctx, websocket.MessageText, reply)
	}()
	res := callHandler(ServeConnectionScan, newRequest(t, http.MethodPost, "/api/connections/scan", map[string]any{"device_id": dev.ID}))
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	assert.NotContains(t, res.Body.String(), "is not one of this machine", "the raw English error must be localized")
	waitDeviceGone(t, dev.ID, conn)
}
