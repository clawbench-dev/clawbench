# demo-app：平台能力样例应用

日期：2026-12-02
状态：**第一批已实施（2026-12-02）**，见文末「实施记录」。

---

# 实施记录（第一批）

第一批已落地，端到端跑通。与之不符的细节以本文件为准。

## 实际交付

| 模块 | 文件 | 说明 |
|---|---|---|
| 清单 | `internal/apphost/manifest.go` | 清单结构与校验，未知字段按错处理 |
| 注册表 | `internal/apphost/registry.go` | 扫目录读清单，坏应用不隐藏、不拖垮整体 |
| 进程托管 | `internal/apphost/process.go` | 起停、端口分配、健康检查、日志、运行态 |
| 进程组 | `internal/apphost/proc_unix.go`、`proc_windows.go` | 停止时连子进程一起收 |
| 令牌 | `internal/apphost/token.go` | HMAC 签名的作用域令牌，密钥每次启动重生成 |
| 目录边界 | `internal/apphost/workspace.go` | 只有带后台的应用有目录，路径不许越界 |
| 接口 | `internal/handler/apps.go` | 列表 / 起停 / 状态 / 转发 / 纯前端代发 / 页面 |
| 路由 | `internal/handler/handler.go` | `/api/apps` 与 `/api/apps/` 两条注册 |
| 装配 | `cmd/server/main.go` | 建注册表、建令牌签发器、交给 handler |
| 左栏 | `web/src/composables/useHostApps.ts` | 运行期应用清单，与编译期页签并存 |
| 左栏渲染 | `web/src/components/dock/HostAppFrame.vue`、`HostAppTabButton.vue` | iframe 容器与入口按钮 |
| 左栏接入 | `web/src/App.vue` | 两种栏位都追加应用条目与面板 |
| 样例 | `examples/demo-app/`、`examples/demo-app-lite/` | 带后台 / 纯前端，能力清单刻意一致 |
| 目录边界 | `internal/apphost/workspace.go` | 私有目录只有带后台的应用有 |
| 路由 | `internal/handler/apps.go` | 列表 / 起停 / 转发 / 代发 / 页面 |
| 装配 | `cmd/server/main.go` | 启动时装配，退出时 StopAll |
| 样例 | `examples/demo-app/`、`examples/demo-app-lite/` | 两个样本，界面相近、路径不同 |

## 与设计的偏差点

1. **清单不落在 `{data-dir}/apps/<id>/manifest.json` 之外**——与原设计一致，没有落库。
2. **健康检查前就启动进程监视**。原设计是"健康检查失败后再监视"，实测发现"启动即崩"的应用每次都要等满 30 秒超时，且日志里真正的原因晚 30 秒才出现。改为先监视、`exited` 通道让健康检查立刻失败，并附上日志尾。
3. **`APP_WORKSPACE` 由平台注入**，清单里写它会被判错（与 `APP_PORT` 同一处理）。
4. **应用未运行时转发返回 409**，不自动启动：启动是显式动作，不能把 30 秒藏进一次请求里。

## 端到端验证（真实实例，非单测）

在 `/tmp/e2e-data` 启动独立实例（端口 21123），装入两个样例应用，逐条验证：

- 应用列表同时列出 hosted 与 frontend 两种形态
- 未启动时转发 → 409
- 启动 → running，分配端口 30001，记下 PID
- 转发 `/api/apps/demo-app/api/self` → 应用回答，**用户 cookie 未出现在应用日志中**
- 应用私有目录可写可读；`../escape.txt` 被拒（400）
- 纯前端页面 `/ui/` 正常发出；对其 `start` → 400
- 纯前端 `app.self` 代发返回身份，且 `workspace: null`
- 纯前端代读项目文件成功；清单外的 `file.write` → 403；`../../etc/passwd` → 403
- 停止 → 进程消失、端口释放
- 再次启动 → 新 PID、端口可复用
- 主服务收到 SIGTERM 退出 → **应用进程随之结束，无孤儿**

## 测试

- `internal/apphost/`：覆盖率 90.2%，`-race` 干净
- `internal/handler/`：全量通过（含 OpenAPI 双向校验）
- `cmd/server/`：路由守卫测试通过

`-race` 在 `internal/handler` 里报出的竞态**全部来自既有测试脚手架**
（`store.SetDBForTest` / `setupTestEnv` 的全局状态），本次新增文件不在任何竞态栈中。

## 本次修复的真问题

1. **`Runtime()` 锁外读取运行态**——`-race` 抓到 watch 写 state 时状态查询正在读它。改为锁内取快照。
2. **健康检查空等超时**——见偏差点 2。
3. **令牌签的是原文、验的是编码串**——自己签的自己不认。统一为"解码后再验"。

## 第二批及后续（2026-11-28 更新）

原计划第二批的能力已全部落地：调 AI 不弄脏会话（`_ask`）、外部写通知（`_notify`）、
分享（`_share`）、脚本（`_script`）、任务（`_task*`）、放进聊天框（`_chat/inject`）、
iframe 语音桥（`clawbench-voice.js`）、拖拽与文字注入、前端左栏嵌入。

之后又补了四块：

1. **应用中心改成插件**（`web/src/plugins/appcenter/`）：独立页签、面板、设置页；
   应用条目与编译期页签进同一条溢出计算。
