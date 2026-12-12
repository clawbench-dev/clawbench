package handler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"clawbench/internal/apphost"
)

// 出站访问（net.fetch）的执行器与受限客户端。
//
// 这一份代码是"应用能访问哪些外部地址"的唯一执行点。它做三件事，缺一不可：
//
//  1. 按服务名查清单，应用报不出新地址；
//  2. 拼路径时挡掉越界片段；
//  3. **拨号时按解析后的 IP 再判一次**——只查清单挡不住 DNS rebinding。
//
// 第 3 点是有先例的：我们调研过的 deepseek-harness 在 policy.ts 里写着"会做
// 公网地址解析与连接钉扎"，实际那一步是空的。注释写了策略、代码没实现，比不写
// 更危险——所以这里把它放在 DialContext 里，而不是放在请求前的一次检查里。

const (
	// outboundRequestBodyLimit 是应用能提交的请求体上限。
	// 与 /invoke 的 1MB 一致：这个口子是"访问一个服务"，不是"传文件"。
	outboundRequestBodyLimit = 1 << 20
	// outboundResponseBodyLimit 是读回来的响应体上限。
	// 超了截断而不是报错，与 file.read 同一套口径。
	outboundResponseBodyLimit = 1 << 20
	// outboundTimeout 是单次出站的总超时。
	outboundTimeout = 30 * time.Second
)

