---
name: usage-monitor-authoring
description: 给 ClawBench 用量监控接数据：写自定义命令脚本（输出固定 JSON）、配置监控源、调试试运行，或在代码里新增一个内置提供商适配器。
---

# 用量监控：接数据与开发

## 适用
- 用户要「接一个自己的用量数据源」「写一个自定义用量命令」「把某家 AI 的额度接进用量监控」。
- 要改 `internal/providerusage/` 的内置提供商，或排查「试运行失败 / 窗口不显示 / 显示 0%」。
不适用：只改用量监控页面样式（那是 `web/src/components/stats/UsageMonitorPanel.vue` 等前端文件）；旧的本机 token 账本统计已经删除，不要再找 `usage_meter` / `/api/usage/stats`。

## 两条路先分清

| 只想接自己的数据（大多数情况） | 要内置到程序里 |
|---|---|
| 写一条命令（Shell / Python / Node / Go 都行），在设置里添加「自定义命令」 | 改 `internal/providerusage/builtins.go` 加适配器，重新编译 |
| 不改程序、不用重启 | 改代码、补测试、构建；新增提供商还要补前端图标和文案 |

**拿不准先走自定义命令。** 内置适配器也走同一套统一结果，只是不用用户自己写命令。

## 自定义命令：配置步骤

入口：**设置 → 用量监控 → 底部「添加监控源」→ 模型提供商选「自定义命令」**。

- **命令**：服务端后台定时执行，不依赖当前目录，建议写绝对路径，例如 `python3 /home/you/scripts/usage.py`。
- **密钥（可选）**：填 API Key，服务端通过环境变量 `CLAWBENCH_USAGE_KEY` 传给命令，不要写进命令行参数（会出现在进程列表里）。另外还会传 `CLAWBENCH_USAGE_MONITOR`（监控源名称）和 `CLAWBENCH_USAGE_PROVIDER`（固定为 `command`）。
- **刷新间隔**：默认 60 秒，范围 5–86400 秒。
- **超时时间**：默认 10 秒，范围 1–120 秒；超时会杀掉整条命令进程组。
- **提醒阈值 / 用尽提醒**：窗口已用百分比达到阈值提醒一次，用尽再提醒一次；周期重置后自动重新提醒。
- 保存前先点「试运行」，看解析出的三个窗口是否正确。

### 命令输出契约

命令每次正常执行时，只把一段 JSON 打到标准输出（正常输出）：

- 不要混日志、说明文字；日志写到错误输出（标准错误）。
- 出错时返回非 0 退出码，错误原因写标准错误，界面会显示并保留上次成功结果、标记「已过期」。
- 标准输出上限 64KB，标准错误只保留前 4KB 作为错误原因。
- 输出必须是合法 JSON；JSON 后面不能有多余内容。

顶层字段（都可用，`windows` 必须有）：

```json
{
  "plan": "Claude Max",
  "account": "个人",
  "windows": {
    "5h": { "usedPercent": 42, "resetsAt": "2027-01-03T12:00:00Z" },
    "week": {
      "usedPercent": 71,
      "used": 710,
      "limit": 1000,
      "remaining": 290,
      "unit": "credits",
      "resetsAt": "2027-01-06T08:00:00Z"
    },
    "month": null
  },
  "extras": [
    { "label": "Opus 周窗口", "usedPercent": 82, "resetsAt": "2027-01-06T08:00:00Z" }
  ],
  "balances": [
    { "label": "积分包", "used": 420, "limit": 1000, "remaining": 580, "unit": "credits" }
  ]
}
```

字段口径：

- `windows` 固定三个窗口：`5h`（5 小时）、`week`（一周）、`month`（一个月）。也接受别名：`five_hour` / `fivehour` / `rolling` / `session` → `5h`，`7d` / `weekly` → `week`，`30d` / `monthly` → `month`。不认识的窗口键会归到 `extras`（有 `label` 用 `label`，没有就用键名）。
- **没有数据的窗口写 `null`，不要写 0**：界面显示「不提供」，不拿 0% 冒充。界面里的三个窗口缺哪个由这里决定。
- 每个窗口至少要给 `usedPercent`（已用百分比，0–100），或者 `used` + `limit`（已用数量和总量，服务端算百分比）；`remaining` 是剩余数量，可选。
- `unit` 可选：`credits`、`usd`、`cny`、`tokens`、`requests`。credits 会显示成「已用 / 总量 credits」，usd/cny 显示成金额。
- `resetsAt` 是重置时间，接受 RFC3339（如 `2027-01-03T12:00:00Z`）或 unix 秒 / 毫秒；用于显示「几点重置」以及周期重置后重新提醒。
- `extras` 是额外窗口（如某个模型的周窗口），每项至少 `label` + `usedPercent`，也参与阈值提醒。
- `balances` 是积分包 / 余额列表，每项 `label` + `used` / `limit` / `remaining` / `unit`，只展示不占三个主窗口。
- `status` 可选，写 `"unlimited"` 表示无限额（显示 ∞，不算百分比）。

