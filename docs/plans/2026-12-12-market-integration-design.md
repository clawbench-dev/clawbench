# 市场接入设计（MCP / 技能 / 应用）

日期：2026-12-12
状态：已实现（2026-12-12，三阶段一起做完）
关联：`internal/model/mcp.go`、`internal/model/skills.go`、`internal/skill/`、`internal/apphost/`、`internal/cfgwrite/`、`web/src/components/settings/`、`docs/plans/2026-10-19-mcp-config-design.md`
可点原型：`.clawbench/generated/market-settings-demo.html`

## 一句话

把 MCP、技能、应用三个配置页统一成「已安装 + 从市场添加」：市场只负责**发现和安装**，装完仍然落在原来的地方（MCP 配置 / 技能目录 / 应用目录）。MCP 和技能可以接官方市场，也可以自己加源；应用市场没有业界标准，格式由我们自己定，同样可以加多个。

## 为什么不是「一个统一的市场协议」

三样东西的「标准」成色完全不同，强行统一只会做出一个谁都不兼容的中间层：

| 市场 | 有没有业界标准 | 实际能接的东西 |
|---|---|---|
| MCP | 有 | 官方 MCP Registry 的 v0.1 接口 + `server.json`；远端服务本身走 MCP 协议 |
| 技能 | 一半 | 格式有 Agent Skills 规范（`SKILL.md`），但**没有注册表协议**；事实上的分发是 git 仓库，skills.sh 是 Vercel 一家的目录服务 |
| 应用 | 没有 | 没有应用商店协议；MCP Apps 是「在聊天里渲染工具 UI」的扩展，不是市场 |

所以设计是：**一个市场外壳（源列表 + 浏览 + 详情 + 安装确认），三套互不干扰的适配器**。不把 MCP 的 `server.json` 硬套到技能上，也不为了「统一」发明一个中间格式。

## 现状核对：现在三个页面各有什么

这一节是实现的底线：市场层不能把现有能力弄丢。

### MCP（`MCPSetting.vue` + `mcp.servers`）

- 全局一份配置，所有走 ACP 的智能体共用；每个智能体的可用范围是另一套策略。
- 内置 `ClawBench` 服务：不能删、不能测，只能勾选哪些工具可见，显示启用比例。
- 应用带来的 MCP：只读，卸载应用后消失。
- 用户服务：`stdio` / `http` / `sse`，命令/参数/环境变量 或 地址/请求头；可以测试（真实 MCP 握手）、移除。
- 手动添加 + 从 JSON 导入（识别 `mcpServers` 外壳、服务表、单个服务对象）。

### 技能（`SkillsDirsSetting` / `SkillsReposSetting` / `SkillsDiscoveredSetting`）

- 自定义目录：绝对路径，可多选，支持「仅本项目」。
- Git 仓库：地址 + 可选令牌，支持「仅本项目」，可立即同步，显示上次同步时间和每个仓库的错误。
- 已发现列表：搜索、来源标签、可用智能体、同名「被覆盖」、名称不匹配警告、路径可点、未加载诊断、重新扫描。

### 应用中心（`AppCenterSetting` + `internal/apphost`）

- 已安装列表：启动/停止、详情、卸载；坏应用显示原因；「已从左栏收起」标记。
- 安装：上传 zip（50MB / 5000 文件 / 解压 200MB 上限）、手动放目录（显示应用目录、可复制）。
- 应用能力：能力白名单、自带智能体 / MCP / 技能 / 卡片（技能在应用目录的 `skills/` 里，不写进清单）。

### 市场层要补的，只有「目录」这一层

安装动作全部复用现有通道：

| 市场 | 装完落到哪 | 复用什么 |
|---|---|---|
| MCP | `config.yaml` 的 `mcp.servers` | 现有配置写入 + 测试握手 |
| 技能 | `{DataDir}/skills/market/<源>/<技能>` | 现有扫描器；内容 hash 记在来源账本 |
| 应用 | `{DataDir}/apps/<id>` | `apphost.StageArchive` → `Commit` |

