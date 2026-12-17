# 凭证管理设计（issue #801）

> 状态：方案待评审
> 目标：AI 执行任务时能用上凭证，但它的模型请求里永远不出现凭证的值。

## 一句话

用户把凭证存进 ClawBench，AI 只看得见名字和用途，用的时候写 `$名字`，由 ClawBench 在执行命令那一刻填进去；命令的输出在送回给模型之前，先把值抹掉。

## 一、要解决什么

现在 AI 要用一个 API key，只能靠环境变量，而且**用户得在对话里告诉它**「这个 key 在 `OPENAI_API_KEY` 里」。这有两个问题：

1. 用户每次都要手动交代，AI 不会自己知道有哪些可用
2. AI 一旦看到值（比如命令输出里带出来了），这个值就进了它的上下文，然后跟着请求发给模型服务商。用中转站的话，中转站日志里就有明文了

所以要做三件事：**存起来**、**让 AI 知道名字但不知道值**、**执行时填值但输出里抹掉**。

## 二、核心思路

参照 openclaw 的做法（本机 `openclaw` 包里有完整实现和文档，见文末参考），核心是四条：

1. **值存进去就取不出来**。没有任何接口能读回原值，界面上也没有「显示」按钮。忘了就重设。
2. **AI 只看元数据**。名字、用途说明，就这些。
3. **执行时才填值**。AI 写的命令里是 `$OPENAI_API_KEY`，ClawBench 起进程时把值放进环境变量。
4. **输出要洗**。命令跑完，把输出里出现的值替换成 `[已隐藏]`，再交给模型。

## 三、用户看到的样子

设置里多一个「凭证」页签（跟模型提供商、MCP 那些并列）：

- 列表：名字、用途、最后修改时间。没有值，也没有「显示」按钮
- 新增：填名字（只能大写字母数字下划线，比如 `OPENAI_API_KEY`）、用途（一句话，给 AI 看的）、值（密码框，粘进去就存）
- 编辑：只能改名和用途，值只能「重新设置」，不能查看
- 删除：直接删，二次确认

## 四、AI 看到的样子

内置智能体的系统提示词里会多一段：

```
可用的凭证（只有名字，值由系统在执行时注入，你看不到）：
- OPENAI_API_KEY：调用 OpenAI 接口
- PROD_DB_PASSWORD：生产库只读账号
```

AI 写命令时直接用 `$OPENAI_API_KEY` 就行。比如：

```bash
curl -sS https://api.openai.com/v1/models -H "Authorization: Bearer $OPENAI_API_KEY"
```

它拿不到值，也不需要拿。

另外给一个 `secret` 工具，只有一个动作：`list`（返回名字和用途）。提示词里已经列了，这个工具是给「本轮新增了凭证」或者 AI 想确认时用的。

## 五、怎么实现

### 5.1 存在哪里

新建 `internal/secretstore` 包（按项目规矩，新功能开新包，不往 `service` 里堆）。

表 `secrets`：

```sql
CREATE TABLE IF NOT EXISTS secrets (
    name        TEXT PRIMARY KEY,   -- 同时是环境变量名
    description TEXT NOT NULL DEFAULT '',
    value       TEXT NOT NULL,      -- 加密后的密文
    created_at  DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at  DATETIME DEFAULT CURRENT_TIMESTAMP
);
```

**加密**：AES-256-GCM，主密钥存在数据目录的 `secret.key`（权限 0600，首次启动自动生成）。

这里要说明白：**密钥和数据库在同一个目录，所以这层加密防的是「库文件被单独拷走」**（比如备份、发日志时误带），防不住「整个数据目录被拿走」。真要更强，得把主密钥交给系统钥匙串（macOS Keychain / Windows DPAPI / Linux secret-service），那是另一件事，本期不做。

openclaw 连这层都不做，直接明文放 SQLite 靠文件权限。我们多一层是因为成本很低（一个文件 + 几十行代码）。

### 5.2 AI 能看到的清单

`internal/secretstore` 提供 `List()`，只返回 name + description。

**不进系统提示词**：凭证能力做成普通工具（`secret_list` / `secret_http` / `secret_run` / `secret_request`），走和 MCP 工具同一套工具调用机制；模型需要时调 `secret_list` 自己发现名称，不额外往提示词里塞一段凭证清单。

### 5.3 执行时怎么给

