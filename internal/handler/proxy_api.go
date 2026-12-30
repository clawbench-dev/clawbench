//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"clawbench/internal/lanscan"
	lanscanbroker "clawbench/internal/lanscan/broker"
	"clawbench/internal/model"
	"clawbench/internal/portregistry"
)

// ServeProxyPorts returns the list of registered forwarded ports with health status.
//
// Each entry's `detectedProtocol` carries the last probe result for its target
// (http / https / ssh; empty = serial, never probed, or unrecognized). What a
// TCP target speaks is not stored on the mapping and does not change how bytes
// are forwarded — it only drives the UI badge and whether "open" builds an
// http:// or https:// URL. Probe by calling ServeProxyDetectServices.
func ServeProxyPorts(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if !requireProxyRegistry(w, r) {
		return
	}
	ports := portregistry.ProxyService.ListPorts()
	writeJSON(w, http.StatusOK, map[string]any{"ports": ports})
}

// ServeProxyDetectServices probes the targets of the registered TCP mappings
// and reports what each speaks: `{services: {<localPort>: "http"|"https"|"ssh"|""}}`.
//
// The UI calls this when the mappings panel is opened (results are cached, so
// only never-probed targets are dialed) and again with `{force: true}` on the
// refresh button, which re-probes every target — a target that was down when
// the panel opened may have come up since.
func ServeProxyDetectServices(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	if !requireProxyRegistry(w, r) {
		return
	}
	var req struct {
		Force bool `json:"force"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	detected := portregistry.ProxyService.DetectProtocols(r.Context(), req.Force)
	services := make(map[string]string, len(detected))
	for localPort, kind := range detected {
		services[strconv.Itoa(localPort)] = kind
	}
	writeJSON(w, http.StatusOK, map[string]any{"services": services})
}

// requireProxyRegistry writes a 503 and reports false when no registry exists.
//
// The registry is created unconditionally at startup (see
// cmd/server/proxy_registry_gate.go) because it is shared by both transports,
// so nil is only reachable if creation itself failed. Every handler on this
// surface used to dereference service.ProxyService directly; each entry point
// keeps this guard so a failed startup answers with a refusal instead of a
// panic (the panic would be a 500 recovered by middleware, not a crash, but
// "port forwarding unavailable" is the honest answer).
func requireProxyRegistry(w http.ResponseWriter, r *http.Request) bool {
	if portregistry.ProxyService == nil {
		writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "PortForwardUnavailable")
		return false
	}
	return true
}

// ServeProxyPortAction handles GET (list), POST (register), PUT (update) and DELETE (unregister)
// for proxy ports. DELETE uses query parameter: /api/proxy/ports?port=5173
func ServeProxyPortAction(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		ServeProxyPorts(w, r)
	case http.MethodPost:
		registerPort(w, r)
	case http.MethodPut:
		updatePort(w, r)
	case http.MethodDelete:
		unregisterPortByQuery(w, r)
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func registerPort(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Port       int               `json:"port"`
		Host       string            `json:"host"`
		Name       string            `json:"name"`
		Protocol   string            `json:"protocol"`
		Direction  string            `json:"direction"`
		TargetKind string            `json:"targetKind"`
		DeviceID   string            `json:"deviceId"`
		Serial     *model.SerialSpec `json:"serial"`
		LocalPort  int               `json:"localPort"`
		// Source is "auto" only for mappings the client creates on the user's
		// behalf (the localhost-link click handler, the browser prompt).
		// Absent/anything else is "manual", which is never reclaimed.
		Source string `json:"source"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	// Port 0 is allowed through for a serial target (a serial mapping has no
	// TCP port); whether the target shape is valid is decided by the registry.
	if req.Port < 0 || req.Port > 65535 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPortNumber", map[string]any{jsonKeyPort: req.Port})
		return
	}

	if !requireProxyRegistry(w, r) {
		return
	}

	localPort, err := portregistry.ProxyService.RegisterMapping(portregistry.MappingInput{
		Port:       req.Port,
		Host:       req.Host,
		Name:       req.Name,
		Protocol:   req.Protocol,
		Direction:  req.Direction,
		TargetKind: req.TargetKind,
		DeviceID:   req.DeviceID,
		Serial:     req.Serial,
		LocalPort:  req.LocalPort,
		Source:     req.Source,
	})
	if err != nil {
		writeMappingError(w, r, err, req.Direction, req.Protocol)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{jsonKeyStatus: "ok", "localPort": localPort})
}

