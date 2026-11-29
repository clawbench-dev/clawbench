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

## 页面怎么发请求

页面跑在不带同源权限的沙箱里，**它自己 fetch 一定会失败**（浏览器报
`TypeError: Failed to fetch`）：在浏览器看来那是跨站请求，平台不会也不能给它
开跨站许可。

所以页面加载平台提供的一小段脚本，把请求交给**父页面**（平台界面）代发：

```html
<script src="/clawbench-app-client.js"></script>
<script>
  const result = await window.clawbench.invoke('file.read', { path: 'README.md' })
</script>
```

父页面带着你的登录态发出去，再把结果原样送回来。页面自己拿不到 cookie，也
不能指定别的路径——纯前端应用只允许 `invoke`，清单里没声明的能力一律 403。

## 用 SDK 写自己的页面

页面里那几行 `window.clawbench...` 就是 npm 包 `@xulongzhe/clawbench-app-sdk` 的内容。真实
应用可以直接 `npm install @xulongzhe/clawbench-app-sdk` 并 `import { invoke } from '@xulongzhe/clawbench-app-sdk'`，
类型声明也在包里；说明见 [`sdk/README.md`](../../sdk/README.md)。

## 自定义图标

清单里加一行 `"icon": "icon.svg"`（相对应用目录），左栏按钮就用它。支持
svg / png / jpg / webp / gif，上限 64KB；读不到或格式不认就退回默认图标，
不会因此把应用判坏。

## 跟 demo-app 的差别

| | demo-app | demo-app-lite |
|---|---|---|
| 进程 | 有 | 没有 |
| 端口 | 平台分配 | 没有 |
| 身份 | 后端拿作用域令牌 | 平台以用户身份代发 |
| 自己的目录 | 有，可读写 | **没有** |
| 数据怎么来 | 自己调平台接口 | 平台代发 |

两个样例的界面刻意做得很像，就是为了让这个差别一眼看得见。