内置智能体不往普通 `bash` 工具里注入凭证（普通命令拿不到），而是提供专门的 `secret_run` 工具：命令里写 `$名字`，ClawBench 起子进程时把所有凭证放进环境变量（`internal/agentcore/tools/bash.go` 的 `BashTool.Secrets`，复用同一套超时/进程组/输出截断逻辑）。`secret_http` 则直接在 ClawBench 进程内把地址/请求头/请求体里的 `$名字` 换成真值后发请求。

**两个安全细节**：

- **危险名字要拦**：`PATH`、`HOME`、`LD_PRELOAD`、`NODE_OPTIONS`、`BASH_ENV` 这类名字一旦被覆盖，等于给了任意代码执行。存的时候就拒绝（存的时候校验一次，注入的时候再校验一次，双保险）。
- **值不能含 NUL**：环境变量里放不了 `\0`，存的时候校验，报错说清楚。

### 5.4 怎么防止值漏出去

这是整个方案最关键的一块。分两个方向：

**方向一：别让模型看见（必须做）**

所有工具的输出，在**送回模型之前**过一遍替换。新建 `internal/secretredact`：

- 维护一个进程内的「已知凭证值」集合（凭证加载时登记进去）
- 提供 `Redact(s string) string`：把出现的长于 6 个字符的值替换成 `[已隐藏:名字]`
- 同时处理编码变体：URL 编码、JSON 转义（openclaw 的 `secret-redaction-registry` 就是这么干的，否则 `%2F` 这类会漏过去）

接在哪：

- 内置智能体：在工具循环里统一对**所有**工具的最终结果和进度输出过一遍（`agentcore.Spec.Redact`），覆盖 `bash`、`read` 以及 MCP/凭证工具，不用逐工具改
- 第三方 CLI：凭证工具的输出在主进程桥接接口和 `secret_http`/`secret_run` 内部各洗一遍；第三方 CLI 自己的命令仍拿不到凭证

**方向二：别让用户看见（顺手做）**

同样的替换也用在写日志、写数据库的地方。现有 `internal/model/provider_env.go` 里的 `RedactProviderEnv` 是同一个思路，可以参照。

**流式的坑**：输出是一段一段来的，值可能被切成两半。要么在脱敏层留一个「尾巴缓冲区」（长度等于最长凭证值），要么只在最终结果上脱敏、流式展示时先不动。**建议后者**：流式展示给用户看不影响模型上下文，模型拿到的永远是完整的最终结果。

### 5.5 第三方 CLI 怎么办：走 MCP 工具注入

第三方 CLI（claude、codex 这些）执行命令是它自己的进程干的，模型请求也是它自己直接发给服务商的。**不能**在 CLI 启动时把凭证注入环境变量——AI 在 CLI 里 `echo` 一下，值就进了它的上下文，直接发给中转站，我们拦不住。

但 CLI 的**工具调用**是要经过我们或受我们控制的：ClawBench 本来就会把 MCP 服务注入到 ACP 会话（`session/new`、`session/load`、`session/resume`、`SyncLoadSession` 四条路径，内置的 `clawbench` MCP 服务走的就是这条）。所以做成 MCP 工具，由 ClawBench 这边带着真值去执行，模型只传 `$名字` 占位符，只收脱敏后的结果：

- `secret_list`：返回名字和用途
- `secret_http`：AI 传地址、请求头、请求体，里面写 `$名字`；ClawBench 在本地把真值填进去发请求，响应脱敏后返回
- `secret_run`（可选）：AI 传命令，ClawBench 带着注入的环境变量执行，输出脱敏后返回

**我们不往 CLI 的环境变量里放凭证**：AI 自己 `echo $KEY` 只会拿到空值（fail closed）。

局限：

- **用法变了**：AI 不能再在自己的命令行里写 `curl -H "$KEY"`，要改成调这些工具；「AI 写脚本调 API」的场景改成让工具代跑或直接用 `secret_http`。
- **不支持 MCP 的后端用不了**：豆包、OpenClaw 等置了 `MCPUnsupported` 的后端没有这条保护。
- 防不住的那几条与内置智能体相同（编码外传、写进文件）；彻底挡住仍需三期代理。

### 5.6 缺凭证时向用户要（request）

AI 发现需要某个凭证但清单里没有时，可以调 `secret_request`（名字、用途、为什么要）。**工具会停下来等用户**：ClawBench 推一张打码输入卡片到界面，用户填完直接进库，工具只收到「已保存」，模型永远拿不到值；用户取消则工具返回「用户拒绝了」。

