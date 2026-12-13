# 开发 ClawBench 应用

应用是**放进去的数据**，不是编译进 ClawBench 的功能。一个应用就是一个目录：一份清单加一个网页；需要后端时再多一个进程。放进数据目录就能用。

**不用先决定"我做哪种"。** 页面永远由平台发，页面里的请求永远经同一套 SDK——加不加后端只影响一件事：`clawbench.request()` 能不能调到自己那个进程。

## 直接开始

> **复制脚手架**：[`hosted-apps-dev/scaffold`](../../hosted-apps-dev/scaffold) 是一个能直接装上的最小应用，
> 附带一份规约 [`hosted-apps-dev/AGENTS.md`](../../hosted-apps-dev/AGENTS.md)。复制过去改个名字就能跑。
>
> **看一个完整的**：[`hosted-apps-dev/todo-app`](../../hosted-apps-dev/todo-app) 是有后端、有左栏页面、
> 有聊天卡片的完整样例。它不随安装包分发，想跑就自己拷进数据目录。

## 什么时候需要一个后端

| | 带后台（`hosted`） | 只有页面（`frontend`） |
|---|---|---|
| 你要写 | 一个 HTTP 服务 + 页面 | 一个网页 |
| 能做的事 | 全部能力（读写项目文件、上传图片、问答、通知、分享、脚本、任务、放进聊天框、读卡片） | 除 `share.link`、`script.run` 外的能力 |
| 适合 | 需要保存数据、跑命令 | 展示、查询、表单、轻量工具 |

两者**写起来完全一样**：页面都由平台发、请求都经 SDK。差别只在有没有私有目录
（所以 `share.link`、`script.run` 要后端）。

| 只写页面就够（大多数情况） | 要一个进程 |
|---|---|
| 展示、查询、表单、轻量工具 | 数据要放私有目录、跨设备可见 |
| 数据存浏览器里 | 要跑命令 |
| 调外部服务走 `clawbench.outbound` | 要收外部推来的消息（webhook / 回调） |

需要时加的方式是清单里多一行 `command`——**页面代码一个字都不用改**。

写文件、分享链接、跑脚本这三项以"有私有目录"为前提，只有带后端的应用有；
上传图片不算（页面也能传，走 `/_upload` 表单）。

## 文档目录

1. [快速开始](quickstart.md) — 十分钟做一个能跑的最小应用
2. [应用清单](manifest.md) — `manifest.json` 每个字段、能力怎么声明、图标
3. [后端（自己的 HTTP 服务）](backend-go.md) — 起服务、调平台能力、服务端注意事项
4. [页面（前端 SDK）](frontend.md) — 装包、调能力、调自己的接口、调外部服务、语音输入
5. [打包与安装](package-and-install.md) — 目录怎么放、怎么启动、出问题看哪里
6. [给聊天加一张卡片](cards.md) — 标签、模块契约、用户动作
7. [给智能体做一个开场页](welcome.md) — 新会话的空状态、模块契约、填进输入框
8. [常见问题](faq.md) — 报错对照表



## 一个完整示例

- [`hosted-apps-dev/todo-app`](../../hosted-apps-dev/todo-app)：带后端 + 左栏页面 + 聊天卡片 + 智能体开场页 + 自带 MCP 服务的完整样例

**它不随安装包分发**：装上程序之后左栏里是空的（这是有意的——示例的作用是"照着写"，不是占着左栏）。想跑它就把目录拷进数据目录：

```bash
cp -r hosted-apps-dev/todo-app ~/.clawbench/apps/
```

想看最小的起点，用 [`hosted-apps-dev/scaffold`](../../hosted-apps-dev/scaffold)，规约在 [`hosted-apps-dev/AGENTS.md`](../../hosted-apps-dev/AGENTS.md)。

## 版本对应关系

**前端 SDK 的版本号等于平台版本号。** 平台是 v0.150.0，就用 `@xulongzhe/clawbench-app-sdk@0.150.0`。不匹配时不要硬凑，先升级平台或换对应版本的 SDK。

应用后端没有 SDK，不受这条约束（见 [后端（自己的 HTTP 服务）](backend-go.md)）。

平台版本在「设置 → 关于」里看。
