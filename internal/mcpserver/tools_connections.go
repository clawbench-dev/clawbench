package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func init() { register(toolsConnections) }

// connectionDevice is one bridge device as GET /api/connections/devices returns
// it. Native entries (this machine + every connected client) are registered by
// the server automatically and reappear after being deleted once they
// reconnect; standalone bridges are paired with a one-time code.
type connectionDevice struct {
	ID           string   `json:"id"`
	LocalID      string   `json:"local_id"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`
	Platform     string   `json:"platform,omitempty"`
	Capabilities []string `json:"capabilities"`
	Online       bool     `json:"online"`
	Revoked      bool     `json:"revoked"`
	Generation   int64    `json:"generation"`
}

type testMappingArgs struct {
	LocalPort int `json:"local_port" jsonschema:"要探测的那条映射的监听端口（从 list_port_mappings 取）"`
}

// toolsConnections 是桥接器与映射探测这一组。接口去掉了网络与服务两层：
// 映射本身就是要拨的目标（见 tools_proxy.go），这里只剩「有哪些桥接器」
// 「让某台桥接器扫它的网段」和「测某条映射通不通」。
func toolsConnections(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name:        "list_devices",
		Description: "List the bridges (native clients auto-registered by the server, plus standalone bridges paired by code) with stable device IDs, online state and capabilities. A device deleted by the user disappears from this list; a native client reappears once it reconnects. A listed device is not automatically authorized for an operation; specify its exact ID and let the server check access.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		var out struct {
			Devices []connectionDevice `json:"devices"`
		}
		if err := gw.Get(ctx, "/api/connections/devices", &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(out)
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name:        "scan_device_network",
		Description: "Ask ONE exact bridge device to scan every LAN subnet its own network interfaces are on (empty cidr = all of them, merged). Requires device_id and user confirmation; the device validates the CIDR against its own NICs and must have the lan_scan capability (an offline device is an error). Scanning opens TCP connections to many addresses on that subnet, which some network security policies block or alert on — make sure it is the user's own network. Results are candidates only and are not saved automatically — to expose one, add a reverse port mapping pointing at it. Never substitutes another online client.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args struct {
		DeviceID string `json:"device_id" jsonschema:"执行扫描的稳定设备 ID"`
		CIDR     string `json:"cidr,omitempty" jsonschema:"可选网段；空 = 该设备自动选中的网卡网段。必须是该设备网卡所在网段"`
	},
	) (*mcp.CallToolResult, any, error) {
		if args.DeviceID == "" {
			return nil, nil, fmt.Errorf("device_id 必填：先调用 list_devices")
		}
		var out struct {
			DeviceID string          `json:"device_id"`
			OK       bool            `json:"ok"`
			Error    string          `json:"error,omitempty"`
			Result   json.RawMessage `json:"result,omitempty"`
		}
		if err := gw.Post(ctx, "/api/connections/scan", map[string]any{"device_id": args.DeviceID, "cidr": args.CIDR}, &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(out)
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name:        "test_mapping",
		Description: "Probe the target of ONE existing port mapping, by its local_port (from list_port_mappings). A bridge mapping is probed ON that bridge device (via=device); a local forward mapping is dialed by the server; a local reverse mapping cannot be probed and returns an error. The probe checks TCP reachability only and does not run remote commands.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args testMappingArgs) (*mcp.CallToolResult, any, error) {
		if args.LocalPort <= 0 {
			return nil, nil, fmt.Errorf("local_port 必填（从 list_port_mappings 取）")
		}
		var out struct {
			LocalPort int    `json:"local_port"`
			Reachable bool   `json:"reachable"`
			Via       string `json:"via,omitempty"`
			Error     string `json:"error,omitempty"`
		}
		if err := gw.Post(ctx, "/api/connections/test", map[string]any{"local_port": args.LocalPort}, &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(out)
		return res, nil, err
	})
}