2. **自定义图标**：清单 `icon`，data URL 随列表下发；尺寸与 lucide 图标一致。
3. **页面请求改由父页面代发**：沙箱页面自己 fetch 必然 "Failed to fetch"，新增公开的
   `/clawbench-app-client.js` 与 `HostAppFrame` 的 request/response 桥。
4. **前后端 SDK**：`sdk/go`（独立 Go 模块）与 `sdk/js`（npm 包），平台发出的脚本就是
   SDK 那份，有逐字节比对测试。

仍未做：应用商店 / 在线安装、逐应用权限 UI、平台设计令牌下发（应用自己决定外观）。

`examples/demo-app` 的后端已经切到 Go SDK；目录带 `go.mod` + `vendor/`，SDK 打进
vendor，拷贝出去仍能离线编译。

规格见 [`docs/spec/features/apps.md`](../spec/features/apps.md)。

---

# 原始设计

## 要解决什么问题

我们要让用户自己写一个应用（前端 + 后端，技术栈随意），跑在这台机器上，被嵌进
左侧面板，并且能跟平台现有的能力（文件、AI、检索、语音、通知、分享、定时任务）
联动起来。

在动 SDK 之前，先做一个**样例应用**。它自身功能极简单——左边一列能力清单，点一项，
右边原样显示这次调用的请求、返回、耗时、失败原因。它的价值不在功能，而在于：

1. 把"托管 + 转发 + 授权 + 嵌入"这条主线跑通，证明结构成立；
2. 把每一项能力真的打一遍，**平台缺什么、哪里别扭，一次暴露干净**；
3. 为将来的前端 SDK / 后端 SDK 提供真实的需求依据（而不是拍脑袋设计）。

样例应用做完，我们得到的不是"一个 demo"，而是"一个 demo + 平台真的具备了这些能力"。

## 已确认的决策

1. 名字：`demo-app`，代码放 `examples/demo-app/`（**不是** `internal/plugin/`——它不是
   编译进主程序的插件，是独立进程）。
2. 语言：Go，与主程序同一套工具链，用户改起来最省事。
3. 第一版范围：**只做"能跑起来 + 身份查询 + 文件读写"**，把主线打通，先不碰会卡的几项。
4. 样例应用的后端**由平台托管起停**，不允许自己 `nohup` / 注册系统服务。
5. 端口**由平台分配**，经环境变量传入，应用不自己挑。
6. 浏览器**不直连**应用端口，一律走平台转发。
7. 鉴权用**作用域令牌**（Scoped Token）：一份写清"能调哪几个口、只能看哪个项目、
   何时过期"的清单，而不是把登录态给应用。
8. 应用分**两种形态**，清单里一个字段标明（见下「两种形态」）：
   - **带后台**：应用自带一个进程，平台托管起停、分端口、转发，**有自己的可读写目录**；
   - **纯前端**：只有页面，没有进程、没有端口、不用起停，数据由平台代取，
     **没有自己的目录**。
9. 第一批**两种形态一起做**，样例也做成两个：`demo-app`（带后台）与
   `demo-app-lite`（纯前端），能力清单一致，并排放着对比。
8. **前端嵌入放第一批**，不推迟。第一版的验收形态就是"在左侧面板里打开 demo-app"，
   而不是先用浏览器直连应用端口验证。
9. **应用能生成免登录分享链接**，但**只限它自己 workspace 里的产出**。不给他人项目里
   的文件生成链接。

## 两种形态

| | 带后台（`demo-app`） | 纯前端（`demo-app-lite`） |
|---|---|---|
| 进程 | 应用自带，平台托管起停 | 没有 |
| 端口 | 平台分配，反代转发 | 没有，页面由平台直接给 |
| 身份 | 应用后端拿**作用域令牌** | 平台**以真实用户身份**代发 |
| 数据怎么来 | 应用自己调平台接口 | 平台按页面声明取好，再送进页面 |
| 目录 | 有，可读写 | **没有** |
| 主要风险 | 进程越权 | 页面偷读登录态 / 直连接口 |

**为什么不能把"纯前端"当成"带后台但后台为空"**：三处走法根本不同——身份、启动、
安全。混着做，第二批接第二种形态时第一批要返工。

**纯前端能做什么**：查数据、筛选排序、图表、实时订阅、调一次 AI 拿结果、往聊天区
丢内容、写一条通知、语音输入、拖拽。覆盖了大多数"用完就丢的小界面"。

**纯前端做不到**：不能按自己的节奏自动刷（页面关了就没了）、不能联网调外部接口
（沙箱规则）、不能自己存状态（刷新即失）、不能放密钥（代码用户看得到）、
**没有自己的目录，所以也不能存产出、不能生成分享链接**。
凡是要碰这五样的，必须有后台。

## 为什么三件事必须这样定

**平台托管起停**：本项目硬约束是「一个数据目录只能跑一个服务端」、长期运行的东西
只有一个归属。应用进程属于这一类，自起会绕过这条规矩，也会在数据目录被锁的情况下
留下孤儿进程。

**端口由平台分配**：写死端口迟早撞车，撞了表现为"应用起不来但没有明显报错"。平台
分配 + 环境变量传入，应用启动时照读即可。

**浏览器不直连**：直连意味着应用要自己处理登录、自己的端口暴露在局域网里、将来想换
容器或换机器就得改前端。走平台转发一次换来三件事，值得。

## 技术名词对照（供使用者查资料）

