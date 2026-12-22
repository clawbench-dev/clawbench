package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// proxyToolEnv 起一个假主进程，提供端口映射与隧道信息的几个接口，
// 并把每次写入请求记录下来供断言。
type proxyToolEnv struct {
	gw *Gateway

	mu       sync.Mutex
	ports    []map[string]any
	requests []fakeRequest
	// lastPost / lastPut / lastDelete 是最近一次对应方法的请求体/查询串。
	lastPost   map[string]any
	lastPut    map[string]any
	lastPath   string
	lastQuery  string
	detected   []map[string]any
	scanResult map[string]any
	// sshInfo 是 /api/ssh/info/full 的响应体。
	sshInfo map[string]any
}

type fakeRequest struct {
	Method string
	Path   string
	Query  string
	Body   map[string]any
}

func newProxyToolEnv(t *testing.T, ports []map[string]any) *proxyToolEnv {
	t.Helper()
	dir := t.TempDir()
	env := &proxyToolEnv{ports: ports}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.mu.Lock()
		defer env.mu.Unlock()
		require.Equal(t, "tok-proxy", r.Header.Get("X-ClawBench-MCP-Token"))

		var body map[string]any
		if r.Body != nil && (r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch) {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		env.requests = append(env.requests, fakeRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: body})

		switch {
		case r.URL.Path == "/api/proxy/ports" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"ports": env.ports})
		case r.URL.Path == "/api/proxy/ports" && r.Method == http.MethodPost:
			env.lastPost = body
			port, _ := body["port"].(float64)
			local := int(port)
			if local == 8080 {
				// 模拟「端口被占用、分配到了别处」——调用方不能假定 localPort == port。
				local = 18080
			}
			env.ports = append(env.ports, map[string]any{
				"port": int(port), "localPort": local, "host": body["host"], "name": body["name"],
				"protocol": body["protocol"], "direction": body["direction"],
				"targetKind": body["targetKind"], "deviceId": body["deviceId"], "serial": body["serial"],
				"active": false, "enabled": true,
			})
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "localPort": local})
		case r.URL.Path == "/api/proxy/ports" && r.Method == http.MethodPut:
			env.lastPut = body
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		case r.URL.Path == "/api/proxy/ports" && r.Method == http.MethodDelete:
			env.lastPath, env.lastQuery = r.URL.Path, r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		case r.URL.Path == "/api/proxy/ports/enabled" && r.Method == http.MethodPut:
			env.lastPut = body
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		case r.URL.Path == "/api/ssh/info/full":
			info := env.sshInfo
			if info == nil {
				info = map[string]any{
					"enabled": true, "port": 20001, "transport": "ssh",
					"connectionStats": map[string]any{"connected": true, "clientCount": 1, "activeChannels": 2},
				}
			}
			_ = json.NewEncoder(w).Encode(info)
		case r.URL.Path == "/api/proxy/detect":
			_ = json.NewEncoder(w).Encode(map[string]any{"ports": env.detected})
		case r.URL.Path == "/api/proxy/lan-scan" && r.Method == http.MethodPost:
			env.lastPost = body
			res := env.scanResult
			if res == nil {
				res = map[string]any{
					"subnet": "192.168.1.0/24", "scanned": 254, "truncated": false, "elapsed_ms": 10,
					"devices": []map[string]any{{"ip": "192.168.1.10", "ports": []map[string]any{{"port": 8080, "protocol": "http"}}}},
				}
			}
			_ = json.NewEncoder(w).Encode(res)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok-proxy"))
	env.gw = NewGateway(srv.URL, dir, "", "")
	return env
}

// callProxyTool 用内存传输走一遍完整的 MCP 协议调用一个端口映射工具。
func callProxyTool(t *testing.T, gw *Gateway, name string, args any) (map[string]any, *mcp.CallToolResult) {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "clawbench", Version: "test"}, nil)
	toolsProxy(srv, gw)

	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = srv.Run(ctx, st)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })

	params := &mcp.CallToolParams{Name: name}
	if args != nil {
		raw, err := json.Marshal(args)
		require.NoError(t, err)
		params.Arguments = json.RawMessage(raw)
	}
	res, err := session.CallTool(ctx, params)
	require.NoError(t, err)
	if res.IsError {
		return nil, res
	}
	return decodeForTest(t, res), res
}

