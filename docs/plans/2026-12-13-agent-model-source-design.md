# 智能体「模型来源」三选一（设计）

日期：2026-12-13
状态：已实现（2026-12-13）
关联：`internal/model/discovery.go`、`internal/model/provider_env.go`、`internal/service/providers.go`、`web/src/components/settings/SettingsAgentDetail.vue`、`ProviderFormDialog.vue`、`docs/spec/features/model-providers.md`

## 一句话

智能体详情里加一行「模型来源」，点开三选一：**智能体侧登录**、**自定义模型提供商**、**&lt;后端名&gt; 官方 Token**。不支持的置灰并写明原因；自定义提供商和官方 Token 都能在弹层里当场配置，不用跳去别的页面。

## 先对齐叫法

| 说法 | 指什么 |
|---|---|
| **模型来源** | 这个智能体的模型凭据从哪来。三种：登录、自定义提供商、官方 Token。 |
| **智能体侧登录** | 用它自己的账号登录（`claude auth login`、扫码等），ClawBench 不保存凭据。 |
| **自定义模型提供商** | 你在「设置 › 模型提供商」里配好的服务：地址 + API Key。 |
| **官方 Token** | 这个 AI 厂商自己发的凭据，地址固定、不能改。名字带后端名，例如 **CodeBuddy 官方 Token**、**Claude 官方 Token**、**Cursor 官方 Token**。 |
| **内联配置** | 提供商表单 / Token 输入框直接出现在选择弹层里，不另开一个模态框。 |

> 拼写提醒：是 **CodeBuddy**，不是 CodeBady。

## 决策清单

| # | 决策 | 理由 |
|---|---|---|
| 1 | 三种来源做成一个选择器，不再用勾/叉标签 | 用户要的是「选一个」，不是「看三个状态」。 |
| 2 | 默认「智能体侧登录」 | 和现在的默认一致（不绑提供商就用 CLI 自己的配置）；用户不用改任何东西就能用。 |
| 3 | 默认不支持时，按「自定义提供商 → 官方 Token」的顺序落到第一个可用的 | 内置智能体没有登录，自动落到自定义提供商。 |
| 4 | 官方 Token 的标题用后端显示名：`{BackendSpec.Name} 官方 Token` | 用户一眼知道这是哪家的 Token；不要笼统写「官方 Token」。 |
| 5 | 不支持的选项置灰 + 写明原因，点不了 | 比「消失」清楚；用户知道是「不支持」而不是「界面漏了」。 |
| 6 | 自定义提供商：有已配的就列出来选；一个都没有就直接展开新建表单 | 不让用户为了选一个来源先跳去设置页。 |
| 7 | 官方 Token：弹层里直接填，保存后选中 | 同理，能内联就不跳页。 |
| 8 | 智能体侧登录：先显示「怎么登录」（命令 / 扫码），确认后再选中 | 用户点这个选项就是想登录；不告诉命令等于没帮上忙。 |
| 9 | 三种来源都落到 `agents.provider_id`，不新增「来源类型」列 | 绑定本身就能说明来源：空 = 登录；绑定的 provider 是自定义 = 自定义；是官方 = 官方 Token。避免两份状态互相打架。 |
| 10 | 官方 Token 复用 `providers` 表，新增 `kind`（`custom` / `official`） | 凭据只存一处，加密、绑定、注入、删除接管都走现有链路；不另起一套 Token 存储。 |
| 11 | 切换来源只改绑定，不删旧行 | 用户可能切回来；删了就得重填 Key。 |
| 12 | 官方 Token 行按后端只保留一条，多个智能体共用 | Token 是这台机器/这个账号的，不是每个智能体一份；重复存会出现两份不一致的 Key。 |

## 界面与流程

### 1. 详情页那一行

```
模型来源                          智能体侧登录  ›
用它自己的账号登录，ClawBench 不接管凭据
```

- 点整行打开选择弹层。
- 右边显示当前来源的名字（官方 Token 显示全名，例如 `CodeBuddy 官方 Token`）。
- 下面一行是这个来源的一句话说明。

### 2. 选择弹层：三个选项

```
模型来源
  ○ 智能体侧登录
     用它自己的账号登录，ClawBench 不接管凭据
  ○ 自定义模型提供商
     用你在设置里配好的服务（地址 + Key）
  ○ CodeBuddy 官方 Token
     填 CodeBuddy 官方给的 Token，地址是固定的
```

- 当前选中的打勾。
- 不支持的置灰，并在下面写原因（例如「这个 AI 不能换服务地址」「这个 AI 没有官方 Token」）。
- 点支持的选项后，按类型进入下一层。

### 3. 智能体侧登录：先教怎么登录

