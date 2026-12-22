//nolint:goconst // JSON response field names are domain strings, not config constants
package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"clawbench/internal/lanscan"
)

// 端口映射工具：读写设置里「端口映射」那张表（服务端的 portregistry +
// forwarded_ports 表）。
//
// 三条必须守住的事（工具描述里也写明了）：
//
//  1. 只能改映射，改不了隧道线与白名单（allowed_ports）。放宽白名单等于放开
//     整台服务端的端口，一次对话不该有这权力 —— 那三个设置项只在
//     list_port_mappings 里带出来给人看，要改去设置页（那儿有「修改配置」确认框）。
//  2. 删除走确认弹窗（internal/confirm/rules.go 登记了 DELETE /api/proxy/ports），
//     新增 / 修改 / 启停不弹（可逆、改回来就行）。
//  3. direction 必填、不给默认值：forward 的 host 是**服务端**去拨，reverse 的
//     host 是**客户端**去拨。给了默认，模型会一律按正向加，结果是用户客户端内网的
//     设备永远不通，而它向用户报「添加成功」。
func init() {
	register(toolsProxy)
}

type proxyPortWire struct {
	Port      int    `json:"port"`
	LocalPort int    `json:"localPort"`
	Host      string `json:"host"`
	Name      string `json:"name"`
	Protocol  string `json:"protocol"`
	Direction string `json:"direction"`
	Active    bool   `json:"active"`
	Enabled   bool   `json:"enabled"`
}

type proxyPortsWire struct {
	Ports []proxyPortWire `json:"ports"`
}

// sshInfoWire 只取 /api/ssh/info/full 里本工具要用的字段。
type sshInfoWire struct {
	Enabled         bool   `json:"enabled"`
	Port            int    `json:"port"`
	Transport       string `json:"transport"`
	ConnectionStats *struct {
		Connected      bool `json:"connected"`
		ClientCount    int  `json:"clientCount"`
		ActiveChannels int  `json:"activeChannels"`
	} `json:"connectionStats"`
}

// portMappingView 是给模型看的一条映射。
type portMappingView struct {
	LocalPort int    `json:"local_port" jsonschema:"监听端口（这条映射的键：修改/删除/启停都用它）"`
	Port      int    `json:"port" jsonschema:"目标端口（正向 = 服务端拨的端口；反向 = 客户端本地的端口）"`
	Host      string `json:"host" jsonschema:"目标主机（正向 = 服务端去拨；反向 = 客户端去拨；空 = 127.0.0.1）"`
	Direction string `json:"direction" jsonschema:"forward = 服务端拨 host（ssh -L）；reverse = 客户端拨 host（ssh -R）"`
	Protocol  string `json:"protocol" jsonschema:"http 或 https"`
	Name      string `json:"name,omitempty" jsonschema:"用户起的名字"`
	Active    bool   `json:"active" jsonschema:"此刻是否活着"`
	Enabled   bool   `json:"enabled" jsonschema:"是否启用（停用的不转发）"`
}

// tunnelView 是当前隧道状态（模型据此解释「为什么都 active:false」）。
type tunnelView struct {
	Transport string `json:"transport" jsonschema:"服务端选定的传输方式：ssh 或 h2"`
	SSHPort   int    `json:"ssh_port" jsonschema:"SSH 监听端口（transport=ssh 时有效）"`
	Enabled   bool   `json:"ssh_enabled" jsonschema:"SSH 监听是否在跑"`
	Connected bool   `json:"connected" jsonschema:"此刻是否有客户端连着隧道"`
	ClientNum int    `json:"client_count" jsonschema:"连着隧道的客户端数"`
}

type listPortMappingsResult struct {
	Mappings []portMappingView `json:"mappings" jsonschema:"当前全部端口映射"`
	Count    int               `json:"count" jsonschema:"映射数量"`
	Tunnel   tunnelView        `json:"tunnel" jsonschema:"隧道状态"`
}

type addPortMappingArgs struct {
	Port      int    `json:"port" jsonschema:"目标端口（1-65535）"`
	Direction string `json:"direction" jsonschema:"必填：forward（服务端去拨 host，ssh -L）或 reverse（客户端去拨 host，ssh -R）。给客户端内网的设备加映射必须用 reverse"`
	Host      string `json:"host,omitempty" jsonschema:"目标主机，空 = 127.0.0.1。含义随 direction 变：forward 指服务端侧的主机，reverse 指客户端侧的主机"`
	Name      string `json:"name,omitempty" jsonschema:"显示名，例如 dev-server"`
	Protocol  string `json:"protocol,omitempty" jsonschema:"http（默认）或 https"`
}

