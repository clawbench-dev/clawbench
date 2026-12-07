package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/apphost"
)

// TestEveryTableCapabilityHasAnExecutor 确认能力表和执行器一一对应。
//
// 两处各写一份名单时的典型故障是"清单里声明了、调用时 501"：加能力只改了表，
// 忘了写执行器；或者执行器还在、表里已经没有这个能力（谁都调不到的死代码）。
func TestEveryTableCapabilityHasAnExecutor(t *testing.T) {
	for _, spec := range apphost.CapabilitySpecs() {
		_, hasExecutor := capabilityExecutors[spec.Name]
		if spec.Reserved {
			if hasExecutor {
				t.Fatalf("%q is marked Reserved but has an executor: either drop Reserved or wire it", spec.Name)
			}
			continue
		}
		if !hasExecutor {
			t.Fatalf("%q is in the capability table but has no executor", spec.Name)
		}
	}
	for name := range capabilityExecutors {
		if _, ok := apphost.LookupCapability(name); !ok {
			t.Fatalf("executor %q is not in the capability table: it can never be reached", name)
		}
	}
}

// TestEveryBackendCapabilityHasAnEntry 确认"允许带后台应用调用"的能力都有对应入口。
//
// 没有新接口、只靠代发的能力（例如 card.read）从后端根本调不到；表里说 Backend=true
// 就必须真有一条路，否则调用方拿到的 404 会被误以为是路径写错了。
func TestEveryBackendCapabilityHasAnEntry(t *testing.T) {
	for _, spec := range apphost.CapabilitySpecs() {
		if !spec.Backend || spec.Reserved {
			continue
		}
		if _, ok := appPlatformRouteForCapability(spec.Name); !ok {
			t.Fatalf("%q is marked Backend but no platform endpoint serves it", spec.Name)
		}
	}
	for _, route := range appPlatformRoutes {
		if route.Capability == "" {
			continue
		}
		spec, ok := apphost.LookupCapability(route.Capability)
		if !ok || !spec.Backend {
			t.Fatalf("route %q serves %q, but the capability table does not allow backend use", route.Path, route.Capability)
		}
	}
}

// TestPlatformRouteTableIsConsistent 确认这张表本身没有重复路径、空 handler，
// 以及精确注册的条目确实都带上了正确的进门方式。
func TestPlatformRouteTableIsConsistent(t *testing.T) {
	paths := map[string]bool{}
	for _, route := range appPlatformRoutes {
		if route.Path == "" || route.Handler == nil {
			t.Fatalf("platform route has an empty path or handler: %+v", route)
		}
		if paths[route.Path] {
			t.Fatalf("platform route %q is declared twice", route.Path)
		}
		paths[route.Path] = true
		if route.Capability == "" && route.Exact {
			t.Fatalf("%q is exact but names no capability; only capability routes are registered", route.Path)
		}
	}
}

// TestDispatchOrderIsIdentityFirst 确认"先认调用者、再看参数"。
//
// 顺序错了会出现两种错误回答：不认识的应用能靠错参数探出它存不存在，或者
// 参数错误被当成"没权限"。这里用"空能力 + 未知应用"与"空能力 + 真实应用"
// 各试一次，看状态码是否分别落在 404 / 400。
func TestDispatchOrderIsIdentityFirst(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["app.self"]}`)

	unknown := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/apps/ghost/invoke", http.NoBody)
	ServeAppInvoke(unknown, r)
	if unknown.Code != http.StatusNotFound {
		t.Fatalf("unknown app: status %d, want 404 (%s)", unknown.Code, unknown.Body.String())
	}

	known := httptest.NewRecorder()
	ServeAppInvoke(known, httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke", http.NoBody))
	if known.Code != http.StatusBadRequest {
		t.Fatalf("known app without a capability: status %d, want 400 (%s)", known.Code, known.Body.String())
	}
}

// TestInvokeRejectsMultipartCapability 确认 JSON 代发不会放行 multipart 能力。
//
// file.upload 曾标着 Invoke=true，于是 /invoke 一路放行到执行器，执行器手里只有
// JSON、没有文件，最后报的是"文件太大或格式不对"——用户会去压缩图片，而真正
// 的问题是通道错了。现在入口就按能力表的形状拒掉，错误里指向上传接口。
func TestInvokeRejectsMultipartCapability(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["file.upload"]}`)

	w := httptest.NewRecorder()
	ServeAppInvoke(w, appReq(t, http.MethodPost, "/api/apps/lite/invoke",
		`{"capability":"file.upload","payload":{}}`))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403: %s", w.Code, w.Body.String())
	}
	if body := w.Body.String(); !strings.Contains(body, "not available to frontend apps") {
		t.Fatalf("message should name the channel, got %s", body)
	}
}

// TestExecFileUploadWithoutFormExplainsTheChannel 确认执行器不会把"通道错了"
// 说成"文件太大"：这条兜底只在有人把 multipart 能力接到 JSON 路上时才走到。
func TestExecFileUploadWithoutFormExplainsTheChannel(t *testing.T) {
	w := httptest.NewRecorder()
	c := &appCall{
		Capability: mustCapability(apphost.CapabilityFileUpload),
		Response:   w,
		Request:    httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke", http.NoBody),
	}
	if err := execFileUpload(c); err != nil {
		t.Fatalf("execFileUpload: %v", err)
	}
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}
	if body := w.Body.String(); !strings.Contains(body, "_upload") {
		t.Fatalf("message should point at the upload endpoint, got %s", body)
	}
}