func TestListPortMappings(t *testing.T) {
	env := newProxyToolEnv(t, []map[string]any{
		{"port": 3000, "localPort": 3000, "host": "", "name": "dev", "protocol": "http", "direction": "forward", "active": true, "enabled": true},
		{"port": 22, "localPort": 2222, "host": "192.168.1.10", "name": "nas", "protocol": "http", "direction": "reverse", "active": false, "enabled": true},
	})
	got, _ := callProxyTool(t, env.gw, "list_port_mappings", nil)
	require.NotNil(t, got)

	assert.Equal(t, float64(2), got["count"])
	mappings, _ := got["mappings"].([]any)
	require.Len(t, mappings, 2)
	first, _ := mappings[0].(map[string]any)
	assert.Equal(t, "forward", first["direction"])
	second, _ := mappings[1].(map[string]any)
	assert.Equal(t, "reverse", second["direction"])

	tunnel, _ := got["tunnel"].(map[string]any)
	assert.Equal(t, "ssh", tunnel["transport"])
	assert.Equal(t, true, tunnel["connected"], "隧道状态要带出来，否则模型解释不了为什么都 active:false")
}

// TestAddPortMappingRequiresDirection 钉住「direction 必填、不给默认值」。
func TestAddPortMappingRequiresDirection(t *testing.T) {
	env := newProxyToolEnv(t, nil)
	_, res := callProxyTool(t, env.gw, "add_port_mapping", map[string]any{"port": 3000})
	require.NotNil(t, res)
	assert.True(t, res.IsError, "不给 direction 必须报错，不能默认成 forward")
	assert.Empty(t, env.requests, "参数不合法时不该打到主进程")
}

func TestAddPortMappingRejectsUnknownDirection(t *testing.T) {
	env := newProxyToolEnv(t, nil)
	_, res := callProxyTool(t, env.gw, "add_port_mapping", map[string]any{"port": 3000, "direction": "sideways"})
	require.NotNil(t, res)
	assert.True(t, res.IsError)
}

func TestAddPortMappingReverse(t *testing.T) {
	env := newProxyToolEnv(t, nil)
	got, _ := callProxyTool(t, env.gw, "add_port_mapping", map[string]any{
		"port": 22, "direction": "reverse", "host": "192.168.1.10", "name": "nas",
	})
	require.NotNil(t, got)
	assert.Equal(t, "reverse", env.lastPost["direction"])
	assert.Equal(t, "192.168.1.10", env.lastPost["host"])
	assert.Equal(t, true, got["ok"])
	assert.Equal(t, float64(22), got["local_port"])
}

// TestAddPortMappingReportsAllocatedPort 钉住「分配到的监听端口可能不等于目标端口」。
func TestAddPortMappingReportsAllocatedPort(t *testing.T) {
	env := newProxyToolEnv(t, nil)
	got, _ := callProxyTool(t, env.gw, "add_port_mapping", map[string]any{"port": 8080, "direction": "forward"})
	require.NotNil(t, got)
	assert.Equal(t, float64(18080), got["local_port"])
	msg, _ := got["message"].(string)
	assert.Contains(t, msg, "18080")
}

// TestUpdatePortMappingMergesOmittedFields 钉住「没传的字段保持原值」。
func TestUpdatePortMappingMergesOmittedFields(t *testing.T) {
	env := newProxyToolEnv(t, []map[string]any{
		{"port": 3000, "localPort": 3000, "host": "10.0.0.5", "name": "dev", "protocol": "http", "direction": "forward", "active": true, "enabled": true},
	})
	_, res := callProxyTool(t, env.gw, "update_port_mapping", map[string]any{"local_port": 3000, "name": "renamed"})
	require.NotNil(t, res)
	assert.False(t, res.IsError, "name 之外什么都不传也该成立（保留其余字段）")

	assert.Equal(t, float64(3000), env.lastPut["port"])
	assert.Equal(t, "10.0.0.5", env.lastPut["host"], "host 没传要保持原值")
	assert.Equal(t, "renamed", env.lastPut["name"])
	assert.Equal(t, "forward", env.lastPut["direction"], "方向不可改，必须回传原方向")
}

func TestUpdatePortMappingUnknownLocalPort(t *testing.T) {
	env := newProxyToolEnv(t, nil)
	_, res := callProxyTool(t, env.gw, "update_port_mapping", map[string]any{"local_port": 9999, "name": "x"})
	require.NotNil(t, res)
	assert.True(t, res.IsError)
}