type addPortMappingResult struct {
	OK        bool   `json:"ok" jsonschema:"是否成功"`
	LocalPort int    `json:"local_port" jsonschema:"实际分配的监听端口（端口被占时会自动换一个，未必等于 port）"`
	Direction string `json:"direction" jsonschema:"这条映射的方向"`
	Message   string `json:"message" jsonschema:"给模型看的一句话结果"`
}

type updatePortMappingArgs struct {
	LocalPort int    `json:"local_port" jsonschema:"要改的那条映射的监听端口（从 list_port_mappings 取）"`
	Port      int    `json:"port,omitempty" jsonschema:"新的目标端口；0 表示不改"`
	Host      string `json:"host,omitempty" jsonschema:"新的目标主机；不传表示不改"`
	Name      string `json:"name,omitempty" jsonschema:"新的显示名；不传表示不改"`
	Protocol  string `json:"protocol,omitempty" jsonschema:"新的协议（http/https）；不传表示不改"`
}

type updatePortMappingResult struct {
	OK      bool             `json:"ok" jsonschema:"是否成功"`
	Mapping *portMappingView `json:"mapping,omitempty" jsonschema:"改完之后的这条映射"`
	Message string           `json:"message" jsonschema:"给模型看的一句话结果"`
}

type deletePortMappingArgs struct {
	LocalPort int `json:"local_port" jsonschema:"要删除的那条映射的监听端口（从 list_port_mappings 取）"`
}

type setPortMappingEnabledArgs struct {
	LocalPort int  `json:"local_port" jsonschema:"要启停的那条映射的监听端口"`
	Enabled   bool `json:"enabled" jsonschema:"true = 启用转发，false = 停用"`
}

type setPortMappingEnabledResult struct {
	OK      bool   `json:"ok" jsonschema:"是否成功"`
	Message string `json:"message" jsonschema:"给模型看的一句话结果"`
}

type detectedPortView struct {
	Port        int    `json:"port" jsonschema:"端口号"`
	Protocol    string `json:"protocol" jsonschema:"http / https / other"`
	ProcessName string `json:"process_name,omitempty" jsonschema:"占着这个端口的进程名"`
	ProcessArgs string `json:"process_args,omitempty" jsonschema:"进程的部分命令行"`
}

type scanServerPortsResult struct {
	Ports   []detectedPortView `json:"ports" jsonschema:"服务端本机在监听的端口"`
	Count   int                `json:"count" jsonschema:"数量"`
	Message string             `json:"message" jsonschema:"给模型看的一句话结果"`
}

type scanLanDevicesArgs struct {
	Where string `json:"where,omitempty" jsonschema:"由谁去扫：server（默认，服务端自己所在的网段）或 client（一台在线客户端所在的网段）"`
	CIDR  string `json:"cidr,omitempty" jsonschema:"网段，例如 192.168.1.0/24；空 = 自动选中的那张网卡的网段。必须是某张网卡所在网段，不接受任意网段"`
}