```
智能体侧登录
  用它自己的账号登录，ClawBench 不接管凭据。

  怎么登录
  运行 codebuddy，在 TUI 里输入 /login（或设置 CODEBUDDY_API_KEY）
  [codebuddy]  [复制命令]        ← 能扫码的后端在这里多一个「扫码登录」

  [返回]  [就用登录]
```

- 文案直接取后端声明的 `LoginHint`，命令取 `LoginCmd`；能扫码的（豆包）再加扫码按钮，复用现有的登录组件。
- 点「就用登录」才真正选中；点「返回」回到三个选项。

### 4. 自定义模型提供商：列表或内联新建

有已配的提供商：

```
选择模型提供商
  ● MiniMax        openai · https://api.minimax.io/v1
  ○ OpenRouter     openai · https://openrouter.ai/api/v1
  ＋ 新建提供商
```

一个都没配（或点「新建提供商」）：

```
新建模型提供商
  名称      [例如 MiniMax]
  协议      [OpenAI] [Anthropic] [Gemini]
  地址      [https://api.example.com/v1]
  API Key   [sk-...]

  [取消]  [保存并使用]
```

- 表单字段和校验直接复用现有 `ProviderFormDialog` 的内容（名称、协议、地址、认证方式、API Key、模型），不另写一套简化版。
- 保存后自动选中这个提供商并回到详情页。

### 5. 官方 Token：内联填写

```
CodeBuddy 官方 Token
  填 CodeBuddy 官方给的 Token，地址是固定的。

  Token     [••••••••]
            在 CodeBuddy 控制台生成 Token，粘贴到这里。

  [返回]  [保存并使用]
```

- 只有 Token 一个输入框；地址不用填、也不能改。
- 已经有 Token 时显示「已保存」，输入框留空表示不修改（和现在的账号表单一致）。
- CodeBuddy 这种官方 Token 还带「版本 / 企业域名」的，直接复用现有的账号表单字段（版本 + 域名），不要只给一个 Token 框。

## 每个后端支持什么

三个能力都要有明确来源，不能靠猜：

| 能力 | 数据来源 | 说明 |
|---|---|---|
| 自定义提供商 | 现有 `providerProtocols` / `providerKeyOnly` / 内置 | 已经算好了；有协议或只收 Key 就能绑。 |
| 智能体侧登录 | 现有 `LoginHint` / `LoginCmd` / `QRLoginCmd` | 外部 CLI 都有；内置没有；自定义 ACP 没有声明，按不支持处理。 |
| 官方 Token | **需要新增一个后端能力位**（暂定 `BackendSpec.OfficialToken`） | 现在没有「这是不是厂商自己的 Token」这个信号，`ProviderEnv` 里的 Key 变量既可能是官方 Key，也可能是 BYOK 的 Key，不能靠变量名猜。 |

### 官方 Token 初步清单（实现前逐个核实）

| 后端 | 官方 Token | 凭据 | 备注 |
|---|---|---|---|
| CodeBuddy | ✓ | `CODEBUDDY_API_KEY` | 还带版本 / 企业域名，复用账号表单 |
| Claude | ✓ | `ANTHROPIC_API_KEY` | 地址固定 |
| Cursor | ✓ | `CURSOR_API_KEY` | 地址固定 |
| Command Code | ✓ | `COMMAND_CODE_API_KEY` | 地址固定 |
| Kiro | ✓ | `KIRO_API_KEY` | 存为 private（声明了 OwnServiceEnv） |
| TRAE | ✓ | `TRAECLI_PERSONAL_ACCESS_TOKEN` | 存为 private（声明了 OwnServiceEnv） |
| Antigravity | ✓ | `GEMINI_API_KEY` | 地址固定 |
| Grok | ✓ | `XAI_API_KEY` | 地址固定 |
| DeepSeek Harness | ✓ | `DEEPSEEK_API_KEY` | 地址固定 |
| Codex | ⚠️ 待核实 | `OPENAI_API_KEY` | 现在主要走配置文件，需确认官方 Key 的可靠路径 |
| Kimi | ⚠️ 待核实 | `KIMI_API_KEY` | 只在 `type=kimi` 生效，配置文件更可靠 |
| Qwen / MiMo / Pi / OMP / ZCode / Hermes / OpenCode | ⚠️ 待核实 | — | 这些更像「接第三方模型」的工具，是否有厂商自己的 Token 要逐个确认 |
| Copilot | ✗ | — | 官方是 GitHub 登录；`COPILOT_PROVIDER_*` 是 BYOK，不是官方 Token |
| Cline | ✗ | — | 只认账号登录；`CLINE_API_KEY` 只是「是否登录」的门槛 |
| MiniMax | ✗ | — | 官方只能登录；BYOK 要写它自己的 config.yaml |
| Qoder / Qoder CN | ✗ | — | 只能登录 |
| 豆包 | ✗ | — | 只能扫码登录 |
| OpenClaw | ✗ | — | 配置在它的 Gateway 上 |
| 内置智能体 | ✗ | — | 没有官方 Token，只用你配好的提供商 |
| 自定义 ACP | ✗ | — | 由它自己的配置决定，ClawBench 不知道 |

