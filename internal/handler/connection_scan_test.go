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
	"clawbench/internal/version"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConnectionPairConsumesCodeAndRejectsReuse(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	resetPairLimiterForTest()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	code, _, err := deviceaccess.CreatePairing()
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

func TestConnectionScanRequiresExplicitOnlineDeviceAndNeverSubstitutes(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	withScan, credential, err := deviceaccess.RegisterDeviceCredential("", "Connector", "connector", "linux-amd64", []string{"lan_scan", "tcp_probe"})
	require.NoError(t, err)
	noScan, _, err := deviceaccess.RegisterDeviceCredential("", "Laptop", "native", "linux", []string{"tcp_probe"})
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
	dev, credential, err := deviceaccess.RegisterDeviceCredential("", "Connector", "connector", "linux-amd64", []string{"lan_scan"})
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

// TestConnectionScanLocalizesDeviceError: the device reports scan errors in
// neutral English (lanscan's own error text); the endpoint must not show that
// raw to a Chinese user — it maps the known ones to the locale table.
func TestConnectionScanLocalizesDeviceError(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	dev, credential, err := deviceaccess.RegisterDeviceCredential("", "Connector", "connector", "linux-amd64", []string{"lan_scan"})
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

func TestConnectorReleaseAndDownloadReflectRealAssetOnly(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	defer func() { model.DataDir = origDataDir }()

	// No asset on disk yet: the manifest must be empty and the download 404.
	rec := callHandler(ServeConnectorRelease, newRequest(t, http.MethodGet, "/api/connections/bridge/release", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var manifest struct {
		Assets []map[string]any `json:"assets"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &manifest))
	assert.Empty(t, manifest.Assets)

	missing := callHandler(ServeConnectorDownload, newRequest(t, http.MethodGet, "/api/connections/bridge/download?platform=linux-amd64", nil))
	assert.Equal(t, http.StatusNotFound, missing.Code)

	// Place the asset: manifest reports it with a real SHA256, download serves it.
	dir := filepath.Join(model.DataDir, "bridge")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "clawbench-bridge-linux-amd64"), []byte("bridge-binary"), 0o755))

	rec = callHandler(ServeConnectorRelease, newRequest(t, http.MethodGet, "/api/connections/bridge/release", nil))
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &manifest))
	require.Len(t, manifest.Assets, 1)
	assert.Equal(t, "linux-amd64", manifest.Assets[0]["platform"])
	assert.Equal(t, "clawbench-bridge", manifest.Assets[0]["filename"])
	assert.Equal(t, float64(len("bridge-binary")), manifest.Assets[0]["size"])
	assert.Len(t, manifest.Assets[0]["sha256"], 64)

	dl := callHandler(ServeConnectorDownload, newRequest(t, http.MethodGet, "/api/connections/bridge/download?platform=linux-amd64", nil))
	require.Equal(t, http.StatusOK, dl.Code)
	assert.Equal(t, "bridge-binary", dl.Body.String())
	assert.Contains(t, dl.Header().Get("Content-Disposition"), `filename="clawbench-bridge"`)

	other := callHandler(ServeConnectorDownload, newRequest(t, http.MethodGet, "/api/connections/bridge/download?platform=windows-amd64", nil))
	assert.Equal(t, http.StatusNotFound, other.Code)
}

func TestConnectorDownloadPageIsPlainHTML(t *testing.T) {
	req := newRequest(t, http.MethodGet, "/bridge/", nil)
	req.Header.Set("X-Locale", "zh")
	rec := callHandler(ServeConnectorDownloadPage, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/html")
	body := rec.Body.String()
	assert.Contains(t, body, "桥接器")
	assert.Contains(t, body, "/api/connections/bridge/release")
	assert.Contains(t, body, "/api/connections/bridge/download")
	assert.NotContains(t, body, "/api/connections/connector/")
	// Dark landing-page look (the old light page used #f3f6fa) with the same
	// design tokens; the two command blocks carry copy buttons and the ids for
	// the three download groups.
	assert.Contains(t, body, "--bg:#0a0806")
	assert.Contains(t, body, "--accent:#fe8019")
	assert.NotContains(t, body, "#f3f6fa")
	assert.Contains(t, body, `data-copy-btn`)
	assert.Contains(t, body, "i-win")
	assert.Contains(t, body, "i-mac")
	assert.Contains(t, body, "i-linux")
	// The platform icons are filled with the accent color; without an explicit
	// fill they default to black and vanish against the dark card background.
	assert.Contains(t, body, `.dl-icon{flex:none;width:18px;height:18px;color:var(--accent);fill:currentColor}`)
	assert.Contains(t, body, "svg.setAttribute('fill', 'currentColor')")
	// The GitHub fallback manifest carries several candidate URLs (`urls`); the
	// page must try them in order instead of hard-wiring the first one, or a
	// dead mirror is a dead link.
	assert.Contains(t, body, "a.urls")
	assert.Contains(t, body, "downloadUrls(a)")
	assert.Contains(t, body, "followDownload")

	// The same page in English: the locale must switch the copy, not just the
	// Chinese strings leak through to an English reader.
	enReq := newRequest(t, http.MethodGet, "/bridge/", nil)
	enReq.Header.Set("X-Locale", "en")
	enRec := callHandler(ServeConnectorDownloadPage, enReq)
	require.Equal(t, http.StatusOK, enRec.Code)
	enBody := enRec.Body.String()
	assert.Contains(t, enBody, "Bridge")
	assert.NotContains(t, enBody, "桥接器")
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

	dir := filepath.Join(model.DataDir, "bridge")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	// Drop two of the known platforms; the other three stay absent.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "clawbench-bridge-linux-amd64"), []byte("linux-bin"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "clawbench-bridge-darwin-arm64"), []byte("darwin-bin"), 0o755))

	rec := callHandler(ServeConnectorRelease, newRequest(t, http.MethodGet, "/api/connections/bridge/release", nil))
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
	darwin := callHandler(ServeConnectorDownload, newRequest(t, http.MethodGet, "/api/connections/bridge/download?platform=darwin-arm64", nil))
	require.Equal(t, http.StatusOK, darwin.Code)
	assert.Equal(t, "darwin-bin", darwin.Body.String())
	assert.Contains(t, darwin.Header().Get("Content-Disposition"), `filename="clawbench-bridge"`)

	// A platform absent on disk is still 404 (no fake link), and an unknown
	// platform name is 404 too.
	assert.Equal(t, http.StatusNotFound, callHandler(ServeConnectorDownload, newRequest(t, http.MethodGet, "/api/connections/bridge/download?platform=windows-amd64", nil)).Code)
	assert.Equal(t, http.StatusNotFound, callHandler(ServeConnectorDownload, newRequest(t, http.MethodGet, "/api/connections/bridge/download?platform=../../etc/passwd", nil)).Code)
}

// TestConnectorDownloadFilenameIsSameAcrossPlatforms: every platform downloads
// under the same name the pairing command uses (./clawbench-bridge); only
// Windows gets the .exe suffix so the file can be run directly.
func TestConnectorDownloadFilenameIsSameAcrossPlatforms(t *testing.T) {
	for _, p := range []string{"linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64"} {
		assert.Equal(t, "clawbench-bridge", connectorDownloadFilename(p), p)
	}
	assert.Equal(t, "clawbench-bridge.exe", connectorDownloadFilename("windows-amd64"))
}

// TestConnectorReleaseFallsBackToGitHubMirrorWhenNoLocalFile: a platform with
// no local build points at the published release asset (through the GitHub
// mirror candidates) instead of disappearing, while a local build keeps its
// local download URL. A dev build matches no release tag, so it still lists
// only what is present locally.
func TestConnectorReleaseFallsBackToGitHubMirrorWhenNoLocalFile(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	defer func() { model.DataDir = origDataDir }()
	prevVersion := version.Version
	t.Cleanup(func() { version.Version = prevVersion })

	// Dev build: no tag → no remote fallback, no local files → empty.
	version.Version = ""
	rec := callHandler(ServeConnectorRelease, newRequest(t, http.MethodGet, "/api/connections/bridge/release", nil))
	var empty struct {
		Assets []map[string]any `json:"assets"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &empty))
	assert.Empty(t, empty.Assets)

	// Release build with one local platform: that one is local, the other four
	// fall back to the GitHub release URLs for the same tag.
	version.Version = "v9.9.9"
	dir := filepath.Join(model.DataDir, "bridge")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "clawbench-bridge-linux-amd64"), []byte("linux-bin"), 0o755))

	rec = callHandler(ServeConnectorRelease, newRequest(t, http.MethodGet, "/api/connections/bridge/release", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var manifest struct {
		Assets []struct {
			Platform string   `json:"platform"`
			Filename string   `json:"filename"`
			Source   string   `json:"source"`
			URL      string   `json:"url"`
			URLs     []string `json:"urls"`
		} `json:"assets"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &manifest))
	require.Len(t, manifest.Assets, len(connectorPlatforms))
	byPlatform := map[string]int{}
	for i, a := range manifest.Assets {
		byPlatform[a.Platform] = i
		assert.NotEmpty(t, a.URL, a.Platform)
		if a.Source == "github" {
			assert.NotEmpty(t, a.URLs, a.Platform)
		}
	}
	local := manifest.Assets[byPlatform["linux-amd64"]]
	assert.Equal(t, "local", local.Source)
	assert.Equal(t, "/api/connections/bridge/download?platform=linux-amd64", local.URL)

	win := manifest.Assets[byPlatform["windows-amd64"]]
	assert.Equal(t, "github", win.Source)
	assert.Equal(t, "clawbench-bridge-windows-amd64-v9.9.9.exe", win.Filename)
	// Every candidate carries the published asset path; the mirror prefix may
	// or may not be in front of it depending on the machine's region.
	for _, u := range win.URLs {
		assert.Contains(t, u, "github.com/clawbench-dev/clawbench/releases/download/v9.9.9/clawbench-bridge-windows-amd64-v9.9.9.exe")
	}
	assert.Equal(t, win.URLs[0], win.URL)
}

// TestConnectionDeviceInterfacesRoundTrip: the interface-list command is
// dispatched to that exact device, its reported NICs come back as
// {interfaces:[...]}, and a device without lan_scan (or offline) is refused
// the same way a scan is (read-only, no scan gate involved).
func TestConnectionDeviceInterfacesRoundTrip(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	withCap, credential, err := deviceaccess.RegisterDeviceCredential("", "Connector", "connector", "linux-amd64", []string{"lan_scan"})
	require.NoError(t, err)
	noCap, _, err := deviceaccess.RegisterDeviceCredential("", "Laptop", "native", "linux", []string{"tcp_probe"})
	require.NoError(t, err)

	// Offline: refused with the disconnected conflict, no substitution.
	offline := callHandler(ServeConnectionDeviceInterfaces, newRequest(t, http.MethodPost, "/api/connections/devices/interfaces", map[string]any{"device_id": withCap.ID}))
	assert.Equal(t, http.StatusConflict, offline.Code)

	// Capability gate.
	capReq := callHandler(ServeConnectionDeviceInterfaces, newRequest(t, http.MethodPost, "/api/connections/devices/interfaces", map[string]any{"device_id": noCap.ID}))
	assert.Equal(t, http.StatusBadRequest, capReq.Code)

	conn := dialDeviceWS(t, credential)
	deadline := timeNowPlusSeconds(2)
	for !deviceaccess.DefaultBroker().IsOnline(withCap.ID) {
		if timeNowAfter(deadline) {
			t.Fatal("device session did not attach")
		}
		sleepMillis(5)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, data, rErr := conn.Read(ctx)
		if rErr != nil {
			return
		}
		var cmd struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		}
		if json.Unmarshal(data, &cmd) != nil || cmd.ID == "" {
			return
		}
		if cmd.Type != "list_interfaces" {
			t.Errorf("expected list_interfaces command, got %q", cmd.Type)
			return
		}
		reply, _ := json.Marshal(map[string]any{
			"id": cmd.ID, "ok": true,
			"result": []map[string]any{
				{"name": "eth0", "ip": "192.168.1.5", "cidr": "192.168.1.0/24", "default": true},
				{"name": "wg0", "ip": "10.8.0.2", "cidr": "10.8.0.0/24", "default": false},
			},
		})
		_ = conn.Write(ctx, websocket.MessageText, reply)
	}()

	res := callHandler(ServeConnectionDeviceInterfaces, newRequest(t, http.MethodPost, "/api/connections/devices/interfaces", map[string]any{"device_id": withCap.ID}))
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	assert.Contains(t, res.Body.String(), `"ok":true`)
	assert.Contains(t, res.Body.String(), "192.168.1.0/24")
	assert.Contains(t, res.Body.String(), "eth0")
	waitDeviceGone(t, withCap.ID, conn)
}

// TestConnectionDeviceListenPortsRoundTrip: the own-listening-ports command is
// dispatched to that exact device, its reported ports come back as {ports:[...]},
// and a device without port_scan (or offline) is refused.
func TestConnectionDeviceListenPortsRoundTrip(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	withCap, credential, err := deviceaccess.RegisterDeviceCredential("", "Desktop", "native", "linux-x64", []string{"port_scan"})
	require.NoError(t, err)
	noCap, _, err := deviceaccess.RegisterDeviceCredential("", "Phone", "native", "android-arm64", []string{"tcp_probe", "lan_scan"})
	require.NoError(t, err)

	// Offline: refused with the disconnected conflict, no substitution.
	offline := callHandler(ServeConnectionDeviceListenPorts, newRequest(t, http.MethodPost, "/api/connections/devices/listen-ports", map[string]any{"device_id": withCap.ID}))
	assert.Equal(t, http.StatusConflict, offline.Code)

	// Capability gate: a phone (no port_scan) is refused.
	capReq := callHandler(ServeConnectionDeviceListenPorts, newRequest(t, http.MethodPost, "/api/connections/devices/listen-ports", map[string]any{"device_id": noCap.ID}))
	assert.Equal(t, http.StatusBadRequest, capReq.Code)
	assert.Contains(t, capReq.Body.String(), "ConnectionDeviceLacksCapability")

	conn := dialDeviceWS(t, credential)
	deadline := timeNowPlusSeconds(2)
	for !deviceaccess.DefaultBroker().IsOnline(withCap.ID) {
		if timeNowAfter(deadline) {
			t.Fatal("device session did not attach")
		}
		sleepMillis(5)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, data, rErr := conn.Read(ctx)
		if rErr != nil {
			return
		}
		var cmd struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		}
		if json.Unmarshal(data, &cmd) != nil || cmd.ID == "" {
			return
		}
		if cmd.Type != "listen_ports" {
			t.Errorf("expected listen_ports command, got %q", cmd.Type)
			return
		}
		reply, _ := json.Marshal(map[string]any{
			"id": cmd.ID, "ok": true,
			"result": []map[string]any{
				{"port": 5173, "protocol": "http", "processName": "node"},
				{"port": 22, "protocol": "other", "processName": "sshd"},
			},
		})
		_ = conn.Write(ctx, websocket.MessageText, reply)
	}()

	res := callHandler(ServeConnectionDeviceListenPorts, newRequest(t, http.MethodPost, "/api/connections/devices/listen-ports", map[string]any{"device_id": withCap.ID}))
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	assert.Contains(t, res.Body.String(), `"ok":true`)
	assert.Contains(t, res.Body.String(), "5173")
	assert.Contains(t, res.Body.String(), "node")
	waitDeviceGone(t, withCap.ID, conn)
}

// TestConnectionPairGrantsPortScanToConnectorAndDeclaringNative: a standalone
// bridge (running on a real OS) gets port_scan by default; a native client only
// gets it when it declares it (the desktop does; Android/HarmonyOS cannot).
func TestConnectionPairGrantsPortScanToConnectorAndDeclaringNative(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	resetPairLimiterForTest()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)

	// Connectors are granted port_scan by default.
	connCode, _, err := deviceaccess.CreatePairing()
	require.NoError(t, err)
	connResp := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": connCode, "name": "office-gateway",
	}))
	require.Equal(t, http.StatusCreated, connResp.Code, connResp.Body.String())
	var connOut struct {
		Device deviceaccess.Device `json:"device"`
	}
	require.NoError(t, json.Unmarshal(connResp.Body.Bytes(), &connOut))
	assert.True(t, connOut.Device.HasCapability("port_scan"))

	// A native client without the declaration does not get it.
	noneCode, _, err := deviceaccess.CreatePairing()
	require.NoError(t, err)
	noneResp := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": noneCode, "name": "phone", "kind": "native",
	}))
	require.Equal(t, http.StatusCreated, noneResp.Code, noneResp.Body.String())
	var noneOut struct {
		Device deviceaccess.Device `json:"device"`
	}
	require.NoError(t, json.Unmarshal(noneResp.Body.Bytes(), &noneOut))
	assert.False(t, noneOut.Device.HasCapability("port_scan"))

	// A native client that declares it (desktop) gets it.
	declCode, _, err := deviceaccess.CreatePairing()
	require.NoError(t, err)
	declResp := callHandler(ServeConnectionPair, newRequest(t, http.MethodPost, "/api/connections/pair", map[string]any{
		"code": declCode, "name": "desktop", "kind": "native", "capabilities": []string{"port_scan", "bogus"},
	}))
	require.Equal(t, http.StatusCreated, declResp.Code, declResp.Body.String())
	var declOut struct {
		Device deviceaccess.Device `json:"device"`
	}
	require.NoError(t, json.Unmarshal(declResp.Body.Bytes(), &declOut))
	assert.True(t, declOut.Device.HasCapability("port_scan"))
	assert.False(t, declOut.Device.HasCapability("bogus"))
}
