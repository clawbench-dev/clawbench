# oh-my-pi（OMP）ACP 探针结果

> 调研日期：2026-12-13 ｜ CLI 版本：`omp 19.5.1`（`@oh-my-pi/pi-coding-agent`）｜ 运行时：bun 1.4.5
>
> 探针测试（已入库）：`internal/ai/omp_acp_probe_integration_test.go`（`-tags integration`，`omp` 缺失或无凭据时 skip）
>
> ```bash
> MINIMAX_API_KEY=... go test -tags integration -v -run 'TestOMPACPProbe' -timeout 900s ./internal/ai/
> ```
>
> 模型：`minimax-cn/MiniMax-M3`。凭据走环境变量：OMP 每个提供商一个变量，
> CN 端点是 `MINIMAX_CN_API_KEY`（`MINIMAX_API_KEY` 属于全球版 `minimax`，拿 CN key 会 401）。
> `--api-key` 也能用，但会把密钥放进 argv，ClawBench 的 provider 绑定只写环境变量。

## 结论摘要

**支持 ACP，能力面比多数适配器都全。** `omp acp` 是四个入口（TUI / `-p` / RPC / ACP）之一，协议走 stdio 的换行分隔 JSON-RPC，`protocolVersion: 1`。实测流式、工具、权限、模式、模型/思考切换、会话 list/load/resume/fork/close、轮中插话（steering）、取消全部可用。

接入前要知道的四件事：

1. **运行时依赖 bun ≥ 1.4.4。** npm 包 `dist/cli.js` 是 bun 产物（`#!/usr/bin/env bun`、`bun:` 协议），node 直接跑会报 `ERR_UNSUPPORTED_ESM_URL_SCHEME`。替代方案是 `omp.sh/install` 的预编译二进制。
2. **鉴权必须在外部准备好。** `authMethods` 只有 `agent`（"Use existing local credentials"，读 `~/.omp`）。没有 key 时 `session/new` 能过，`session/prompt` 直接报 `No API key found for <provider>`。实测 `omp acp --model provider/model --api-key <key>` 可用（子命令 `strict=false`，会解析全局 flag），也可以预先写 `~/.omp` 的凭据。
3. **`--model` 用 `provider/model` 形式**（如 `minimax-cn/MiniMax-M3`），模型列表就是 `provider/model` 字符串；切换只能走 `session/set_config_option`（`configId: "model"`），**没有 `session/set_model`**。
4. **客户端声明 `fs` / `terminal` 能力会改变工具走向。** 声明了 `fs.writeTextFile` 就走客户端的 `fs/write_text_file`；声明了 `terminal` 就走 `terminal/create`（客户端不实现就整条工具失败）。什么都不声明时工具全部在 omp 进程内执行，事件照常推 `tool_call` / `tool_call_update`。

## 一、能力面（实测 initialize）

| 项 | 值 |
|---|---|
| `agentInfo` | `{name:"omp", title:"omp", version:"19.5.1"}` |
| `protocolVersion` | `1` |
| `loadSession` | `true` |
| `sessionCapabilities` | `{list, fork, resume, close}` |
| `promptCapabilities` | `{embeddedContext:true, image:true}`（无 audio） |
| `mcpCapabilities` | `{http:true, sse:true}` |
| `authMethods` | `agent`（本地凭据）；客户端 `auth.terminal=true` 时多一个 `terminal` |
| `_meta.steering` | `{supported:true}` |

方法名：`session/new`、`session/load`、`session/resume`、`session/list`、`session/fork`（**不带** `unstable_` 前缀，实测 `unstable_session/fork` 报 `Unknown ACP ext method`）、`session/close`、`session/prompt`、`session/cancel`、`session/set_mode`、`session/set_config_option`、`_session/steering`。

## 二、模式与配置项

`session/new` 返回 `modes` 与 `configOptions` 两套并行结构：

- **modes**：`default`、`plan`（plan 只在未 `--no-tools` 时出现；描述是"只读规划，先写 markdown 计划再改代码"）。
- **configOptions**：
  - `mode`（`category:"mode"`）——与 modes 同源，切它也会补发 `current_mode_update` 通知。
  - `model`（`category:"model"`）——值为 `provider/model`，实测 20 个 MiniMax 模型（`minimax` / `minimax-cn` 各 10 个）。
  - `thinking`（`category:"thought_level"`）——`off` / `auto` / `low` / `medium` / `high`，当前值 `high`。

`session/set_mode`、`session/set_config_option` 都返回 `{}` / 新的 `configOptions`，且会推 `config_update` 通知。

## 三、一轮 prompt 的事件形状

实测 `session/prompt`（纯文本 "Reply with exactly: OMP-ACP-OK"）：

- 通知：`available_commands_update` ×1、`session_info_update` ×2（标题）、`agent_thought_chunk`、`agent_message_chunk` ×2、`usage_update`。
- 响应：`{stopReason:"end_turn", usage:{inputTokens, outputTokens, totalTokens, cachedReadTokens}}`——**用量直接带在 prompt 响应里**。
- 文本 `OMP-ACP-OK` 与要求一致；`session/cancel` 后 `stopReason:"cancelled"`。

工具调用（write）：

```
tool_call        {title:"write: /path/probe-write.txt", kind:"edit", status:"pending", rawInput:{path,content}, locations:[{path}]}
tool_call_update {status:"in_progress", rawOutput:{...}}
tool_call_update {status:"completed", ...}
```