一次安装的完整链路：

```
页面点「安装」→ POST /api/markets/{kind}/install
  → handler 校验登录/参数
  → market.Install：按 sourceId 找适配器，拉详情，拼出「要写什么」
  → 写入现有落点（配置 / 技能目录 / 应用目录）
  → 返回安装结果（名称、版本、是否覆盖）
  → 前端刷新已安装列表；账本记一行（阶段 3）
```

失败时按「哪一步」返回：源连不上 / 详情格式不对 / 本机缺运行器 / 校验失败 / 写入冲突。前端原样显示，不翻译成「安装失败」。

## 市场源模型

### 配置结构

内置源是**代码常量**，配置文件只存「用户加的源」和「停用了哪些内置源」。这样内置源永远不会因为手改配置而消失，也不需要把代码里的地址抄进配置。

```yaml
markets:
  mcp:
    disabled: [official]          # 内置源只能停用，不能删
    sources:
      - id: corp
        name: 公司内部市场
        type: mcp-registry
        url: https://mcp.corp.example
        token: ""                 # 可选，私有源用；只写不回显
  skills:
    sources:
      - id: team
        name: 团队技能市场
        type: claude-marketplace
        url: https://git.corp.example/ai/skills-market.git
        token: ""
  apps:
    sources:
      - id: internal
        name: 公司内部市场
        type: clawbench-app-index
        url: https://apps.corp.example/index.json
```

内置源：

| 类型 | id | 地址 | 能否删 |
|---|---|---|---|
| MCP | `official` | `registry.modelcontextprotocol.io` | 否，可停用 |
| 技能 | `skillssh` | `skills.sh` | 否，可停用 |
| 应用 | 无 | — | 应用没有官方市场，全部是用户加的 |

### 源的类型（只认这四种）

| `type` | 用于 | 说明 |
|---|---|---|
| `mcp-registry` | MCP | 兼容官方注册表接口的任何地址（官方那套是开源的，可以自己架） |
| `skills-sh` | 技能 | skills.sh 的目录接口；只有一个内置实例 |
| `claude-marketplace` | 技能 | 任意 git 仓库，根目录有 `.claude-plugin/marketplace.json` |
| `clawbench-app-index` | 应用 | 我们自己的 `index.json` 格式 |

**不做「自动识别类型」**：类型由用户选或由内置源固定。认不出的类型直接拒绝并说明，不做兜底猜测。

### 多源怎么展示

- 页面上的「市场源」条：列出所有启用的源和条目数，后面是「＋ 添加市场 / ＋ 添加应用市场」。
- 市场弹层左侧源列表第一项是「**全部来源**」（默认），把启用源的内容合并展示，每条标出来自哪个源。
- 点单个源只看它。
- 停用源不影响已经装好的东西；删除源也不卸载。

## 三种协议怎么接

### MCP：官方注册表

接口（v0.1 冻结，仍未 GA）：`GET /v0.1/servers?limit=&cursor=&search=&updated_since=&version=latest`，返回 `servers[]`（每项含 `server` 和 `_meta`）和 `metadata.nextCursor`。

注意两点：路径是 **`/v0.1/servers`**（不是 `/v0/servers`）；不带 `version` 时会把同一个服务的历史版本都列出来，列表默认要带 `version=latest`。

`server.json` 的字段映射到现有 `model.MCPServer`：

