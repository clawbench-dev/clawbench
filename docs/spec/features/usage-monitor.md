# 用量监控（按模型提供商接口）

2027-01-02 起，「数据统计」页签的第一个子页与顶部胶囊/浮层改为按**模型提供商自己的用量接口**查询，按 **5 小时 / 一周 / 一个月** 三个窗口展示，不再使用本机 token 账本。

## 要点

- 监控源存在 `usage_monitors` 表：内置适配器（Claude Code / Codex / CodeBuddy / OpenCode Go / Kimi / GLM / MiniMax）或自定义命令（定时执行，读取标准输出 JSON）。
- 快照结构固定三个窗口（`5h` / `week` / `month`），每个窗口可带 `usedPercent`、`used`、`limit`、`remaining`、`unit`（credits / usd / cny / tokens / requests）、`resetsAt`；缺失窗口为 `null`，界面直接不显示这一格（不写「不提供」占位）。
- 一个源失败不影响其他源；保留上次成功结果并标「已过期」。
- 没有「默认监控源」：顶部胶囊与手机端资源面板每 5 秒轮流翻牌显示下一个已启用的源（悬停胶囊或浮层打开时暂停）；数据统计页的用量面板按手动切换的源展示。
- 60 秒刷新 + 手动刷新；WebSocket 推送 `usage_monitor_update`；达到阈值或用尽各提醒一次（`usage_meter_update`，走通知中心/原生通知）。
- 接口：`GET/POST /api/usage/monitors`、`GET/PUT/DELETE /api/usage/monitors/{id}`、`POST /api/usage/monitors/{id}/refresh`、`POST /api/usage/monitors/test`、`GET /api/usage/monitors/providers`。
- 实现：`internal/providerusage/`（存储、命令执行、内置适配器、缓存与通知）、`internal/plugin/stats/usage_monitors.go`（HTTP 入口）、前端 `UsageMonitorPanel.vue` / `UsageMeterPopover.vue` / `UsageMonitorsSetting.vue`。
- 完整设计见 [`docs/plans/2027-01-02-provider-usage-monitor-design.md`](../../plans/2027-01-02-provider-usage-monitor-design.md)。
- 出厂技能 `usage-monitor-authoring`（`internal/skill/shipped/usage-monitor-authoring/SKILL.md`）给模型/开发者提供自定义命令契约、配置调试与新增内置提供商的说明；改契约时同步它。