func toolsProxy(srv *mcp.Server, gw *Gateway) { //nolint:gocognit,gocyclo // many independent branches; splitting would scatter the shared validation flow
	addTool(srv, &mcp.Tool{
		Name: "list_port_mappings",
		Description: "List every port mapping (local port, target port, host, direction, protocol, enabled, active) " +
			"plus the current tunnel status. Call this before changing anything: every other port tool is keyed by " +
			"the mapping's local_port. Semantics of the fields: a `forward` mapping (ssh -L) has the SERVER dial " +
			"`host:port`; a `reverse` mapping (ssh -R) has the CLIENT dial `host:port`. The allowed port range and the " +
			"transport wire (ssh / h2) are server settings and are NOT editable through these tools — send the user to " +
			"the settings page for those.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		var ports proxyPortsWire
		if err := gw.Get(ctx, "/api/proxy/ports", &ports); err != nil {
			return nil, nil, err
		}
		var info sshInfoWire
		if err := gw.Get(ctx, "/api/ssh/info/full", &info); err != nil {
			return nil, nil, err
		}
		out := listPortMappingsResult{
			Mappings: make([]portMappingView, 0, len(ports.Ports)),
			Count:    len(ports.Ports),
			Tunnel: tunnelView{
				Transport: info.Transport,
				SSHPort:   info.Port,
				Enabled:   info.Enabled,
			},
		}
		if info.ConnectionStats != nil {
			out.Tunnel.Connected = info.ConnectionStats.Connected
			out.Tunnel.ClientNum = info.ConnectionStats.ClientCount
		}
		for _, p := range ports.Ports {
			out.Mappings = append(out.Mappings, portMappingView{
				LocalPort: p.LocalPort, Port: p.Port, Host: p.Host, Direction: p.Direction,
				Protocol: p.Protocol, Name: p.Name, Active: p.Active, Enabled: p.Enabled,
			})
		}
		res, err := textResult(out)
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "add_port_mapping",
		Description: "Add one port mapping. `direction` is required and has no default: `forward` makes the SERVER " +
			"dial host:port (ssh -L); `reverse` makes the CLIENT dial host:port (ssh -R). A device on the client's " +
			"own LAN must be `reverse` — putting it in a forward mapping registers fine, never connects, and reports " +
			"success. Ports outside the server's allowed range are rejected (403).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args addPortMappingArgs) (*mcp.CallToolResult, any, error) {
		direction, err := normalizeDirectionArg(args.Direction)
		if err != nil {
			return nil, nil, err
		}
		var out struct {
			Status    string `json:"status"`
			LocalPort int    `json:"localPort"`
		}
		err = gw.Post(ctx, "/api/proxy/ports", map[string]any{
			"port":      args.Port,
			"host":      args.Host,
			"name":      args.Name,
			"protocol":  args.Protocol,
			"direction": direction,
		}, &out)
		if err != nil {
			return nil, nil, err
		}
		msg := fmt.Sprintf("已添加端口映射：%s 监听 %d（目标 %s）", direction, out.LocalPort, targetLabel(args.Host, args.Port))
		if out.LocalPort != args.Port {
			msg += fmt.Sprintf("；目标端口是 %d，但监听端口分配到了 %d", args.Port, out.LocalPort)
		}
		res, err := textResult(addPortMappingResult{
			OK: true, LocalPort: out.LocalPort, Direction: direction, Message: msg,
		})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "update_port_mapping",
		Description: "Change an existing port mapping (target port / host / name / protocol). Keyed by local_port " +
			"(the listening port from list_port_mappings). Fields you do not pass keep their current value. The " +
			"direction of a mapping is fixed — flip it by deleting and re-adding.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args updatePortMappingArgs) (*mcp.CallToolResult, any, error) {
		current, err := findPortMapping(ctx, gw, args.LocalPort)
		if err != nil {
			return nil, nil, err
		}
		port := current.Port
		if args.Port > 0 {
			port = args.Port
		}
		host := current.Host
		if strings.TrimSpace(args.Host) != "" {
			host = strings.TrimSpace(args.Host)
		}
		name := current.Name
		if args.Name != "" {
			name = args.Name
		}
		protocol := current.Protocol
		if args.Protocol != "" {
			protocol = args.Protocol
		}
		err = gw.Put(ctx, "/api/proxy/ports", map[string]any{
			"localPort": args.LocalPort,
			"port":      port,
			"host":      host,
			"name":      name,
			"protocol":  protocol,
			"direction": current.Direction,
		}, nil)
		if err != nil {
			return nil, nil, err
		}
		after, err := findPortMapping(ctx, gw, args.LocalPort)
		if err != nil {
			// 改成功了但读不回来：不把整次操作算失败，只说清结果没能回读。
			res, rerr := textResult(updatePortMappingResult{OK: true, Message: "已修改，但回读失败，请再 list 一次确认"})
			return res, nil, rerr
		}
		res, rerr := textResult(updatePortMappingResult{
			OK: true, Mapping: &after,
			Message: fmt.Sprintf("已修改端口映射 %d: %s → %s", after.LocalPort, after.Direction, targetLabel(after.Host, after.Port)),
		})
		return res, nil, rerr
	})

	addTool(srv, &mcp.Tool{
		Name: "delete_port_mapping",
		Description: "Delete one port mapping by local_port. Destructive: the user is asked to confirm before it " +
			"runs (403 = declined, 409 = timed out/away; blocks up to ~2 min). There is no 'clear all' tool — delete " +
			"one at a time so the user can see each mapping.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args deletePortMappingArgs) (*mcp.CallToolResult, any, error) {
		if args.LocalPort <= 0 {
			return nil, nil, fmt.Errorf("local_port 必填（从 list_port_mappings 取）")
		}
		err := gw.Delete(ctx, fmt.Sprintf("/api/proxy/ports?port=%d", args.LocalPort), nil)
		if err != nil {
			return nil, nil, err
		}
		res, rerr := textResult(map[string]any{
			"ok":      true,
			"message": fmt.Sprintf("已删除端口映射 %d", args.LocalPort),
		})
		return res, nil, rerr
	})

	addTool(srv, &mcp.Tool{
		Name: "set_port_mapping_enabled",
		Description: "Enable or disable an existing port mapping by local_port. Disabling stops forwarding (the " +
			"entry stays in the list); enabling restores it. Reversible, so no confirmation is asked.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args setPortMappingEnabledArgs) (*mcp.CallToolResult, any, error) {
		if args.LocalPort <= 0 {
			return nil, nil, fmt.Errorf("local_port 必填（从 list_port_mappings 取）")
		}
		err := gw.Put(ctx, "/api/proxy/ports/enabled", map[string]any{
			"localPort": args.LocalPort,
			"enabled":   args.Enabled,
		}, nil)
		if err != nil {
			return nil, nil, err
		}
		state := "停用"
		if args.Enabled {
			state = "启用"
		}
		res, rerr := textResult(setPortMappingEnabledResult{
			OK: true, Message: fmt.Sprintf("已%s端口映射 %d", state, args.LocalPort),
		})
		return res, nil, rerr
	})

	addTool(srv, &mcp.Tool{
		Name: "scan_server_ports",
		Description: "List the TCP ports the SERVER machine is currently listening on (port, protocol, process " +
			"name). Read-only. Use it to find something worth mapping. It scans the server only — for devices on " +
			"the local network use scan_lan_devices.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		var out struct {
			Ports []struct {
				Port        int    `json:"port"`
				Protocol    string `json:"protocol"`
				ProcessName string `json:"processName"`
				ProcessArgs string `json:"processArgs"`
			} `json:"ports"`
		}
		if err := gw.Get(ctx, "/api/proxy/detect", &out); err != nil {
			return nil, nil, err
		}
		views := make([]detectedPortView, 0, len(out.Ports))
		for _, p := range out.Ports {
			views = append(views, detectedPortView{
				Port: p.Port, Protocol: p.Protocol, ProcessName: p.ProcessName, ProcessArgs: p.ProcessArgs,
			})
		}
		msg := fmt.Sprintf("服务端本机有 %d 个监听端口", len(views))
		if len(views) == 0 {
			msg = "服务端本机没扫到监听端口"
		}
		res, rerr := textResult(scanServerPortsResult{Ports: views, Count: len(views), Message: msg})
		return res, nil, rerr
	})

	addTool(srv, &mcp.Tool{
		Name: "scan_lan_devices",
		Description: "Scan a local network for devices (TCP connect probe on a fixed list of common ports). " +
			"`where=server` scans the network the server is on; `where=client` asks an online client to scan the " +
			"network the server cannot see (the client's own LAN) — that needs the ClawBench app open. Only a subnet " +
			"one of the machine's own NICs is on is allowed, never an arbitrary range. The user is asked to confirm " +
			"before every scan (403 = declined, 409 = no client / timeout). Returns devices with the ports they " +
			"answered on; a `truncated` result means the time budget ran out or the subnet is wider than /24. " +
			"To expose a discovered device through a mapping, add a REVERSE mapping (client dials it).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args scanLanDevicesArgs) (*mcp.CallToolResult, any, error) {
		where := strings.ToLower(strings.TrimSpace(args.Where))
		if where == "" {
			where = "server"
		}
		if where != "server" && where != "client" {
			return nil, nil, fmt.Errorf("where 只能是 server 或 client")
		}
		var res lanscan.Result
		if err := gw.Post(ctx, "/api/proxy/lan-scan", map[string]any{
			"where": where,
			"cidr":  args.CIDR,
		}, &res); err != nil {
			return nil, nil, err
		}
		out, err := textResult(res)
		return out, nil, err
	})
}

