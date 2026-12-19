package browser

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/portregistry"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// swapWSManagerForTest 换掉进程级 WS 管理器，并按 clientID → 远端地址建好
// 订阅（browser 的判断只读这一个字段）。
func swapWSManagerForTest(t *testing.T, clients map[string]string) func() {
	t.Helper()
	mgr := ws.NewManagerForTest()
	for id, addr := range clients {
		ws.SeedSubscriptionForTest(mgr, id, addr)
	}
	orig := ws.GetManager()
	ws.SetManagerForTest(mgr)
	return func() { ws.SetManagerForTest(orig) }
}

// waitForCommand 等「客户端」收到第一条命令。
func waitForCommand(t *testing.T, sent *sentCommands) {
	t.Helper()
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)
}

func TestIsLoopbackHost(t *testing.T) {
	yes := []string{"127.0.0.1", "localhost", "LOCALHOST", "localhost.", "::1", "127.1.2.3", "app.localhost", "[::1]"}
	for _, h := range yes {
		assert.True(t, isLoopbackHost(h), "%q 应当算本机", h)
	}
	no := []string{"", "example.com", "192.168.1.1", "10.0.0.1", "0.0.0.0", "localhost.example.com"}
	for _, h := range no {
		assert.False(t, isLoopbackHost(h), "%q 不该算本机", h)
	}
}

func TestParseLoopbackURL(t *testing.T) {
	o, ok := parseLoopbackURL("http://127.0.0.1:3000/a/b?x=1#frag")
	require.True(t, ok)
	assert.Equal(t, "http", o.Scheme)
	assert.Equal(t, 3000, o.Port)
	assert.Equal(t, "/a/b", o.Path)
	assert.Equal(t, "x=1", o.Query)
	assert.Equal(t, "frag", o.Frag)

	o, ok = parseLoopbackURL("https://localhost:8443/")
	require.True(t, ok)
	assert.Equal(t, "https", o.Scheme)
	assert.Equal(t, 8443, o.Port)

	// 没有端口的不猜：`http://localhost/` 通常是服务端自己那个网页服务。
	_, ok = parseLoopbackURL("http://localhost/")
	assert.False(t, ok)

	// 非回环地址不改写。
	_, ok = parseLoopbackURL("https://example.com:443/x")
	assert.False(t, ok)

	// 只认 http / https。
	_, ok = parseLoopbackURL("ftp://127.0.0.1:21/")
	assert.False(t, ok)
	_, ok = parseLoopbackURL("file:///etc/passwd")
	assert.False(t, ok)

	// 坏输入不炸。
	for _, raw := range []string{"", "   ", "127.0.0.1:3000", "http://", "http://127.0.0.1:99999/"} {
		_, ok = parseLoopbackURL(raw)
		assert.False(t, ok, "%q 不该算有效的本机地址", raw)
	}
}

func TestLoopbackOrigin_Rewritten(t *testing.T) {
	o, ok := parseLoopbackURL("http://127.0.0.1:3000/a?x=1#frag")
	require.True(t, ok)
	assert.Equal(t, "http://localhost:13000/a?x=1#frag", o.rewritten(13000))

	o, ok = parseLoopbackURL("https://127.0.0.1:8080")
	require.True(t, ok)
	assert.Equal(t, "https://localhost:18080", o.rewritten(18080))
}

func TestHostOf(t *testing.T) {
	assert.Equal(t, "127.0.0.1", hostOf("127.0.0.1:53702"))
	assert.Equal(t, "::1", hostOf("[::1]:53702"))
	assert.Equal(t, "::1", hostOf("::1"))
	assert.Equal(t, "127.0.0.1", hostOf("127.0.0.1"))
	assert.Equal(t, "", hostOf(""))
	assert.Equal(t, "", hostOf("   "))
}

// 同一台机器时不该建映射：127.0.0.1 对客户端来说本来就是那台机器。
func TestPrepareNavigate_SameMachineDoesNotRewrite(t *testing.T) {
	withBroker(t)
	// broker 没有主人 → sameMachine 读不到地址 → 按「不在同一台」处理。
	// 这里直接验「主人连在本机上」的判定给 false。
	assert.True(t, isLoopbackHost(hostOf("127.0.0.1:40000")))

	mapped := 0
	restore := SetPortMapperForTest(func(int, string, string, string, string) (int, error) {
		mapped++
		return 0, nil
	})
	defer restore()

	// 没有主人时走「不在同一台」那条路，所以这里只验证同机判定本身。
	assert.False(t, sameMachine(""))
	assert.False(t, sameMachine("no-such-client"))
	assert.Zero(t, mapped, "只是问 sameMachine，不该去建映射")
}