| 我们说的 | 通常叫法 |
|---|---|
| 应用自带后端、独立进程 | 独立进程 / 侧车进程（sidecar） |
| 走平台转发访问应用 | 反向代理 |
| 那份"授权单" | 作用域令牌（scoped token） |
| 平台对外开放的能力 | 宿主 API / 嵌入契约 |
| 前后端各一套的接入包 | 浏览器端 SDK / 服务端 SDK |

---

# 第一批：现在就能跑通的

范围：**能跑起来 + 身份查询 + 文件读写 + 在左侧面板里打开**。

## 1.1 平台侧要做的事（新增，按依赖顺序）

### (a) 应用清单与注册表

新增 `internal/apphost/`：

- `manifest.go`——应用清单的结构：应用 id、显示名、**形态（`kind: "hosted" | "frontend"`）**、
  启动命令、工作目录、需要的环境变量、健康检查路径、失败是否自动重启、允许的能力清单。
  `kind: "frontend"` 的应用不读启动命令、不分配端口、不参与进程监管。清单本身存 JSON 文件
  （`{data-dir}/apps/<id>/manifest.json`），**不建数据库表**——第一版只需要能被读到，
  `app` 的单据化留到第二批再谈。
- `registry.go`——读 `{data-dir}/apps/*/manifest.json`，对外提供 `List / Get`。
- `state.go`——每个应用一个运行态：`stopped / starting / running / failed`，加已分配
  端口、进程号、启动时间。**运行态只有这一个归属**，前端不能另存一份。

要改的文件：
- 新增 `internal/apphost/manifest.go`、`registry.go`、`state.go`、`process.go`
- 新增 `internal/apphost/*_test.go`

### (b) 进程托管

`internal/apphost/process.go`：

- 启动：`exec.CommandContext` + 独立进程组（`Setpgid`），保证停止时能连子进程一起收掉。
  **这块照抄 `internal/service/task_script.go` 的做法**（它已经处理了超时、进程组 kill、
  输出上限），不要另写一套。
- 端口分配：从平台端口往上找空闲端口（避开主服务端口和 SSH 端口，参考
  `cmd/server/main.go` 的 `reservedPortsFor`），分配后经环境变量 `APP_PORT` 传入。
- 健康检查：轮询清单里的健康检查路径，超时进 `failed`，不阻塞主服务启动。
- 停止：先发信号，宽限期后杀进程组。
- 日志：写 `{data-dir}/apps/<id>/app.log`，滚动截断。**走封装，不裸 `log`**。

启动策略：**不随主服务一次性拉起全部应用**。有人打开该应用时才起，闲置一段时间后停。
第一版可以只做"打开即起、主服务退出时全停"，闲置回收放到第二批。

### (c) 反向代理

新增 `internal/handler/apps.go`（因为要挂路由，必须落在 handler 包；业务在
`internal/apphost`）：

- `GET /api/apps`——列出应用（清单摘要 + 运行态 + 形态）。
- `POST /api/apps/{id}/start`、`POST /api/apps/{id}/stop`——显式起停（`frontend`
  形态一律返回 400，它没有可起停的东西）。
- `GET /api/apps/{id}/status`——运行态 + 端口 + 最近日志尾部。
- **`/{id}` 前缀的全部请求转发**到该应用的 `APP_PORT`（仅 `hosted`）。
- **`frontend` 形态**：`GET /api/apps/{id}/ui/` 直接把该应用的静态页面发出去；
  **`POST /api/apps/{id}/invoke`** 是平台代发入口——请求体写明要调哪项能力、参数是什么，
  平台按清单校验后以真实用户身份执行，结果回给页面。

转发要点：
- 必须走 `middleware.Auth`（登录用户才能访问），路径形态以 `RegisterRoutes` 里的
  实际注册为准。
- 转发时**注入作用域令牌头**（见 (d)），应用据此回调平台接口。
- 转发**不带**用户的 session cookie——cookie 留在平台侧，这是把登录态与应用隔开的关键。
- 路由要同时在 `internal/api/openapi.yaml` 登记（`openapi_drift_test.go` 会双向校验
  路径与鉴权）。

要改的文件：
- 新增 `internal/handler/apps.go`、`internal/handler/apps_test.go`
- 改 `internal/handler/handler.go:351` `RegisterRoutes` 加路由
- 改 `internal/api/openapi.yaml`
- 改 `cmd/server/main.go`：`registerPlugins(port)` 附近启动 apphost 的进程监管，
  退出时 `defer` 停全部应用（注意 `startPlugins / stopPlugins` 现有的先后顺序约束，
  见 `cmd/server/main.go:1446-1465` 的注释）

### (d) 作用域令牌

新增 `internal/apphost/token.go`：

- 令牌内容：应用 id、允许的能力列表、允许的项目 id、签发时间、过期时间。
- 签名：**复用现有的 `model.VerifyAIToken` 那套思路**——用 `model.CookieToken` 做密钥，
  改密码即作废全部在途令牌。不要新造一套密钥体系。
- 校验：`middleware` 里加一条与 `IsAITokenRequest` 平行的判定，要求
  **`IsLocalhost(r)` 且令牌有效且能力在清单内**。三层缺一不可：令牌从外网重放要被拒、
  过期要被拒、能力越界要被拒。

第一版允许的能力只有三项：`identity:read`、`file:read`、`file:write`。

要改的文件：
- 新增 `internal/apphost/token.go`、`token_test.go`
- 改 `internal/middleware/auth.go`：新增 scoped-token 判定函数（与
  `IsAITokenRequest` 并列，不要改造已有函数）
