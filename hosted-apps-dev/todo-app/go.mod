// 待办样例是**独立模块**：它被拷到用户的数据目录里跑，不属于平台本体。
//
// 只用标准库，没有 require：样例要能在没有网络、没有 vendor 的机器上 `go run`。
// 真实应用可以引用 sdk/go（示例见 hosted-apps-dev/AGENTS.md 里关于后端的说明）。
module todo-app

go 1.25.0
