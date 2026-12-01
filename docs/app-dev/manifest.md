# 应用清单 `manifest.json`

一个应用就是一个目录：

```
{数据目录}/apps/<id>/
  manifest.json     ← 必须有
  icon.svg          ← 可选
  其他文件…
```

目录名必须和清单里的 `id` 完全一样。`id` 只能用小写字母、数字、连字符。

## 字段

| 字段 | 必填 | 说明 |
|---|---|---|
| `id` | 是 | 唯一标识，同时是目录名 |
| `name` | 是 | 左栏和应用中心里显示的名字 |
| `kind` | 是 | `hosted`（带后台）或 `frontend`（只有页面） |
| `description` | 否 | 一句话说明 |
| `icon` | 否 | 图标文件，相对应用目录，见下面 |
| `capabilities` | 否 | 允许使用的平台能力，见下面 |

带后台（`hosted`）还要：

| 字段 | 必填 | 说明 |
|---|---|---|
| `command` | 是 | 启动命令，第一个是可执行文件，其余是参数 |
| `workingDir` | 否 | 工作目录，相对应用目录；默认就是应用目录 |
| `env` | 否 | 额外环境变量 |
| `healthPath` | 否 | 健康检查路径，比如 `/healthz`；返回 2xx 才算启动成功 |

纯前端（`frontend`）还可以写 `entry`，指定入口页，默认 `index.html`。

## 校验是严格的

- **未知字段直接报错**。手写清单拼错一个字段名，如果静默忽略，你会以为它生效了。
- **`kind` 漏写、纯前端写了 `command`**：都算错。
- **`APP_PORT` / `APP_WORKSPACE` 不能写在 `env` 里**：这两个由平台注入。写死一个假端口，症状是「起来了但打不通」。

清单有问题不会让应用消失：应用中心会把它列出来，并显示坏在哪。

## 能力

能力是白名单：**没写的一律拒绝**。新能力加进来时，老应用自动拿不到。

| 能力 | 能做什么 | 纯前端能用 |
|---|---|---|
| `app.self` | 我是谁：当前用户、项目、已开功能 | 是 |
| `file.read` | 读项目里的文件 | 是（平台代读） |
| `file.list` | 列项目里的一层目录 | 是（平台代列） |
| `file.write` | 写自己的私有目录 | 否（没有目录） |
| `ai.ask` | 问一句 AI，**不建会话、不写对话历史** | 是 |
| `notify.write` | 往通知中心写一条 | 是 |
| `share.link` | 给自己的文件生成免登录链接 | 否（没有目录） |
| `script.run` | 在自己的目录里跑一小段命令 | 可以声明，但没有目录，调用会被拒 |
| `chat.inject` | 把文字放进聊天输入框，不发送 | 是 |
| `task.write` | 注册定时任务（只能跑脚本） | 是 |

**明确不开放**：终端、SSH 隧道、邮件、群聊编排。这些要么等于把机器交出去，要么握着别人的凭据，要么状态机太复杂。

## 自定义图标

```json
{
  "id": "hello",
  "name": "你好",
  "kind": "frontend",
  "icon": "icon.svg"
}
```

- 支持 `svg / png / jpg / jpeg / webp / gif`
- 单文件不超过 64KB
- 路径相对应用目录，不能跑出去
- 读不到、格式不认、太大：只退回默认图标，**不影响应用可用**

图标在左栏里的尺寸和普通图标一致，不用自己留边距。

## 完整例子

带后台：

```json
{
  "id": "summarizer",
  "name": "一句话总结",
  "kind": "hosted",
  "description": "把一段文字压缩成一句话",
  "icon": "icon.svg",
  "command": ["go", "run", "main.go"],
  "healthPath": "/healthz",
  "capabilities": ["ai.ask"]
}
```

纯前端：

```json
{
  "id": "hello",
  "name": "你好",
  "kind": "frontend",
  "description": "点一下，问 AI 一句话",
  "capabilities": ["ai.ask"]
}
```

## 接下来

- [后端（Go SDK）](backend-go.md)
- [页面（前端 SDK）](frontend.md)
- [打包与安装](package-and-install.md)