- 改 `internal/model/`（若需新增令牌载荷类型）

### (e) 身份查询

- `GET /api/apps/self/identity`——返回当前用户、当前项目、已开启的功能开关。

功能开关直接复用 `ServeFeatures`（`internal/handler/features.go:40`）的逻辑，
但**要给应用用的版本返回精简形态**，不要把内部 `Reason` 的原始英文常量泄露到界面上。

要改的文件：
- 新增 `internal/handler/apps_identity.go`（或并入 `apps.go`）
- 对应测试

### (f) 应用目录边界

**只有带后台的应用有私有目录**，路径 `{data-dir}/apps/<id>/workspace/`：

- 应用读写文件**只能落在这个目录里**，且只有 `hosted` 形态才有。
- 跨目录访问（比如读用户项目文件）必须走平台接口，由平台按令牌的项目范围校验。
- 实现上复用 `resolveAbsPath` / roots 那套路径收敛，**不要自己拼接路径**。
- **`frontend` 形态没有目录**。它读文件只能由平台代取（读哪个由平台按真实用户权限
  决定），写入完全没有通道。连带后果：**它不能生成分享链接**——分享的前提是"有个
  东西在某个地方"，它没有。所以 `demo-app-lite` 的能力清单里没有"写文件"和"分享"两项。

要改的文件：
- 新增 `internal/apphost/workspace.go`
- 改 `internal/handler/file.go` 的路径解析入口，使其接受"应用作用域"这一种新身份

## 1.2 前端嵌入（第一批必做）

### (g) 运行期加载一个页签

左栏页签现在是**编译期**枚举的（`import.meta.glob('@/plugins/*/plugin.ts')`），运行时没有
"注册一个页签"的接口。要支持装应用进来，必须新增一层运行期加载。

现成能复用的是 `web/src/composables/dockPluginTypes.ts` 里的 `DockPlugin` 字段约定
（`order / titleKey / icon / panel / badge / available / deeplinks`），把它从"编译期清单"
改成"运行期加载一个 iframe"。

**一个必须先解决的问题**：现有预览一律用 `sandbox="allow-scripts allow-same-origin"`
（如 `web/src/components/file/HtmlPreviewBody.vue:28`）。这个组合意味着页面与主站同源、
能读登录态、能发任意请求——正是"应用不可信"要挡的东西。应用 iframe **不能照抄这个
组合**，必须去掉 `allow-same-origin`，靠平台转发 + postMessage 桥通信。

要改的文件：
- 新增 `web/src/composables/useHostApps.ts`——拉 `/api/apps`、维护运行态、提供打开/关闭
- 新增 `web/src/components/dock/HostAppFrame.vue`——只渲染 iframe 的容器，地址走
  `/api/apps/{id}/`（平台转发），**不加 `allow-same-origin`**
- 改 `web/src/composables/dockPluginRuntime.ts`：页签清单 = 编译期插件 + 运行期应用
- 改 `web/src/App.vue`：左栏渲染时把运行期应用一并画出来
- 新增测试 `web/src/composables/__tests__/useHostApps.test.ts`：断言未登录 / 别的项目
  看不到该应用

第一版**不支持应用页签拖拽排序、不支持应用自定义图标**，统一用一个默认图标。

## 1.3 两个样例应用

```
examples/demo-app/               带后台（kind: hosted）
  main.go           服务入口：读 APP_PORT，起 HTTP
  manifest.json     清单（启动命令、健康检查、能力声明）
  ui/index.html     单页：左清单右结果
  README.md         怎么跑、怎么加一项能力

examples/demo-app-lite/          纯前端（kind: frontend）
  manifest.json     清单（没有启动命令，只有能力声明）
  index.html        同一个界面，但数据走平台代发
  README.md         与 demo-app 的差异逐条对照
```

第一版的界面只放四项（两边**完全一样**，只有背后走的路不同。纯前端没有目录，
所以"列我的目录 / 写一个文件 / 读回来"这三项在它那边换成"列一个项目目录 / 读一个
项目文件 / 问一句 AI"——同样四项、同一个排版，一眼能看出差别在哪）：

| 清单项 | 带后台怎么走 | 纯前端怎么走 | 期望结果 |
|---|---|---|---|
| 我是谁 | 后端拿令牌调身份接口 | 平台代发 | 用户 + 项目 + 已开功能 |
| 列目录 | 后端调文件接口（自己 workspace） | 平台代发（列项目目录） | 列表；纯前端那个是空目录 |
| 写一个文件 | 后端调文件接口 | **不支持**（没有目录） | 带后台成功 + 路径 |
| 读回来 | 后端调文件接口 | 平台代发（读项目文件） | 内容与预期一致 |

每项右侧固定显示四行：**请求（方法 + 路径 + 有没有带令牌）、状态码、耗时、原始返回或错误**。
不做美化、不做摘要——越透明越好。**两个样例并排放着，同一件事两条路的差别一眼可见**，
这正是将来写两套 SDK 的需求依据。

## 1.4 第一批的验收标准

1. `./build.sh` 通过，`go test ./internal/apphost/ ./internal/handler/` 通过，
   `npx vitest run web/src/composables/__tests__/useHostApps.test.ts` 通过。
2. 手动验收：把 `examples/demo-app` 与 `examples/demo-app-lite` 都装进 `{data-dir}/apps/`，
   **在左侧面板里分别打开** → 两个的四项全部点通，结果一致。
