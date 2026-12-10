# 开发 ClawBench 应用

应用是**放进去的数据**，不是编译进 ClawBench 的功能。你可以用任何语言写一个 HTTP 服务（带后台），或者只写一个网页（纯前端），放进数据目录就能用。

这套文档按实际开发顺序排：先决定做哪种，再写后端，再写页面，最后打包安装。

## 先选路线

> **不想看这些，直接复制脚手架**：[`scaffold/app`](../../scaffold/app) 是一个能直接装上的
> 最小应用，附带一份规约 [`scaffold/AGENTS.md`](../../scaffold/AGENTS.md)。复制过去改个名字
> 就能跑。

| | 带后台（`hosted`） | 只有页面（`frontend`） |
|---|---|---|
| 你要写 | 一个 HTTP 服务 + 页面 | 一个网页 |
| 能做的事 | 全部能力（读写自己的目录、上传图片、问答、通知、分享、脚本、任务、放进聊天框、读卡片） | 除 `file.write`、`share.link`、`script.run` 外的能力 |
| 适合 | 需要保存数据、跑命令、调外部接口 | 展示、查询、表单、轻量工具 |

拿不准就选「只有页面」：它更简单，也没有进程要管。**写文件、分享链接、跑脚本
这三项都以"有私有目录"为前提**，只有带后台能拿到；需要它们时再升级成带后台。

上传图片不算在这三项里：纯前端也能传，走 `/_upload` 表单，不走 `/invoke`。

## 文档目录

1. [快速开始](quickstart.md) — 十分钟做一个能跑的最小应用
2. [应用清单](manifest.md) — `manifest.json` 每个字段、能力怎么声明、图标
3. [后端（Go SDK）](backend-go.md) — 装包、起服务、调平台能力
4. [页面（前端 SDK）](frontend.md) — 装包、调能力、调自己的接口、语音输入
5. [打包与安装](package-and-install.md) — 目录怎么放、怎么启动、出问题看哪里
6. [给聊天加一张卡片](cards.md) — 标签、模块契约、用户动作
7. [常见问题](faq.md) — 报错对照表

## 两个可以直接抄的完整示例

- [`examples/demo-app`](../../examples/demo-app)：带后台，Go 写的，演示全部能力
- [`examples/demo-app-lite`](../../examples/demo-app-lite)：只有页面，演示平台代发
- [`internal/apphost/builtin/todo-app`](../../internal/apphost/builtin/todo-app)：带后台 + 左栏页面 + 聊天卡片 + 互动的完整样例

两个示例都用 SDK 写成：后端用 Go SDK，页面用前端 SDK。想看清每一步实际发了什么，SDK 源码和平台规格里都有。

## 版本对应关系

**SDK 的版本号等于平台版本号。** 平台是 v0.150.0，就用 `sdk/go@v0.150.0` 和 `@xulongzhe/clawbench-app-sdk@0.150.0`。两者不匹配时不要硬凑，先升级平台或换对应版本的 SDK。

平台版本在「设置 → 关于」里看。
