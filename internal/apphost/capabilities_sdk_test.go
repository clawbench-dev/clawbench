package apphost

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestNoGoAppSDK 确认仓库里**没有** Go 应用 SDK。
//
// # 它被删掉了（2026-12-16）
//
// sdk/go 曾经存在，缩到最后只剩三件事：读 APP_PORT / APP_WORKSPACE、从请求头里
// 认出平台、发一次 HTTP。这三件事 `hosted-apps-dev/todo-app` 用标准库手写了不到
// 几十行，而且那个示例就是官方自己维护的范本——连写范本的人都手写，说明这个包
// 的收益已经低于它的维护成本：
//
//   - 它守护的只是四个请求头名和两个环境变量名，一份文档就够；
//   - 没有人拿它写过应用，所以它从没被真实使用验证过，文档里教 `client.Ask(...)`
//     和三个参数的 `Call(...)` 已经和代码对不上，照抄就编译不过；
//   - 每次发布还要多打一个 `sdk/go/vX.Y.Z` 标签，并让所有取版本的地方都要限定
//     只认本体标签，否则构建出来的版本号会变成 `sdk/go/...`。
//
// 能力表里的 SDKMethods 字段当年已先删掉，这里钉住同一个决定的另一半：不要
// 因为"就抽一个方便的小包嘛"又把它长回去。真要长回来，先改
// docs/spec/features/hosted-apps.md 的设计说明。
func TestNoGoAppSDK(t *testing.T) {
	_, file, _, runtimeOK := runtime.Caller(0)
	if !runtimeOK {
		t.Fatal("cannot locate this file")
	}
	dir := filepath.Join(filepath.Dir(file), "..", "..", "sdk", "go")
	if _, err := os.Stat(dir); err == nil {
		t.Fatalf("%s is back: apps build platform requests with the standard library "+
			"(see hosted-apps-dev/docs/backend-go.md); if a Go SDK is really wanted again, "+
			"change the design note in docs/spec/features/hosted-apps.md first", dir)
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat %s: %v", dir, err)
	}
}
