# ACP `session/fork` 实测结果

**日期**：2026-12-13
**环境**：Linux，ClawBench @ 0928f73，`--port 20881 --data-dir /tmp/cbtest-fork`
**探针**：`internal/ai/acp_fork_probe.go`

## 为什么测这个

Fork 一个会话能**复用父会话的提示词前缀**，服务端缓存照样命中，重放几乎免费。
不支持 fork 的后端只能把历史当成文本重新塞进去（见 `internal/service/fork_context.go`），
那部分原文按全价付钱。所以「谁支持 fork」决定了一个后台复盘是便宜还是昂贵。

## 结论（2026-12-13 复核：改用真实会话）

复核方式：直接对各家 CLI 的 ACP 子命令（`kimi acp`、`opencode acp`、`mimo acp`、`omp acp`、
`hermes acp`、`codebuddy --acp`、`mcode acp`、`qodercli --acp`、`qoderclicn --acp`、
`traecli acp serve`）发 `initialize` → `session/new` → `session/fork`，不经过 ClawBench。

第一版探针拿**假会话 id** 去调，判据是「只要不是 -32601 就算方法存在」。这个判据有假阳性：
方法注册了、实现却 `raise NotImplementedError` 的后端会回 `-32603 Internal error`，
照样被记成「支持」。**kimi 就是这样被误判的。**

复核改成：先 `session/new` 建一个空会话，再 fork 它。

- 成功 → 支持
- 业务错误（如 opencode 的 `Cannot fork empty session`）→ 支持（它查了会话）
- `-32601` → 不支持
- `-32603 Internal error` → **不算支持**（空壳）

| 后端 | 宣告 fork | 真实会话 fork | 代码里是什么 | 判定 |
|------|:---:|:---:|---|:---:|
| kimi 1.46.0 | ✗ | `-32603 Internal error` | `kimi_cli/acp/server.py:298` 是 `raise NotImplementedError` | **不支持** |
| opencode 2.2.7 | ✓ | `-32602 Cannot fork empty session` | 路由注册 `session/fork` → `forkSession`，有真实实现 | **支持** |
| mimo | ✓ | 成功（返回新 sessionId） | `unstable_forkSession` → `sdk.session.fork` | **支持** |
| omp | ✓ | 成功（返回新 sessionId） | 真实的 `unstable_forkSession` 实现 | **支持** |
| hermes | ✓ | 成功（返回 sessionId/models/modes） | `acp_adapter/server.py:666` 真实实现 | **支持** |
| codebuddy 2.189.0 | ✗ | `-32601 Method not found` | 包内有 `forkSession`，但没挂到 ACP 请求表 | **不支持** |
| minimax（mcode） | ✓ | 未测（未登录） | 只找到客户端声明和一个应用级 `session_fork` 工具，**没找到 ACP 服务端处理** | 存疑，倾向不支持 |
| qoder 1.1.104 | ✓ | 未测（未登录） | 路由有 `case session_fork`，`forkSession` 有真实实现 | 代码支持，待登录实测 |
| qodercn | ✓ | 未测（未登录） | 与 qoder 同形，有真实实现 | 代码支持，待登录实测 |
| trae 0.216.0 | ✓ | 未测（未登录） | 有 fork 专属错误串（flush live session / invalid sessionId） | 代码支持，待登录实测 |

上一版里 doubao、dsh、openclaw、pi 判为 ✗，本轮未复核，沿用结论。

**未完成实测**（`session/new` 回 `-32000 Authentication required`，会话建不起来）：
minimax、qoder、qodercn、trae、antigravity、cline、commandcode、copilot、cursor、grok、kiro、qwen

## 判据已改（2026-12-13）

`internal/ai/acp_fork_probe.go` 已按上面的复核结论改掉：

- 用 `session/new` 刚建好的**真实空会话**去 fork，不再用假 id；
- `-32601` 和 `-32603` 都不算支持，其余业务错误（invalid params / 未知会话 / 认证 / 忙）算支持；
- fork 成功后尝试删除那个一次性会话；没有 `session/delete` 的后端会留一个空会话，只记日志；
- 探针从「进程启动时」挪到「`session/new` 之后」，并且**每次服务启动、每个智能体只测一次**——否则每开一个会话就会多一个孤儿会话。重启会重测一次，顺便把旧版本探针写错的结论纠正过来。

代价要认：如果某个后端对**空会话**返回 `-32603`、但对有内容的会话其实能 fork，会被永久记成不支持；
反过来，一次瞬时的内部错误也会被当成定论。目前观测到的 `-32603` 只有 kimi 这种空壳，没有遇到这种误判。

## 两条要点

**1. 宣告完全不可靠，而且两个方向都会错。**
opencode 2.2.7 现在宣告了；kimi 不宣告、实现却是空壳；minimax 宣告了、代码里找不到服务端实现。
判定必须以真实会话的实测为准——这就是 `GetForkSession` 先看 `ForkSessionConfirmed` 的原因。

**2. 未登录 ≠ 不支持。**
补测前必须先让对应 CLI 完成登录，否则拿到的是「建不起会话」，与 fork 能力无关。
这类后端在 `GetForkSessionProbed` 里保持 false（未测），不会被误记为「不支持」。

## 补记：CodeBuddy 的 fork 不在 ACP 里

2026-12-13 复测（CodeBuddy 2.189.0）：直接对 `codebuddy --acp` 发 `session/fork`，
返回 `-32601 "Method not found": session/fork`，与上表一致。

但它的包里确实有 fork：

- CLI 有 `--fork-session`（配合 `--resume` / `--continue`，续接时换新会话号）；
- bundle 里有 `forkSession` 实现（检查持久化、子智能体、快照会话），面向 IDE/TUI，
  没有注册到 ACP 的请求表。

所以判据仍然是「ACP 实测」，不是「包里有没有代码」。哪天它的适配器开放这个方法，
探针会在下一个新进程里自动把能力位翻成 true，不需要改代码。

## 怎么复现

```bash
go build -o clawbench ./cmd/server
./clawbench --port 20881 --data-dir /tmp/cbtest-fork &
# 登录拿 cookie
PW=$(cat /tmp/cbtest-fork/auto-password)
curl -X POST localhost:20881/login -H 'Content-Type: application/json' \
     -d "{\"password\":\"$PW\"}" -c /tmp/cbtest-fork/cookies.txt
# 设项目（发消息前必须）
curl -X POST localhost:20881/api/project -b /tmp/cbtest-fork/cookies.txt \
     -H 'Content-Type: application/json' -d '{"path":"/tmp/cbtest-fork/proj"}'
# 建会话 → 发一条消息 → 探针随会话建立自动执行
SID=$(curl -s -X POST localhost:20881/api/ai/sessions -b /tmp/cbtest-fork/cookies.txt \
      -H 'Content-Type: application/json' -d '{"agentId":"kimi"}' \
      | python3 -c 'import json,sys;print(json.load(sys.stdin)["sessionId"])')
curl -X POST "localhost:20881/api/ai/chat?session_id=$SID" -b /tmp/cbtest-fork/cookies.txt \
     -H 'Content-Type: application/json' -d '{"message":"hi","agentId":"kimi"}'
# 看结果
grep "session/fork probe" /tmp/cbtest-fork/out.log
```

注意：会话数有上限（默认 15），批量测时要用
`DELETE /api/ai/session/archive?session_id=<id>&backend=<bk>`（必须 DELETE，且不带 body）腾位置。
