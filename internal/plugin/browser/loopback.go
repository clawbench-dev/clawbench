package browser

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"clawbench/internal/model"
	"clawbench/internal/portregistry"
	"clawbench/internal/ws"
)

// 「服务端本机地址」的那一层。
//
// 浏览器跑在用户的桌面客户端里，`127.0.0.1` 指的是**那台电脑**。所以 AI 让
// 浏览器打开 `http://127.0.0.1:3000` 时，客户端会去连它自己，而用户想看的
// 页面常常是长在服务端那台机器上的（Vite、Jupyter、FastAPI…）。
//
// 补法不是让客户端直连服务端，而是复用项目里已有的「端口映射」：建一条
// forward 映射，客户端本地会监听一个端口，通过隧道转到服务端的这个端口。
// 再把地址改写成客户端上的 `http://localhost:本地端口`，浏览器就能开了。
//
// 两个前提：
//   - **两端不在一台机器上**才需要。同一台机器（桌面客户端连本机服务端）时，
//     127.0.0.1 对客户端来说本来就是那台机器，建映射只会多余且把地址改坏。
//   - **端口必须在允许范围内**（端口映射的白名单，默认 1024-65535）。被拒就
//     把原因交给模型，而不是让它拿到一句「拒绝连接」再去猜。

// isLoopbackHost 报告一个 host 是不是「这台机器自己」。
func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimSuffix(h, ".")
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	// 带方括号的 IPv6 字面量（`[::1]`）在 net.ParseIP 那儿解析不出来，
	// hostOf 的裸地址分支已经剥过一次，这里再剥一次兜住直接传进来的。
	if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// loopbackOrigin 描述一个需要改写的「服务端本机地址」。
type loopbackOrigin struct {
	Scheme string
	Port   int
	Path   string
	Query  string
	Frag   string
}

// parseLoopbackURL 解析一个地址；它不是服务端本机地址时返回 ok=false。
//
// 只认 http / https，且 host 必须是回环地址（127.0.0.1 / localhost / ::1 / …）。
// 端口必须写出来：没有端口的 `http://localhost/` 通常是服务端自己那个网页
// 服务，不是用户要的某个端口映射，不猜。
func parseLoopbackURL(raw string) (loopbackOrigin, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return loopbackOrigin{}, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return loopbackOrigin{}, false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return loopbackOrigin{}, false
	}
	if !isLoopbackHost(u.Hostname()) {
		return loopbackOrigin{}, false
	}
	portStr := u.Port()
	if portStr == "" {
		return loopbackOrigin{}, false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return loopbackOrigin{}, false
	}
	return loopbackOrigin{
		Scheme: scheme,
		Port:   port,
		Path:   u.Path,
		Query:  u.RawQuery,
		Frag:   u.Fragment,
	}, true
}

// rewritten 把地址换到客户端本地的那个监听端口上。
//
// host 用 localhost 而不是 127.0.0.1：映射的客户端监听在 loopback 上，两者
// 等价；localhost 是看得懂的写法，出错时页面上那句「拒绝连接」也是对人说的。
func (o loopbackOrigin) rewritten(localPort int) string {
	u := url.URL{
		Scheme:   o.Scheme,
		Host:     net.JoinHostPort("localhost", strconv.Itoa(localPort)),
		Path:     o.Path,
		RawQuery: o.Query,
		Fragment: o.Frag,
	}
	return u.String()
}

// portMapper 建一条端口映射，返回客户端本地监听的那个端口。
type portMapper func(port int, host, name, protocol, direction string) (localPort int, err error)

// portMapperHook 是「怎么建映射」那一件事。
//
// 做成包级变量是为了单测能换掉它：真的建映射要一个跑起来的端口注册表，而
// 这里要测的只是「该不该建、建了以后地址怎么改」。生产里它是
// defaultPortMapper（见 plugin_portregistry.go）。
var portMapperHook = defaultPortMapper

// SetPortMapperForTest 替换建映射的钩子，返回恢复函数。只给测试用。
func SetPortMapperForTest(fn portMapper) func() {
	orig := portMapperHook
	portMapperHook = fn
	return func() { portMapperHook = orig }
}

