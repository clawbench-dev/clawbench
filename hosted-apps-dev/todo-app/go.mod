// 待办样例是**独立模块**：它被拷到用户的数据目录里跑，不属于平台本体。
//
// 只用标准库，没有 require：样例要能在没有网络、没有 vendor 的机器上 `go run`。
// 真实应用也可以换成任意语言：平台交互就是几个环境变量、几个请求头加一次 HTTP
// POST，写法见 hosted-apps-dev/docs/backend-go.md（Go SDK 已删除，标准库就够）。
module todo-app

go 1.25.0