3. 反向验收（这一条比上面更重要）：
   - 不带登录态访问 `/api/apps/demo-app/` → 401；
   - 把应用端口直接用浏览器打开 → **应该打不到**（只能经平台转发）；
   - 伪造一个越权令牌 → 403；
   - 主服务被 `kill` 后，应用进程**不残留**（`/proc` 里查不到）；
   - 应用 iframe 的 `sandbox` 属性里**不含 `allow-same-origin`**（测试钉住）；
   - **`demo-app-lite` 的 `/invoke` 请求里声明清单外的能力 → 403**；
   - **`demo-app-lite` 请求写文件 / 请求分享 → 拒绝**（它没有目录，这两项根本不在它
     的能力清单里）；
   - 对 `frontend` 形态调 `start` / `stop` → 400。
4. 端到端耗时与日志：`app.log` 里有启动、健康检查、请求、停止四类记录。

---

# 第二批：会卡的，以及每个卡点要改平台哪里

这一批每一项都**现在跑不通**。列在这里的目的是：样例应用做到哪一步，就把对应那一处
平台代码补上。**跑不通本身是本批次要收集的最有价值的产物。**

## 2.1 不弄脏会话地调用 AI

**现状**：所有 AI 调用路径都要先有一个 `session_id`，就要在项目里落一行
`chat_sessions`。相关实现：`internal/handler/chat.go:151`（`AIChat`）、
`internal/handler/queue.go:285`（入队）、`/api/ai/session/btw`（旁路提问，走独立表
`btw_questions`，**不进对话**）。

**卡点**：应用想"帮我总结这段，别记进我的对话历史"，现在做不到。

**要改**：新增一个不落会话的调用入口。最省事的做法是**把 btw 那条路抽出来做成通用版**——
它已经在用独立表、已经不进对话历史、已经有"不污染"的语义，改造成本最低。

- 改 `internal/handler/chat.go`（或新增 `internal/handler/ai_stateless.go`）
- 改 `internal/service/`：复用 btw 的落库路径，不要新建第二套
- 改 `internal/api/openapi.yaml`
- 新增契约测试：断言调用后 `chat_history` 与 `chat_sessions` 行数不变

## 2.2 iframe 里的语音输入

**现状**：语音输入的设计是"焦点在谁身上就往谁那写"（`web/src/utils/voiceTarget.ts`）。
父文档里 `document.activeElement` 是那个 `<iframe>` 元素，`createVoiceTarget` 返回
null，于是识别结果落进"胶囊"缓冲区，进不了应用的输入框。

**卡点**：应用页面里的输入框接不到语音。

**要改**：
- `web/src/utils/voiceTarget.ts`：新增"iframe 内宿主"这一类，经 `postMessage` 桥接，
  复用已有的 `VoiceTargetHost` 七方法抽象（读全文 / 读选区 / 是否聚焦 / 替换 /
  恢复选区 / 是否还活着 / 光标矩形）——**这套抽象已经证明能接任意编辑器**
  （CodeMirror 就是这么接的，见 `web/src/components/file/CodeMirrorViewer.vue:645`），
  不要再造一套。
- `web/src/composables/useVoiceInput.ts`：识别结果分发时先问应用宿主。
- 应用侧提供一份极简的桥接脚本（放进 demo-app 的 `ui/`，作为样例的一部分）。
- 测试：`web/src/utils/__tests__/voiceTarget.test.ts` 补 iframe 宿主用例

## 2.3 从外部写一条站内通知

**现状**：`internal/plugin/notifications/notifications.go` 只有 `GET` / `DELETE
/api/notifications`，写入在 `internal/service/notifications.go:150` `StoreNotification`，
**没有对外入口**。

**卡点**：应用没法让用户收到"你的导出完成了"这类通知。

**要改**：
- `internal/plugin/notifications/` 新增写入路由，走 scoped token 的能力位 `notify:write`
- 写入路径复用 `StoreNotification`，不新建存储
- 前端 `web/src/components/notifications/` 不需要改（本来就能显示）
- 测试：越权写入要 403

## 2.4 系统推送

**现状**：前端有 `useNotification.ts` 的 `showBrowserNotification`，桌面走 Electron 的
`nativeNotify` 桥（`desktop/src/main/notification.ts:122`），但**没有给外部页面的公开通道**。

**卡点**：应用最小化时弹不出系统通知。

**要改**：
- 前端新增一个受控入口（应用经平台转发调用，不是页面直接调）
- 需要注意桌面端"最小化时仍能弹"这一条是桌面壳的核心价值，不能因为多一层转发就失效
- 测试：`web/src/composables/__tests__/` 补用例

## 2.5 文件接口收口

**现状**：读写删改分散在 `/api/file/*` 十几个动词下，内聚性差。

**卡点**：应用要记一堆零散路径，样例里每加一项就要多写一段。

**要改**：包一层统一的"文件操作"入口，内部转调现有实现。**不删旧接口**（前端还在用）。

## 2.6 应用注册定时任务

**现状**：`internal/service/task_script.go:160` 的 `RunTaskScript`（超时、进程组 kill、
输出上限都做了）是个现成的半成品沙箱，但它只挂在定时任务的"前置脚本"字段上，**没有
独立入口**。

**卡点**：应用没法在没人打开时自己跑。

