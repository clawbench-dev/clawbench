//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"clawbench/internal/deviceaccess"
)

type connectionScanRequest struct {
	DeviceID string `json:"device_id"`
	CIDR     string `json:"cidr"`
}

// ServeConnectionScan runs a LAN scan ON the specified device. The server never
// substitutes "some online client": it dispatches to that exact device's live
// connection and waits for its own answer. The device itself re-validates the
// CIDR against its own interfaces.
func ServeConnectionScan(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req connectionScanRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.DeviceID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidInput")
		return
	}
	devices, err := deviceaccess.ListDevices()
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	var target *deviceaccess.Device
	for i := range devices {
		if devices[i].ID == req.DeviceID {
			target = &devices[i]
			break
		}
	}
	if target == nil || target.Revoked {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFoundShort")
		return
	}
	hasCap := false
	for _, c := range target.Capabilities {
		if c == "lan_scan" {
			hasCap = true
			break
		}
	}
	if !hasCap {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ConnectionDeviceLacksCapability", map[string]any{"Capability": "lan_scan"})
		return
	}
	if !deviceaccess.DefaultBroker().IsOnline(req.DeviceID) {
		// Same wording as /test and /stream: the device is offline, not a
		// permission problem ("访问被拒绝" would read as "you may not").
		writeLocalizedErrorf(w, r, http.StatusConflict, "ConnectionDeviceDisconnected")
		return
	}

	// One scan at a time across the server (and one per device): a scan runs up
	// to 256 concurrent probes, so overlapping requests must be refused rather
	// than queued or stacked.
	release, gateErr := deviceaccess.DefaultScanGate().Acquire(req.DeviceID)
	if gateErr != nil {
		writeLocalizedErrorf(w, r, http.StatusConflict, "ConnectionScanBusy")
		return
	}
	defer release()

	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	actor := connectionActor(r)
	res, err := deviceaccess.DefaultBroker().Dispatch(ctx, req.DeviceID, deviceaccess.DeviceCommand{
		Type: "scan", CIDR: req.CIDR,
	}, 25*time.Second)
	if err != nil {
		msg := dispatchErrorMessage(r, err)
		recordConnectionEvent(deviceaccess.ConnectionEvent{
			DeviceID: req.DeviceID, Action: "scan", Actor: actor, OK: false, Detail: msg,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"device_id": req.DeviceID, "ok": false, "error": msg,
		})
		return
	}
	if !res.OK {
		msg := localizeScanError(r, res.Error)
		recordConnectionEvent(deviceaccess.ConnectionEvent{
			DeviceID: req.DeviceID, Action: "scan", Actor: actor, OK: false, Detail: msg,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"device_id": req.DeviceID, "ok": false, "error": msg,
		})
		return
	}
	result := res.Result
	if len(result) == 0 {
		result = json.RawMessage(`{}`)
	}
	recordConnectionEvent(deviceaccess.ConnectionEvent{
		DeviceID: req.DeviceID, Action: "scan", Actor: actor, OK: true, Detail: scanSummary(result),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"device_id": req.DeviceID, "ok": true, "result": result,
	})
}

// localizeScanError maps the device's error text to a localized message. The
// device reports errors in neutral English (lanscan's own errors are English
// by design); showing that raw to a Chinese user is what the locale table is
// for. An unknown message is passed through unchanged rather than hidden.
func localizeScanError(r *http.Request, msg string) string {
	lower := strings.ToLower(msg)
	// The localized text names the subnet where the raw message did, so the
	// user can see which one was refused.
	cidr := ""
	for _, field := range strings.Fields(msg) {
		if strings.Contains(field, "/") || strings.Count(field, ".") == 3 {
			cidr = strings.TrimRight(field, ":,")
			break
		}
	}
	switch {
	case strings.Contains(lower, "no scannable network interface"):
		return T(r, "LanScanNoInterface")
	case strings.Contains(lower, "interface subnets"):
		return T(r, "LanScanForeignSubnet", map[string]any{"CIDR": cidr})
	case strings.Contains(lower, "invalid subnet"):
		return T(r, "LanScanInvalidSubnet", map[string]any{"CIDR": cidr})
	case strings.Contains(lower, "only ipv4 subnets"):
		return T(r, "LanScanOnlyIPv4", map[string]any{"CIDR": cidr})
	}
	return msg
}

// scanSummary turns a scan result into a short audit detail ("subnet=…;
// devices=N"), without copying any host list into the audit log.
func scanSummary(result json.RawMessage) string {
	var parsed struct {
		Subnet  string            `json:"subnet"`
		Devices []json.RawMessage `json:"devices"`
	}
	if err := json.Unmarshal(result, &parsed); err != nil {
		return ""
	}
	return fmt.Sprintf("subnet=%s; devices=%d", parsed.Subnet, len(parsed.Devices))
}

