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
// Go SDK 都有对应方法。
//
// 两边各写一份名单时的典型故障是"平台能做、SDK 没封装"：应用作者只好照着
// 待办样例手拼 HTTP，于是同一件事故障点从平台挪到了每个应用里。这里直接解析
// SDK 源码的方法集合，表改了没补方法会红。
func TestSDKCoversEveryBackendCapability(t *testing.T) {
	methods := sdkClientMethods(t)
	for _, spec := range CapabilitySpecs() {
		if !spec.Backend || spec.Reserved {
			continue
		}
		if len(spec.SDKMethods) == 0 {
			t.Fatalf("%q is callable from app backends but lists no SDK method", spec.Name)
		}
		for _, m := range spec.SDKMethods {
			if !methods[m] {
				t.Fatalf("%q maps to SDK method %s, which does not exist", spec.Name, m)
			}
		}
	}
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