// TestDeletePortMappingPassesLocalPort 钉住删除用的是查询串里的 port=<localPort>。
func TestDeletePortMappingPassesLocalPort(t *testing.T) {
	env := newProxyToolEnv(t, nil)
	got, res := callProxyTool(t, env.gw, "delete_port_mapping", map[string]any{"local_port": 5173})
	require.NotNil(t, res)
	assert.False(t, res.IsError)
	assert.Equal(t, "/api/proxy/ports", env.lastPath)
	assert.Contains(t, env.lastQuery, "port=5173")
	assert.Equal(t, true, got["ok"])
}

func TestDeletePortMappingRequiresLocalPort(t *testing.T) {
	env := newProxyToolEnv(t, nil)
	_, res := callProxyTool(t, env.gw, "delete_port_mapping", map[string]any{})
	require.NotNil(t, res)
	assert.True(t, res.IsError)
	assert.Empty(t, env.requests)
}

func TestSetPortMappingEnabled(t *testing.T) {
	env := newProxyToolEnv(t, nil)
	got, res := callProxyTool(t, env.gw, "set_port_mapping_enabled", map[string]any{"local_port": 3000, "enabled": false})
	require.NotNil(t, res)
	assert.False(t, res.IsError)
	assert.Equal(t, float64(3000), env.lastPut["localPort"])
	assert.Equal(t, false, env.lastPut["enabled"])
	assert.Equal(t, true, got["ok"])
}

func TestScanServerPorts(t *testing.T) {
	env := newProxyToolEnv(t, nil)
	env.detected = []map[string]any{{"port": 3000, "protocol": "http", "processName": "node", "processArgs": "vite"}}
	got, res := callProxyTool(t, env.gw, "scan_server_ports", nil)
	require.NotNil(t, res)
	assert.False(t, res.IsError)
	assert.Equal(t, float64(1), got["count"])
	ports, _ := got["ports"].([]any)
	require.Len(t, ports, 1)
	p, _ := ports[0].(map[string]any)
	assert.Equal(t, "node", p["process_name"])
}

// TestScanLanDevicesDefaultsToServer 钉住 where 缺省是 server，且 cidr 原样传下去。
func TestScanLanDevicesDefaultsToServer(t *testing.T) {
	env := newProxyToolEnv(t, nil)
	got, res := callProxyTool(t, env.gw, "scan_lan_devices", map[string]any{})
	require.NotNil(t, res)
	assert.False(t, res.IsError)
	assert.Equal(t, "server", env.lastPost["where"])
	devices, _ := got["devices"].([]any)
	require.Len(t, devices, 1)
	d, _ := devices[0].(map[string]any)
	assert.Equal(t, "192.168.1.10", d["ip"])
}

func TestScanLanDevicesWhereClient(t *testing.T) {
	env := newProxyToolEnv(t, nil)
	_, res := callProxyTool(t, env.gw, "scan_lan_devices", map[string]any{"where": "client", "cidr": "192.168.1.0/24"})
	require.NotNil(t, res)
	assert.False(t, res.IsError)
	assert.Equal(t, "client", env.lastPost["where"])
	assert.Equal(t, "192.168.1.0/24", env.lastPost["cidr"])
}

func TestScanLanDevicesRejectsUnknownWhere(t *testing.T) {
	env := newProxyToolEnv(t, nil)
	_, res := callProxyTool(t, env.gw, "scan_lan_devices", map[string]any{"where": "galaxy"})
	require.NotNil(t, res)
	assert.True(t, res.IsError)
	assert.Empty(t, env.requests)
}