| `server.json` | `MCPServer` |
|---|---|
| `remotes[].type = streamable-http` | `transport: http` |
| `remotes[].type = sse` | `transport: sse` |
| `remotes[].url` | `url` |
| `packages[].registryType = npm` | `command: npx`, `args: ["-y", "<identifier>@<version>"]` |
| `packages[].registryType = pypi` | `command: uvx`, `args: ["<identifier>"]` |
| `packages[].registryType = oci` | `command: docker`, `args: ["run","-i","--rm","<identifier>"]` |
| `packages[].runtimeHint` | 有就覆盖上面的默认运行器（如 `npx` / `uvx` / `dnx`） |
| `environmentVariables[]` | 安装时弹表单；`isSecret` 用密码框 |
| `remotes[].headers[]` | 安装时弹表单 |

规则：

- 一个服务同时有 `remotes` 和 `packages` 时，优先远程；远程连不上再让用户选本地包。
- 装之前检查本机有没有对应的运行器（`npx` / `uvx` / `docker`），没有就提示，不装一个跑不起来的。
- 名称冲突（同名 MCP 已存在）：默认不覆盖，让用户选「替换」或「换个名字」。MCP 的 `name` 是 ACP 的 server name，改名会让智能体重建工具缓存，所以必须让用户明确知道。
- 注册表里的 `server.json` name 是反向域名（如 `io.github.modelcontextprotocol/filesystem`），**不能直接当服务名**（现有校验只允许字母、数字、`_`、`-`）。取最后一段并过一遍规则（`filesystem`），重名时再加源前缀或序号，让用户确认。
- 只读 `server.json`，不执行注册表返回的任何脚本。注册表返回的 `websiteUrl` / `repository` 只展示。

### 技能：skills.sh

**实测结论（2026-12-12）：skills.sh 的正式 JSON 接口（`/api/v1/skills`）匿名不可用**（401，要求 Vercel OIDC 令牌），但**站点自己的搜索接口 `GET https://www.skills.sh/api/search?q=...` 匿名可用**（Algolia 后端，带安装量，支持 `limit`，无 offset/翻页）。所以内置技能源走**网页 + 搜索接口 + git 安装**：