### 命令实现与调试

1. 先在服务器上手动跑命令，确认标准输出是一段纯 JSON：
   ```sh
   python3 /home/you/scripts/usage.py | python3 -m json.tool
   ```
2. 如果数据源返回的字段和上面不一样，在脚本里转换后再输出；不要把原始报错 JSON 当结果输出。
3. 脚本里取密钥用 `$CLAWBENCH_USAGE_KEY`（Windows 命令里是 `%CLAWBENCH_USAGE_KEY%`）。
4. 到界面点「试运行」；失败时看错误输出里的原因（退出码 / 超时 / JSON 不合法 / 字段类型不对）。试运行不会保存监控源。
5. 保存后首次刷新可能需要等一个刷新间隔，也可以点手动刷新。

## 新增内置提供商（改代码）

1. **后端适配器**：在 `internal/providerusage/builtins.go` 里：
   - 加 `ProviderXxx` 常量；
   - 在 `ListBuiltinProviders` 里登记名称、描述（用 `tr("UsageProviderXxxDesc")`）、是否需要密钥；
   - 在 `DetectBuiltin` 里判断本机是否已登录 / 有凭据；
   - 写 `fetchXxx` 函数，把对方返回翻译成统一 `Snapshot`，在 `FetchBuiltin` 里分支调用；
   - 窗口字段缺失保持 `nil`，不要填 0；解析失败把原因返回，由上层保留上次结果。
2. **凭据**：内置适配器优先读本机 CLI 登录文件；没有登录文件或用户填了密钥时用 `monitor.Secret`。密钥永远只通过请求头或环境变量使用，不写日志、不回显。
3. **前端**：在 `web/src/utils/usageMonitor.ts` 的 `providerGlyph` 加图标和颜色，在 `web/src/i18n/locales/zh.ts` / `en.ts` 的 `usageMonitor.providers` 加名称；否则界面只能显示 id。
4. **测试**：在 `internal/providerusage/providerusage_test.go` 补解析样例（正常、缺窗口、认证失败、窗口换槽位），需要 mock HTTP 时用 `httptest` + 对应 `*_BASE_URL` 环境变量。新增文案不要直接写中文到 Go / 前端源码里（有硬编码文案守卫），后端走 `tr("...")` 和 `active.{zh,en}.yaml`，前端走 i18n 文案表。
5. **文档**：更新 `docs/spec/features/usage-monitor.md` 的适配器清单；需要改接口字段时同步 `internal/api/openapi.yaml`。
6. **验证**：`go test ./internal/providerusage/ ./internal/plugin/stats/`；前端 `npm run typecheck` 和对应测试；`npm run build`，需要生效再按项目规则重启服务。

## 常见坑

- 命令输出混了日志 / 提示文字 → 报「JSON 后面还有多余内容」或「响应不是合法 JSON」。日志一律走标准错误。
- 用 `0` 代替缺失窗口 → 界面显示 0% 而不是「不提供」，也会误触发阈值判断。
- 用相对路径或依赖当前目录 → 后台执行目录不是用户打开终端的位置，找不到文件。写绝对路径。
- 在命令字符串里明文写 API Key → 会出现在进程列表和配置里。用「密钥」字段传环境变量。
- 只给了 `used` 没给 `limit`，或只给了 `limit` 没给 `used` → 无法算百分比；两个都给，或者直接给 `usedPercent`。
- 内置适配器把「对方没提供这个窗口」写成 0% → 用户会以为额度用完了；缺失就留 `null`。
- 前端新增提供商只加后端没加 `providerGlyph` / i18n → 抽屉和切换条显示成原始 id。

## 参考

- 功能规格：`docs/spec/features/usage-monitor.md`
- 完整设计：`docs/plans/2027-01-02-provider-usage-monitor-design.md`
- 后端实现：`internal/providerusage/`（`types.go` 契约与解析、`command.go` 命令执行、`builtins.go` 内置适配器、`manager.go` 缓存与通知）