**要改**：
- 把 `RunTaskScript` 从任务表解耦成一个可独立调用的能力
- 明确边界：**应用只能跑"自己的活儿"，不能借定时任务发起 AI 调用**（AI 那部分仍由
  用户在任务里配，避免成本不可控）
- 改 `internal/service/scheduler.go` 与 `internal/handler/`
- 测试：注册的任务只跑脚本、不触发 AI

## 2.7 分享

**现状**：`internal/plugin/share/` 已经完整（文件/会话生成免登录只读链接，token 即凭证，
关闭功能即撤销、共享同一套 `confineSharePath` 收敛）。

**结论（已定）**：应用**可以**生成免登录链接，但**只限自己 workspace 里的产出**。
不给他人项目里的文件生成链接。

**要改**：
- `internal/plugin/share/` 新增一类可分享对象：应用产物（落在应用 workspace 下的路径）
- 管理面的项目归属判定：从"令牌里的项目"推出来，不接受调用方自己传项目 id
- 复用现有的 token 格式与撤销机制（`ShareDisableEffect`），不新建一套
- 测试：拿别人的项目 id 申请 → 拒绝；应用关功能后旧链接立刻失效

## 2.8 拖拽与文字注入

**现状**：
- 拖拽：`web/src/utils/attachDrag.ts:36` 用自定义 MIME 传 `{path, isDir, ...}` 的 JSON；
  `web/src/utils/quoteDrag.ts:42` 传引用说明数据。两者**故意用两个 MIME**，理由是引用
  条目的 `Path` 是人类可读标签而非路径，混进 `filePaths` 会导致整条发送 404。
- 跨 iframe：**字符串能过去，真正的 `File` 对象不行**（`webkitGetAsEntry` 的文件夹
  展开在 iframe 里失效）。
- 文字注入：`web/src/utils/chatInputInjection.ts:14` 的 `injectChatInput(text)` 已经写好，
  **但全项目没有任何调用方**（只有它自己的测试）。

**卡点**：只有一处——应用往聊天区拖东西时，必须走"传路径"或"传说明数据"，**不能传文件本体**。

**要改**：基本不用改平台。样例里按"传路径字符串"实现即可。这份约束要写进
demo-app 的 README，否则将来使用者一定会踩。

---

# 不做的事（明确边界）

| 能力 | 为什么不开 |
|---|---|
| 终端 | 给的是完整 shell，等于把机器交出去 |
| SSH 隧道 | 暴露内网拓扑（接口专门为此拆成公开版和登录版两份） |
| 邮件 | 手里握着多个账号的凭据 |
| 群聊编排 | 状态机复杂，容易牵连全局状态 |

将来若要开放这三项，应当是**能力位**式（比如只给只读的 `/api/ssh/info`），
而不是整个路由前缀。

# 风险与已知取舍

1. **不先写 SDK**。先让 demo-app 裸调接口跑通，再把别扭处抄成 SDK。理由：SDK 只是把手，
   真正拦事的是平台校验；先写 SDK 会逼着在没有真实应用的情况下猜需求，改一次就牵动所有
   使用方。
2. **不做应用间互相调用**。默认不允许，要调用必须明确写进能力清单。加这一层会让权限模型
   多出一层"谁代替谁"的语义。
3. **不做容器与远程机器**。第一版只支持本机进程。定义好清单结构，将来加 `runtime: container`
   不会推倒现有设计。
4. **运行态只有一个归属**（`internal/apphost/state.go`）。前端不另存一份——这是本项目
   反复踩过的坑（会话运行态就是这么收的）。
5. **应用清单第一版用 JSON 文件而非数据库表**。代价是没有查询、没有事务；收益是不必现在
   就定表结构。等"版本、权限、发布"这几件事进来时再单据化。

## 实施中实际踩到并修掉的问题

这一节只记"为什么代码是现在这样"，不重复上文的设计。

1. **健康检查空等 40 秒**。应用启动后立刻崩掉时，原实现要等满健康检查超时才报错，
   而且日志里看不出原因。改为：进程一退出就立即失败，并把应用日志的尾巴带进错误。
   实测从 30 秒降到 0.2 秒。判据不是"快"，而是"崩了要知道为什么崩"。
2. **运行态读取有数据竞争**。`-race` 抓到 `Runtime()` 读的时候 `watch()` 正在写。
   修法是读之前拿锁。这类问题在单线程测试里看不出来，只有并发跑起停才会现。
3. **令牌签的是原文、验的是编码后的串**，自己签的自己不认。统一成解码后再验。
4. **反斜杠在 Linux 上不算越界**。`..\x` 在 POSIX 上是一个名字里带反斜杠的合法文件。
   写它的人想的是"回退两级"，所以直接按越界拒绝——比接受一个名字诡异的文件更接近
   意图，也不会换到 Windows 后突然变成真越界。

## 第二批里已经做完的两项

原计划放在第二批，但它们其实是样例最想要的能力，所以提前做了：

- **不弄脏会话地调 AI**：`POST /api/apps/_ask`。走用户选定的摘要模型
  （`ai_summary`），不建会话、不写 `chat_history`、不碰运行态。返回里带
  `sessionCreated: false`，界面可以直接告诉用户"这次没有产生对话记录"。
  与 `/btw` 不是同一件事：btw 读会话上下文并落 `btw_questions`，这里什么都不落。