- 列表：抓 `https://www.skills.sh/`（`skills.sh` 会 308 到 `www`），解析每行 `<a href="/owner/repo/skill">`、`<h3>` 技能名、`<p>owner/repo`。游标就是页面路径（`/`、`/trending`、`/hot`），可切换排序。
- 搜索：`q` 非空时改走 `/api/search?q=<词>&limit=<页大小>`，返回全站匹配（带 `installs`），不再只在首页两百行里过滤——首页根本没有 `playwright`（它在 /trending 页），之前本地过滤会误报「没有匹配」。结果里不合法的 id 丢弃，坏响应按源错误上报。
- 详情：抓 `https://www.skills.sh/owner/repo/skill`，解析 `<meta name="description">`、JSON-LD 里的 `userInteractionCount`（安装量）和页面上的 `npx skills add <repo> --skill <name>`。
- 安装：按命令里的仓库地址克隆（`https://github.com/<owner>/<repo>.git` 兜底），在克隆里找目录名或 frontmatter `name` 匹配的那个 `SKILL.md`，复制到 `{DataDir}/skills/market/skills-sh/<owner>/<repo>/<skill>`。
- **路径安全**：`owner` / `repo` / `skill` 都必须先过「单段路径」校验（不能含 `/`、`\`、`..`），再拼目录。
- 技能更新：比较远端 HEAD（`git ls-remote`），不用内容 hash。

### 技能：自定义市场（Claude 清单）

- 源是一个 git 仓库，根目录 `.claude-plugin/marketplace.json`：
  - 顶层：`name`、`owner`、`plugins[]`
  - 每项：`name`、`description`、`source`（相对路径 / `github` / `git-subdir` / `url` / `archive` / `npm` / `command`）
- 我们只支持 `相对路径`、`github`、`git-subdir`、`url`（都是 git）；`npm` / `archive` / `command` 明确报「不支持」。
- 只读插件目录下的 `skills/*/SKILL.md`；插件里的 commands / agents / hooks / MCP **忽略**，但在详情里提示「这个插件还包含 N 个非技能组件，ClawBench 不会安装」。
- 安装：复用现有 git clone（`skill.EnsureRepo` 的克隆/拉取和大小上限），把技能目录复制到 `{DataDir}/skills/market/<source>/<plugin>/<skill>`。
- 普通技能仓库（没有 marketplace.json）继续走现有的「手动加 git 仓库」，不占市场位。

### 应用：自定 `index.json`

```json
{
  "schemaVersion": 1,
  "name": "公司内部市场",
  "apps": [
    {
      "id": "meeting-assistant",
      "name": "会议助手",
      "description": "会议录音转写、纪要生成与待办提取。",
      "version": "1.5.0",
      "author": "内部工具组",
      "icon": "https://apps.corp.example/icons/meeting.svg",
      "zipUrl": "https://apps.corp.example/packages/meeting-1.5.0.zip",
      "sha256": "……",
      "size": 2516582,
      "minPlatformVersion": "0.110.0",
      "homepage": "https://apps.corp.example/meeting"
    }
  ]
}
```

规则：

- 只允许 `https`（本机开发允许 `http://127.0.0.1` / `localhost`，仅当源地址也是本机时）。
- `sha256` 必填，下载后校验失败直接丢弃，不落位。
- 下载体积先看 `size`，再用现有 50MB 上限兜底；解压仍走 `apphost` 的 5000 文件 / 200MB 限制。
- 安装流程复用 `StageArchive` → 停旧进程 → `Commit`；装之前把清单里的能力、自带智能体/MCP/技能列出来让用户确认。
- 同名应用（同 `id`）视为升级，走现有的覆盖逻辑；版本不比较大小，只展示。

## 安装落点与「来源账本」

安装本身不新增存储：MCP 进配置、技能进目录、应用进应用目录。

但「这个条目是从哪个源、哪个版本装的」需要记下来，否则做不了「可更新」。设计一张小表（新增迁移，不影响现有表）：

```sql
CREATE TABLE market_installs (
  kind        TEXT NOT NULL,          -- mcp | skill | app
  local_key   TEXT NOT NULL,          -- mcp: server name；skill: 目录名；app: app id
  source_id   TEXT NOT NULL,
  item_id     TEXT NOT NULL,
  version     TEXT NOT NULL DEFAULT '',
  hash        TEXT NOT NULL DEFAULT '',
  installed_at INTEGER NOT NULL,
  checked_at   INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (kind, local_key)
);
```

- 写入时机：安装成功后写一行。MCP 写的是配置、技能/应用写的是文件，**没法和一个数据库事务绑在一起**；账本写失败不回滚安装（下次按「无来源」处理），只记日志。
- 读不到账本时（老版本装的、手动改的），列表照常显示，只是没有「可更新」标记；不猜来源。
- 删除/卸载时清掉对应行；账本里有、实际已不存在的条目，启动时惰性清理。
- 更新检查：MCP / 应用比 `version`，技能比远端 HEAD（`git ls-remote`）。只标记，不自动更新。

阶段 1、2 可以先不做这张表（只装不升）；阶段 3 再加，接口不变。

## 界面设计

### 页面骨架

三页共用同一个结构（原型已按这个做）：

```
[设置头 36dp：⚙ 设置 › MCP 服务]        ← 沿用 SettingsPage，不新造
[说明文字（桌面显示，手机隐藏）]
[从市场添加] [手动添加]                   ← 主次按钮
[搜索已安装…]
[筛选：全部 / 官方市场 / 自定义源 / 手动 / 应用自带]
[市场源：官方注册表 7 · 公司内部 2 · ＋ 添加市场]
[已安装 6]                               ← 卡片
  …
```

- 不再加一个大标题，说明文字降级成一行提示；手机上直接隐藏，省垂直空间。
- 市场源条是页面上的**主入口**：一眼看到接了几个市场，也有「添加」。市场弹层里的「管理市场源」是第二个入口，两个进的是同一个页面。
- 手机上工具条三行：主按钮 + 手动；搜索；筛选（横滑胶囊）。市场源条第四行（横滑）。

### 市场弹层

- 桌面：宽弹层（960 档），左侧源列表 + 右侧搜索/分类/结果；详情是同一弹层里的第二层。
- 手机：底部抽屉（BottomSheet 形态），从设置头下面开始，顶部拖拽把手，标题居中；详情底部固定整行「安装」。
- 外壳复用现有的 `BottomSheet` / `ModalDialog`（宽档），不在市场里另造一套弹窗和关闭手势。
- 列表行：图标 + 名称 + 来源/版本 + 一行描述；右侧「查看」；已装的显示「已安装」。
- 详情：连接方式/将执行什么、需要的密钥、提供多少工具、装到哪、会请求哪些能力；底部「安装」。
- 确认：把「会做什么」再列一遍（起进程 / 写目录 / 下载并校验），加一句风险提示，然后才装。
- 源管理：内置源可停用不可删，自定义源可删；下面一个添加表单，按类型写清要填什么。

### 手机上的列表行

不在行里铺两三个按钮，右侧只留一个「⋯」：

- 第一行：名称 +（可更新 / 被覆盖 / 名称不匹配）
- 第二行：来源 · 版本 · 传输方式 · 工具数（技能是描述；应用是作者 · 版本 · 运行状态 · 能力数）
- 点「⋯」弹出菜单：测试 / 启动停止 / 更新 / 移除
- 点整行进详情

### 前端结构

```
web/src/components/market/
  MarketSourceBar.vue   页面上的市场源条
  MarketSheet.vue       浏览 / 详情 / 确认 / 源管理 / 手动添加 / JSON 导入
  MarketItemRow.vue     结果行（桌面与手机两种排法）
web/src/composables/useMarkets.ts   源列表、搜索结果、安装状态
```

接入点：`MCPSetting.vue`、技能设置的三张卡、`AppCenterSetting.vue`。弹层内容只有一份，桌面和手机只是外壳不同。

## 接口设计

新增一组端点（需要同步 `internal/api/openapi.yaml`，字段名从 handler 抄）：

| 方法 | 路径 | 作用 |
|---|---|---|
| GET | `/api/markets` | 三个类型的源列表 + 启用状态 + `has_token` |
| POST | `/api/markets/{kind}/sources` | 添加自定义源 |
| PATCH | `/api/markets/{kind}/sources/{id}` | 改名、启停、换令牌 |
| DELETE | `/api/markets/{kind}/sources/{id}` | 删除自定义源（内置拒绝） |
| GET | `/api/markets/{kind}/items?source=&q=&cursor=` | 浏览/搜索；`source=all` 聚合 |
| GET | `/api/markets/{kind}/item?source=<id>&id=<itemId>` | 详情（item id 可能带 `/`，例如 MCP 的 `io.github.x/y`、技能的 `owner/repo/skill`，不能放进路径段） |
| POST | `/api/markets/{kind}/install` | 安装，body 带 `sourceId`、`itemId`、`env`/`headers` |

约定：

- 令牌只写不回显，返回 `has_token`；与技能仓库、模型提供商一致。
- 安装写配置必须走 `cfgwrite.Patch`（锁在包里），不要自己读文件再写，也不要和现有 PATCH 抢写。
- 列表接口做缓存（每个源 30–60 秒）和大小上限（响应 5MB、详情 10MB、超时 15 秒）；对外统一用不透明的 `cursor`，适配器内部自己翻页（MCP 用 `nextCursor`，skills.sh 用 `page`）。
- 错误要说清是哪个源、哪一步：连不上 / 格式不对 / 校验失败 / 运行器缺失。

## 后端结构

新增 `internal/market`（新功能默认开新包，不往 `internal/service` 堆）：

```
internal/market/
  types.go          Source / Item / InstallRequest
  registry.go       读配置、合并内置源、增删改
  fetch.go          带超时/大小上限/重定向限制的 HTTP 客户端
  mcp_registry.go   官方注册表 + server.json → MCPServer
  skills_sh.go      skills.sh 列表/搜索/详情
  claude_market.go  marketplace.json + git
  app_index.go      index.json + 下载
  install_mcp.go    合并 mcp.servers
  install_skill.go  写技能目录 + 触发扫描
  install_app.go    StageArchive → Commit
```

依赖方向：`market` 可以引 `model` / `cfgwrite` / `apphost` / `skill`；**不能**引 `handler`。handler 侧新增 `internal/handler/markets.go`，只做鉴权、参数校验、调用 market。

如果单个适配器超过 ~500 行，再拆成 `internal/market/mcpregistry`、`skillssh` 等子包；一开始不为了「好看」拆太碎。

## 安全与信任

三样东西的风险等级不同，不能做成同一个「安装」按钮：

| 类型 | 实际发生什么 | 装前必须显示 |
|---|---|---|
| MCP（stdio） | 在这台机器上起一个进程，等于装软件 | 完整命令、发布者、需要的密钥 |
| MCP（http/sse） | 把请求发到你填的地址 | 地址、请求头 |
| 技能 | 把指令塞进模型上下文，模型可能照做 | 来源、文件数、写入目录 |
| 应用 | 同页跑 JS，能调平台能力 | 能力清单（写文件/执行脚本标红）、包大小、sha256 |

其他底线：

- 一律不自动更新；「可更新」只是标记。
- 自定义源的令牌只存服务端，前端只看到「已设置」。
- 服务端去抓用户填的地址，天然有 SSRF 面；源是管理员自己配的，允许内网地址（公司市场就在内网），但限制协议、重定向、响应大小和超时，不跟随到 `file://`。
- 应用包必须 sha256 通过才落位；技能比远端 HEAD；MCP 记录来源和版本。

## 兼容与迁移

- 现有 `mcp.servers`、`skills.dirs/repos`、`apps/` 一律不动；市场是**新增**的配置段，没有数据库迁移（账本表除外，阶段 3）。
- 市场装出来的条目和手动添加的完全一样，现有测试、握手、同步、启停都继续可用。
- 停用/删除源不卸载已装条目。
- 内置源由代码提供；老配置文件里没有 `markets` 段时按「全默认」处理。
- 新增 HTTP 接口同步 `openapi.yaml`；`openapi_drift_test.go` 会校验路径与鉴权。

## 明确不做

- **不自动更新**，也不后台定时刷市场；目录按需拉、短缓存。
- **不接第三方 MCP 目录**（Smithery / mcp.so / Glama / PulseMCP）：每家一套私有 API，接一家写一套适配，v1 只接有标准的官方注册表；想要哪家，等它兼容注册表接口或单独排期。
- **不做项目级市场源**：技能仓库可以「仅本项目」，市场源先全局。
- **不统一协议**：不发明中间格式，不把 `server.json` 套到技能上。
- **不做评分、评论、下载量排行之外的运营功能**。
- **不做远程图标**：v1 只显示包内图标或首字母，避免页面加载时泄露对内网图标的访问。
- **不做市场内容的离线镜像**：装完即落本地，源不可用不影响已装条目。

## 分阶段实施

| 阶段 | 内容 | 验收 |
|---|---|---|
| 1 | 市场源框架（配置、增删改、内置源）+ MCP 适配器（官方 + 自定义）+ 市场弹层 + 页面市场源条 + 手机抽屉 | 能浏览官方注册表、装一个 stdio 和一个 remote 服务；能加自己的兼容源；装完能在 MCP 页测试通过 |
| 2 | 技能（skills.sh + Claude 清单）+ 应用（index.json + 多源） | 三个市场都能浏览/安装；能加多个源；「全部来源」能看到合并结果 |
| 3 | 来源账本 + 更新检查 + E2E + 细节收口 | 装过的条目能显示「可更新」；升级走确认；三个市场的 e2e 全绿 |

先做 1 的原因：MCP 是唯一有正式标准的，能把「源 → 条目 → 安装 → 落到现有配置」这条链路一次打通；技能和应用复用同一个外壳，风险低。

## 实现记录（2026-12-12）

三个阶段一起做完了，落地时有三处必须记下来的偏差：

1. **skills.sh 改走网页 + git**。JSON 接口匿名 401（Vercel OIDC），改为解析 `https://www.skills.sh/` 的服务端渲染页面，安装时克隆页面给出的仓库。详情里的描述、安装量都从页面解析；列表里的安装量是 0（列表页没有这个字段），点进详情才显示。
2. **市场安装的技能要有扫描来源**。原设计只说「写到 `{DataDir}/skills/market`」，但现有扫描器不扫这个目录，装完不会出现在技能列表里。实现给 `internal/skill` 加了 `SourceMarket`（优先级 4，在 git 之后、其他智能体之前），并把 `{DataDir}/skills/market` 加进扫描和新鲜度检查；`InstallSkill` 写完显式 `RescanFilesystem()`。
3. **来源账本提前到本期**。`market_installs` 表和更新检查（MCP / 应用比版本，技能比远端 HEAD）一起做了，页面上有「检查更新」和行内「可更新 / 更新」。更新 MCP 时保留原 `env` / `headers`（账本不存密钥），否则升级会清掉用户填的令牌。

其他实现细节：

- 应用市场索引的 `sha256` 必填；`zipUrl` 只允许 https，本机回环允许 http（本地测试）。
- 应用安装复用 `StageArchive → 停旧进程 → Commit`，响应是市场统一形状 `{ok,name,version,replaced}`；上传安装的响应不变。
- 源令牌只写不回显；内置源只能停用，不能删；自定义源停用即删除（UI 只给内置源开关，自定义源给编辑/删除）。
- 「全部来源」默认聚合所有启用源；每行标出来源。第三方 MCP 目录仍未接。

浏览器实测（2026-12-12，桌面 1440 + 手机 390，假市场 + 官方注册表 + skills.sh）后补的四处修复：

1. **应用详情空能力崩溃**：index 里省略 capabilities 时 wire 值是 null，详情页直接渲染会把整个抽屉卸掉。后端把缺省归一成 `[]`，前端 `?? []` 兜底；AppDetail 渲染正常显示「不需要额外能力」。
2. **技能详情「共 0 个文件」误导**：skills.sh 的详情在装之前不知道文件数。files ≤ 0 时换成不带数字的文案（详情和确认页两处）。
3. **安装超时**：大仓库克隆（agent-browser 43MB）撞上客户端 120s / git 120s 双重上限。客户端安装与更新放宽到 330s，`gitTimeout` 与应用包 `downloadTimeout` 放宽到 5 分钟；客户端超时改说人话（重试或换小技能）。
4. **Esc 与搜索**：Esc 处理挪到 document 级（BottomSheet 会 teleport 到 body，宿主上的 capture 永远收不到键），输入框里先失焦再返回；搜索加 300ms 防抖，不用等回车。更新完成后来源栏的「N 个可更新」同步清掉，不再残留。


**搜索接口补充（2026-12-12 第二轮实测）**：技能搜索原设计只在首页行里本地过滤，实测暴露两个问题：搜 `playwright` 返回 0（该技能在 /trending 页，不在首页）；搜索框暗示全站搜索但只覆盖当前页。后来发现站点的 UI 搜索接口 `/api/search` 匿名开放，改为：`q` 非空走该接口（带安装量、覆盖全站约一万个技能），`q` 为空仍用首页行；坏 JSON 按源错误上报，非法 id 丢弃。MCP 官方注册表的 `search` 参数已直传（注册表自己的模糊匹配会把 README 提到关键词的条目也排进来，属上游行为）。

验证：`go build ./...`；`go test ./internal/market/... ./internal/skill/... ./internal/model/ ./internal/db/`；`go test ./internal/handler/ -run 'Market|AppInstall|OpenAPI'`；`npm run typecheck`；市场 / 技能 / 设置页的 vitest 109 项全过（含本轮补的回归）。真实接口手测：官方 MCP 注册表列表、skills.sh 列表/详情/安装、假 app index 的下载+sha256+落位、MCP 与应用更新。

## 测试计划

- **适配器单测**（fixture）：官方注册表列表/`server.json`、skills.sh 列表/详情、`marketplace.json`、`index.json`；覆盖字段缺失、未知传输、超大响应、坏 JSON。
- **安装单测**：临时数据目录；MCP 合并后不丢原有条目；同名冲突的替换/改名；技能文件写入后能被扫描器发现；应用 zip 的 sha256 失败不落位。
- **接口测试**：源增删改、令牌不回显、内置源不可删、`source=all` 聚合、分页游标、openapi 漂移。
- **前端**：市场源条、弹层各视图、手机行菜单、空/加载/失败状态；移动端宽度（390）无横向滚动。
- **E2E**：本地起一个假注册表 + 假 index 服务，在临时数据目录里装 MCP / 技能 / 应用各一次；真机手测官方注册表和 skills.sh。

## 风险与未决

1. **skills.sh 匿名访问（已实测）**：JSON 接口要 Vercel OIDC，匿名 401。已改走服务端渲染的网页 + git 安装，内置源无需令牌。
2. **MCP Registry 仍是 v0.1**：接口冻结但不是 GA，v1 可能改。适配器隔离在一个文件里，升级只改它。
3. **应用市场格式是自定的**：没有外部标准可对齐；`schemaVersion` 先定 1，加字段只增不改，破坏性变更才升版本。
4. **同名冲突**：MCP 按 name、技能按目录、应用按 id。MCP 改名会影响智能体的工具缓存，必须让用户确认；技能和应用可以按「源 + 名称」隔离目录。
5. **更新检查的成本**：源多、条目多时不能每次进页面全量拉；已按源缓存 + 手动「检查更新」按钮，整次检查 8 秒预算，慢源跳过。
6. **项目级市场**：现有技能仓库支持「仅本项目」；市场源先做全局，项目级留到后面（装到全局市场目录，再决定是否复制到项目）。
7. **应用图标**：`index.json` 里的图标是远程 URL，页面加载会泄露访问；要么代理，要么只接受包内图标。倾向后者，v1 先不显示远程图标。

## 附录：原型与已核对的事实

- 原型：`.clawbench/generated/market-settings-demo.html`（桌面 / 手机、多源、全部来源、安装确认、源管理、旧功能状态都能点）。
- 已核对代码：
  - `internal/model/mcp.go`：`MCPConfig.Servers`、三种传输、`Env`/`Headers`。
  - `internal/model/skills.go`：`SkillsConfig`（`dirs` / `project_dirs` / `repos` / `refresh_hours` / `last_sync_at`）、`SkillRepo`（`url` / `token` / `slug` / `project_id`）。
  - `internal/skill/registry.go`：五种来源的优先级、`RepoDirFor` 的目录规则。
  - `internal/apphost/install.go`：`StageArchive` / `Commit`、50MB / 5000 文件 / 200MB 上限。
  - `internal/apphost/manifest.go`：`Version` / `Author` / `Capabilities` / `Agents` / `MCP` / `Cards` / `Hidden`（技能是应用目录里的 `skills/`，不写在清单里）。
  - `internal/cfgwrite/cfgwrite.go`：`Patch` + 全局锁，市场写配置必须走它。
  - `web/src/components/settings/settingsFieldMap.ts`：三页在设置里的挂载点。