> 表里 ⚠️ 的几项，实现前用探针确认；不能凭变量名或厂商宣传直接标 ✓，标错会让用户以为能填、填了却没用。

## 默认值与切换规则

1. 默认「智能体侧登录」。
2. 登录不支持 → 自定义提供商支持就选它；否则官方 Token 支持就选它。
3. 内置智能体：登录、官方 Token 都不支持，默认落到自定义提供商。
4. 自定义 ACP：三个都不支持，行上显示「由它自己的配置决定」，点开三个都置灰。
5. 切换来源只改 `agents.provider_id`：
   - 登录 → `NULL`
   - 自定义 → 绑定 `kind=custom` 的 provider
   - 官方 Token → 绑定 `kind=official` 的 provider
6. 旧行不删；用户切回来时直接复用。

## 存储与接口

### 数据

- `providers` 新增 `kind TEXT NOT NULL DEFAULT 'custom'`（`custom` / `official`）。
- 官方 Token 行：
  - 名称自动为 `{BackendSpec.Name} 官方 Token`。
  - `backend` 填对应后端，`protocol` 用该后端的原生协议（只收 Key 的后端用 `private`）。
  - `base_url` 留空；`api_key` 存 Token。
  - 每个后端最多一条，多个智能体共用。
- 迁移：现有 `protocol=private` 且带 `backend` 的账号行视为 `official`；其它为 `custom`。
- 不新增 `agents` 列：来源由 `provider_id` + `provider.kind` 推导。

### 接口

- `GET /api/agents` 增加（或复用）一个字段，告诉前端这个后端三种来源各自支不支持、官方 Token 叫什么、登录提示是什么。建议直接在 agent 上带：
  - `modelSources: { login: bool, custom: bool, official: bool }`
  - `officialTokenName: string`（例如 `CodeBuddy 官方 Token`）
  - 现有的 `loginHint` / `loginCmd` / `supportsQRLogin` 继续用。
- 官方 Token 的保存走现有 `POST /api/providers`（`kind=official`）或专用的小接口；不要在前端直接拼 provider 请求，字段校验留在服务端。
- `internal/api/openapi.yaml` 同步字段与说明。

## 前端改动

- `SettingsAgentDetail.vue`：「模型提供商」那一行改成「模型来源」，点开 `ModelSourceSheet`。
- 新增 `ModelSourceSheet.vue`：三个选项 + 三个子页（登录 / 提供商列表 / 官方 Token）。
- 自定义提供商复用 `ProviderFormDialog` 的表单内容；官方 Token 复用账号表单（CodeBuddy 带版本/域名）。
- 登录子页复用 `LoginCommandButton` / `LoginQRButton` 的交互。
- 文案：
  - `agentSourceLogin` / `agentSourceCustom` / `agentSourceOfficial`（`{name} 官方 Token`）
  - 各选项的说明、置灰原因、保存按钮。
- 窄屏：弹层用现有的 BottomSheet 样式；选项和表单都能滚动。

## 边界情况

- **一个提供商都没配**：自定义选项直接进新建表单；保存后自动选中。
- **官方 Token 已存在**：输入框留空 = 不修改；显示「已保存」；要清空另走「清除 Token」。
- **CodeBuddy 官方 Token**：不能只收 Token，还要版本（公有云 / 中国版 / iOA / 专享版 / 私有化）和可能的域名；复用账号表单，不另做简化版。
- **删除被绑定的官方 Token 行**：沿用现有 409「被智能体引用」+ 先解绑再删。
- **换后端**：新后端不支持当前来源时，按「登录 → 自定义 → 官方」重新落默认，并在响应里告诉用户。
- **自定义 ACP**：三个都置灰，行上显示「由它自己的配置决定」，不要让用户以为漏了配置。
- **安全**：Token 存库、加密、列表只回 `hasKey`，不回明文；和现在的 provider key 一致。

## 测试