func TestPrepareNavigate_NonLoopbackIsUntouched(t *testing.T) {
	mapped := 0
	restore := SetPortMapperForTest(func(int, string, string, string, string) (int, error) {
		mapped++
		return 0, nil
	})
	defer restore()

	got, changed, err := prepareNavigate("https://example.com/a")
	require.NoError(t, err)
	assert.Zero(t, mapped, "公网地址不该建端口映射")
	assert.False(t, changed)
	assert.Equal(t, "https://example.com/a", got)
}

// 跨机器 + 本机地址：建一条 forward 映射，地址改到客户端本地端口上。
func TestPrepareNavigate_RewritesLoopbackToLocalPort(t *testing.T) {
	withBroker(t)

	var gotArgs []any
	restore := SetPortMapperForTest(func(port int, host, name, protocol, direction string) (int, error) {
		gotArgs = []any{port, host, name, protocol, direction}
		return 13000, nil
	})
	defer restore()

	got, changed, err := prepareNavigate("http://127.0.0.1:3000/a?x=1")
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, "http://localhost:13000/a?x=1", got)
	require.Len(t, gotArgs, 5)
	assert.Equal(t, 3000, gotArgs[0])
	assert.Equal(t, "", gotArgs[1])
	assert.Equal(t, "http", gotArgs[3])
	assert.Equal(t, "forward", gotArgs[4])
}

// 端口没变（本地直接监听在原端口上）时不改地址。
// 端口号没变（注册表按目标端口原样分配，很常见）时，地址仍然要改：改写的
// 一半意义是把 host 从 127.0.0.1 换成 localhost —— 那才是客户端本地监听的
// 那一端。两者端口相同不代表它是同一个地址。
func TestPrepareNavigate_SamePortStillRewritesHost(t *testing.T) {
	withBroker(t)
	restore := SetPortMapperForTest(func(int, string, string, string, string) (int, error) {
		return 3000, nil
	})
	defer restore()

	got, changed, err := prepareNavigate("http://127.0.0.1:3000/")
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, "http://localhost:3000/", got)
}

// 端口映射被拒（不在白名单里）：给出能行动的理由，而不是让模型拿到
// 「拒绝连接」去猜。
func TestPrepareNavigate_PortRefusedGivesActionableError(t *testing.T) {
	withBroker(t)
	restore := SetPortMapperForTest(func(int, string, string, string, string) (int, error) {
		return 0, errors.New("port 22 is not in the allowed range")
	})
	defer restore()

	_, changed, err := prepareNavigate("http://127.0.0.1:22/")
	require.Error(t, err)
	assert.False(t, changed)
	var pe *navigatePortError
	require.True(t, errors.As(err, &pe))
	assert.Contains(t, err.Error(), "22")
	assert.Contains(t, err.Error(), "端口映射")
}

// 没有端口注册表（启动失败/测试里没装）：原样交出，让客户端自己去试。
func TestPrepareNavigate_NoRegistryFallsBackToOriginal(t *testing.T) {
	withBroker(t)
	restore := SetPortMapperForTest(func(int, string, string, string, string) (int, error) {
		return 0, errNoProxyRegistry
	})
	defer restore()

	got, changed, err := prepareNavigate("http://127.0.0.1:3000/")
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, "http://127.0.0.1:3000/", got)
}

// 同机时不该建映射。（用真实的 ws.Manager 记录主人地址的那条路。）
func TestSameMachine_TrueWhenOwnerConnectedFromLoopback(t *testing.T) {
	restore := swapWSManagerForTest(t, map[string]string{"local": "127.0.0.1:40000"})
	defer restore()

	assert.True(t, sameMachine("local"))
}

func TestSameMachine_FalseWhenOwnerConnectedFromAnotherMachine(t *testing.T) {
	restore := swapWSManagerForTest(t, map[string]string{"remote": "192.168.1.50:40000"})
	defer restore()

	assert.False(t, sameMachine("remote"))
}

