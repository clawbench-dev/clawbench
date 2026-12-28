# ClawBench Safecode Kit

这是基于 [ClawBench 上游仓库](https://github.com/clawbench-dev/clawbench) 维护的个人版本。上游功能会持续同步，本仓库保留个人需要的委派模式、Kimi Code 适配和家庭版部署改动。

## 相对上游的修改

- 同步上游 `main`，包含上下文压缩状态修复。压缩过程不再被错误显示成持续旋转的“深度思考”。
- 增加委派模式。主智能体可以按成员角色派发任务，成员使用独立会话运行，支持并行工作树、跨项目分组复制与导入、成员对话、暂停、停止、接管、审批和结果回传。
- 增加委派相关的后端路由、调度器、会话保护、队列隔离、MCP 工具、数据库迁移、单元测试和端到端测试。
- 委派面板和选择器回到 ClawBench 原有的界面风格，沿用原来的面板、页签、行布局、图标、间距和交互，不引入新的视觉元素。
- 修正 Kimi Code 2.x 的配置目录适配。使用 `KIMI_CODE_HOME` 和 `.kimi-code`，每个智能体拥有独立配置文件，同时保留用户登录状态和会话数据。
- 清理本次开发产生的临时部署脚本和测试日志，保留仍被功能、CI 或回归验证使用的测试。

## Kimi Code

本版本使用 Kimi Code 的 ACP 入口 `kimi acp`。本地已验证 ACP 初始化、新建会话，以及模式、思考档位和模型配置的读取。Kimi Code 2.11.1 的配置根目录由 `KIMI_CODE_HOME` 控制。在当前 HTTPS 证书环境下，Windows 用户环境需要保留 `NODE_OPTIONS=--use-system-ca`。设置后已完成真实的 `session/new → session/prompt` 测试，委派提示收到正常的 `end_turn` 和文本回传。

## 代码来源

- 上游仓库：[clawbench-dev/clawbench](https://github.com/clawbench-dev/clawbench)
- 个人仓库：[fredqin2006-X/clawbench](https://github.com/fredqin2006-X/clawbench)
- 家庭版同步目标：[fredqin2006-X/clawbench-safecode-kit](https://github.com/fredqin2006-X/clawbench-safecode-kit)

## 开发

```powershell
go test ./internal/plugin/delegate
npm run test -- --run web/src/components/delegate
```

完整的上游使用说明和开发文档仍保留在 `docs/` 目录中。
