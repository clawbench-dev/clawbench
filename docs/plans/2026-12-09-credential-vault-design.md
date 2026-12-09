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

系统提示词里怎么接进去：`internal/agentcore/prompt.go` 的 `buildSystemPrompt` 已经有一段「工具清单」，在它后面加一段凭证清单即可。凭证数量一般十几个，占不了多少上下文。

**注意**：这一段只在有凭证时才加，没有就不加，别让提示词里出现一个空标题。

### 5.3 执行时怎么给

内置智能体的 bash 在 `internal/agentcore/tools/bash.go:98`：

```go
cmd := exec.CommandContext(ctx, shell, flag, args.Command)
cmd.Dir = env.Root
```

现在没设 `cmd.Env`，所以子进程直接继承服务端的环境变量。改法是在 `Env` 结构里加一个字段：

```go
// Secrets 是本轮注入给子进程的凭证（名字 → 值）。只在命令执行期间存在。
Secrets map[string]string
```

然后：

```go
if len(env.Secrets) > 0 {
    cmd.Env = append(os.Environ(), formatSecrets(env.Secrets)...)
}
```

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

- 内置智能体：`bash.go` 的 `Result.Text` 在返回前过一遍；`read.go` 读文件也要过（AI 可能先把值写进文件再读出来）
- 第三方 CLI：ACP 事件流转发前过一遍（见 5.5，但这条路救不了中转站）

**方向二：别让用户看见（顺手做）**

同样的替换也用在写日志、写数据库的地方。现有 `internal/model/provider_env.go` 里的 `RedactProviderEnv` 是同一个思路，可以参照。

**流式的坑**：输出是一段一段来的，值可能被切成两半。要么在脱敏层留一个「尾巴缓冲区」（长度等于最长凭证值），要么只在最终结果上脱敏、流式展示时先不动。**建议后者**：流式展示给用户看不影响模型上下文，模型拿到的永远是完整的最终结果。

### 5.5 第三方 CLI 怎么办

**本期明确不支持**，原因不是偷懒，是链路上做不到：

第三方 CLI（claude、codex 这些）执行命令是它自己的进程干的，模型请求也是它自己直接发给服务商的。ClawBench 既插不进它的命令执行，也看不到它的模型请求。

也就是说：就算我们在 CLI 启动时把凭证注入环境变量，AI 在 CLI 里 `echo` 一下，这个值就进了 CLI 的上下文，然后**直接发给中转站**，我们拦不住，日志里照样有明文。

issue 的核心威胁就是「中转站日志」，所以这条路必须堵死，不能给用户一个假的安心。

二期如果要做，唯一可行的是**代理**：给 CLI 注入一个本地代理地址 + 自签证书，让它的网络请求都走我们，我们在这层把「假字符串」换成真值。openclaw 就是这么做的，工程量大，而且要处理证书固定（有些 CLI 不认自签证书）。等一期跑顺了再评估。

### 5.6 多端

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
| 第三方 CLI 的 AI 看到值 | ❌ 挡不住（本期不支持） |

前四条是 issue 说的场景，够用。第五、六条要挡，只能上代理（AI 拿到的东西本身就是密文，它没法编码一个它不认识的东西）。

这一点必须在界面上写清楚，别让用户以为存进去就绝对安全了。

## 七、分期

**一期（对应 issue 的四条诉求）**

1. `internal/secretstore`：建表、加密、增删改查、名字校验
2. `internal/secretredact`：注册表 + 替换（含 URL/JSON 编码变体）
3. 设置页「凭证」页签（先出 HTML demo 确认视觉，再写 Vue）
4. 内置智能体：提示词注入清单、bash 注入环境变量、工具输出脱敏
5. `secret` 工具的 `list` 动作

**二期（体验）**

6. `request` 动作：AI 说「我需要一个叫 X 的凭证」，界面弹打码输入框，值直接进库，AI 只收到名字

   这块要新增一条「工具阻塞等用户输入」的链路。现有的 elicitation 是 ACP 专用的（`internal/handler/elicitation.go`），内置智能体用不了，得单独做一条。

**三期（严格版）**

7. 网络代理 + 假字符串，挡住「AI 故意编码外传」

## 八、测试

- `secretstore`：加密解密往返、名字校验（危险名、非法字符）、值不可读（没有任何返回值的接口）、更新覆盖
- `secretredact`：普通值、URL 编码值、JSON 转义值、短值不脱敏（避免把正常文本洗掉）、多个值交叉
- `agentcore`：提示词里有清单、没凭证时没有空段、bash 拿得到环境变量、bash 输出里的值被洗掉、read 读出来的值被洗掉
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