// TestListPortMappingsExposesBridgeAndSerialFields 钉住新字段能带到模型面前：
// target_kind（空值归一成 local）、device_id、serial。
func TestListPortMappingsExposesBridgeAndSerialFields(t *testing.T) {
	env := newProxyToolEnv(t, []map[string]any{
		{
			"port": 22, "localPort": 2222, "host": "192.168.1.10", "name": "nas", "protocol": "ssh",
			"direction": "reverse", "targetKind": "bridge", "deviceId": "dev-1", "active": false, "enabled": true,
		},
		{
			"port": 0, "localPort": 2323, "host": "", "name": "uart", "protocol": "serial",
			"direction": "reverse", "targetKind": "bridge", "deviceId": "dev-1",
			"serial": map[string]any{"port": "/dev/ttyUSB0", "baud": 115200, "dataBits": 8, "parity": "none", "stopBits": 1, "flow": "none"},
			"active": false, "enabled": true,
		},
		{
			"port": 3000, "localPort": 3000, "host": "", "name": "dev", "protocol": "http",
			"direction": "forward", "active": true, "enabled": true,
		},
	})
	got, res := callProxyTool(t, env.gw, "list_port_mappings", nil)
	require.NotNil(t, res)
	require.False(t, res.IsError)
	mappings, _ := got["mappings"].([]any)
	require.Len(t, mappings, 3)

	bridge, _ := mappings[0].(map[string]any)
	assert.Equal(t, "bridge", bridge["target_kind"])
	assert.Equal(t, "dev-1", bridge["device_id"])
	assert.NotContains(t, bridge, "serial", "非串口映射不该带 serial")

	serial, _ := mappings[1].(map[string]any)
	assert.Equal(t, "bridge", serial["target_kind"])
	spec, ok := serial["serial"].(map[string]any)
	require.True(t, ok, "串口映射要带出 serial 规格")
	assert.Equal(t, "/dev/ttyUSB0", spec["port"])
	assert.Equal(t, float64(115200), spec["baud"])

	local, _ := mappings[2].(map[string]any)
	assert.Equal(t, "local", local["target_kind"], "老行没有 targetKind 时归一到 local")
	assert.NotContains(t, local, "device_id")
}

// TestAddPortMappingBridgeTarget 钉住桥接器映射的参数原样落到 POST body：
// targetKind / deviceId，且视图结果里带 target_kind 与 device_id。
func TestAddPortMappingBridgeTarget(t *testing.T) {
	env := newProxyToolEnv(t, nil)
	got, res := callProxyTool(t, env.gw, "add_port_mapping", map[string]any{
		"port": 22, "direction": "reverse", "target_kind": "bridge", "device_id": "dev-1",
		"host": "192.168.1.10", "name": "nas", "protocol": "ssh",
	})
	require.NotNil(t, res)
	require.False(t, res.IsError)
	assert.Equal(t, "bridge", env.lastPost["targetKind"])
	assert.Equal(t, "dev-1", env.lastPost["deviceId"])
	assert.Equal(t, "reverse", env.lastPost["direction"])
	assert.Equal(t, "ssh", env.lastPost["protocol"])
	assert.NotContains(t, env.lastPost, "serial", "没给 serial 就不该带这个键")
	assert.Equal(t, "bridge", got["target_kind"])
	assert.Equal(t, "dev-1", got["device_id"])
	msg, _ := got["message"].(string)
	assert.Contains(t, msg, "dev-1")
}

// TestAddPortMappingSerialSpec 钉住串口规格按 model.SerialSpec 的 JSON 标签
// （camelCase：dataBits / stopBits / keepSecs）送到主进程，并补齐默认值。
func TestAddPortMappingSerialSpec(t *testing.T) {
	env := newProxyToolEnv(t, nil)
	got, res := callProxyTool(t, env.gw, "add_port_mapping", map[string]any{
		"port": 0, "direction": "reverse", "target_kind": "bridge", "device_id": "dev-1",
		"name": "uart", "protocol": "serial",
		"serial": map[string]any{"port": "/dev/ttyUSB0", "baud": 9600},
	})
	require.NotNil(t, res)
	require.False(t, res.IsError)
	spec, ok := env.lastPost["serial"].(map[string]any)
	require.True(t, ok, "serial 规格要作为对象送到主进程")
	assert.Equal(t, "/dev/ttyUSB0", spec["port"])
	assert.Equal(t, float64(9600), spec["baud"])
	assert.Equal(t, float64(8), spec["dataBits"], "缺省 dataBits 归一为 8")
	assert.Equal(t, "none", spec["parity"])
	assert.Equal(t, float64(1), spec["stopBits"])
	assert.Equal(t, "none", spec["flow"])
	assert.Equal(t, float64(60), spec["keepSecs"], "断开后保持打开缺省 60 秒")
	assert.NotContains(t, spec, "data_bits", "线格式是 camelCase")
	assert.Equal(t, true, got["ok"])
}