// normalizeDirectionArg 校验 direction 必填，且只能是 forward / reverse。
//
// 刻意不「空值当 forward」：给了默认，模型会一律按正向加，用户客户端内网的设备
// 就永远不通，而模型报的是成功。
func normalizeDirectionArg(direction string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(direction)) {
	case "forward":
		return "forward", nil
	case "reverse":
		return "reverse", nil
	case "":
		return "", fmt.Errorf("direction 必填：forward（服务端拨 host）或 reverse（客户端拨 host）；给客户端内网的设备加映射必须用 reverse")
	default:
		return "", fmt.Errorf("direction 只能是 forward 或 reverse，收到的是 %q", direction)
	}
}

// targetLabel 拼 "host:port"（host 空时显示 127.0.0.1），用在给模型的说明里。
func targetLabel(host string, port int) string {
	if strings.TrimSpace(host) == "" {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("%s:%d", host, port)
}

// findPortMapping 读一次端口列表，挑出 localPort 那一条。
func findPortMapping(ctx context.Context, gw *Gateway, localPort int) (portMappingView, error) {
	var ports proxyPortsWire
	if err := gw.Get(ctx, "/api/proxy/ports", &ports); err != nil {
		return portMappingView{}, err
	}
	for _, p := range ports.Ports {
		if p.LocalPort == localPort {
			return portMappingView{
				LocalPort: p.LocalPort, Port: p.Port, Host: p.Host, Direction: p.Direction,
				Protocol: p.Protocol, Name: p.Name, Active: p.Active, Enabled: p.Enabled,
			}, nil
		}
	}
	return portMappingView{}, fmt.Errorf("没有监听端口为 %d 的映射（先用 list_port_mappings 看一遍）", localPort)
}