// 主人地址未知（handler 没记，或订阅根本没建）时按「不在同一台」处理：
// 多建一条映射至少不会错，少建一条会让页面直接打不开。
func TestSameMachine_UnknownAddressIsNotSame(t *testing.T) {
	assert.False(t, sameMachine(""))
	assert.False(t, sameMachine("no-such-client"))
}

// 在同机的情况下 navigate 不该改写地址。
func TestPrepareNavigate_SameMachineSkipsMapping(t *testing.T) {
	b, _ := withBroker(t)
	b.Claim("local")
	restoreMgr := swapWSManagerForTest(t, map[string]string{"local": "127.0.0.1:40000"})
	defer restoreMgr()

	mapped := 0
	restore := SetPortMapperForTest(func(int, string, string, string, string) (int, error) {
		mapped++
		return 0, nil
	})
	defer restore()

	got, changed, err := prepareNavigate("http://127.0.0.1:3000/")
	require.NoError(t, err)
	assert.Zero(t, mapped, "同机时不该建端口映射")
	assert.False(t, changed)
	assert.Equal(t, "http://127.0.0.1:3000/", got)
}

// serveExec 这条路上：navigate 带本机地址时，发给客户端的命令里 url 已经被
// 改写（或没改写），而不是原样透传。
func TestServeExec_NavigateRewritesLoopbackURL(t *testing.T) {
	b, sent := withBroker(t)
	b.Claim("dev-1")
	defer tokenForTest(t)()

	restore := SetPortMapperForTest(func(int, string, string, string, string) (int, error) {
		return 13000, nil
	})
	defer restore()

	done := make(chan struct{})
	go func() {
		defer close(done)
		rec := httptest.NewRecorder()
		serveExec(rec, postJSONWithMCPToken(
			`{"name":"navigate","args":{"url":"http://127.0.0.1:3000/a"}}`))
	}()

	waitForCommand(t, sent)
	cmd := sent.at(0)
	assert.Equal(t, "navigate", cmd.Name)
	assert.Equal(t, "http://localhost:13000/a", cmd.Args["url"])
	require.NoError(t, b.Resolve(Result{ID: cmd.ID, OK: true, Text: "ok"}))
	<-done
}

// navigate 之外的动作原样透传（不碰 args）。
func TestServeExec_NonNavigateArgsUntouched(t *testing.T) {
	b, sent := withBroker(t)
	b.Claim("dev-1")
	defer tokenForTest(t)()

	mapped := 0
	restore := SetPortMapperForTest(func(int, string, string, string, string) (int, error) {
		mapped++
		return 0, nil
	})
	defer restore()

	done := make(chan struct{})
	go func() {
		defer close(done)
		rec := httptest.NewRecorder()
		serveExec(rec, postJSONWithMCPToken(
			`{"name":"type","args":{"ref":"r1","text":"http://127.0.0.1:3000"}}`))
	}()

	waitForCommand(t, sent)
	cmd := sent.at(0)
	assert.Equal(t, "type", cmd.Name)
	assert.Equal(t, "http://127.0.0.1:3000", cmd.Args["text"])
	assert.Zero(t, mapped, "非 navigate 动作不该建端口映射")
	require.NoError(t, b.Resolve(Result{ID: cmd.ID, OK: true, Text: "ok"}))
	<-done
}

// 端口的映射不出来时，工具拿到 409 + 一句能行动的话（不是 500，也不是
// 「拒绝连接」）。
func TestServeExec_NavigatePortRefusedIsConflict(t *testing.T) {
	b, _ := withBroker(t)
	b.Claim("dev-1")
	defer tokenForTest(t)()

	restore := SetPortMapperForTest(func(int, string, string, string, string) (int, error) {
		return 0, errors.New("port 22 is not in the allowed range")
	})
	defer restore()

	rec := httptest.NewRecorder()
	serveExec(rec, postJSONWithMCPToken(
		`{"name":"navigate","args":{"url":"http://127.0.0.1:22/"}}`))
	assert.Equal(t, 409, rec.Code)
	assert.Contains(t, rec.Body.String(), "22")
}