type pairRequest struct {
	Code     string `json:"code"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	// Kind is the device class the redeeming client declares: "connector" (the
	// standalone Linux connector) or "native" (the desktop / Android / HarmonyOS
	// client registering itself as a device). Anything else is treated as a
	// connector, which is what the pairing page documents.
	Kind string `json:"kind"`
	// Capabilities lets a native client declare an extra capability it really
	// implements. Today the only grantable one is `serial` (an Android phone
	// with a USB-serial line — design §7). Everything else is granted by kind
	// below, and an unknown value is ignored rather than refused (a newer client
	// may ask for something this server does not know yet).
	Capabilities []string `json:"capabilities,omitempty"`
}

// ServeConnectionPair exchanges a short-lived single-use pairing code for a
// stable device identity and a one-time credential. It is public (no session
// cookie) because a freshly downloaded connector has none; the code is the
// credential, and it is consumed on first use.
// pairLimiter throttles /api/connections/pair per client IP. The endpoint is
// PUBLIC (the pairing code is the only credential), so without a limit an
// attacker could try codes as fast as the network allows. 10 attempts/minute
// with a burst of 5 is far above what a human pairing once ever needs.
var pairLimiter = newTokenBucket(10, 5)

// resetPairLimiterForTest gives each test a fresh bucket: the limiter is
// package-level, so several tests hitting /api/connections/pair in one run
// would otherwise drain the shared burst and get 429 on a legitimate call.
func resetPairLimiterForTest() {
	pairLimiter = newTokenBucket(10, 5)
}

func ServeConnectionPair(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	// Rate-limit before doing any work: the code is checked against an in-memory
	// map, and a rejected guess must cost the attacker a slot.
	if !pairLimiter.allow(clientIP(r), "connections-pair") {
		writeLocalizedErrorf(w, r, http.StatusTooManyRequests, "AccessDenied")
		return
	}
	var req pairRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	networkID, err := deviceaccess.ConsumePairing(req.Code)
	if errors.Is(err, deviceaccess.ErrPairingInvalid) || errors.Is(err, deviceaccess.ErrInvalid) {
		writeLocalizedErrorf(w, r, http.StatusUnauthorized, "AccessDenied")
		return
	}
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	kind := "connector"
	if req.Kind == "native" {
		kind = "native"
	}
	name := req.Name
	if name == "" {
		if kind == "native" {
			name = T(r, "ConnectionDefaultDeviceName")
		} else {
			name = T(r, "ConnectionDefaultConnectorName")
		}
	}
	// tcp_stream and serial are granted to connectors only: they are the device
	// type that implements stream frames (and, for serial, the UART reader).
	// A native client keeps probe+scan until its channel learns the stream
	// handshake (advertising a capability the device cannot serve would turn
	// every stream into a dial timeout).
	caps := []string{"tcp_probe", "lan_scan"}
	if kind == "connector" {
		caps = append(caps, "tcp_stream", "serial")
	}
	// A native client may declare the capabilities it really implements:
	// `serial` (Android's USB-serial reader) and `tcp_stream` (the desktop
	// device channel, which now carries stream frames). Only these two are
	// grantable this way — a capability the device cannot serve would turn
	// every stream into a dial timeout.
	if kind == "native" {
		for _, c := range req.Capabilities {
			switch c {
			case "serial", "tcp_stream":
				caps = append(caps, c)
			}
		}
	}
	device, credential, err := deviceaccess.RegisterDeviceCredential(networkID, name, kind, req.Platform, caps)
	if errors.Is(err, deviceaccess.ErrNotFound) || errors.Is(err, deviceaccess.ErrInvalid) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidInput")
		return
	}
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	recordConnectionEvent(deviceaccess.ConnectionEvent{
		DeviceID: device.ID, Action: "pair", Actor: "device", OK: true, Detail: "kind=" + kind,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"device": device, "credential": credential, "network_id": networkID,
	})
}

type pairingCodeRequest struct {
	NetworkID string `json:"network_id"`
}

// ServeConnectionPairingCode issues one short-lived single-use pairing code for
// a network. Authenticated: only a logged-in user may add a connector.
func ServeConnectionPairingCode(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req pairingCodeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	code, expires, err := deviceaccess.CreatePairing(req.NetworkID)
	if errors.Is(err, deviceaccess.ErrInvalid) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidInput")
		return
	}
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"code": code, "expires_at": expires.UTC().Format(time.RFC3339),
	})
}