// errNoProxyRegistry 端口注册表还没建起来（启动失败或测试里没装）。
//
// 拿到它时把地址原样交出去，让客户端自己连着看、把「连不上」原封不动地
// 报回来——那比在这里猜一句更像真话。
var errNoProxyRegistry = errors.New("端口映射服务不可用")

// defaultPortMapper 往端口注册表里登记一条 forward 映射。
//
// 自动创建：这条映射是 AI 打开「服务端本机地址」时替用户补的，用户没在端口
// 映射面板里点过它。登记成 auto，空闲 30 分钟就被回收（见 portregistry 的
// ReapIdleAutoPorts）；用户之后在面板里手动加同一条会把它升成 manual。
func defaultPortMapper(port int, host, name, protocol, direction string) (int, error) {
	if portregistry.ProxyService == nil {
		return 0, errNoProxyRegistry
	}
	return portregistry.ProxyService.RegisterPortWithSource(port, host, name, protocol, direction, model.PortSourceAuto)
}

// hostOf 从 `127.0.0.1:53702` 这样的地址里剥出 host；剥不出返回空串。
func hostOf(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return strings.Trim(addr, "[]")
}

// sameMachine 报告「浏览器主人」是不是就是服务端这台机器。
//
// 依据是 WS 订阅时记下的远端地址（`ws.Manager.ClientRemoteAddr`）：主人在
// 同机时，127.0.0.1 对两边是同一个东西，建映射不但多余，还会把地址改到一
// 个不该出现的本地端口上。拿不到地址（没有订阅、没记地址）按「不在同一台」
// 处理：多建一条映射至少不会错。
func sameMachine(owner string) bool {
	mgr := ws.GetManager()
	if mgr == nil || owner == "" {
		return false
	}
	return isLoopbackHost(hostOf(mgr.ClientRemoteAddr(owner)))
}

// prepareNavigate 看这条 navigate 要不要改写地址，并在需要时建端口映射。
//
// 返回的 string 就是发给客户端的地址；changed=false 表示没改写（原样发）。
// 返回 err 时调用方要把它作为工具错误交给模型——只有一种：这个端口映射不
// 出来（不在白名单里，或注册表拒绝），原样打开必然失败，提前说清比让模型
// 拿着「拒绝连接」去猜要好。
func prepareNavigate(rawURL string) (string, bool, error) {
	origin, ok := parseLoopbackURL(rawURL)
	if !ok {
		return rawURL, false, nil
	}
	if sameMachine(Default().State()) {
		// 客户端与服务端在同一台机器上：127.0.0.1 本来就是那台机器，不用改。
		return rawURL, false, nil
	}
	localPort, err := portMapperHook(origin.Port, "", "浏览器页签", origin.Scheme, model.DirectionForward)
	if err != nil {
		if errors.Is(err, errNoProxyRegistry) {
			return rawURL, false, nil
		}
		return "", false, &navigatePortError{port: origin.Port, err: err}
	}
	if localPort <= 0 {
		// 注册表没给出端口（不该发生）：原样交出，让客户端去试。
		return rawURL, false, nil
	}
	// 地址一定要改，即使端口号没变：改写不只是换端口，也是把 `127.0.0.1`
	// 换成 `localhost` —— 后者才是客户端本地监听的那一端，写死在 127.0.0.1
	// 上的地址在客户端那台机器上未必是同一个东西。
	return origin.rewritten(localPort), true, nil
}

// navigatePortError 是「这个端口映射不出来」的说明。
//
// 单独一个类型是为了让 routes.go 把它变成给模型看的一句话，而不是 500：
// 「这个端口不在允许范围内，换个端口或让用户在端口映射面板里放开它」是
// 模型能据此行动的信息。
type navigatePortError struct {
	port int
	err  error
}

func (e *navigatePortError) Error() string {
	return fmt.Sprintf("端口 %d 没法映射到客户端：%v。请换一个端口，或让用户在「端口映射」里放开它", e.port, e.err)
}

func (e *navigatePortError) Unwrap() error { return e.err }
