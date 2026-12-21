package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func init() { register(toolsConnections) }

type connectionNetwork struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type connectionDevice struct {
	ID           string   `json:"id"`
	NetworkID    string   `json:"network_id"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`
	Platform     string   `json:"platform,omitempty"`
	Capabilities []string `json:"capabilities"`
	Online       bool     `json:"online"`
	Revoked      bool     `json:"revoked"`
	Generation   int64    `json:"generation"`
}

type connectionService struct {
	ID       string `json:"id"`
	DeviceID string `json:"device_id"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	Enabled  bool   `json:"enabled"`
}

type connectionServiceArgs struct {
	DeviceID string `json:"device_id" jsonschema:"服务所属的稳定设备 ID（从 list_devices 获取）"`
	Name     string `json:"name" jsonschema:"服务显示名"`
	Host     string `json:"host" jsonschema:"目标主机名或 IP；不带协议、路径或凭据"`
	Port     int    `json:"port" jsonschema:"目标 TCP 端口（1-65535）"`
	Protocol string `json:"protocol" jsonschema:"一期仅支持 ssh"`
}

type updateDeviceServiceArgs struct {
	ServiceID string `json:"service_id" jsonschema:"当前项目中要修改的服务 ID"`
	Name      string `json:"name" jsonschema:"服务显示名"`
	Host      string `json:"host" jsonschema:"目标主机名或 IP"`
	Port      int    `json:"port" jsonschema:"目标 TCP 端口"`
	Protocol  string `json:"protocol" jsonschema:"一期仅支持 ssh"`
	Enabled   bool   `json:"enabled" jsonschema:"是否启用"`
}

type deleteDeviceServiceArgs struct {
	ServiceID string `json:"service_id" jsonschema:"当前项目内要删除的服务 ID（从 list_device_services 获取）"`
}

type testDeviceServiceArgs struct {
	DeviceID  string `json:"device_id" jsonschema:"必须明确指定的稳定设备 ID"`
	ServiceID string `json:"service_id" jsonschema:"此设备和当前项目中登记的服务 ID"`
}

func toolsConnections(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name:        "list_networks",
		Description: "List registered network boundaries. These are installation-wide records; this only discovers topology and does not authorize an operation.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		var out struct {
			Networks []connectionNetwork `json:"networks"`
		}
		if err := gw.Get(ctx, "/api/connections/networks", &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(out)
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name:        "list_devices",
		Description: "List registered native-client and connector devices with stable device IDs, online state and capabilities. A listed device is not automatically authorized for a service operation; specify the exact ID and let the server check access.",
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
		Name:        "list_device_services",
		Description: "List SSH services explicitly registered for one device in the current project. Must pass the exact stable device_id; this does not test connectivity.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args struct {
		DeviceID string `json:"device_id" jsonschema:"稳定设备 ID（从 list_devices 获取）"`
	}) (*mcp.CallToolResult, any, error) {
		if args.DeviceID == "" {
			return nil, nil, fmt.Errorf("device_id 必填：先调用 list_devices")
		}
		var out struct {
			Services []connectionService `json:"services"`
		}
		if err := gw.Get(ctx, "/api/connections/services?device_id="+url.QueryEscape(args.DeviceID), &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(out)
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name:        "register_device_service",
		Description: "Register one SSH TCP target under an exact stable device ID and the current project. This records an explicitly selected target; it does not remotely scan, execute commands, or open a connection. User confirmation is required.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args connectionServiceArgs) (*mcp.CallToolResult, any, error) {
		var out struct {
			Service connectionService `json:"service"`
		}
		if err := gw.Post(ctx, "/api/connections/services", map[string]any{
			"device_id": args.DeviceID, "name": args.Name, "host": args.Host, "port": args.Port, "protocol": args.Protocol,
		}, &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{"service": out.Service, "message": "服务已登记；此结果不代表设备在线或 TCP 端口可达。"})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name:        "update_device_service",
		Description: "Update one exact service record in the current project. Does not change the legacy global port-mapping table.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args updateDeviceServiceArgs) (*mcp.CallToolResult, any, error) {
		var out struct {
			Service connectionService `json:"service"`
		}
		if err := gw.Put(ctx, "/api/connections/services", map[string]any{
			"service_id": args.ServiceID, "name": args.Name, "host": args.Host, "port": args.Port, "protocol": args.Protocol, "enabled": args.Enabled,
		}, &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(out.Service)
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name:        "scan_device_network",
		Description: "Ask ONE exact device to scan the LAN segment of its own network interface. Requires device_id and user confirmation; the device validates the CIDR against its own NICs. Results are candidates only and are not saved automatically. Never substitutes another online client.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args struct {
		DeviceID string `json:"device_id" jsonschema:"执行扫描的稳定设备 ID"`
		CIDR     string `json:"cidr,omitempty" jsonschema:"可选网段；空 = 该设备自动选中的网卡网段。必须是该设备网卡所在网段"`
	}) (*mcp.CallToolResult, any, error) {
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
		Name:        "test_device_service",
		Description: "Test TCP reachability of one registered SSH endpoint. Both device_id and service_id are required and rechecked in the current project. When that device has a live command channel the probe runs on the device itself (via=device); otherwise the server dials the stored endpoint (via=server). The reply says which one ran, and never claims the device performed a server-side probe. This does not execute remote commands.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args testDeviceServiceArgs) (*mcp.CallToolResult, any, error) {
		if args.DeviceID == "" || args.ServiceID == "" {
			return nil, nil, fmt.Errorf("device_id 和 service_id 都必填")
		}
		var out struct {
			DeviceID  string `json:"device_id"`
			ServiceID string `json:"service_id"`
			Reachable bool   `json:"reachable"`
			Via       string `json:"via,omitempty"`
			Error     string `json:"error,omitempty"`
		}
		if err := gw.Post(ctx, "/api/connections/test", map[string]any{"device_id": args.DeviceID, "service_id": args.ServiceID}, &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(out)
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name:        "delete_device_service",
		Description: "Delete one exact service record from the current project. User confirmation is required; this does not affect the legacy global port-mapping table.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args deleteDeviceServiceArgs) (*mcp.CallToolResult, any, error) {
		if args.ServiceID == "" {
			return nil, nil, fmt.Errorf("service_id 必填：先调用 list_device_services")
		}
		var out map[string]string
		if err := gw.Delete(ctx, "/api/connections/services?service_id="+url.QueryEscape(args.ServiceID), &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{"ok": true, "service_id": args.ServiceID})
		return res, nil, err
	})
}
