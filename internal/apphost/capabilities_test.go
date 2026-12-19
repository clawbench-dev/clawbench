package apphost

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestKnownCapabilitiesComeFromTheTable 确认清单校验用的名单就是能力表本身：
// 两边各维护一份时，加能力只改一处的那一半会悄悄失效。
func TestKnownCapabilitiesComeFromTheTable(t *testing.T) {
	specs := CapabilitySpecs()
	if len(specs) != len(KnownCapabilities()) {
		t.Fatalf("table has %d capabilities, validator has %d", len(specs), len(KnownCapabilities()))
	}
	for _, spec := range specs {
		if !IsKnownCapability(spec.Name) {
			t.Fatalf("%q is in the table but not recognized by the manifest validator", spec.Name)
		}
		if strings.TrimSpace(spec.Summary) == "" {
			t.Fatalf("%q has no summary: the docs table would show an empty row", spec.Name)
		}
		if !spec.Invoke && !spec.Backend && !spec.Card && !spec.Reserved {
			t.Fatalf("%q is reachable through no entry and is not marked Reserved", spec.Name)
		}
	}
	if _, ok := LookupCapability("FILE.READ"); !ok {
		t.Fatal("lookup must be case-insensitive, like manifest validation")
	}
}

// TestUnknownCapabilityRejectedByManifest 确认未声明在表里的能力名会让清单加载失败，
// 而不是被静默忽略。
func TestUnknownCapabilityRejectedByManifest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	body := `{"id":"bad","name":"Bad","kind":"frontend","capabilities":["teleport"]}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifest(path); err == nil {
		t.Fatal("unknown capability must fail manifest validation")
	}
}

// TestTransportMatchesEntryPoints 确认"请求体形状"与"允许哪条入口"不自相矛盾。
//
// 这条守卫来自一次真实的假门：file.upload 曾标着 Invoke=true，于是 JSON 代发
// 放行了它，执行器手里却只有 JSON、没有文件，最后报"文件太大或格式不对"——
// 调用方会去压缩图片，而真正的问题是通道错了。
func TestTransportMatchesEntryPoints(t *testing.T) {
	for _, spec := range CapabilitySpecs() {
		switch spec.Transport {
		case TransportJSON:
			// JSON 体是两条 JSON 入口的共同前提，形状之外不加限制。
		case TransportMultipart:
			if spec.Invoke {
				t.Fatalf("%q is multipart but allows JSON invoke: the executor can never see a file", spec.Name)
			}
		case TransportNone:
			if spec.Invoke || spec.Backend || spec.Card {
				t.Fatalf("%q has no transport but claims a channel", spec.Name)
			}
			if !spec.Reserved {
				t.Fatalf("%q has no transport and is not Reserved: it can never be called", spec.Name)
			}
		default:
			t.Fatalf("%q has transport %q, which no entry understands", spec.Name, spec.Transport)
		}
	}
}

// TestReservedCapabilitiesExposeNothing 确认"预留"是真的没有入口：任何通道都不开。
// 预留一半（比如悄悄留个通道）比没有更糟，作者会照着写。
//
// SDK 那一半现在由 TestSDKDoesNotWrapCapabilities 统一钉住（SDK 不再封装任何
// 能力，所以"预留能力有没有 SDK 方法"这个问题不再存在）。
func TestReservedCapabilitiesExposeNothing(t *testing.T) {
	for _, spec := range CapabilitySpecs() {
		if !spec.Reserved {
			continue
		}
		if spec.Invoke || spec.Backend || spec.Card || spec.Transport != TransportNone {
			t.Fatalf("%q is Reserved but exposes a channel", spec.Name)
		}
	}
}

// TestCardReadIsNotBackendCallable 记下一条曾经踩过的坑。
//
// card.read 曾经同时"表里说 Backend=false"和"SDK 里有 ReadCard"，而那个方法
// 打的 /api/apps/_renderers 只有 GET——照着写的人只会拿到 405。
//
// SDK 不再封装能力之后，"SDK 里有没有方法"这一面已经没有了，但**能力表这一面
// 仍然要成立**：后端调不到的能力，不该标成 Backend。
func TestCardReadIsNotBackendCallable(t *testing.T) {
	spec, ok := LookupCapability(CapabilityCardRead)
	if !ok {
		t.Fatalf("%q missing from the table", CapabilityCardRead)
	}
	if spec.Backend {
		t.Fatalf("%q must not be Backend: its endpoint /api/apps/_renderers is GET-only and takes no token", CapabilityCardRead)
	}
}

// TestReachableFromPageMatchesEntries 确认"页面可达"的口径包含表单通道。
//
// file.upload 不走 JSON 代发，但页面确实能传：口径只看 Invoke 会把它算成
// "纯前端做不到"，文档里那张路线表就会漏掉一条。
func TestReachableFromPageMatchesEntries(t *testing.T) {
	for _, spec := range CapabilitySpecs() {
		want := spec.Invoke || spec.Transport == TransportMultipart
		if spec.ReachableFromPage() != want {
			t.Fatalf("%q: ReachableFromPage=%v, want %v", spec.Name, spec.ReachableFromPage(), want)
		}
	}
}

// TestJSSDKSugarStaysInsideTheTable 确认前端 SDK 里写死的能力名都在表里且允许代发。
//
// client.js 是发给应用页面的脚本，它把 file.list、ai.ask 之类的能力名直接写在
// 源码里。表里一旦改了口径（比如某项不再允许页面代发），这些"糖"就成了骗人的
// 说明书，而且只在运行时才发现。这里从源码里把那些名字抠出来对一遍。
func TestJSSDKSugarStaysInsideTheTable(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "sdk", "js", "client.js"))
	if err != nil {
		t.Fatalf("read sdk/js/client.js: %v", err)
	}
	found := map[string]bool{}
	for _, m := range jsCapabilityLiteralRE.FindAllStringSubmatch(string(src), -1) {
		found[m[1]] = true
	}
	if len(found) == 0 {
		t.Fatal("found no capability literals: the parser pattern is wrong")
	}
	for name := range found {
		spec, ok := LookupCapability(name)
		if !ok {
			t.Fatalf("sdk/js/client.js uses %q, which is not in the capability table", name)
		}
		if !spec.Invoke {
			t.Fatalf("sdk/js/client.js offers %q but the table does not allow JSON invoke", name)
		}
	}
}

// jsCapabilityLiteralRE 抓前端 SDK 里 `capability: 'name'` 形式的字面量。
var jsCapabilityLiteralRE = regexp.MustCompile(`capability:\s*'([a-z][a-z0-9]*(?:\.[a-z][a-z0-9]*)+)'`)

// TestCardCapabilityNamesMatchFrontend 确认能力表的 Card 列和前端卡片桥里的
// 清单一致。两边各写一份名单时，加了一项"卡片可用"的能力而前端没跟上，
// 卡片调用会一直报"没声明"。
func TestCardCapabilityNamesMatchFrontend(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "utils", "cardCapabilities.ts"))
	if err != nil {
		t.Fatalf("read card capabilities: %v", err)
	}
	inList := map[string]bool{}
	collecting := false
	for _, line := range strings.Split(string(src), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "export const CARD_CAPABILITIES") {
			collecting = true
			continue
		}
		if !collecting {
			continue
		}
		if trimmed == "] as const" {
			break
		}
		name := strings.Trim(strings.TrimSuffix(strings.TrimSpace(trimmed), ","), "'")
		if name != "" {
			inList[name] = true
		}
	}
	if len(inList) == 0 {
		t.Fatal("could not parse CARD_CAPABILITIES")
	}
	for _, spec := range CapabilitySpecs() {
		if spec.Card != inList[spec.Name] {
			t.Fatalf("%q: table Card=%v, frontend list=%v", spec.Name, spec.Card, inList[spec.Name])
		}
	}
}