// TestAddPortMappingBridgeRequiresDeviceID 钉住 bridge 必须配 device_id，
// 且 forward 不能是 bridge —— 都在本地拦下，不打到主进程。
func TestAddPortMappingBridgeRequiresDeviceID(t *testing.T) {
	env := newProxyToolEnv(t, nil)
	_, res := callProxyTool(t, env.gw, "add_port_mapping", map[string]any{
		"port": 22, "direction": "reverse", "target_kind": "bridge",
	})
	require.NotNil(t, res)
	assert.True(t, res.IsError)
	assert.Empty(t, env.requests)

	_, res = callProxyTool(t, env.gw, "add_port_mapping", map[string]any{
		"port": 22, "direction": "forward", "target_kind": "bridge", "device_id": "dev-1",
	})
	require.NotNil(t, res)
	assert.True(t, res.IsError, "forward 的对端永远是本机客户端")
	assert.Empty(t, env.requests)

	_, res = callProxyTool(t, env.gw, "add_port_mapping", map[string]any{
		"port": 22, "direction": "reverse", "target_kind": "somewhere",
	})
	require.NotNil(t, res)
	assert.True(t, res.IsError)
	assert.Empty(t, env.requests)
}

// TestUpdatePortMappingKeepsBridgeFields 钉住只改名字时不会把桥接器与串口
// 信息弄丢：PUT body 必须回传原来的 targetKind / deviceId / serial。
func TestUpdatePortMappingKeepsBridgeFields(t *testing.T) {
	env := newProxyToolEnv(t, []map[string]any{
		{
			"port": 22, "localPort": 2222, "host": "192.168.1.10", "name": "nas", "protocol": "ssh",
			"direction": "reverse", "targetKind": "bridge", "deviceId": "dev-1", "active": false, "enabled": true,
		},
		{
			"port": 0, "localPort": 2323, "host": "", "name": "uart", "protocol": "serial",
			"direction": "reverse", "targetKind": "bridge", "deviceId": "dev-1",
			"serial": map[string]any{"port": "/dev/ttyUSB0", "baud": 115200, "dataBits": 8, "parity": "none", "stopBits": 1, "flow": "none"},
			"active": false, "enabled": true,
		},
	})
	_, res := callProxyTool(t, env.gw, "update_port_mapping", map[string]any{"local_port": 2222, "name": "renamed"})
	require.NotNil(t, res)
	require.False(t, res.IsError)
	assert.Equal(t, "bridge", env.lastPut["targetKind"])
	assert.Equal(t, "dev-1", env.lastPut["deviceId"])
	assert.Equal(t, "reverse", env.lastPut["direction"])

	_, res = callProxyTool(t, env.gw, "update_port_mapping", map[string]any{"local_port": 2323, "name": "uart2"})
	require.NotNil(t, res)
	require.False(t, res.IsError)
	spec, ok := env.lastPut["serial"].(map[string]any)
	require.True(t, ok, "没改 serial 时要回传原来的串口规格")
	assert.Equal(t, "/dev/ttyUSB0", spec["port"])
}

// TestUpdatePortMappingChangesBridgeTarget 钉住能换桥接器或换串口规格。
func TestUpdatePortMappingChangesBridgeTarget(t *testing.T) {
	env := newProxyToolEnv(t, []map[string]any{
		{
			"port": 22, "localPort": 2222, "host": "192.168.1.10", "name": "nas", "protocol": "ssh",
			"direction": "reverse", "targetKind": "bridge", "deviceId": "dev-1", "active": false, "enabled": true,
		},
		{
			"port": 0, "localPort": 2323, "host": "", "name": "uart", "protocol": "serial",
			"direction": "reverse", "targetKind": "bridge", "deviceId": "dev-1",
			"serial": map[string]any{"port": "/dev/ttyUSB0", "baud": 115200, "dataBits": 8, "parity": "none", "stopBits": 1, "flow": "none"},
			"active": false, "enabled": true,
		},
	})
	_, res := callProxyTool(t, env.gw, "update_port_mapping", map[string]any{"local_port": 2222, "device_id": "dev-2"})
	require.NotNil(t, res)
	require.False(t, res.IsError)
	assert.Equal(t, "dev-2", env.lastPut["deviceId"])
	assert.Equal(t, "bridge", env.lastPut["targetKind"], "换桥接器不改变对端类型")

	_, res = callProxyTool(t, env.gw, "update_port_mapping", map[string]any{
		"local_port": 2323, "serial": map[string]any{"port": "/dev/ttyACM0", "baud": 9600, "stopBits": 2},
	})
	require.NotNil(t, res)
	require.False(t, res.IsError)
	spec, ok := env.lastPut["serial"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "/dev/ttyACM0", spec["port"])
	assert.Equal(t, float64(9600), spec["baud"])
	assert.Equal(t, float64(2), spec["stopBits"])
}