// 用真实的端口注册表走一遍：真注册一条映射，改写后的地址是客户端真正会
// 监听的端口（注册表按目标端口优先分配，没被占用就是同一个端口）。
//
// 用假钩子只能验「该不该建」，这一条验「建了之后地址对不对」——两者之间
// 还有一个真实注册表，它的行为（幂等、端口分配、白名单）是地址的来源。
func TestPrepareNavigate_WithRealPortRegistry(t *testing.T) {
	withBroker(t)

	orig := portregistry.ProxyService
	portregistry.ProxyService = portregistry.NewProxyRegistry(0)
	t.Cleanup(func() {
		portregistry.ProxyService.Stop()
		portregistry.ProxyService = orig
	})

	// 挑一个当前没人用的端口：注册表会优先按目标端口分配，被占用才换。
	port := 0
	for p := 41000; p < 42000; p++ {
		ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p))
		if err != nil {
			continue
		}
		_ = ln.Close()
		port = p
		break
	}
	require.NotZero(t, port, "找不到空闲端口，这条测试造不出来")

	raw := "http://127.0.0.1:" + strconv.Itoa(port) + "/x?y=1"
	got, changed, err := prepareNavigate(raw)
	require.NoError(t, err)
	require.True(t, changed, "跨机器时本机地址应当被改写")

	// 地址换到了注册表分配的那个本地端口（端口空闲时注册表按目标端口原样
	// 分配，所以这里两者可能相同——变化的是 host，从 127.0.0.1 变成
	// localhost，这是客户端本地监听那一端）。
	u, err := url.Parse(got)
	require.NoError(t, err)
	assert.Equal(t, "localhost", u.Hostname())
	assert.Equal(t, "/x", u.Path)
	assert.Equal(t, "y=1", u.RawQuery)
	localPort, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	assert.Equal(t, port, localPort, "空闲端口的映射按目标端口原样分配")

	// 注册表里确实多了一条 forward 映射，且指回原来的端口。
	found := false
	for _, p := range portregistry.ProxyService.ListPorts() {
		if p.Port == port && p.Direction == "forward" && p.LocalPort == localPort {
			found = true
		}
	}
	assert.True(t, found, "注册表里应当有这条映射")

	// 这条映射是 AI 替用户补的，不是用户在面板里点的：必须登记成 auto，
	// 空闲 30 分钟后才回收得掉（见 portregistry.ReapIdleAutoPorts）。
	for _, p := range portregistry.ProxyService.ListPorts() {
		if p.Port == port {
			assert.Equal(t, model.PortSourceAuto, p.Source, "浏览器补的映射必须标记为自动创建")
		}
	}
}

// 没有在线的主人时不建端口映射：那条映射会留在注册表里，而用户从来没要过它
// （命令本身也会因为「没有客户端」失败）。
func TestServeExec_NoLiveOwnerDoesNotCreateMapping(t *testing.T) {
	b, _ := withBroker(t)
	b.Claim("dev-1")
	defer tokenForTest(t)()

	// 让主人掉线（认领还在，但设备离线）。
	b.SetHooksForTest(func(string) bool { return false }, nil)

	mapped := 0
	restore := SetPortMapperForTest(func(int, string, string, string, string) (int, error) {
		mapped++
		return 13000, nil
	})
	defer restore()

	rec := httptest.NewRecorder()
	serveExec(rec, postJSONWithMCPToken(
		`{"name":"navigate","args":{"url":"http://127.0.0.1:3000/"}}`))
	assert.Equal(t, http.StatusConflict, rec.Code, "没有在线客户端时应当报 409")
	assert.Zero(t, mapped, "没有在线客户端时不该建端口映射")
}

// 有在线的主人时才建（对照上面那条）。
func TestServeExec_LiveOwnerCreatesMapping(t *testing.T) {
	b, sent := withBroker(t)
	b.Claim("dev-1")
	defer tokenForTest(t)()

	mapped := 0
	restore := SetPortMapperForTest(func(int, string, string, string, string) (int, error) {
		mapped++
		return 13000, nil
	})
	defer restore()

	done := make(chan struct{})
	go func() {
		defer close(done)
		rec := httptest.NewRecorder()
		serveExec(rec, postJSONWithMCPToken(
			`{"name":"navigate","args":{"url":"http://127.0.0.1:3000/"}}`))
	}()

	waitForCommand(t, sent)
	cmd := sent.at(0)
	assert.Equal(t, 1, mapped, "有在线主人时应当建端口映射")
	assert.Equal(t, "http://localhost:13000/", cmd.Args["url"])
	require.NoError(t, b.Resolve(Result{ID: cmd.ID, OK: true, Text: "ok"}))
	<-done
}
