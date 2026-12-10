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

// TestSDKDoesNotWrapCapabilities 确认 Go SDK **不再为任何能力提供封装方法**。
//
// # 方向变了（2026-12-10）
//
// 这条测试以前是反过来的：它要求"能力表里每个后端可用的能力，SDK 都要有方法"，
// 理由是"平台能做、SDK 没封装，作者只好手拼 HTTP"。后来发现那个理由站不住——
// 每个封装方法都只是一次普通 HTTP POST，应用自己写三行就有；而 SDK 里塞十几个
// 方法，等于让作者多学一套只有它一个用户的知识。
//
// 所以 SDK 缩到"怎么找到平台 + 怎么发一次请求 + 怎么解析错误"。这条测试现在钉的是
// **不要再长回去**：能力表里的 SDKMethods 必须全部为空，sdk/go 里也不许出现封装方法。
//
// 这是一条顺手会被破坏的约束（"就加一个方便的方法嘛"），所以用测试钉住。
func TestSDKDoesNotWrapCapabilities(t *testing.T) {
	// 表里已经没有 SDKMethods 这个字段了——那是刻意的，见 capabilities.go 的注释。
	// 所以这里直接钉源码：能力封装方法一旦被加回来就会红。
	methods := sdkClientMethods(t)
	for _, name := range []string{
		"Ask", "AskStream", "Notify", "Self", "ReadFile", "ListFiles",
		"Share", "RunScript", "InjectChat", "InjectChatWithFiles",
		"UploadImage", "CreateTask", "Outbound",
	} {
		if methods[name] {
			t.Fatalf("(*Client).%s is back: capability wrappers were removed on purpose, "+
				"apps should build the request themselves", name)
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