- **从外部写一条通知**：`POST /api/apps/_notify`。新增通知种类 `app`，按
  "无本地来源"注册（与 forge、usage 同类）。同一个 `eventId` 重复提交只落一条，
  这是幂等的；不传就由平台生成，因为"应用主动留一条提醒"每点一次就该多一条。

两项都通过纯前端形态的 `/invoke` 代发通道可达（能力名 `ai.ask`、`notify.write`），
带后台的应用则用令牌直接调这两个接口——两条路都在样例里演示了。

## 实施中踩到的第二组问题（第二批两项 + 管理能力）

5. **`/api/apps/_ask` 把所有错误都报 500**。没配摘要模型是调用方**可以处理**的
   状态，界面据此能提示"去设置里选一个模型"；报 500 时它除了"出错了"没有别的
   可说。改成 400 + `SummaryModelNotConfigured`，并加了钉住这个行为的测试。
6. **前端读了一个服务端根本不返回的字段**。前端按 `{apps, broken}` 两段解析，
   而服务端一直把坏应用混在 `apps` 里、用 `broken` 标记。结果"坏在哪"永远显示
   不出来。改成按服务端的真实形状拆开——这类"两边各自以为"的错，测试里用假数据
   是发现不了的，只有对着真接口跑才现。
7. **删除应用的顺序**。先删目录再停进程会留下占着端口的孤儿，而平台再也找不到
   它。接口强制"先停再删"，并有测试钉住。
8. **转发没告诉应用平台地址**。应用只知道自己在 127.0.0.1 的某个端口上，拼不出
   平台在哪，就没法回调平台接口。补 `X-ClawBench-Platform` 头。

## 端到端实测（最终，2026-12-02）

独立实例（端口 21125），数据目录 `/tmp/fin-data`，装了两个样例**外加一个故意写坏
的应用**，逐条验证：

| 验证点 | 结果 |
|---|---|
| 未启动时转发 | 409 |
| 启动 → running + 平台分配端口 | 通过 |
| 转发访问应用，应用看到项目与平台地址 | 通过 |
| 用户 cookie 没传到应用 | 通过（应用日志里查不到） |
| 私有目录写 → 读 | 通过 |
| `../escape.txt` | 被拒 |
| 纯前端页面 | 200 |
| 纯前端代读项目文件 | 通过 |
| 纯前端代写通知 | 200 |
| 清单外能力 | 403 |
| `../../etc/passwd` | 被拒 |
| 同一 `eventId` 提交两次 | 库里只有 1 条 |
| 没配模型时调 `_ask` | 400 + 明确 msgKey |
| 坏应用出现在列表里并给出原因 | 通过 |
| 对它调 start / 打开页面 | 400 / 404 |
| 删除应用 | 200，进程结束，目录消失，端口释放 |
| 主服务 SIGTERM | 应用进程跟着结束，无孤儿 |

## 第二批完成情况（2026-12-02 续）

第二批里除"应用注册定时任务"之外全部做完，包括原本列为"会卡"的几项。

### 补上的平台能力

| 能力名 | 接口 | 说明 |
|---|---|---|
| `share.link` | `POST /api/apps/_share` | 给应用 workspace 里的文件生成免登录链接，路径钉死在 workspace |
| `script.run` | `POST /api/apps/_script` | 在应用 workspace 里跑一小段命令；超时上限 2 分钟，输出截断。**工作目录是起点不是沙箱**：脚本以服务进程权限运行，可以 `cd` 出去 |
| `chat.inject` | `POST /api/apps/_chat/inject` | 把文字放进聊天输入框，**不发送** |
| `ai.ask` / `notify.write` | `_ask` / `_notify` | 第一批末尾已做；这一轮补了纯前端代发路径 |

### iframe 里的语音输入

这是原本判定"会卡"的一项，实际做法是给 iframe 挂一条**转发型宿主**
（`web/src/utils/voiceBridge.ts`）：父文档把"读全文 / 读选区 / 替换 / 恢复选区"
用 postMessage 交给 iframe 内部的页面。

应用那一侧只需要引一行（`examples/demo-app-lite/clawbench-voice.js`），不引就没有
语音、别的一切照常——不是必须项。

父 → 子只能靠消息，所以用**最近一次应答的缓存**把同步接口接起来：焦点一进页面
就广播探测，子页面也主动推状态，真正写入前缓存已经是新的。

安全上不按 `origin` 判断（沙箱 iframe 的 origin 是 `"null"`），改按**来源窗口
identity**：只有正盯着的那一个 iframe 能应答。

### 拖拽与文字注入

- **拖拽**：应用没法直接往聊天区拖（它的 drop 事件在 iframe 边界内部）。由容器
  `HostAppFrame.vue` 接住 `drop`、用现成的 `readAttachDragData` / `readQuoteDragData`
  解析、再派发事件给 App.vue。**只认这两种内部格式**，别的格式不 `preventDefault`，
  以免把外层落点的判定搞乱。
- **文字注入**：`injectChatInput` 这条通道早就写好了、一直没有调用方，现在接上了。
  只放进输入框、不发送。

### 系统推送

应用写的通知在写入后广播一条 `app_notification` 事件，前端收到弹系统横幅。
**只有真的插进去才广播**（`RowsAffected() == 0` 说明是重复投递，再弹就成了
"同一件事弹两遍"）。只对 `NotificationKindApp` 广播，别的 kind 各有自己的弹窗路径。

### 应用管理界面

左栏应用区末尾的「管理」按钮打开一个面板：装了哪些、什么状态、**坏在哪**、能删。