// writeMappingError maps a registry refusal to the localized response. A
// mapping that names a bridge device which cannot serve it gets the same
// wording as every other capability refusal (ConnectionDeviceLacksCapability
// with the missing capability's label), so the user sees which device lacks
// what instead of a bare "access denied".
func writeMappingError(w http.ResponseWriter, r *http.Request, err error, direction, protocol string) {
	switch {
	case errors.Is(err, portregistry.ErrBridgeNeedsCapability):
		need := portregistry.BridgeCapabilityFor(model.NormalizeDirection(direction), model.NormalizeProtocol(protocol))
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ConnectionDeviceLacksCapability",
			map[string]any{"Capability": capabilityLabel(r, need)})
	case errors.Is(err, portregistry.ErrBridgeDeviceNotFound):
		writeLocalizedErrorf(w, r, http.StatusNotFound, "ConnectionDeviceNotFound")
	default:
		writeLocalizedError(w, r, model.Forbidden(err, "AccessDenied"))
	}
}

func updatePort(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LocalPort  int               `json:"localPort"`
		Port       int               `json:"port"`
		Host       string            `json:"host"`
		Name       string            `json:"name"`
		Protocol   string            `json:"protocol"`
		Direction  string            `json:"direction"`
		TargetKind string            `json:"targetKind"`
		DeviceID   string            `json:"deviceId"`
		Serial     *model.SerialSpec `json:"serial"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	if req.LocalPort <= 0 || req.LocalPort > 65535 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPortNumber", map[string]any{jsonKeyPort: req.LocalPort})
		return
	}

	if !requireProxyRegistry(w, r) {
		return
	}

	if err := portregistry.ProxyService.UpdateMapping(req.LocalPort, portregistry.MappingInput{
		Port:       req.Port,
		Host:       req.Host,
		Name:       req.Name,
		Protocol:   req.Protocol,
		Direction:  req.Direction,
		TargetKind: req.TargetKind,
		DeviceID:   req.DeviceID,
		Serial:     req.Serial,
	}); err != nil {
		writeMappingError(w, r, err, req.Direction, req.Protocol)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{jsonKeyStatus: "ok"})
}

func unregisterPortByQuery(w http.ResponseWriter, r *http.Request) {
	portStr := r.URL.Query().Get("port")
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPortInQuery")
		return
	}

	if !requireProxyRegistry(w, r) {
		return
	}

	if err := portregistry.ProxyService.UnregisterPort(port); err != nil {
		writeLocalizedError(w, r, model.NotFound(err, "FileNotFoundShort"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{jsonKeyStatus: "ok"})
}

// ServeProxySetPortEnabled toggles a forwarded port's user-controlled enabled state.
// Body: {"localPort": 8080, "enabled": false}
func ServeProxySetPortEnabled(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPut) {
		return
	}
	var req struct {
		LocalPort int  `json:"localPort"`
		Enabled   bool `json:"enabled"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.LocalPort <= 0 || req.LocalPort > 65535 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPortNumber", map[string]any{jsonKeyPort: req.LocalPort})
		return
	}
	if !requireProxyRegistry(w, r) {
		return
	}
	if err := portregistry.ProxyService.SetPortEnabled(req.LocalPort, req.Enabled); err != nil {
		writeLocalizedError(w, r, model.NotFound(err, "FileNotFoundShort"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{jsonKeyStatus: "ok"})
}

// ServeProxyRebind moves a forward mapping to a different local listen port.
//
// Body: {"localPort": <current key>, "newLocalPort": <port the client bound>}
//
// The client owns a forward's listener, so when its requested port is already
// occupied locally it binds the next free one and calls this to re-key the
// registry — otherwise DELETE/PUT/enable (all keyed by localPort) and the UI's
// URL would point at a port nothing listens on.
//
// Status: 400 malformed, 404 source unknown (deleted concurrently), 409 the new
// port is already a registered mapping (the client retries with another).
func ServeProxyRebind(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		LocalPort    int `json:"localPort"`
		NewLocalPort int `json:"newLocalPort"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.LocalPort <= 0 || req.LocalPort > 65535 || req.NewLocalPort <= 0 || req.NewLocalPort > 65535 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPortNumber", map[string]any{jsonKeyPort: req.LocalPort})
		return
	}
	if !requireProxyRegistry(w, r) {
		return
	}

	err := portregistry.ProxyService.RebindPort(req.LocalPort, req.NewLocalPort)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]any{jsonKeyStatus: "ok", "localPort": req.NewLocalPort})
	case errors.Is(err, portregistry.ErrRebindPortNotFound):
		writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFoundShort")
	case errors.Is(err, portregistry.ErrRebindTargetTaken):
		// Distinct status so the client can retry with a different port rather
		// than treating it as a permanent failure.
		writeLocalizedErrorf(w, r, http.StatusConflict, "PortAlreadyRegistered")
	default:
		writeLocalizedError(w, r, model.Forbidden(err, "AccessDenied"))
	}
}

// ServeProxyDetect returns auto-detected listening ports on the server.
func ServeProxyDetect(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if !requireProxyRegistry(w, r) {
		return
	}
	ports := portregistry.ProxyService.DetectListeningPorts()
	writeJSON(w, http.StatusOK, map[string]any{"ports": ports})
}

// lanScanRequest 是 POST /api/proxy/lan-scan 的请求体。
//
// Where 决定谁去扫：
//   - "server"（默认）：服务端扫它自己所在网段，同步返回结果；
//   - "client"：服务端没有客户端那边的网卡，所以要请一台在线客户端代扫
//     （推 WS 事件 → 客户端交回结果，见 internal/lanscan/broker/broker.go）。
type lanScanRequest struct {
	Where string `json:"where"`
	CIDR  string `json:"cidr"`
}

// ServeProxyLanScan 扫一个网段里的局域网设备。
// POST /api/proxy/lan-scan
//
// 只扫本机某张网卡所在的网段（`cidr` 空串 = 自动选中的那张）：这个东西很容易
// 被当成「扫别人内网」的工具，所以不接受手填任意网段。这道校验由
// lanscan.ValidateCIDR 在服务端做一遍，客户端代扫时也各自再验一遍。
func ServeProxyLanScan(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req lanScanRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	where := req.Where
	if where == "" {
		where = "server"
	}
	switch where {
	case "server":
		res, err := lanscan.Scan(r.Context(), req.CIDR)
		if errors.Is(err, lanscan.ErrScanInProgress) {
			writeLocalizedErrorf(w, r, http.StatusConflict, "LanScanInProgress")
			return
		}
		if err != nil {
			// lanscan's own error text is neutral English; map the known ones to
			// the locale table instead of handing the English sentence to a
			// Chinese UI (unknown text is passed through, never hidden).
			if key := lanScanErrorKey(err); key != "" {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, key, map[string]any{"CIDR": lanScanErrorCIDR(err)})
				return
			}
			writeLocalizedError(w, r, model.NewAppError(http.StatusBadRequest, err.Error(), err))
			return
		}
		writeJSON(w, http.StatusOK, res)
	case "client":
		res, err := lanscanbroker.Default().Request(r.Context(), req.CIDR)
		if err != nil {
			writeLanScanError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	default:
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
	}
}

// writeLanScanError 把客户端代扫的失败映射成给调用方看的状态码与文本。
//
// 与 internal/plugin/browser 的 writeExecError 同一条理由：离线 / 超时都是
// 409（「这次没做成，可以再试或换个做法」），不是 403——403 会被模型读成
// 「我没权限」，于是它不再尝试，用户也看不到该做的那一步（打开客户端）。
func writeLanScanError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, lanscanbroker.ErrNoClient):
		writeLocalizedErrorf(w, r, http.StatusConflict, "LanScanNoClient")
	case errors.Is(err, lanscanbroker.ErrTimeout):
		writeLocalizedErrorf(w, r, http.StatusConflict, "LanScanTimeout")
	case errors.Is(err, lanscanbroker.ErrShuttingDown):
		writeLocalizedErrorf(w, r, http.StatusConflict, "LanScanShuttingDown")
	default:
		// 客户端自己报的原因（比如「这台设备没有可扫描的网段」）：原样转达，
		// 别吞掉——那是唯一能说明到底哪一步不对的信息。已知的 lanscan 英文
		// 文本先映射到语言表。
		if key := lanScanErrorKey(err); key != "" {
			writeLocalizedErrorf(w, r, http.StatusConflict, key, map[string]any{"CIDR": lanScanErrorCIDR(err)})
			return
		}
		writeLocalizedError(w, r, model.NewAppError(http.StatusConflict, err.Error(), err))
	}
}

// lanScanErrorCIDR pulls the subnet out of a lanscan error message so the
// localized text can still name it (the raw message carries it; the locale
// string would otherwise lose which subnet was refused).
func lanScanErrorCIDR(err error) string {
	msg := err.Error()
	for _, field := range strings.Fields(msg) {
		if strings.Contains(field, "/") || strings.Count(field, ".") == 3 {
			return strings.TrimRight(field, ":,")
		}
	}
	return ""
}

// lanScanErrorKey maps a lanscan error to its locale key ("" when unknown, so
// the caller can pass the original text through).
func lanScanErrorKey(err error) string {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "no scannable network interface"):
		return "LanScanNoInterface"
	// The server's own lanscan says "this machine's"; the desktop and Android
	// clients say "this device's" — both come back through this mapper.
	case strings.Contains(msg, "interface subnets"):
		return "LanScanForeignSubnet"
	case strings.Contains(msg, "invalid subnet"):
		return "LanScanInvalidSubnet"
	case strings.Contains(msg, "only ipv4 subnets"):
		return "LanScanOnlyIPv4"
	case strings.Contains(msg, "a lan scan is already running"):
		return "LanScanInProgress"
	}
	return ""
}

// ServeProxyLanScanResult 让客户端把扫完的结果交回来。
// POST /api/proxy/lan-scan-result
//
// 登录态接口（与 /api/browser/result 同一套）：客户端扫完自己 POST 回来。
// 不存在的 id、已过期、已经交回过，都是 404：重复提交不会让调用方收到两次。
func ServeProxyLanScanResult(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxLanScanResultBody)
	var res lanscanbroker.ClientResult
	if err := json.NewDecoder(r.Body).Decode(&res); err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	if res.ID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}
	if err := lanscanbroker.Default().Resolve(res); err != nil {
		writeLocalizedError(w, r, model.NotFound(err, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// maxLanScanResultBody 是 /api/proxy/lan-scan-result 的请求体上限。
//
// 一次扫描最多 254 台设备 × 22 个端口，正常几十 KB；给 1MB 的余量是为了
// 「网段里设备特别多」也能交回来，再大就是异常（或者有人往这里灌数据）。
const maxLanScanResultBody = 1 << 20

// ServeProxyLanInterfaces 列本机可扫描的网卡（网段下拉用）。
// GET /api/proxy/lan-interfaces
func ServeProxyLanInterfaces(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	ifaces := lanscan.Interfaces()
	if ifaces == nil {
		ifaces = []lanscan.Interface{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"interfaces": ifaces})
}
