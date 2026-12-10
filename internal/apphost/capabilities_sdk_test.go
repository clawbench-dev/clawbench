package apphost

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestSDKCoversEveryBackendCapability 确认能力表上"带后台应用可用"的每一项，
// 要么 Go SDK 有对应方法，要么**明确声明了不需要**。
//
// 两边各写一份名单时的典型故障是"平台能做、SDK 没封装"：应用作者只好照着
// 待办样例手拼 HTTP，于是同一件事故障点从平台挪到了每个应用里。这里直接解析
// SDK 源码的方法集合，表改了没补方法会红。
//
// # 为什么允许"声明式豁免"
//
// 有些能力刻意不进 Go SDK：出站调用（net.fetch）就是一次普通 HTTP 请求，
// 应用自己写三行就有；SDK 再封一层只会让作者多学一套只有它一个用户的知识。
// 这类能力在表里把 SDKMethods 留空**并且**写进 sdkExemptCapabilities，
// 两处缺一处都会红——豁免必须是有意的，不能是"忘了写"。
func TestSDKCoversEveryBackendCapability(t *testing.T) {
	methods := sdkClientMethods(t)
	for _, spec := range CapabilitySpecs() {
		if !spec.Backend || spec.Reserved {
			continue
		}
		exempt := sdkExemptCapabilities[spec.Name]
		if len(spec.SDKMethods) == 0 {
			if !exempt {
				t.Fatalf("%q is callable from app backends but lists no SDK method "+
					"(if that is deliberate, add it to sdkExemptCapabilities with a reason)", spec.Name)
			}
			continue
		}
		// 有方法名的能力不能被同时标成豁免：那会让上面那条豁免检查说不清。
		if exempt {
			t.Fatalf("%q is both exempt and has SDK methods; pick one", spec.Name)
		}
		for _, m := range spec.SDKMethods {
			if !methods[m] {
				t.Fatalf("%q maps to SDK method %s, which does not exist", spec.Name, m)
			}
		}
	}
}

// sdkExemptCapabilities 是"后端可调、但刻意不进 Go SDK"的能力。
//
// 每条都要写理由：豁免一旦可以随手加，这个测试就不再防任何事。
var sdkExemptCapabilities = map[string]bool{
	// 出站调用就是一次普通 HTTP 请求，应用自己写三行就有。见
	// docs/plans/2026-12-10-app-outbound-fetch-design.md 第 3.5 节。
	CapabilityNetFetch: true,
}

// sdkClientMethods 读出 sdk/go 里 (*Client) 的全部方法名。
func sdkClientMethods(t *testing.T) map[string]bool {
	t.Helper()
	_, file, _, runtimeOK := runtime.Caller(0)
	if !runtimeOK {
		t.Fatal("cannot locate this file")
	}
	dir := filepath.Join(filepath.Dir(file), "..", "..", "sdk", "go")
	fset := token.NewFileSet()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read sdk/go: %v", err)
	}
	out := map[string]bool{}
	for _, e := range entries {
		// 只读 SDK 自己的 Go 源文件；测试与子目录不参与"方法集合"。
		if e.IsDir() || filepath.Ext(e.Name()) != ".go" || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		fileAST, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", e.Name(), err)
		}
		ast.Inspect(fileAST, func(n ast.Node) bool {
			fn, ok := n.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 {
				return true
			}
			star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
			if !ok {
				return true
			}
			if id, ok := star.X.(*ast.Ident); ok && id.Name == "Client" {
				out[fn.Name.Name] = true
			}
			return true
		})
	}
	if len(out) == 0 {
		t.Fatal("found no Client methods: the parser path is wrong")
	}
	return out
}