没有"安装"按钮——装应用是把一个目录放进数据目录，给一个按不动的按钮比不给更糟。

### 这一轮踩到并修掉的问题

1. **应用后端调不通新接口（401）**。带后台的应用回调平台时只有令牌、没有 cookie
   （转发时刻意去掉了），而新接口挂在需要登录的路由表里。补了一条"应用令牌"通道：
   有效令牌**且**带项目归属才放行。令牌只回答"哪个应用在调"，不回答"是谁在用"，
   所以没有项目上下文一律 403。
2. **`chat.inject` 加进了能力名单却没接分支**，纯前端调它报"unknown capability"。
   只有对着真接口跑才现。
3. **代发问答的错误码和直连不一致**：同一件事（没配模型）一处 400、一处 500。
   抽了共用的 `writeAskError`。
4. **`ScriptOutcome` 是整数枚举**，`string(res.Outcome)` 转出来是单个控制字符。
   改成显式映射。
5. **`createVoiceTarget` 不检查 `alive()`**。注册过的宿主哪怕已经死了也被当成目标，
   语音会往一个不存在的框里写。加了一道检查——顺带修好了"CodeMirror 卸载后语音
   仍往里写"这个原有隐患。

### 最终实测（端口 21130）

| 验证点 | 结果 |
|---|---|
| 坏应用出现在列表里并带原因 | 通过 |
| 应用凭令牌调 `_share` | 返回 token 与地址 |
| 该链接不带 cookie 访问 | 200 |
| `../../etc/passwd` 申请分享 | 403 |
| 应用凭令牌跑脚本 | 工作目录是它自己的 workspace |
| 纯前端代发 `chat.inject` | `queued=true, sent=false` |
| 纯前端跑脚本 | 400「没有 workspace」 |
| 代发 `ai.ask` / 直连 `_ask` | 都是 400 + `SummaryModelNotConfigured` |
| 伪造令牌 / 令牌无项目 | 401 / 403 |

## 闲置回收（已实施）

应用是"有人打开才起"的，所以必须有反方向的另一半：没人用了要收回去。否则每个
被点过一次的应用都会开到主服务退出，占着端口和内存。

实现在 `internal/apphost/idle.go`，配置项 `app_idle_stop_minutes`（默认 30，0 = 不回收）。

**判据**：running 且距最后一次活动超过时限。活动 = 启动成功那一刻起算，之后每个
转发进来的请求都刷新（`Supervisor.Touch`）。

三处刻意的选择：

- **正在启动的不算闲置**。第一版从 `StateStarting` 起算，测试里 50ms 的窗口直接把
  刚起来的应用杀了——真实场景就是"启动要几秒的机器上，那几秒被当成闲置"。
- **查询状态不刷新活动时间**。前端轮询状态是内部噪声，刷了的话只要面板开着应用就
  永远不会被回收，这项功能等于没有。
- **判据抽成 `collectIdleVictims`**。它是这个功能的核心，测试要能直接验证"选中谁 /
  不选谁"，而不是只能通过"停没停"间接猜。

## 应用自建定时任务（已实施）

应用可以给自己注册定时任务，两条硬约束：

1. **只能跑脚本，不能提交 AI 指令**。定时任务在没人看着的时候触发，能调 AI 就等于
   替用户花钱而他不知道何时花、花了多少。实现上本接口根本没有 `prompt` 字段，
   缺脚本直接拒。
2. **只能看和管自己的任务**。任务表加了 `app_id`，列表查询永远带它；删除时先确认
   归属，别人的任务一律按"不存在"处理——报"不允许"等于告诉调用方这个 id 上有东西。

能力名 `task.write`，接口三件：`/api/apps/_task`（建）、`/api/apps/_task/list`（列）、
`/api/apps/_task/delete`（删）。

## 实施中踩到的第三组问题

1. **任务表的列与扫描参数错位**。加 `app_id` 之后有三处没跟上：`GetTaskByID` 的
   Scan 少一个参数、列表查询的 SELECT 没加列、还有一处 `app_id` 被写了两次。
   症状是"任务建成功了但按 id 查不到"，报 404 而不是 SQL 错——所以是跑真接口才
   发现的。**加一列要一起改的地方有四处**：建表、迁移、INSERT、每一处 SELECT+Scan。
2. **应用令牌进来时下游看不到项目**。令牌验过了，但业务层用
   `GetProjectFromCookie` 读项目，而应用后端没有 cookie——报的是"no project
   selected"，看起来像应用没传项目，其实是平台没把它接上。修法是在 `appTokenAllowed`
   里把令牌绑定的项目落进一个同名 cookie，**覆盖而不是追加**（应用完全可以自己塞
   一个别的项目，追加的话读到的会是它塞的那个）。
3. **数据库没起来时报成了 404**。"读不到"和"没有这条"是两件事，混为一谈会让用户
   以为自己的任务被删了。现在分别报 503 和 404。
4. **回收从"开始启动"起算**。见上。

## 尚未做的

- **从压缩包安装应用**。装应用仍是"把目录放进 `{data-dir}/apps/`"。管理面板能看、
  能删、能看到坏在哪，但没有"安装"按钮——给一个按不动的按钮比不给更糟。
- **容器化运行**。第一版只支持本机进程；清单结构已经留好，将来加 `runtime: container`
  不会推倒现有设计。
- **应用之间互相调用**。默认不允许，要调用必须明确写进能力清单。