- 客户端不声明 fs 时：omp 自己写文件，**没有权限询问**，`agentRequests` 为空。
- 客户端声明 `fs.writeTextFile` 时：改走客户端 `fs/write_text_file`，同样**没有权限询问**。
- bash：先 `session/request_permission`（选项 `allow_once` / `allow_always` / `reject_once` / `reject_always`），同意后若客户端声明 `terminal` 则发 `terminal/create`（`command:"/bin/bash", args:["-l","-c",...], env, cwd, outputByteLimit`）。

## 四、轮中插话与取消

- `_session/steering` 在 prompt 进行中（第 4 秒）返回 `{outcome:"injected", queue:"steering"}`，本轮继续跑完。
- 空闲时调用返回 `{outcome:"promptRequired", queue:"steering"}`（不是报错）。
- 支持 `_meta.steering.queue:"followUp"` 走原生 follow-up 队列。
- `session/cancel` 立刻生效，prompt 以 `cancelled` 结束。

## 五、ClawBench 生产链路（L2 实测）

`internal/ai` 的 `ACPBackend.ExecuteStream` 直接跑通：后端 spawn `omp acp` →
`session/new` → `set_config_option(model)` 应用 `minimax-cn/MiniMax-M3` → 流式回包。
事件序列：`session_capture / mode_update / model_list_update / config_update /
thinking_effort_update / commands_update / thinking×5 / thinking_done / content /
usage_update / metadata / usage_update / done`，正文 `OMP-ACP-OK`，无 error 事件。

模型切换就是走默认的 config option（`configId:"model"`），不需要 `session/set_model`；
思考强度同理（`configId:"thinking"`，`category:"thought_level"`）。

## 六、接入 ClawBench 的注意点

- **不要声明 `fs` / `terminal` 能力**，除非真的实现：omp 会把读写和命令都甩给客户端，缺实现就整条工具失败（`probe does not implement terminal/create`）。
- **模型切换走 config option**（`session/set_config_option` + `configId:"model"`），不要发 `session/set_model`；思考强度同理走 `configId:"thinking"`。
- **鉴权前置**：按提供商设置环境变量（CN 版 `MINIMAX_CN_API_KEY`、全球版 `MINIMAX_API_KEY`、Anthropic/OpenAI 同名变量），或让 `~/.omp` 预先登录；`--api-key` 也可用但会进 argv。
- **没登录时是 prompt 错误，不是 -32000**：session 能建，第一轮才回 `-32603`，文本里带 provider 的 `401 … invalid api key`（data 里通常有 `httpStatus:401`）。ClawBench 现在把它归类成 `auth_required`，横幅直接给「复制登录命令」（`omp`，TUI 里 `/login`）+ 登录说明，与其它后端一致；不会再让用户对着裸 401 点重试。没有 key 时错误发生在 prompt 阶段，表现为 JSON-RPC `-32603` 内嵌 provider 的 401 文本（`{"provider":"minimax","model":"MiniMax-M2","httpStatus":401}`）——可以直接透给用户。
- **进程依赖 bun**：npm 包的 bin 是 bun 产物（`#!/usr/bin/env bun`），没有 bun 时进程一启动就退，前端只看到 `peer disconnected before response`。安装命令因此写成一步装两个包：`npm install -g bun @oh-my-pi/pi-coding-agent`。官方 `omp.sh/install` 会 302 到 `raw.githubusercontent.com`，该域名在部分网络不可达（2026-12-13 实测超时），不适合当默认安装命令。
- `session/fork` 是稳定方法名；`session/resume` 在同一连接上也能直接调用（实测可用）。

## 七、绑定提供商：必须写 models.json（2026-12-13 补测）

只注入环境变量（`OPENAI_BASE_URL` / `OPENAI_API_KEY`）**不够**：OMP 把模型 id 解析成
`provider/model` 并在自己的目录里查，环境变量带来的 provider 只有它自带的那份清单
（`openai/gpt-5` 之类），绑定提供商的模型（如 `deepseek-v4.1-flash`）根本不在里面。
实测 `set_config_option(model="custom-local:deepseek-v4.1-flash")` 直接回
`-32603 Unknown ACP model`，回合继续用 OMP 自己的默认模型，于是 401。

正确做法是给每个智能体一个私有 agent 目录（`PI_CODING_AGENT_DIR`），在里面写
`models.json` 声明 provider 与模型；目录里其它文件（`agent.db` 登录态、`sessions`）
由 ClawBench 软链回 `~/.omp/agent`。实测该文件生效后
`omp -p ... --model clawbench/deepseek-v4.1-flash` 正常返回。

两条格式细节（与 Pi 不同，容易照抄踩坑）：

- **`apiKey` 不展开 `$ENV`**：`"$CB_KEY"`、`"${CB_KEY}"`、`"{env:CB_KEY}"` 都会原样发给
  上游并被 401；只有 **`!command`** 形式会执行命令取 stdout。ClawBench 因此写
  `"!printenv CLAWBENCH_PROVIDER_API_KEY"`，密钥不落盘。
- 模型 id 一律 `provider/model`，picker 必须发带前缀的形式（`clawbench/<id>`）。

## 七、已知缺口（非阻塞）

OMP 的 `edit` 工具 `rawInput` 是一个补丁 DSL（`{"input":"@@:open f\n@@:find\n…"}`），
真正的改动以 ACP 标准 `diff` 内容块（`{type:"diff", path, oldText, newText}`）回传。
ClawBench 目前不消费 `diff` 内容块，所以编辑卡片显示的是原始 JSON 而不是红绿 diff；
正文和工具状态都正常。要补的话是在共享 ACP 层消费 diff 块，不属于 OMP 专属。