- 后端能力位：每个后端的三种来源支持情况与清单一致（覆盖测试，新增后端必须填）。
- 默认值：登录支持 → 登录；登录不支持 → 自定义；内置 → 自定义；ACP → 三个都置灰。
- 官方 Token：保存后创建/更新一条 `kind=official` 行并绑定；再次打开显示「已保存」；空输入不覆盖。
- 自定义提供商：有列表时选中并绑定；空列表时新建并绑定。
- 登录：显示后端自己的提示与命令；扫码后端多一个扫码按钮。
- 切换来源：旧行保留、绑定切换正确。
- 迁移：老 `private` 账号行变成 `official`，老 `provider_id` 仍能显示为自定义提供商。
- 前端组件测试：三个子页、置灰原因、表单校验、窄屏。

## 待确认

1. 官方 Token 的能力位放 `BackendSpec` 还是 `ProviderEnvSpec`？（倾向 `BackendSpec`，它是「这个后端有没有官方 Token」的事实。）
2. 官方 Token 行是否要从「设置 › 模型提供商」的通用列表里隐藏？（倾向隐藏，只在智能体来源弹层和后端账号面板里出现，避免用户误以为是普通提供商。）
3. CodeBuddy 的官方 Token 是否直接复用账号表单（版本 + 域名）？还是只做 Token 输入、版本去账号面板改？
4. 自定义 ACP 的三个选项是全部置灰，还是只显示一行「由它自己的配置决定」、不弹三选一？
5. 官方 Token 清单里 ⚠️ 的后端，逐个跑探针确认后再定 ✓/✗。


## 实现备注（2026-12-13）

- 官方 Token 的标题在**前端**拼：服务端只下发后端显示名（`officialTokenName`）和协议（`officialTokenProtocol`），`<name> 官方 Token` 走语言文件，避免 Go 里出现用户可见中文。
- 目前只把已验证的后端标成 `OfficialToken: true`：CodeBuddy、Claude、Cursor、Command Code、Kiro、TRAE、Antigravity、Grok、DeepSeek Harness。Codex / Kimi / Qwen / MiMo / Pi / OMP / ZCode / Hermes / OpenCode 仍是 false，等探针确认后再开。
- Kiro / TRAE 补了 `OwnServiceEnv`，官方 Token 才能存成 private 行并绑定到正确的后端。
- 官方 Token 行**不再从「设置 › 模型提供商」里隐藏**，而是单独成组（见下节）；列表里能改、能删、能测。
- `providers.kind` 迁移：现有 private 且带 backend 的行标为 official，其余 custom；老 `provider_id` 绑定仍按自定义提供商显示。

## 提供商面板重做（同日）

原来的页签（通用 / CodeBuddy / Cursor / Command Code / Antigravity）把两件事混在一页：同一个 provider 在通用列表里是一行，点进去却跳到另一个页签的表单；页签只认一个账号（有第一个之后「添加」就没了）；官方 Token 被过滤出列表后，没有页签的后端（Claude / Grok / Kiro / TRAE / DSH）建出来的 Token 无处可看、无处可删。

改成**一个列表、两个分组**，分组轴就是凭据是谁发的，和智能体页的叫法一致：

- **自定义模型提供商**：自己填端点 + 密钥。
- **官方 Token**：厂商发的 Token。点「添加」先从后端目录里选后端（`GET /api/backends` 的 `official_token`），再填名称 / 版本 / 地址 / Token；编辑器就是原 `OwnServiceAccountForm`，改成弹窗（`OfficialTokenDialog.vue`），字段按后端注册表出。
- 行压成两行：`名称 + 已设置/缺 Key` / `端点 · N 个智能体在用 · N 个模型`（官方 Token 的端点位置换成版本或「官方端点」）。协议和认证方式留在编辑器里 —— 它们是出问题时才改的东西。
- 「应用到智能体」从保存后的隐藏副作用变成编辑器里的按钮，只对自己服务（private）的 Token 显示：批量绑定会跳过逐台的「改配置文件」确认，原生协议的 Token 走智能体页绑定。
- 预设目录降为列表下方一行脚注。

配套的服务端改动：

- `GET /api/backends` 增加 `official_token` 与 `official_token_protocol`，前端不再持有后端名单。
- **官方 Token 现在无论什么协议都记 `backend`**（以前只有 private 记）：`validateProviderFields` 允许 `kind=official` 带 backend，并要求该后端确实支持官方 Token；`ProviderEnvSupportedProvider` / `selectableProvider` 按 owner 拒绝绑到别的后端。这同时解决了列表里图标认不出厂商的问题。
- 官方 Token 改名 / 换版本仍走 `PUT /api/providers/{id}`，`kind` 一并回传。
- 老数据：`kind` 出现之前的 private 行按协议归到 Token 组，打开时先选后端、保存时 adopt（`backendId` 用 `||` 兜住空值）。
- 同一后端建第二个 Token 时默认名自动加序号，不撞唯一约束。