这条「工具阻塞等用户输入」的链路是本期要新做的（现有 elicitation 是 ACP 专用、且只有部分后端支持，内置智能体没有提问工具）。做成一条统一机制：内置智能体的工具循环和 MCP 工具共用同一套阻塞 + 推送卡片 + 响应通道，前端卡片复用现有提问卡片的样式。要注意：用户取消/回合被取消时卡片要收掉、阻塞要释放；等待要有时限。

### 5.7 多端

凭证存在服务端，Web / Android / Termux 都只是连过来用。客户端只做编辑界面，没有本地存储，也没有平台差异。

## 六、这套方案挡得住什么、挡不住什么

| 场景 | 挡得住吗 |
|---|---|
| 中转站日志里出现凭证 | ✅ 挡住（值从来没进过请求） |
| 对话记录里出现凭证 | ✅ 挡住（输出已脱敏） |
| 用户截个图发给别人 | ✅ 挡住（界面上不显示值） |
| AI 不小心 `echo $KEY` | ✅ 挡住（输出脱敏） |
| AI 故意把值 base64 后输出 | ❌ 挡不住 |
| AI 把值写进文件、用户后来打开 | ❌ 挡不住 |
| 有人拿到整个数据目录 | ❌ 挡不住（密钥在同一目录） |
| 第三方 CLI 的 AI 看到值 | ⚠️ 走 MCP 工具时挡住；自己 bash 里没有凭证（空值）；不支持 MCP 的后端无保护 |

前四条是 issue 说的场景，够用。第五、六条要挡，只能上代理（AI 拿到的东西本身就是密文，它没法编码一个它不认识的东西）。

这一点必须在界面上写清楚，别让用户以为存进去就绝对安全了。

## 七、分期

**一期（对应 issue 的四条诉求，含第三方 CLI 与 request）**

1. `internal/secretstore`：建表、加密、增删改查、名字校验
2. `internal/secretredact`：注册表 + 替换（含 URL/JSON 编码变体）
3. 设置页「凭证」页签（先出 HTML demo 确认视觉，再写 Vue）
4. 内置智能体：挂载 `secret_list` / `secret_http` / `secret_run` / `secret_request` 工具（不加提示词清单）、所有工具输出统一脱敏
5. 第三方 CLI：内置 MCP 服务提供同四个凭证工具（见 5.5）
6. `secret_request` + 「工具阻塞等用户输入」统一通道 + 打码输入卡片（见 5.6）

**二期（严格版）**

8. 网络代理 + 假字符串，挡住「AI 故意编码外传」

   一期里 AI 拿不到真值、无法自己编码外传，但通过 `secret_run` 可以让命令把值编码后输出（如 `echo $KEY | base64`）。代理把真值换成假字符串后，AI 根本接触不到真值，这条路才堵死。

## 八、测试

- `secretstore`：加密解密往返、名字校验（危险名、非法字符）、值不可读（没有任何返回值的接口）、更新覆盖
- `secretredact`：普通值、URL 编码值、JSON 转义值、短值不脱敏（避免把正常文本洗掉）、多个值交叉
- `agentcore`：工具结果与进度输出统一脱敏
- `secrettools` / `secretrequest`：列表不返回值、HTTP 代填与响应脱敏、带凭证命令输出脱敏、申请卡片的保存/拒绝/超时/取消
- 一个端到端的：存一个假凭证 → 让内置智能体 `echo $X` → 断言模型收到的工具结果里没有那个值

## 九、明确不做

- 不回读值（没有「显示」按钮，没有 reveal 接口）
- 不做凭证分组、共享、权限（谁登录谁都能看全部，本期单用户场景）
- 不做 Bitwarden / 1Password 集成（issue 里提到的方向，但那是三期以后的事，而且要先解决「外部服务不可用时怎么办」）
- 不做按项目隔离（凭证是全局的，跟现在模型提供商一样）

## 参考

openclaw 的完整实现在本机全局 npm 目录下：

- `openclaw/docs/gateway/secrets/secret-store-and-egress.md` — 存储、假字符串、代理的完整说明
- `openclaw/docs/tools/secrets.md` — AI 侧的工具设计（list / request / delete）
- `openclaw/dist/sentinel-D8TyDpFw.mjs` — 假字符串的加密实现（AES-256-GCM）
- `openclaw/dist/secret-redaction-registry-DorVHn0l.mjs` — 输出脱敏注册表
- `openclaw/dist/proxy-server-BeEBvbC_.mjs` — 代理里的替换逻辑

值得注意的是：openclaw 文档里也明确写了，这套代理**只对它自己启动的进程有效**，ACP 子进程（Claude Code 这类）不走这条路。跟我们的结论一致。