// outboundRequest 是 net.fetch 的调用参数。
type outboundRequest struct {
	Service string            `json:"service"`
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Query   map[string]string `json:"query"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

// outboundPlan 是一次出站请求的全部已校验参数。
//
// 把"校验"与"发出去"分成两步，是为了让每一步都能单独读：哪一条不合法、
// 为什么拒，都集中在 resolveOutbound 里；真正的网络交互只在 doOutbound 里。
type outboundPlan struct {
	service string
	method  string
	target  *url.URL
	headers map[string]string
	body    string
}

// execNetFetch 按清单里声明的地址发出一次请求，把结果原样带回。
func execNetFetch(c *appCall) error {
	var p outboundRequest
	if !decodeCapabilityPayload(c, &p) {
		return nil
	}
	plan, ok := resolveOutbound(c, p)
	if !ok {
		return nil
	}
	return doOutbound(c, plan)
}

// resolveOutbound 把调用参数按清单校验一遍，产出一份可以直接发出去的请求描述。
//
// 任何一条不合法都直接写响应并返回 false——调用方只需要判断"还该不该继续"。
func resolveOutbound(c *appCall, p outboundRequest) (outboundPlan, bool) {
	service := strings.TrimSpace(p.Service)
	if service == "" {
		writeLocalizedErrorf(c.Response, c.Request, http.StatusBadRequest, "MissingOutboundService")
		return outboundPlan{}, false
	}

	// 清单里没有这个名字就是 403：与"能力没声明"同一套口径，不区分
	// "没这个服务"和"不许用"，免得变成名字的探测器。
	svc, ok := lookupOutbound(c.Manifest, service)
	if !ok {
		writeJSON(c.Response, http.StatusForbidden, map[string]string{
			strReqError: fmt.Sprintf("service %q is not declared in the app manifest outbound section", service),
		})
		return outboundPlan{}, false
	}

	method, ok := outboundMethod(svc, p.Method)
	if !ok {
		writeJSON(c.Response, http.StatusForbidden, map[string]string{
			strReqError: fmt.Sprintf("method %q is not allowed for service %q (allowed: %s)",
				p.Method, service, strings.Join(effectiveMethods(svc), ", ")),
		})
		return outboundPlan{}, false
	}

	target, err := buildOutboundURL(svc, p.Path, p.Query)
	if err != nil {
		writeJSON(c.Response, http.StatusForbidden, map[string]string{strReqError: err.Error()})
		return outboundPlan{}, false
	}

	headers, err := allowedOutboundHeaders(svc, p.Headers)
	if err != nil {
		writeJSON(c.Response, http.StatusForbidden, map[string]string{strReqError: err.Error()})
		return outboundPlan{}, false
	}

	if len(p.Body) > outboundRequestBodyLimit {
		writeJSON(c.Response, http.StatusRequestEntityTooLarge, map[string]string{
			strReqError: fmt.Sprintf("request body exceeds %d bytes", outboundRequestBodyLimit),
		})
		return outboundPlan{}, false
	}

	if !outboundLimiter.allow(c.AppID, service) {
		c.Response.Header().Set("Retry-After", "60")
		writeJSON(c.Response, http.StatusTooManyRequests, map[string]string{
			strReqError: "too many outbound calls; retry later",
		})
		return outboundPlan{}, false
	}

	return outboundPlan{service: service, method: method, target: target, headers: headers, body: p.Body}, true
}

// doOutbound 发出请求并把状态码 / 响应头 / 响应体原样写回。
func doOutbound(c *appCall, plan outboundPlan) error {
	ctx, cancel := context.WithTimeout(c.Request.Context(), outboundTimeout)
	defer cancel()

	var bodyReader io.Reader
	if plan.body != "" {
		bodyReader = strings.NewReader(plan.body)
	}
	req, err := http.NewRequestWithContext(ctx, plan.method, plan.target.String(), bodyReader)
	if err != nil {
		writeJSON(c.Response, http.StatusBadRequest, map[string]string{strReqError: "cannot build request: " + err.Error()})
		return nil
	}
	for k, v := range plan.headers {
		req.Header.Set(k, v)
	}
	// 平台自己的身份头一律不带出去：那是"平台"跟应用说的话，
	// 不该顺手转给第三方。
	stripPlatformHeaders(req.Header)

	resp, err := outboundClient().Do(req)
	if err != nil {
		// 超时与"连不上"分开报：应用要能告诉用户"对方太慢"还是"它拒绝了我"。
		if errors.Is(err, context.DeadlineExceeded) || isTimeout(err) {
			writeJSON(c.Response, http.StatusGatewayTimeout, map[string]string{
				strReqError: fmt.Sprintf("service %q did not answer within %s", plan.service, outboundTimeout),
			})
			return nil
		}
		writeJSON(c.Response, http.StatusBadGateway, map[string]string{
			strReqError: fmt.Sprintf("service %q is unreachable: %v", plan.service, err),
		})
		return nil
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, outboundResponseBodyLimit+1))
	if err != nil {
		writeJSON(c.Response, http.StatusBadGateway, map[string]string{
			strReqError: "failed reading the response: " + err.Error(),
		})
		return nil
	}
	truncated := false
	if len(data) > outboundResponseBodyLimit {
		data = data[:outboundResponseBodyLimit]
		truncated = true
	}

	// 响应原样返回，平台不解析。应用把它当 HTML 塞进页面的风险由应用自己承担——
	// 这条写进了开发文档。
	writeJSON(c.Response, http.StatusOK, map[string]any{
		jsonKeyStatus: resp.StatusCode,
		"headers":     flattenHeaders(resp.Header),
		"body":        string(data),
		jsonTruncated: truncated,
	})
	return nil
}

// lookupOutbound 按名字查一条出站声明（大小写不敏感，与清单校验一致）。
func lookupOutbound(m *apphost.Manifest, service string) (apphost.OutboundService, bool) {
	for name, svc := range m.Outbound {
		if strings.EqualFold(name, service) {
			return svc, true
		}
	}
	return apphost.OutboundService{}, false
}

// effectiveMethods 返回一条声明实际允许的方法（留空默认 GET）。
func effectiveMethods(svc apphost.OutboundService) []string {
	if len(svc.Methods) == 0 {
		return []string{http.MethodGet}
	}
	out := make([]string, 0, len(svc.Methods))
	for _, m := range svc.Methods {
		out = append(out, strings.ToUpper(strings.TrimSpace(m)))
	}
	return out
}

// outboundMethod 归一调用方给的方法名，并确认它在声明里。
func outboundMethod(svc apphost.OutboundService, raw string) (string, bool) {
	method := strings.ToUpper(strings.TrimSpace(raw))
	if method == "" {
		method = http.MethodGet
	}
	for _, allowed := range effectiveMethods(svc) {
		if allowed == method {
			return method, true
		}
	}
	return "", false
}

// buildOutboundURL 把声明的前缀、调用方给的路径与查询串拼起来。
//
// 路径里出现点段就拒：URL 解析器会把 %2e / %2f / %5c 还原成点段，
// "v1/" + "../admin" 能拼出别的主机路径，甚至别的应用。
func buildOutboundURL(svc apphost.OutboundService, path string, query map[string]string) (*url.URL, error) {
	raw := strings.TrimSpace(path)
	// 先检查再裁前导斜杠：反过来会把 "//evil.com/x" 裁成 "/evil.com/x"，
	// 而 "//evil.com/x" 一旦进入 URL 解析就是**另一个主机**。这个顺序
	// 不是风格问题——倒过来的写法能让白名单整个失效。
	if apphost.PathEscapes(raw) {
		return nil, fmt.Errorf("path %q must not contain .., //, backslashes or their percent-encoded forms", path)
	}
	fragment := strings.TrimPrefix(raw, "/")
	// 裁掉一个前导斜杠之后还要再看一次："/.." 这种形式裁完是 ".."，
	// 拼上去仍然是点段。
	if apphost.PathEscapes(fragment) {
		return nil, fmt.Errorf("path %q must not contain .., //, backslashes or their percent-encoded forms", path)
	}
	base, err := url.Parse(svc.URL)
	if err != nil {
		return nil, fmt.Errorf("declared url is unusable: %w", err)
	}
	joined := base.Path + fragment
	base.Path = joined
	if len(query) > 0 {
		q := base.Query()
		// 排序只为让同样的输入产生同样的 URL（便于日志与测试断言）。
		keys := make([]string, 0, len(query))
		for k := range query {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			q.Set(k, query[k])
		}
		base.RawQuery = q.Encode()
	}
	return base, nil
}

// allowedOutboundHeaders 挑出清单允许的请求头。
//
// 平台头无条件剥掉；清单里能写什么在 apphost 校验时已经挡过一遍（Cookie、
// Host 之类根本写不进去），这里再挡一次是因为"清单校验"与"请求发出去"之间
// 隔了一道，不能假设调用方一定守规矩。
func allowedOutboundHeaders(svc apphost.OutboundService, want map[string]string) (map[string]string, error) {
	if len(want) == 0 {
		return nil, nil
	}
	permitted := make(map[string]bool, len(svc.Headers))
	for _, h := range svc.Headers {
		permitted[strings.ToLower(strings.TrimSpace(h))] = true
	}
	out := make(map[string]string, len(want))
	for name, value := range want {
		lower := strings.ToLower(strings.TrimSpace(name))
		if !permitted[lower] {
			return nil, fmt.Errorf("header %q is not allowed for this service", name)
		}
		if isDeniedOutboundHeader(lower) {
			return nil, fmt.Errorf("header %q can never be forwarded", name)
		}
		// 换行会被用来注入额外的头。
		if strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("header %q contains a line break", name)
		}
		out[name] = value
	}
	return out, nil
}

// deniedOutboundHeaders 是无论清单怎么写都不转发的请求头。
//
// 与 apphost.validateOutbound 里的那份同源：那边管"清单能不能写"，这里管
// "请求能不能带"。两处都必要——清单是用户手写的，请求是运行时构造的。
var deniedOutboundHeaders = map[string]bool{
	"host":                true,
	"cookie":              true,
	"origin":              true,
	"referer":             true,
	"connection":          true,
	"content-length":      true,
	"transfer-encoding":   true,
	"keep-alive":          true,
	"te":                  true,
	"trailer":             true,
	"upgrade":             true,
	"proxy-authorization": true,
}

func isDeniedOutboundHeader(lower string) bool {
	return deniedOutboundHeaders[lower] || strings.HasPrefix(lower, "x-clawbench-")
}

func stripPlatformHeaders(h http.Header) {
	for k := range h {
		if strings.HasPrefix(strings.ToLower(k), "x-clawbench-") {
			h.Del(k)
		}
	}
}

// flattenHeaders 把多值头压成一份 map[string]string，只给应用看。
func flattenHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for k, v := range h {
		out[k] = strings.Join(v, ", ")
	}
	return out
}

func isTimeout(err error) bool {
	var netErr net.Error
	if errors.As(err, &netErr) {
		return netErr.Timeout()
	}
	return false
}

// outboundClient 返回受限的 HTTP 客户端。
//
// 三条约束各有原因，不能省：
//   - 不复用默认客户端：应用之间的连接池分开，一个应用挂住不拖累别的；
//   - CheckRedirect 拒绝：重定向到 169.254.169.254 是最常见的绕过手法，
//     3xx 原样回给应用，由它自己决定跟不跟；
//   - DialContext 里按解析后的 IP 再判一次，挡住 DNS rebinding。
func outboundClient() *http.Client {
	once.Do(func() {
		transport := &http.Transport{
			// 每次连接都过一遍地址判定：域名可以在装上之后改解析。
			DialContext:           guardedDialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 20 * time.Second,
			MaxIdleConns:          32,
			IdleConnTimeout:       60 * time.Second,
			// 出站不跟随环境变量里的代理：那会让"白名单"失去意义
			// （请求去了代理，代理再连内网）。
			Proxy: nil,
		}
		client = &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	})
	return client
}

var (
	once   sync.Once
	client *http.Client
)

// outboundAllowLoopbackForTest 让执行器测试能打到 httptest 起的本地服务。
//
// 它是包内变量而不是配置项，也**没有**任何 HTTP 入口能改它：一旦它可配置，
// "不许访问本机"这条边界就变成了一个开关，那这条边界等于不存在。
// 生产代码里它恒为 false。
var outboundAllowLoopbackForTest = false

// guardedDialContext 在真正建立连接之前按 IP 再判一次地址。
//
// 解析放在这里做（而不是交给 Transport 的默认实现）：只有拿到 net.IP 才能
// 判断它是不是私网，而私网判定必须发生在"已经解析、还没连"这个时刻。
func guardedDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no address for %q", host)
	}
	// 任何一个解析结果落在私网就整体拒绝：只连第一个会给出
	// "攻击者把公网 IP 排前面" 的空子。
	for _, ipAddr := range ips {
		if apphost.PrivateAddr(ipAddr.IP) {
			// 只放行回环，且只在测试里：别的私网段即使测试也不该通。
			if outboundAllowLoopbackForTest && ipAddr.IP.IsLoopback() {
				continue
			}
			return nil, fmt.Errorf("%q resolves to a private address (%s)", host, ipAddr.IP)
		}
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
}

// outboundLimiter 按 应用 + 服务 限流。
//
// 一个写坏的应用（比如在 setInterval 里狂发）会把目标服务的额度、甚至平台
// 自己的出口带宽吃光。数值先写死：第一版给配置项只会得到一个没人知道该填
// 多少的字段。
var outboundLimiter = newTokenBucket(60, 10)

type tokenBucket struct {
	mu       sync.Mutex
	rate     float64
	burst    float64
	buckets  map[string]*bucketState
	lastSwep time.Time
}

type bucketState struct {
	tokens float64
	last   time.Time
}

func newTokenBucket(perMinute, burst int) *tokenBucket {
	return &tokenBucket{
		rate:    float64(perMinute) / 60.0,
		burst:   float64(burst),
		buckets: make(map[string]*bucketState),
	}
}

func (b *tokenBucket) allow(appID, service string) bool {
	key := appID + "\x00" + strings.ToLower(service)
	now := time.Now()

	b.mu.Lock()
	defer b.mu.Unlock()

	// 顺手清理长期不用的条目：应用可以有很多，桶不能无限长。
	if now.Sub(b.lastSwep) > time.Hour {
		for k, st := range b.buckets {
			if now.Sub(st.last) > time.Hour {
				delete(b.buckets, k)
			}
		}
		b.lastSwep = now
	}

	st, ok := b.buckets[key]
	if !ok {
		st = &bucketState{tokens: b.burst, last: now}
		b.buckets[key] = st
	}
	elapsed := now.Sub(st.last).Seconds()
	st.tokens += elapsed * b.rate
	if st.tokens > b.burst {
		st.tokens = b.burst
	}
	st.last = now
	if st.tokens < 1 {
		return false
	}
	st.tokens--
	return true
}

// 供测试直接覆盖限流阈值。
func setOutboundLimiterForTest(perMinute, burst int) func() {
	old := outboundLimiter
	outboundLimiter = newTokenBucket(perMinute, burst)
	return func() { outboundLimiter = old }
}

// ServeAppFetch 处理 POST /api/apps/_fetch。
//
// 与其它后端入口同构：身份、能力声明与项目由 newBackendCall 统一确认，
// 然后交给 execNetFetch。它存在的意义是让带后台应用的**进程**也能走同一条
// 白名单——进程自己本来就能访问任意地址，但那条路不经过清单，换了人维护就
// 会出现"平台管着、脚本偷偷绕过"的两套。
func ServeAppFetch(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	req, ok := readAppPayload(w, r)
	if !ok {
		return
	}
	c, ok := newBackendCall(w, r, req.AppID, apphost.CapabilityNetFetch)
	if !ok {
		return
	}
	c.Payload = req.Payload
	_ = executeCapability(c)
}
