# demo-app-lite（纯前端）

**只有页面，没有后台。** 没有进程、没有端口、没有自己的目录。所有能力都由平台
以「正在看这个页面的你」的身份代发。

## 怎么装

```bash
cp -r examples/demo-app-lite ~/.clawbench/apps/demo-app-lite
```

## 清单

```json
{
  "id": "demo-app-lite",
  "name": "Demo App Lite",
  "kind": "frontend",
  "capabilities": ["app.self", "file.read"]
}
```

没有 `command`（纯前端写了 command 会直接报错），也没有 `healthPath`。

## 页面怎么走

页面在 `/api/apps/demo-app-lite/ui/`，所有调用都走一个口：

```
POST /api/apps/demo-app-lite/invoke
{"capability": "file.read", "payload": {"path": "README.md"}}
```

页面自己**不能发任何请求**（它跑在沙箱里，没有登录态）。它把"我要用哪项能力"
告诉平台，平台先查这份清单有没有声明，再以你的身份去执行。

清单里没声明的能力一律 403——按钮上那个"试写文件"就是干这个的。

## 跟 demo-app 的差别

| | demo-app | demo-app-lite |
|---|---|---|
| 进程 | 有 | 没有 |
| 端口 | 平台分配 | 没有 |
| 身份 | 后端拿作用域令牌 | 平台以用户身份代发 |
| 自己的目录 | 有，可读写 | **没有** |
| 数据怎么来 | 自己调平台接口 | 平台代发 |

两个样例的界面刻意做得很像，就是为了让这个差别一眼看得见。
