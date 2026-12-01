# 文件管理

文件管理让用户在 Web 界面中浏览、查看、编辑、上传项目文件——这是代码工作站的基座能力。目录浏览（`browse` Tab）和文件查看（`view` Tab）各自独立：目录浏览专注文件列表操作，文件查看以覆盖层形式展示文件内容，支持栈式导航在文件间跳转。目录浏览也采用栈式导航，支持多级目录的 push/pop/truncate 操作。文件路径标注支持双候选路径解析，优先基于当前文件目录解析，解析失败时自动回退到项目根目录。文件跳转返回时精准还原阅读位置——同一文件复用像素 scrollTop，rendered↔raw/编辑切换用行锚点。从目录浏览到代码预览，从文件上传到符号提取，覆盖了日常开发中"看代码、传文件、下归档"的核心场景。

## 流程图

### 文件操作链路

```mermaid
flowchart TD
    A[文件管理入口] --> B[目录浏览]
    A --> C[文件预览覆盖层]
    A --> D[文件操作]

    B --> B1[列表/网格切换]
    B --> B2[面包屑导航]
    B --> B3[多选模式]

    C --> C1[代码预览 + 语法高亮]
    C --> C2[代码符号大纲]
    C --> C3[Markdown 渲染]
    C --> C4[媒体/PDF 预览]
    C --> C5[栈式文件间跳转]
    C --> C6[代码编辑模式]
    C --> C7[Excalidraw 画布编辑]

    D --> D1[创建/复制/移动/重命名]
    D --> D2[删除/批量删除]
    D --> D3[上传/文件夹上传/目录树下载]
    D --> D4[归档打包]
    D --> D5[排序/视图切换]
    D --> D6[目录跳转/拖放移动]
```

### 文件覆盖层导航

```mermaid
sequenceDiagram
    participant 用户
    participant browse Tab
    participant view Tab

    用户->>browse Tab: 点击文件
    browse Tab->>view Tab: switchTab('view') + openFile(path)
    view Tab-->>用户: 显示文件预览（FileOverlay）
    用户->>view Tab: 点击文件内链接
    view Tab->>view Tab: openFile(newPath) 入栈
    view Tab-->>用户: 显示新文件
    用户->>view Tab: 返回
    view Tab->>view Tab: goBack() 出栈
    view Tab-->>用户: 显示上一个文件
    用户->>view Tab: 关闭
    view Tab->>view Tab: closeOverlay() 清空栈
    view Tab-->>用户: 显示空状态（最近文件列表）
```

### 目录导航栈

```mermaid
sequenceDiagram
    participant 用户
    participant useFileNavStack
    participant loadFiles

    用户->>useFileNavStack: push(file)
    useFileNavStack->>FileOverlay: 打开文件覆盖层
    Note over useFileNavStack: 文件链接可继续入栈

    用户->>useFileNavStack: pop()
    useFileNavStack->>FileOverlay: 返回上一个文件

    用户->>useFileNavStack: clear()
    useFileNavStack->>FileOverlay: 关闭覆盖层
    Note over useFileNavStack: 目录浏览状态独立维护
```

### 文件变更监听

```mermaid
sequenceDiagram
    participant 后端
    participant handler
    participant 前端

    后端->>handler: fsnotify 事件（200ms 防抖，按路径分别去重）
    handler->>前端: WebSocket file_watch 事件
    前端->>前端: 刷新目录列表
    前端->>前端: 闪动高亮变更文件
    前端->>前端: 如当前文件被修改，刷新内容
    前端->>前端: 如被改的是预览中的图片，就地补版本号重取
```

文件监听走 WebSocket 而非 SSE 是刻意的：明文 HTTP 部署下浏览器对每个源限制 6 条 HTTP/1.1 连接，常驻 `EventSource` 会永久占用其中一条并拖慢并发 REST（实测 5 个 SSE 会把 6 个并发 REST 串行到 1230ms，WebSocket 升级成 101 后即移出连接池，仍为 214ms）。监听目标不再有独立的 update 端点，改由 socket 的 `{"type":"watch","dir","file"}` 消息指定；服务端每 30s 发 `{"type":"ping"}` 探活，客户端带半开检测（60s 无消息强制重连）。

## 功能与设计要点

### 功能清单

- **目录浏览**：列表和网格两种视图，面包屑导航（分隔符为 `/`），支持多选操作。目录导航采用栈式模型，支持 push/pop/truncate 操作，加载失败时自动回滚到上一个状态。移动端文件浏览最基本的能力。多选时顶部工具栏**原地替换**为多选工具栏（复用相同按钮样式与高度，面包屑始终可见），替代了原先贴底的独立操作栏；PC 端支持 Shift+click 范围选
- **右键菜单的命中范围与资源管理器一致**：列表/网格中只有图标与文件名区域右键才弹出条目菜单（重命名/删除/复制…），行内边距、大小/日期等 meta 列与列间空隙回落为空白处菜单（粘贴/新建文件/新建文件夹/终端）。此前整行任意位置都命中条目，与用户从 Windows 资源管理器带来的预期不符；名字标签在信息列内是 `width:100%`，所以短文件名右侧的空白仍属条目，与"名称整列"语义一致。长按仍按行绑定，不受影响
- **关闭预览后保留列表行高亮**：关闭文件覆盖层会把 `currentFile` 置空，而列表的 `currentFile` watcher 曾无条件把空路径写进 `selectedPath`，把刚打开那一行的选中态清掉——而关闭后正好切回文件管理页签，用户直接看到高亮消失。现在只在外部推入真实路径时才同步；目录切换本身有独立的 `currentDir` watcher 负责清空选中，无需靠空值兜底
- **目录跳转**：在文件管理器工具栏中点击定位按钮，弹出路径输入对话框，输入后直接跳转到目标目录。支持 Enter 确认和 Esc 关闭。两个宿主的输入语义**不同**，提示文案必须分别如实描述：文件管理器接受「绝对路径**或**以项目为基准的相对路径」（项目内绝对路径会被归一为相对，项目外保持绝对走 `/api/projects`），而项目选择对话框**只接受绝对路径**（传相对路径会被拒）
- **新建文件是「未命名缓冲」**：点「新建文件」不再先弹文件名，而是直接打开一个空的未命名编辑器，**首次保存时**才询问文件名（与 VS Code 的 untitled 标签一致）。未命名态在 `CurrentFile` 上以 `untitled` + `targetDir` 标记，不写盘、也不覆盖「上次打开文件」记录；保存走 `saveUntitled`——弹名 → 校验（空名/含路径分隔符）→ batch-exists 查重（`/api/file/write` 会静默覆盖已有文件）→ 原子写入后原地接管真实路径（原地改同一对象，避免 `props.file` 监听把用户踢出编辑器）。未命名态下隐藏所有依赖磁盘路径的操作（分享/下载/Git 历史等），退出等同关闭未保存标签（Back 手势经确认后发专用 `closeUntitled` 事件——`overlayClose` 会被 busy 状态机吞掉），导航栈剔除空 path 占位项以免 Back 落到无法恢复的目标
- **HTML 预览的「检查元素」**：渲染出的 HTML 预览里点开检查开关（全屏查看器与聊天里的 HTML 快捷卡共用），悬停即在页面上框出元素与它的身份（标签、选择器等），点选后弹出与划词相同的引用条，把**来源文件、选择器、尺寸、可见文本与元素 HTML** 一起交给对话——模型据此能直接定位「你看到的那块」。检查模式下点击会被拦截、不让页面自身的链接与表单跑起来，划词引用暂时让位；「选父级」把目标上升为整块容器，适合引用一个卡片/区块而不是里面某个字。退出条件覆盖所有风险口（Esc、切文件、刷新文档、关掉引用条）——检查开关挂着时页面点击是被吃掉的，留一个逃不出去的态就是让预览变"点不动"。检查器只在开关打开期间存在，高亮与标签画在预览文档自己里面，浮条复用宿主既有的引用条，因此全屏查看器与聊天快捷卡两处表现一致
- **文件预览覆盖层**：点击文件时切换到 `view` Tab，以覆盖层形式预览文件内容。覆盖层支持栈式导航——文件中的链接可以继续打开新文件（入栈），返回时出栈回到上一个文件，关闭覆盖层清空栈后显示空状态（最近文件 / 收藏页签或"打开文件管理器"按钮）
- **语法高亮的覆盖范围与代价分层**：文件类型表登记 220+ 种文件类型、173 种文本语言（其中 `plaintext` 是只有标签没有语法的占位类型），剩下 172 种按两条渲染路径（CodeMirror 编辑器与 highlight.js 预览）的覆盖面分成四类：**77 种两边都有**、**25 种只有 CodeMirror**（toml、cobol、liquid、angular、pug、velocity、cypher、turtle、sparql、dtd、textile、z80 等）、**69 种只有 highlight.js**（elixir、nim、awk、prolog、ada、asciidoc、pgsql 等）、**1 种两边都没有**（`regex`）。两条语言表各自演化（CodeMirror 侧是 `@codemirror/lang-*` + `legacy-modes` + 少量手写 `simpleMode`，highlight.js 侧是它自带的 grammar 集合），因此同一份文件在编辑器与预览窗格里可能一个有颜色一个没有——这不是缺陷，但也不该被描述成「两条路径都能着色」。**没有任何一个引擎覆盖的语言才会真的全无颜色**，所以「补语法」有两种做法：能挂到某个引擎就挂（nix 在两个引擎都没有现成语法，CodeMirror 侧手写了一个 `simpleMode` 覆盖关键字/两种字符串/路径/插值），连语法都不值得写的（`.tf`/`.tfvars`/`.hcl`，两个引擎都没有 HCL）则映射到 `plaintext` 只为拿到 TF/HCL 标签与配色，不再被当成未知类型。代价靠**两层**摊平：首屏只静态引入约 57 种日常语言，其余每种一个独立动态 chunk，打开对应文件时才下载（实测单语言 chunk 从几百字节到几 KB）。这条分层是刻意的：语法高亮是「打开就有」的体验，而用户一年可能只打开一次 `.proto`。**着色是同步的**（渲染函数里到处在调），未加载的语言先回落纯文本，由一次版本号自增触发重渲染补齐——否则每条渲染路径都得改成异步。冲突扩展名按主流用法固定（`.m` 归 Objective-C、`.v` 归 Verilog、`.h` 归 C），`.ipynb` 保持纯文本（它是 JSON 容器，但所有渲染它的工具展示的都是单元格源码，映射成 json/python 会让 diff 把单元格里的数字当 token 着色）
- **文件查看与编辑**：代码文件使用 CodeMirror 渲染，支持浏览/编辑双模式切换。浏览模式提供语法高亮、行号、VS Code 风格 sticky scroll（作用域定义行钉顶）和代码符号大纲；编辑模式提供 undo/redo、脏状态追踪、退出确认和语言感知的自动补全（11 种语言，基于 CodeMirror 内置补全源）。Markdown 支持渲染预览与源码编辑的标题锚定滚动同步；图片、PDF、音频（内联播放器）、视频（内联播放器）和 Office 文档使用专用预览器；OpenAPI 文件以 Swagger UI 渲染，支持"Try it out"在线测试（CORS 代理转发 API 请求绕过浏览器限制）。无法安全预览的类型回退到下载或文本模式
- **CSV / TSV 与聊天里的表格共用一套控件（`DataTable`）**：表格不再按"来源"分家——CSV 预览、聊天里的 Markdown 表格、Markdown 预览、会议纪要、forge 正文、任务提示词都用同一个 `DataTable`，因此同一张表在这些地方长得一样、能做的事也一样。**表头栏的标题位置本身就是「简单表 / 数据表」切换器**：简单表只画表格（复制 / 换行 / 横屏查看），数据表多一整条工具条——全局搜索、点表头排序、每列筛选、列统计、显隐列、冻结列、数据条、合计、复制整列。**默认判定看数据不看来源**：除第一列外，只要有一列的非空值全是数字就默认数据表（第一列常是名称/编号，不参与判断）；数字识别认百分比、货币、单位、万亿、会计负数、全角与空格分组，带范围或比较符的不猜。CSV 的源文件视图仍走编辑器且可编辑（改了就是改文件），表格与文本切换而不是二选一；**长表在文件预览里分页，聊天里的表不分页**（聊天要的是往下滚就能读完，多一条分页栏只会把表格挤窄）。分享页对同一份文件渲染同一套表格，读者不需要登录也能用筛选与排序。表格自带独立的滚动条样式，不跟随全局粗细——40 列的宽表要的是能横向拖到底，而不是一条和正文同样粗的条。样式全部收口在 `css/table.css`（由 `dataTableBorders.css.test.ts` 守住），简单表用 `collapse` + 1px 网格、数据表每条边只画一次
- **文件内查找（VS Code 风格搜索条）**：`Ctrl+F`/`Cmd+F`（或查看器头部的搜索按钮）在代码查看、Markdown 预览、**HTML 预览**与 **PDF 预览**中打开内嵌搜索条——三个选项图标（大小写 Aa / 全词 ab / 正则 .*）内联在输入框内，支持上一个/下一个跳转、匹配计数，编辑模式下附带替换行。CodeMirror 用自定义 ViewPlugin 渲染面板（内建 `@codemirror/search` 面板的扁平 DOM 在窄面板下会把选项组/替换组拆行，自定义实现保证整组换行），文档类预览复用 `PreviewSearchBar`（底部全宽内嵌条，不再弹 SearchDrawer 底部弹框）。**iframe 预览（HTML / OpenAPI）要把整套管线在「那个文档里」重建**：主文档的 selectionchange 与键盘事件都到不了 iframe，因此①搜索与 `<mark>` 包裹引擎抽到 `utils/documentSearch.ts`，所有 Range/TreeWalker 都从节点所属 document 派生（主文档的 Range 跨不了 iframe 文本节点），并跳过 script/style/noscript（否则会把 `<mark>` 注入文档自身的 CSS/JS）；②高亮样式由 `installPreviewSearchStyles` 注入 iframe，含它自己的 keyframes（主文档的 `line-flash` 进不了 frame）；③**焦点在 iframe 内时 `Ctrl+F` 到不了 App.vue 的 document 监听**，故在 frame 内单独拦截并 emit 打开搜索（放行 Shift/Alt 变体）。**iframe 重载后引用桥必须无条件重建**：Chromium 下 iframe 导航后 `contentWindow` 恒等、只有 `contentDocument` 换新，按窗口相等判重会让旧监听留在已销毁文档上、新文档被跳过（预览内选词不再出引用条且无报错）——因此先 dispose 再 attach，与同文件的搜索快捷键安装保持一致
PDF 预览的搜索条内嵌在预览器底部：页面上只有画布像素，可选中/可高亮的文字来自 pdf.js 按需构建的文本层（每页一层透明文字，缩放只改 CSS 变量不重建）；**匹配计数来自 `getTextContent()` 的按页文本索引**（文本层只存在于已渲染的页，靠它数不出全文档），`<mark>` 高亮落在已构建文本层的页上——计数与高亮都按文本项逐个进行，跨项的短语两边都认不出（与 pdf.js 自身一致）。**跳到一个还没渲染出来的页时先渲染再定位**；文本层上的**选区就是划词引用的来源**（`data-quotable` + 文件路径），选中时文本层自己的字形被强制透明、只留淡蓝底色——它是渲染字形用的近似字体，让浏览器把它连同画布上的真字形一起重画就会出现"重影"（手机端的半透明高亮下最明显）

- **TOC 停靠栏**：Markdown 渲染的目录面板支持左侧/右侧停靠切换（标题栏 PanelLeft/PanelRight 图标，偏好持久化到 localStorage）；导出 HTML 时 TOC 改为右侧内联常驻侧栏，可收起到窄 rail，点击条目滚动不关闭
- **分享页的目录跟随阅读位置**：只读分享页（`web/src/share/ShareView.vue`）的目录不再是一份静态列表——读到哪一节目录就高亮哪一节，宽屏常驻栏与窄屏抽屉共用同一套判定。三条各自处理：**渲染视图**按标题在内容区顶部的位置判定（越过 60px 即成为当前章节），滚动事件经 rAF 合并，不每帧重算；**源码视图**改跟编辑器上报的当前行（CodeMirror 的 DOM 是虚拟化的，量位置不可靠），并按文件路径过滤别人的事件；**点击跳转**先钉住被点那条 1.5 秒，避免平滑滚动途中高亮一路闪过去。目录自身也会滚动让当前项保持可见，窄屏抽屉打开时直接定位到当前章节。高亮复用离线导出 HTML 目录的同一套 `.share-toc-item.active` 样式——分享页与应用内、在线与离线读同一份文档时，目录看起来必须是同一个东西
- **Markdown 渲染与导出**：Markdown 渲染预览与源码编辑共享标题锚定滚动同步；渲染视图工具栏提供「导出 HTML」——不再克隆屏幕上 DOM，而是从源 markdown 经 `useMarkdownRenderPipeline` 共享渲染管线重建（与 MarkdownPreview 同一份 render + 路径标注 + 图片重写逻辑），产物为自包含单文件：mermaid 已渲染、图片 base64 内嵌、KaTeX 字体按文档实际用到的 family 转 data URI、固定右侧 TOC rail、携带用户代码/界面字体选择、灯箱缩放/平移交互。预览与导出共用管线避免样式漂移，`file://` 打开观感与 App 内一致
- **文件分享链接**：两个入口——FileHeader 的「分享链接」（当前打开的文件）与文件管理器行右键菜单的「分享链接」（任意一行，**不必先打开它**，**目录同样可分享**）。两者复用同一个 `ShareLinkDialog`，菜单入口把被右键的条目路径交给它，而不是当前打开的文件。为任意文件或目录生成不可猜测的随机 token 公开链接（`file_shares` 表映射 token → 绝对路径 + 创建时快照的可读根）。任何人免登录即可只读查看（`/share/{token}` 独立 SPA，按 `{token}/meta` 的 `kind` 分派渲染：文件 → Markdown 带 TOC、代码、图片/PDF/音视频/Office、OpenAPI、CSV/TSV 表格、Excalidraw 画布（**只读**：应用内的画布本身就是编辑器，分享页用同一 iframe 宿主并置 `readonly`，即 Excalidraw 的 view mode，只能平移缩放、无工具栏与保存按钮）；目录 → 可浏览的文件列表）并下载文件。**目录链接**打开的是只读浏览页：面包屑 + 条目列表（目录在前、按名称排序、**不隐藏点文件**，即所见即所得）、进入子目录（原地切换 + 浏览器前进后退）、点文件切到该文件的预览（「返回」回到所在文件夹）、单文件下载；列举走 `{token}/list[?path=]`，**只对目录分享开放**（文件分享的根是项目根，列举会泄漏整个项目），越界路径与越界符号链接（列举时直接略过）一律 404。**分享不限文件大小、不限类型**：`/download` 与 `/local` 流式返回无上限，媒体类（图片/PDF/音视频/Office）经 `/local` 流式加载故大文件仍可在线预览；仅需把内容内联进 JSON 的 `/file` 与 `/content` 端点受 10MB 内联上限约束，超限时返回 `200 + tooLarge:true`（仅元数据、`content` 为空）由分享页降级为下载入口，而非拒绝链接。管理端点（POST/GET/DELETE `/api/share`）走鉴权，公开数据端点 `/api/share/{token}/file|list|content|local|download` 无鉴权——token 即唯一凭证，无记录一律 404 零暴露（**HEAD 与 GET 同样放行**：它是客户端与 agent 在传输前探测 URL 的常规手段，返回 405 会让一条能用的分享看起来是坏的；分享页与[会话分享](session-share.md)共用同一份机器可读发现信息注入）；读取范围以创建时快照的根为边界（**目录分享取该目录本身**，不扩到项目根；文件在所选项目内则根为项目根，保留跨目录引用媒体；否则 fail closed 到文件所在目录）。重新生成旋转 token 使旧链接立即失效；删除/批量删除/重命名/移动文件自动清理关联分享；管理入口已收口到[分享中心](share-center.md)，它**按当前项目过滤**（`file_shares.project_id`，与「已分享会话」一致——列表、清空与单条撤销都只作用于本项目，未知或他人的 token 一律 404）；原先文件管理器工具栏的「已分享文件」抽屉已删除
- **所有公开分享页共用一个「自适应屏幕大小」开关**：文件 / 目录 / 会话 / 会议分享页顶栏都有这一项，默认关（按设计尺寸显示）。打开后整页按读者屏幕等比放大，专为投屏或大屏演示准备；只在放大确实会改变显示时才出现——手机上放一个按了没反应的开关只是噪音。它**刻意不复用应用里的界面缩放设置**：那是读者自己的固定偏好，而这个开关是「让这一页适配我的屏幕」，两者必须能各自生效，否则已经设过缩放的读者会看到开关按了毫无变化
- **分享页内文件跳转**：分享的 Markdown 里的**相对链接**（`[指南](./docs/guide.md)`）可点击，在原页面内切换到被引用文件（顶部「返回」+ 浏览器后退均可回到原文档）。实现刻意不复用应用内的路径标注链路——那套以项目根解析、经鉴权端点打开，匿名读者两样都没有；改由 `web/src/share/shareLinks.ts` 只对 `<a href>` 相对链接解析出绝对目标并标注 `data-share-path`，`href` 同时改写为 `/share/{token}?path=…` 深链（无 JS 也能用：新标签/中键/复制链接），`MarkdownPreview` 在分享模式优先拦截点击改为原地切换。范围有意收窄：**仅 Markdown 相对链接**（不含行内 code / 正文裸路径，那些依赖鉴权 batch-exists 且易误报）、**目录链接不开列表**（`{token}/content` 对目录返回 404，页面就地报「不可用」；浏览目录请用目录分享页自己的列表）。目标文件经新增的 `{token}/content?path=` 读取（与 `/file` 同 JSON 形状，故所有预览分支复用），边界与 `/local?path=` 完全一致；`/download` 同样支持 `?path=`，故切换后下载的是当前文件。被引用文件缺失/越界/是目录时页面就地报错并保留「返回」，不会把读者困在死链上
- **按 .gitignore 灰显条目**：目录列表与网格中，git 不会跟踪的条目（命中 `.gitignore`、`.git/info/exclude`、全局排除文件，或位于被排除目录之下）仅**淡化文字与图标**，行本身仍可正常打开/重命名/删除，悬停说明原因。它只是视觉提示而非过滤器——用户想看的往往正是那些被忽略的构建产物或本地配置。非 Git 仓库不出现该标记，行为与之前完全一致
- **Excalidraw 画布**：`.excalidraw`（或短别名 `.xdraw`）文件直接以画布编辑模式打开（无只读浏览态），通过 iframe 内嵌独立 Excalidraw 构建实现绘制与编辑。保存写回原文件，退出时检测未保存修改并确认；语言和主题跟随应用（自动发送到 iframe），与代码编辑器共享同一套脏检查保存流程。两个扩展名共用一个来源（`internal/model/file.go` 的 `excalidrawExts`），供 `IsTextFile`（决定是否可读）与 `DetectSubtype`（路由到画布编辑器）共用，避免两处漂移
- **代码符号提取**：通过 tree-sitter（纯 Go，无 CGO）从源代码文件提取 17 种符号（class、function、method、variable 等），支持 200+ 编程语言。用户快速了解文件的结构和 API
- **Sticky Scroll**：代码浏览模式下，将当前视口外层作用域的定义行（函数/类）钉顶显示，最多 5 行。点击钉顶行可平滑滚动到定义位置。基于后端 tree-sitter 符号数据，解决长文件中上下文迷失的问题
- **文件操作**：创建、复制、移动、重命名、删除、批量删除。所有路径操作都经过 symlink 感知的穿越防护，确保不会访问项目根目录之外的文件——安全是文件操作的底线
- **文件上传**：支持多文件上传，带进度跟踪。大小和数量由配置限制（`upload.max_size_mb`、`upload.max_files`）
- **同名冲突先问再传**：拖拽 / 选择 / 粘贴三个入口都先做一次**只读预检**（与上传共用同一套命名规范化：扩展名小写、空格转下划线），列出会撞名的路径，让用户选**覆盖 / 保留两者 / 取消**。默认仍是自动追加数字后缀——老客户端与预检失败时都退回这个行为，不阻塞上传。覆盖只对本次请求生效（`onconflict=overwrite`），不是全局开关
- **弱网自动重试**：上传把「一次 XHR」改成「单次尝试返回判别式结果 + 重试循环」，最多 3 次（500/1500ms 退避）；**可重试的只有传输类失败**（网络错误、超时、100% 后响应解析失败），业务错误重试只会重复失败。下载按 4 MiB 分块 Range、每块最多 3 次退避重试，断线从已收字节续传，进度条不会在首次抖动时被摘掉；收到 206 时校验起始偏移与总长，避免中间层错误复用切片时静默拼出损坏文件。每次失败尝试都写诊断日志（状态码、readyState、响应体前 200 字节），终态失败额外走 `diagLog`——绕过默认关闭的「调试日志捕获」，否则用户报「传不上去」时没有任何线索
- **上传/下载产品内进度条**：下载原语原本是 fire-and-forget（浏览器与原生桥只负责把文件落到磁盘），UI 拿不到任何字节信息，用户只能看着界面"没反应"。现在三类传输（Web fetch/XHR、Electron 主进程、Android OkHttp）都按字节回报到同一个 `useDownloadProgress` 单例，由 App.vue 渲染统一的 `TransferProgressBar`（上传与下载共用同一组件，只是薄适配器不同）。**进度必须按累计字节计算**——用当前文件的比例会让 N 个文件各自跑一遍 0→100，观感是"一直在重来"；**Android 桥不支持 `@JavascriptInterface` 重载**，故方法名是独立的 `downloadFileWithProgress`；**原生完成信号两端相反**（Electron 靠 Promise settle、Android 靠 `done` 事件），统一按 Promise 收尾会让进度条在 Android 上瞬间消失，故两种形状都要处理。取消用独立的 `cancelled` 标志区分于失败，不弹错误提示。**进度条同时显示速率**：下载与目录上传共用同一个滑动窗口计量器（约 3 秒），而不是「总量 ÷ 已用时间」或「相邻两次事件的瞬时差值」——原生宿主把进度回报节流到约 1%，慢链路上两次事件能隔好几秒，瞬时差值会剧烈摆动；窗口外多留一个采样点作基线，稀疏回报也能算出速率而不是掉到 0。计量器没有定时器，只在收到字节时前进
- **文件夹上传**：支持拖放文件夹上传，保持嵌套目录结构（包括空目录），使用 webkitGetAsEntry 递归遍历。也支持通过文件夹选择器上传
- **目录树下载**：使用 File System Access API（FileSystemDirectoryHandle）将整个目录下载到本地，保持完整目录结构。后端提供 `ServeListTree` 端点递归列出文件
- **拖放移动**：文件管理器内拖放文件/目录到目标目录，实现文件移动
- **面包屑拖拽到聊天**：宽屏模式下，面包屑的每个段（含 Home 图标）可拖拽到聊天区域附加目录路径作为上下文——与文件管理器的拖拽附件使用相同的管道，Home 图标拖拽路径为 `/`
- **多选拖拽到聊天**：多选状态下把已选条目一次性拖到聊天输入区，全部附加为附件（此前只附加光标下的那一个）；拖拽幽灵显示「已选 N 项」，放下后保留多选以便继续批量操作。拖拽载荷区分「目录」与「文件」走同一套元数据判定，陈旧路径不会被误判成文件
- **粘贴上传**：Ctrl+V 粘贴剪贴板图片上传到当前目录
- **缩略图生成**：图片文件自动生成缩略图，用于列表和网格视图的预览。避免加载全尺寸图片消耗带宽
- **缩略图必须限流并缓存，前端只在进入视口时才挂载**：缩略图请求的成本在**服务端解码**（每张都要全图解码 + 高质量缩放），因此并发数直接等于 CPU 占用。此前进入图片较多的目录会在同一 tick 挂载全部缩略图，32 路并发解码把服务端 CPU 打到 638%，连不碰数据库的目录列表接口也从 16ms 拖到 72ms，日志里出现成百次 ≥1s 的缩略图请求且全部在同一瞬间结束（CPU 饱和的典型特征）。三处修复缺一不可：服务端在解码前获取**有界信号量**（容量 `min(4, NumCPU)`，失败路径也必须释放，否则信号量会永久收缩到全阻塞）；加 **LRU 缓存**（512 条 / 32MB 双上限），key 取 `{绝对路径, 大小, mtime, 目标宽度}`——把源文件版本放进 key 而不是另做失效逻辑，图片一改 key 就变、旧条目自然不可达并随 LRU 老化，无需 watcher 或 TTL，也不存在失效延迟；前端改用 `IntersectionObserver` 真正门控挂载（`rootMargin` 200px 提前加载）。`loading="lazy"` 挡不住这个风暴——它只推迟浏览器的 fetch，元素照样创建，首屏可见区仍会立即全部请求。observer 必须**惰性创建**：模板 ref 回调先于 `onMounted` 执行，若在 `onMounted` 里创建，首屏所有行都会走「没有 observer」的 fail-open 分支，懒加载对首屏完全失效；目录切换 / 退出搜索时也要重置可见性，否则基于 name/path 的 key 会让新列表的图「看起来已可见」而全部立即加载
- **内嵌文件搜索**：目录浏览 Tab 内整体切换出搜索视图（不再是独立弹框），支持按文件名搜索、精确匹配（exact）、递归搜索（recursive）和范围切换（当前目录/全局）。搜索结果实时流式展示、文件名高亮匹配，键盘上下导航、Enter 打开文件，并复用目录条目的双击/右键/多选交互。详见[文件发现](file-discovery.md)
- **按内容搜索（grep）**：工具栏 `SearchCode` 按钮 / `Ctrl+Shift+F` 打开独立的「在文件中搜索」对话框，对标 VS Code——支持递归 / 正则 / 全词匹配 / 大小写敏感、文件包含/排除 glob（gitignore 语法）与范围切换（当前目录/整个项目），SSE 流式返回、结果按文件分组可折叠、点击匹配行打开文件并跳到该行。与常驻的文件名搜索是两种不同任务（过滤当前列表 vs. 搜索文件内容并跳行），故形态不同。详见[文件发现](file-discovery.md)
- **排序**：按名称/时间/类型/大小排序，支持升序/降序
- **网格视图**：列表/网格切换，网格视图以缩略图展示
- **工具栏溢出**：响应式工具栏，窄屏时折叠到 More 菜单
- **低频动作常驻「更多」菜单**：工具栏不再把全部动作平铺（宽屏下最多 14 个图标仍显拥挤），而是把 11 个低频或破坏性动作收进常驻菜单——文件详情、打开目录、文件历史、分享链接、以文本打开、导出 HTML、设置为主题背景、自动换行 / 行号 / 粘性滚动、删除。常驻图标降到 5-7 个，More 按钮无条件渲染（菜单永远非空），分「常驻项 / 折叠项」两组。删除这类破坏性动作藏进菜单可避免误触；编辑器偏好项在设置→文件显示里也有同一入口
- **面包屑返回上一级**：面包屑旁提供「上一级」按钮，与 `Alt+Up`/`Backspace` 快捷键同一语义，给触屏用户一个显式的向上入口
- **项目根目录也保留导航行**：停在项目根时面包屑整行曾整个隐藏，连带丢掉了唯一能复制绝对项目路径的入口。现在根目录下面包屑照常渲染——Home 段变成当前项（点击不再自导航、也不挂悬空的 `/` 分隔符），复制按钮拿到的是项目根目录本身而不是空串（空串会让复制静默无效，按钮看着是死的）。「上一级」在根目录禁用且提示「项目根目录」，不再错写成「文件系统根目录」；目录选择器（无项目概念）语义不变
- **预览跟随键盘选择**：预览窗格打开时，用键盘上下键切换列表选中项会同步切换预览内容，无需移动鼠标或再次点击
- **引用到对话**：FileHeader 的引用按钮（气泡图标）打开与 Issue/PR 详情、Markdown 划取共用的引用输入框，把当前文件作为附件带上，用户在框内输入指令后一并发送。按钮本身不表示"已附加"状态（去掉了旧的开关语义与 active 高亮），已附加文件改在聊天输入框的 chip 上移除——一个按钮只做一件事，状态不再由按钮承担
- **文件类型图标**：根据文件扩展名显示对应的图标（代码文件、图片、音频、压缩包等），帮助用户在列表/网格视图中快速识别文件类型
- **归档打包**：选择文件/目录打包为 zip/tar 下载。移动端不方便 `tar czf`，一键打包是刚需
- **文件变更监听**：后端通过 fsnotify 监听文件变更，WebSocket 推送给前端，前端自动刷新目录和文件内容。用户不用手动刷新就能看到 AI 编辑的代码变化。**监听范围不只当前打开的文件**：前端把当前屏幕上渲染的本地图片（Markdown 预览、聊天消息、文件管理器缩略图）也登记给后端，这些图片被后台重写时同样推送 `file_change`，预览里的图就地刷新。打开的文件与登记的图片都通过其**父目录**监听而非直接监听文件——原子保存是「写临时文件 + rename」，会替换 inode，直接监听文件会静默失效
- **预览图片实时刷新**：Markdown 源码没变、只有被引用的图片在后台被重写时，`v-html` 渲染出来的 `<img>` 不会被 Vue 重新渲染，浏览器也继续用已缓存的字节。因此变更到达时直接改写页面上所有该图片元素的 `src` / `data-full-src`（补 `?t=` 版本号）绕过 Vue——这是唯一能触达 `v-html` 表面的机制；同时维护按路径的版本表，Vue 绑定的图片 URL（图片查看器、媒体预览卡、缩略图）在重渲染时读取版本号，不会退回旧 URL。前端通过 MutationObserver 扫描 DOM 自动获知「当前屏幕上有哪些图片」，无需各组件手动登记
- **刷新跳过加载遮罩**：文件管理器的刷新操作（删除、重命名、文件监听变更、tab 切换等）不显示全屏加载遮罩，内容平滑替换；仅首次打开时显示加载遮罩，给用户视觉反馈
- **文件刷新与差异高亮**：`useFileRefresh` 统一三种刷新触发（手动刷新按钮、fsnotify 自动刷新、聊天驱动刷新），保存滚动位置并高亮变更。Markdown 渲染模式使用块级差异标记（无闪烁动画），代码文件使用行级差异 + 两阶段闪烁（红色删除→蓝色新增）。编辑中文件被外部修改时弹窗确认，防止静默覆盖用户未保存的编辑。并发刷新自动去重和合并。**「刷新」是用户的意图，不是「字节变了」**：内容渲染型界面只需在 `content` 变化时重画，但 HTML 预览是按 URL 载入 iframe 的，它可以因为引用的外部 CSS/JS/图片变化而变样、自身源码一个字节没变——只靠内容变化驱动时，这种刷新完全没反应，看起来就是按钮坏了。因此每次刷新**完成之后**（含内容无变化的那次）都会递增一个 tick，URL 渲染型表面据此换 URL 重新导航（用递增而非时间戳，同一毫秒连点两次也能换）
- **变更标记是主题化细轨 + 可导航，不是实心色块**：变更位置在预览右缘以一条 **3px 主题色细轨**（hover 展开为 chip）标出，而非此前占位 20px 的实心色块。**Markdown 与代码面共用同一套变更导航**：`useChangeNav`（下标状态 + 钳制 + 从滚动位置反推高亮）与 `FileChangeNav.vue`（`N/M` 计数 + 上一条/下一条/清除），调用方只提供有序目标位置（Markdown 是块顶 px、代码是行号）与 `scrollTo` 回调，两面行为一致。切换文件时导航下标必须**重置到第一个变更**（`resetKey` 传当前文件路径）——否则会带着上一个文件的位置（在只有 4 个变更的文件上显示 `3/4` 且下一次跳转从错误处开始）。细轨标记的按钮态必须显式 `background: transparent`，否则回退 UA 灰底又变回色块
- **Markdown 嵌套块的重叠标记合并为一条**：容器块（列表/引用/表格）与其内部块若同一处编辑各产生一个标记，会渲染成两条重叠的细轨。比较键排除嵌套块文本后，把重叠的标记合并为**一条综合标记**，点击展示该处的全部 diff——避免同一处改动在轨上叠成色块
- **两条刷新通道各有一个静默失效面**：聊天驱动通道曾**对所有 ACP 后端从未生效**——ACP 把工具终态映射成 `tool_result` 事件（起始 `ToolCall` 恒为 `Done:false`），而触发逻辑只挂在 `tool_use` 且要求 done 为真的分支上；由于本机 agents 表几乎全是 ACP，这条通道等于不存在，只剩 fsnotify 兜底。fsnotify 通道则在**重设监听时丢弃在途事件**：`UpdateWatch` 结尾无条件取消该客户端的 200ms debounce 待发事件，而前端在"屏幕上渲染的图片集合"变化时就会重设监听——AI 回合中聊天区不断渲染图片/工具卡片，很容易命中窗口，正在编辑的那个文件的事件就这样被吞掉，预览停在旧内容直到手动刷新。修法是两条：前端按「进入 done 的转换」触发（`tool_use` 与 `tool_result` 两分支共用，名字/路径回退到活动块，并以 dispatch 前的 done 快照去重，避免同时发两种终态帧的后端触发两次刷新）；后端把无条件取消换成"只丢弃已不再被监听的事件"——目标仍在新监听范围内的待发事件立即投递
- **文件路径标注**：聊天中和代码预览中出现的文件路径自动标注为可点击链接，点击打开文件查看器。支持双候选路径解析：优先基于当前文件所在目录（baseDir）解析相对路径，解析失败时自动回退到项目根目录解析——解决相对路径在不同上下文中可能指向不同文件的问题。**项目外路径（文件与目录）同样可标注和打开**：外部文件走 `/api/fs/file?target=<绝对路径>`，外部目录走文件管理器的项目外浏览（见下条）
- **目录引用也可标注**：回复里列目录是常态（树形图尤其），目录是有效的导航目标（文件管理器文件与目录都能浏览），故路径标注新增一条「**以 `/` 结尾的目录引用**」形态。四道守卫缺一即误报或截断：①**至少两段**（挡 `A/B`、`N/A`、`and/or`、`100MB/s` 这类散文斜杠）；②**必须带尾部 `/`**（否则 `cover/cover.png` 会被截成 `cover/`）；③**右边界必须是 lookahead 而非消费型匹配**（消费型再 reject 会吞掉它覆盖的文本，使 `中文/output/x.mp4` 丢失真正的 `output/x.mp4`）；④**左边界**（防止从长段中间切出假目录）。段长与段数都须有上界，否则长斜杠串上的回溯会退化成 quadratic 并撞仓库自带的 hang guard。另有 URL 守卫（`https://host/a/b/` 的尾巴不算目录）与字面 `\n` 的回退重扫（JSON 未反转义时段类会吞掉 `n`，否则 `\ninternal/model/x.go` 里的真实路径一起丢失）。解析结果经 batch-exists 得 `dir` 类型，由点击拦截器打开文件管理器
- **失效路径必须可见，不能静默消失**（issue #501）：`/api/file/batch-exists` 是刚性 stat 判定，不存在与通配符都返回 `none`。旧行为是「撤销一切可点痕迹」——`<span>` 被解包成裸文本、`<a>`/`<code>` 去掉标注类却**保留 href**，于是死链看起来、点起来都和活链一样，只有点击后才 toast「文件不存在」。现在验证为 `none` 且无可用 fallback 时，元素**保留标注类与文本**（仍是一个 chip，只是变灰），加上 `chat-file-path-inert` + `data-path-type="none"` + 说明性 `title`，`<a>` 额外移除 `href`（存入 `data-inert-href` 仅作诊断）并置 `aria-disabled`。`data-file-path` 有意保留，使列表重挂载后的 `reverifyAnnotations` 能重新标注；`data-path-type="none"` 是各点击处理器（只认 `file`/`dir`）放行它的依据——`FileOverlay`、`TableRowModal` 等直接匹配 `.chat-file-path` 的宿主必须显式排除它。**通配符模式**（`src/*.go`、`**/*.ts`）在标注阶段就被识别（与后端 `containsGlobChars` 同形），同样标记为 inert 并提示「这是通配符模式，不是文件路径」，而不是渲染成一个点不动的普通链接
- **inert 的视觉声明必须压过活 chip 规则**（issue #501 回归）：inert 元素**故意保留** `data-file-path` 且留在原祖先内，因此会同时命中活 chip 的祖先作用域规则——`.chat-message.assistant .chat-file-path` / `.chat-message.user .chat-file-path`（均 0,3,0）、`.markdown-body .chat-file-path` / `.table-row-value .chat-file-path`（0,2,0）、`.chat-file-path[data-file-path] { cursor: pointer }`（0,2,0），以及 hover 时 `.chat-message.assistant a:hover { text-decoration: underline }`（0,3,1）。裸 `.chat-file-path-inert` 是 (0,1,0)，**背景、光标、下划线三项全部输掉**——失效路径因此仍带活 chip 底色、鼠标仍是手型、hover 还多出一条实线下划线，与「看起来和活链一样」的原症状同形。故这三项声明一律带 `!important`（`color` 早已如此）。守护见 `web/src/assets/__tests__/annotationButtons.css.test.ts`：它不是 grep `!important`，而是**解析真实级联**（收集所有可命中 inert 元素的规则、算特异性、按 `!important` → 特异性 → 顺序选出胜者），新增竞争规则时会失败而非静默放行
- **失效路径可点击 → 按文件名在项目内搜索**（issue #501 后续）：路径标注只校验**两个**候选（相对当前文件目录、相对项目根，见 `resolveFilePathDual`），两者都不中即标 `none`——但文件通常仍在项目里，只是 AI 猜错了目录前缀。故验证失效的 chip 变成搜索入口：点击 → `deriveSearchQuery` 取 **basename**（后端 `exact` 比的是目录项 `Name()` 而非全路径，故必须传 basename，前缀错也能命中）→ `InertPathPicker` 用 `useFileSearch`（`scope='global'` + `exact=true` + `immediate`，即全项目递归精确搜索）→ 候选列表 → 点选后经 `openFilePath` 打开。**行号先转存**：`verifyFilePaths` 原本直接删除 `data-line-*`，现改为转存到 `data-inert-line-*`（live 名字是「可解析行目标」的契约，不能留），点选候选时带上，落在原意图行。**两种 inert 形态语义不同**：通配符模式（`markInertLink` 在加标注类**之前**触发）产出裸 `<a class="chat-file-path-inert">`，**无 `data-file-path`**，保持纯提示（`cursor: help` + `aria-disabled`）；验证失效保留 `data-file-path`，改 `cursor: pointer` 并**移除 `aria-disabled`**（可交互元素标 disabled 会把可操作控件从辅助技术里藏起来）。`data-file-path` 的有无正是判别依据，也是 CSS 拆分 `cursor` 的选择器（`.chat-file-path-inert[data-file-path]`，0,2,0 压过基规则 0,1,0）。**点击拦截是单一 document 捕获层**（`web/src/utils/inertPathClick.ts`）：12 个宿主里 10 个用 `:not([data-path-type="none"])` 排除 inert，但 `ToolDetailDrawer` / `FileDiffsDrawer` 匹配裸 `.chat-file-path` 会对不存在的文件 emit `file-open`；逐点加守卫会重演 dragClickGuard「只覆盖 4/50」的教训。捕获层 + `stopPropagation` 一并压制它们。**两个顺序/边界约束**：①必须装在 `dragClickGuard` **之后**（该守卫用 `preventDefault` 而非 `stopImmediatePropagation` 抑制拖拽误点，同节点监听器仍会跑，故本层靠 `e.defaultPrevented` 区分拖拽与真点击）——由 `inertPathClickWiring.test.ts` 源码守卫钉住；②分享页（`isShareMode()`）必须短路，匿名只读不能触发需鉴权的 `/api/dir/search`。**面板不做 tab 绑定**：chip 可能出现在 chat/task/forge 任一面，`useTabDrawer(tabId)` 在窄屏按 `currentTab === tabId` 门控会静默吞掉面板，故直接绑共享 `open` 标志，改由 App.vue 在切 tab 时 `closeInertPathPicker()` 充当等效的 tab 作用域（BottomSheet teleport 到 body，否则会浮在新面板上）**行号剥离必须与标注语法同源**：`deriveSearchQuery` 早期自带一条更窄的正则（`[:#]L?\d+(?:[-,]\d+)*$`），只认 `:42`/`:42-48`/`#L42`，于是 `main.go:L42-L48`、`main.go:42-L48`、`main.go#L42-L48` 会带着行号去搜索（项目里没有这种文件名的文件，面板恒空）。现改为复用 `lineRanges.ts` 的 `TRAILING_LINE_REF_RE`（与 `LINE_SUFFIX_RE` 同一套 `LINE_TOKEN_SRC` 语法，含每 token 的 `L` 前缀与逗号列表）。同批修 `<code>` 正文：`extractLineInfoFromText` 只剥 `:` 后缀，`<code>main.go#L42</code>` 会把 `#L42` 留在 `data-file-path` 里 → `batch-exists` 判 `none` → 活路径被标成失效 chip，再走文件名搜索也搜不到；现同时接受 `#` 片段（走 `LINE_FRAGMENT_RE`）并落成 `data-line-*`
- **媒体加载失败要有兜底提示，且失败的原始元素必须真的被隐藏**（issue #501 + 后续统一）：`rewriteImageUrls` / `createFixLocalImagePaths` 生成 `/api/fs/raw|thumb` URL 时**不做存在性预检**（图片不在 `verifyFilePaths` 的 `[data-file-path]` 扫描范围内），文件不存在时后端 404、浏览器只画一个无提示的裂图。失败提示统一为一个组件 `MediaLoadError.vue`（图标按 `kind` 选 image/video/audio/file，加文案与文件名），**两类宿主共用同一实现**：①Vue 媒体界面（`MediaPreviewBody` / `Lightbox` / `AudioPreview` / `VideoPreview`）直接渲染；②v-html 内容（聊天、分享页）由 `localMediaFallback.ts` 用一个 document 级**捕获阶段** `error` 监听（资源错误不冒泡）对 `img.lightbox-img` 调用 `h()` + `render()` 挂载同一个组件——该组件因此**不能用 `useI18n()`**（无 app 实例会抛 `__VUE_I18N_SYMBOL__` 为 null），一律走全局 `gt()`。样式放在**全局** `media-block.css`（`.media-load-error*`），scoped 样式对命令式挂载不生效。原始失败元素一律**只隐藏不删除**（`local-media-hidden`），并挂 `load`/`loadedmetadata` 复位：文件稍后被创建时 `useMediaWatch` 补 `?t=` 触发重取，占位自动撤销（`AudioPreview`/`VideoPreview`/`Lightbox` 同此契约）。**隐藏规则必须与祖先无关**：`display: none !important` 且选择器不带后代组合——它原先是 `.image-block-wrapper .lightbox-img-wrap img.local-media-hidden`，只匹配 markdown 图框，于是全屏图片查看器、媒体预览卡、分享页、壁纸全都继续画裂图与 alt 文本（正是本条的回归来源）。`!important` 是必需的：图框自身的 `.image-block-wrapper .lightbox-img-wrap img`（0-2-1）压得过裸 `img.local-media-hidden`（0-1-1）。**只允许一个边框**：聊天/分享页的失败图片保留 `.image-block-wrapper` 图框（`localMediaFallback.ts` 把占位卡插进图框内部），而图框自身也有边框与圆角——两个框紧贴时读作「一个元素两条边框、两个圆角」（实测外层 `--radius-sm` 6px 实线、内层 `--radius-md` 10px 虚线）。故 `.image-block-wrapper.image-block-missing` 去掉图框的 `border` **与** `border-radius`（后者必需：图框是 `overflow: hidden`，留着 6px 会把内层 10px 圆角裁掉），让占位卡的虚线框成为唯一一条。`--fill` 变体（查看器/预览卡等无其它内容的宿主）本就无边框，不受影响。**壁纸例外**：壁纸是装饰，失败时只隐藏（回落到 `.wallpaper-layer` 的 `--bg-primary`），**不**显示失败卡片——否则整个应用背后会顶着一块"加载失败"。**不重叠的两套兜底**：文件管理器/附件缩略图与目录预览**不带** `lightbox-img`，它们有自己的 `@error` 回退到类型图标（壁纸设置里的图库缩略图同理，隐藏 img 但保留可删除的 tile）。**全屏媒体失败必须退出全屏**：视频的"最大化"是浏览器原生 HTML5 全屏（应用层无 `requestFullscreen` 代码）。后台删除文件后 `selectFile` 对媒体按扩展名短路（不做存在性检查）→ `<video>` 换 src 重取 404 → `@error` 置 `loadFailed` → 元素被 `.local-media-hidden` 隐藏。**隐藏全屏元素不会退出全屏**：黑底消失（看起来"全屏关了"），但浏览器仍保留 top-layer 的全屏 `<html>`，它吞掉所有指针事件 → 界面可见却完全点不动，必须刷新。注意**移除**元素（unmount）浏览器会自动退出，坏的只有"留在 DOM 里但被隐藏"这条路径，且 `localMediaFallback` 只管 `<img>`。修法=独立模块 `mediaFullscreenGuard.ts`，document 级**捕获阶段** `error` 监听：出错元素是 `<video>`/`<audio>` 且与当前全屏元素存在自身/祖先/后代关系时 `exitFullscreen()`（含 webkit/ms 前缀回退，绝不抛错）。捕获阶段先于组件 `@error` 执行，且隐藏后再退出同样有效，故顺序无关。一处实现覆盖文件查看器、预览卡与 v-html 聊天内联视频；主应用与分享页两个入口都须安装（分享页同样渲染 `VideoPreview`），接线由源码守卫钉住
- **项目外目录浏览**：文件管理器可以浏览项目根之外的目录（`currentDir` 为绝对路径）。目录列表按路径形态选端点——绝对路径走 `/api/projects`（对任意绝对目录返回与 `/api/dir` 相同的 DirEntry 结构），相对路径走 `/api/dir`（见 `web/src/utils/dirList.ts`）。配套约束：`joinPath` 对绝对 dir 保留根（否则 `/tmp` + `a` 会变成项目相对的 `tmp/a`）；行级操作（新建/粘贴/上传/复制路径/缩略图）一律把 `currentDir` 原样传递。后端的目录搜索（`/api/dir/search`）、文件监听（`/api/file/watch/ws`）与终端 cwd 同步支持绝对路径——三者原先都走 `model.ValidatePath`，而该函数是 **join** 语义，会把 `/tmp` 静默拼成 `<项目>/tmp`（搜索返回 0 条、监听盯错目录、终端开在项目根）
- **Windows 上 UNC 共享（Samba）无需映射盘符即可选择**：Windows 的根路径原本只有盘符列表（`platform.ListRootPaths` 逐个 `os.Stat("A:\\".."Z:\\")`），而 `\\server\share` 不属于任何盘符，于是 `isPathUnderAnyRoot` 一律 403 —— 用户必须先 `net use Z:` 才能在项目选择器里看到 Samba。现在 **UNC 共享路径被视为独立根**：`platform.UNCShareRoot` 纯字符串解析出 `\\server\share`（正反斜杠、混合分隔符都接受；前端因 DOM 属性归一化会发 `//server/share`），`IsPathUnderAnyRoot` 在 Windows 上直接放行，共享本身就是卷边界（`..` 爬不出去，与盘符根同语义）。**拒绝**裸服务器名 `\\server`（网络邻居不可枚举）与设备命名空间 `\\.\` / `\\?`（那是设备不是共享，否则会绕过所有根校验）。**POSIX 上不启用**：`//server/share` 在 Unix 只是普通绝对路径（内核合并前导斜杠），无条件放行会让 `//etc/passwd` 绕过更窄的根。选择器根层在盘符之后追加**未映射盘符**的共享（`mpr.dll` 的 `WNetOpenEnumW(RESOURCE_CONNECTED)`，2 秒超时——死掉的 SMB provider 会让枚举阻塞，而根列表在启动时构建），已映射的（带 `LocalName`）跳过以免与盘符重复；枚举失败只是列表里没有，跳转框手输仍可选中。共享根与 `/`、`C:\` 同级：`parent` 为 `null`，面包屑渲染成**单个**根段（否则 `//nas/media` 会拆成 `nas`/`media`，点 `media` 跳到 POSIX 路径 `/nas/media`），`dirName` 对共享根自引用（否则向上走到 `/server`），`joinPath` / `normalizeForCompare` / `resolveShareTarget` 都保留前导 `//`（通用折叠会把它压成 `/`）。
- **指向项目根之外的目录软链接可进入（issue #549）**：目录软链接的目标在浏览基点之外时，`/api/dir` 拒绝跟随它（安全），但目标是**一个普通目录**，用户可以经项目外浏览端点（`/api/projects`）直接浏览。故这类条目仍**判为 `dir`** 并额外携带 `Target`（解析后的绝对路径），客户端据此导航到 `Target` 而不是重新请求软链接自身的基点相对路径（那会得到「access denied」）。**目标是任一配置根之外时仍不可进入**（与端点拒绝口径一致）。`ServeListTree` 对**绝对路径**请求同样按配置根校验而非拼接——它是 `join` 语义，会把 `/tmp/x` 静默变成 `<项目>/tmp/x`
- **两个根：Home 恒为项目根，外部浏览另给文件系统根**：面包屑的 Home 图标**永远**表示项目根（`navigate('')`），与是否在项目外无关——这给用户一个无论走多深都存在的确定出口。因此外部浏览时额外渲染一个 `HardDrive` 面包屑指向**文件系统根**（POSIX `/`、Windows 盘符根 `C:/`），否则一旦 Home 被改成"项目根"，就没有回到 `/` 的入口了（Back 只会在文件系统内一路向上，最后停在 `/`）。`DirBreadcrumb` 的 `projectScoped` prop 区分两种宿主：文件管理器为 `true`（`''` = 项目根，外部时加根面包屑）；ProjectDialog 为 `false`（无项目概念，`''` 本就是文件系统顶层，Home 覆盖该语义，不加额外面包屑）。「上一级」按钮仍在文件系统内向上走，与 Home 的分工是"逐级向上 vs 一步回项目"
- **到达文件系统根时不能把出口藏起来**：面包屑的可见条件是 `parts.length > 0 || isExternalBrowse`，**不能只看 `parts`**——`splitPath('/')` 不产生任何段，只看 `parts` 会让整条面包屑（含唯一回项目的 Home）在 `/` 处消失，而「上一级」在 `/` 又是空操作（`dirName('/') === '/'`），用户被困在文件系统根。Windows 的 `C:\` 因保留 `C:` 段而从不触发，只有 POSIX `/` 会命中。配套：根面包屑在 `/` 时带 `current` 样式且点击无动作；「上一级」按钮在无父级时 `disabled`（不再提供点了没反应的假 affordance）；Back 的 `canGoBackDir` 与 `goBackDir` 必须共用同一个「有父级」判据——曾因 `canGoBackDir` 只看 `currentDir !== ''`（`/` 满足）而**消费了按键却什么都不做**
- **项目外的视觉区分**：项目外内容在四个面都有橙色标识（橙色是本项目既有的"项目外"约定色，见 `annotation-buttons.css` / `code-viewer.css`），统一走 `ExternalBadge` 组件与 `--color-orange` token（36 个主题均有定义，避免硬编码在浅色主题下对比度不足）。**徽标是纯图标、无文字**——早期写过「项目外目录 / 项目外文件」这类短语，后来缩成单个短词（外部 / External），但只要还留着字，它就在和内嵌行的正文抢宽度；现在文案完全退到 `title`（`file.nav.externalTip`）并同时作为 `aria-label`（图标对读屏软件不可见，工具提示是它唯一的可读名称）。文件与目录的区分由图标承担（`FolderOpen` / `FileText`），不需要两套文案。**空间不够时先压文件名，不压徽标**：徽标 `flex-shrink: 0` 且尺寸由图标决定，旁边的文件名 / 目录名（`.file-path-hint` / `.dir-preview-title`）是 `flex: 0 1 auto` + `min-width: 0` + `text-overflow: ellipsis`，长名字先省略号截断，保证"你在项目外"的提示永远完整可见（截断徽标等于把它变成看不出含义的半个图标）。四个面：**文件浏览**（面包屑栏右侧 chip）、**文件预览**（文件名旁）、**目录浏览**（同文件浏览，`currentDir` 为绝对路径即外部）、**目录预览**（标题行）。面包屑栏的 chip 固定在横向滚动区之外，长路径滚动时不会把"你在项目外"的提示一起滚走；面包屑本身的 Home 图标在外部浏览时也转为橙色，与左侧的文件系统根图标区分开（两个相邻的"根"不能长得一样）
- **二进制文件处理**：后端检测并安全处理二进制文件。检测阶段读取前 8KB 查找 null 字节；二进制文本最多返回 64KB，并将非打印字符替换为 `.`；大文本最多返回 512KB，并在 UTF-8 边界截断。默认响应对二进制文件返回 `isBinary: true` 和空内容，前端显示占位符及“Open as text”按钮，用户确认后通过 `?forceText=1` 获取净化文本
- **Markdown 代码链接预览**：Markdown 预览模式下，点击验证通过的代码文件路径或 `path:line` 链接时弹出代码切片预览浮层卡片。支持固定（Pin/Unpin）和头部拖拽；切片不再有行数上限（滚动驱动懒加载，见下条），仅保留 512 KiB 字节安全网与超大文件（> 2 MiB）警告，取数侧则按行窗口请求（见下条），大文件不会整体传输；触摸设备点击路径弹出 BottomSheet 抽屉；桌面端支持 Ctrl/Cmd+Click 快捷固定预览。**三个宿主（浮动卡片 / 文件管理器停靠窗格 / 触屏抽屉）共用同一个工具行组件 `CodePreviewToolbar`（渲染为 `.code-preview-meta`）**：抽屉此前有自己的一套 `.code-preview-sheet-row2` + 底部胶囊按钮栏，导致同一预览按打开位置呈现两种工具栏，已删除；抽屉只保留自己的抽屉外壳（拖拽手柄 + 文件名 + 路径 marquee），**不得再引入按宿主分叉的工具行**。抽屉内该行还须重置浮动态的两条拖拽属性（`cursor: grab` → `default`、`touch-action: none` → `auto`），否则会吞掉滚动抽屉正文的竖向滑动。提供 `markdownCodeLinkPreview` 本地设置开关（默认开启），关闭时完全禁用监听并清理 8 MiB LRU 缓存。图片目标额外提供**放大查看**按钮，点开共享 Lightbox（缩放/拖拽/同目录翻页）且**不关闭预览卡**（Lightbox 是叠加层，关掉回到原预览；在此 close 会连带折叠文件管理器的停靠窗格）。Lightbox 的文件路径改由预览透传（`provide('openLightbox')` 第三参），未传时回退 store——此前标题、同目录翻页与下载目标一律取自 `state.currentFile`，而快捷预览并不打开文件，导致灯箱显示错误文件名、下载退化为新标签页导航
- **停靠预览窗格**：文件管理器工具栏的预览开关（`ScanEye`）打开后，列表下方出现一个可拖拽高度的停靠窗格，点击列表项即在此处预览，不必离开文件管理器打开文件覆盖层。窗格按内容类型分流——文件走与 Markdown 代码链接预览同一套渲染（代码切片、媒体播放器、Markdown 渲染），**目录则列出其内容**（`useDirPreview` 按需拉取 `/api/dir`，因此可以预览并非当前列表所在目录的路径），列表体与快捷预览卡共用同一实现。目录列表的工具栏带**打开目录**按钮（与文件预览的"打开文件"按钮同款图标，语义一致：打开正在列出的这个目录本身，等价于文件卡里的 reveal-in-tree），两个宿主分别接线——文件管理器导航到该目录并收起窗格（列表已变成主列表，留着就是重复），快捷预览卡则展开其子目录。目录条目里的图片复用文件管理器列表同一套缩略图机制（失败时回退类型图标），**失败记录按完整路径而非裸文件名作键**——窗格是同一个实例在目录间复用，两个目录都可能有 `logo.png`，用裸名会把兄弟目录里本可用的缩略图也一并抑制。窗格与列表之间是可拖拽分隔条，PC 与移动端统一为单行 28px 标题栏 + 横向拖拽调宽。与文件覆盖层的分工是"就地速览 vs. 沉浸编辑"——窗格用来快速扫一眼，需要编辑时再进覆盖层
- **预览不受整文件大小上限约束**：`maxGetFileBytes`（10 MiB）原先在解析行窗口**之前**无差别执行，导致大文件连"给我第 N 到 M 行"都拿不到（400 FileTooLarge）——而按行窗口请求本就逐行流式读取、不会整体载入内存。现改为**只有整文件请求受该上限约束**，行窗口请求豁免；同时把 `parseLineWindow` 提前，保持"非法区间一律 400"的既有契约不受影响。扩展名非文本但内容嗅探为文本的文件（`LICENSE`、无扩展名脚本）也走行窗口，不再为大文件整体读入内存。二进制与超限文件在预览卡片里显示与文件查看器**共享的** `UnsupportedFileBody` 占位块（带下载按钮）——此前两处各写一套，样式会漂移；占位态同时隐藏搜索/换行/行号/复制等文本工具（搜索条也要加门控，否则会留下一条点不动的死条）
- **预览按行窗口取数，而非整文件下载后前端切片**：预览只渲染窗口内若干行，因此请求就只取这些行——`GET /api/file` 的 `lineStart`/`lineEnd`（1-based 闭区间）返回该区间并附 `totalLines`。请求窗口在渲染窗口两侧各留一段余量，使上下文扩展是本地重切片而不是再发一次请求；窗口本身也有上限，避免退化成"给我整个文件"。行窗口只对文本生效，二进制与 `forceText` 路径忽略它返回完整净化内容；非法区间（0 / 负数 / 非整数 / 倒序 / 只传结束行）一律 400，**与文件类型无关**——先校验区间再判断类型，否则同一份非法请求会因文件类型不同而得到不同结果
- **预览改为滚动懒加载，不再有行数上限**：此前预览受 200 行硬上限约束，超出部分必须手动点「展开 N 行 / 展开至末尾」才能继续查看。现改为滚动驱动——内容接近视口边缘（阈值 240px）时自动拉取下一块（每次 ≤800 行），行数不再有上限，仅保留 512 KiB 字节安全网。内容不足一屏时主动向下补齐（否则没有滚动条、永远触发不了加载）；向上加载锚定 `scrollTop` 保持阅读位置。字节上限触发后切片必然在同一处截断，再加载不可能变长，因此设一道闸门阻止滚动事件反复打网络。**空窗口自愈必须留在 composable 而非 body**：注解越过 EOF 时首个窗口为空，而空白窗格永远不会滚动，靠 body 触发救不回来
- **空文件不报「行号超出文件范围」**：0 字节文件返回 `TotalLines=0`，而越界判据曾写作 `!windowTruncated`（空窗口分支里无条件为真），于是空文件必然弹出"请求行号超出文件范围"。该提示的语义是"标注的行号在文件末尾之外"，文件一行都没有时不存在越界，因此改为 `total !== 0 && !windowTruncated`。真正的越界（注释指向 EOF 之后）仍照报，有回归测试守住
- **键盘快捷键**：Ctrl+C/X/V 剪贴板操作、Delete/Shift+Delete 删除、Ctrl+N/Ctrl+Shift+N 新建文件/文件夹、F2 重命名、Alt+Up/Backspace 上级目录、Ctrl+R/F5 刷新、Ctrl+Shift+H 显示隐藏文件、Ctrl+Shift+M/Ctrl+A 多选、Ctrl+1/Ctrl+2 列表/网格切换
- **新建后自动选中并滚入视口**：新建文件/目录后自动选中新条目并滚动到可见位置——新建的价值在于"立刻对它做下一步操作"（改名、编辑、拖进去），如果新条目在列表末尾或折叠区外，用户还得自己找一遍。**搜索态是例外**：过滤条件可能不匹配新条目，此时不强行选中（否则会出现"选中了一个看不见的项"）

### 设计要点

- **目录与文件查看独立 Tab**：`browse` Tab 专注目录浏览和文件操作，`view` Tab 专注文件内容预览。打开文件自动切换到 `view` Tab，关闭文件后停留在 `view` 显示空状态（最近文件列表 + "打开文件管理器"按钮），不自动跳回 `browse`。两个 Tab 各自独立，目录浏览状态在切换到 `view` 期间保持不变
- **栈式导航支持深度跳转**：文件内的链接（代码中的 import、聊天中标注的路径）可以继续打开新文件，所有打开的文件构成导航栈。这与浏览器的前进/后退类似，但专门为代码阅读优化。返回体系（含跨界面跳转来源追踪、目录游历事务、滚动/阅读位置精准还原）见[统一返回与跨界面导航](../client/unified-back-navigation.md)
- **文件覆盖层使用导航栈**：`useFileNavStack` 管理文件预览栈。点击文件或文件内链接时入栈，返回操作出栈，关闭覆盖层清空栈；目录浏览和面包屑状态由文件管理模块独立维护
- **双候选路径解析**：文件路径标注时，相对路径同时解析出 baseDir 候选和 projectRoot 候选。标注阶段存储两个候选路径，异步验证时如果主候选不存在但备选存在，自动替换——避免因路径解析上下文不同而导致标注失效
- **校验结果不在缓存 HTML 里，渲染块组件必须自行重校验**：点击门控 `data-path-type` 只由 `verifyFilePaths` 改写实时 DOM 时加上，从不进入 `StaticBlockCache` 存的 HTML 字符串；而校验的调度点只在 `renderTextBlock` 内，缓存命中时该方法根本不跑。于是任何"用缓存 HTML 重建 DOM"的场景（新消息到达、loadMore、切会话都会让列表重挂载）都会留下**看着像标注、点了没反应**的死链，硬刷新清空缓存才恢复。thinking 块是第二条独立触发面（走 `renderMarkdownHtml`，丢弃 `detectedPaths`）。详见[前端架构](../client/frontend-architecture.md)的"路径标注重校验"
- **路径穿越防护是 symlink 感知的**：路径校验先解析 symlink 再判断是否在项目根目录下——简单的字符串比较会被 symlink 绕过。**读和写是两套口径**：写操作（新建/重命名/移动/删除/上传/归档/安全删除）仍然要求解析后仍在项目内（`model.ValidatePath`），读操作（`/api/dir`、`/api/fs/file`、`/api/fs/raw`、`/api/file/batch-exists`、两个搜索接口）走 `httpx.ResolveReadPath`，额外放行一种情况——**词法上在项目内、但符号链接指向项目外，且目标仍在配置的根目录下**。理由是把外部目录链进项目（`data -> /mnt/disk/data`）本来就是用户的正常用法，而列表一直支持进入这种链接：以前只有列表支持、读接口不支持，于是同一个文件"点得开、搜不到、路径标注说已删除"。词法上的 `..` 越界仍然拒绝（只放行链接自身的间接），链接目标在**所有**根之外也仍然拒绝（与绝对路径同一口径；Linux/macOS 根是 `/`，所以实际效果是任何链接都跟随——这并不扩大权限，那些文件本来就能通过绝对路径读到）。放行后返回的是**词法路径**（不解析链接），OS 自己会跟随，行路径也才和客户端请求的那条一致
- **搜索跟随符号链接，和浏览不再打架**：文件名搜索与内容搜索共用 `internal/handler/symlink_walk.go` 的 `walkFollowSymlinks`，取代 `filepath.WalkDir`（它刻意不进符号链接）。三条约束：**结果路径是逻辑路径**（`data/nested.txt` 而不是解析后的真实路径），否则点开还得再翻译一次；**类型与大小取目标**（指向目录的链接按 `dir` 报，否则点开会被当文件打开；指向文件的链接报目标的大小和 mtime，不是链接自身的）；**跟随有上限**（单次搜索最多 20 万条目、深度 64，链接指回自己祖先时按真实路径发现环并跳过），撞到预算就把 done 事件标成 `truncated`，而不是假装搜完了。断链与无法 stat 的条目不进搜索结果——搜索回答"能去哪"，不是"这里有什么"。链接目标在任何根之外的目录**不进入**，并按 `file` 报（与列表把这种链接显示为不可导航文件一致）
- **分享链接以不可猜测 token 为唯一凭证，但凭证不等于无边界**：token 是分享链接唯一防线，因此刻意保持无状态公开访问（不给公开端点加登录），换取"发给任何人即开即用"的零摩擦；无分享记录时一律 404，功能不被使用时零暴露。关闭/重新生成即旋转 token 使旧链接立即失效，不需要令牌黑名单。**但公开端点不能只靠 token 就交出整台机器**：token 的授权范围在创建时（此时请求仍经鉴权）固化为一个根快照，读取时以该快照为边界比较，而不是复用文件浏览器的"可浏览整机"语义——否则持有任意一条有效链接就能读到任意绝对路径文件。边界取值按"最小可用"取舍：文件在所选项目内时取项目根（保留 `../images/x.png` 这类跨目录媒体引用，否则分享的 Markdown 图片全断），否则回退到文件所在目录；项目根**只来自请求携带的项目 cookie，不做"猜一个项目"的兜底**（兜底链会一路退化到 home 甚至 `/`，等于把漏洞原样放回）。迁移前的旧分享记录根为空，同样 fail closed 到文件所在目录，不会因历史数据重新打开缺口
- **gitignore 判定必须与 git 对齐，而不是近似**：文件管理器灰显与代码存量统计都依赖"git 会不会跟踪这个路径"，而 `.gitignore` 的语义（嵌套文件、否定规则、锚定、目录专属模式、`info/exclude`、全局排除文件）足够微妙，手写匹配器必然漂移。因此复用 go-git 的模式引擎，并额外叠加三条来自 index 的规则：**已跟踪文件永不忽略**（git 必须保证其可达）、**含已跟踪文件的目录永不忽略**、**任一真祖先目录被排除则整条路径忽略**（所以 `!build/keep.txt` 在 `build/` 被排除时无效）。判定结果已按真实 `git check-ignore` 做差分验证（本仓上万目录零差异），覆盖 linked worktree（`.git` 是文件、`info/exclude` 在公共 git dir）、symlink 按 lstat 计、以及全局排除文件在各平台的查找顺序差异
- **导出用共享管线而非 DOM 克隆**：HTML 导出从源 markdown 重跑渲染管线而不是克隆屏幕 DOM——克隆会把交互态样式、懒加载内容一并带入且随预览实现漂移；共享管线保证独立文档与 App 内预览逐像素一致，也避免两套渲染逻辑长期分叉。**界面缩放也必须一起导出**：导出页每个尺寸都是设计像素（`--dp` = `1rem / 15`）、根字号是 `calc(15px × var(--ui-scale))`，而 `--ui-scale` 是由 `applyUIScale` 写在 `<html>` 的**行内样式**上、不在任何样式表规则里——序列化样式时读不到它，导出文档就继承 `variables.css` 的 `--ui-scale: 1`，于是从 150% 界面导出的文件按 100% 渲染、整篇一起变小（不是哪里坏了，就是看着不像同一份文档）。所以读取行内变量时要连 `--ui-scale` 一起带进导出的 `:root`；值为 1 或不可解析时省略，遵守「默认值不写」的既有约定
- **fsnotify 防抖**：文件保存可能触发多个底层事件（写入、属性变更、close），防抖避免前端反复刷新
- **缩略图是按需生成的**：不预生成所有图片的缩略图，而是请求时才生成——节省存储空间，且缩略图可从原图随时重建
- **预览器按能力分流**：`FileViewer` 根据文件类型选择 `OfficePreview`、`OpenApiPreview`、`PdfPreview`、`AudioPreview`（内联播放器）、`VideoPreview`（内联播放器）、`CodeMirrorViewer`（代码浏览+编辑）或 `MarkdownPreview`；所有本地资源统一通过[本地文件服务](../infra/local-file-serving.md)加载
- **视频打开即静音自动播放，播放器铺满可用空间并保持比例**：两处视频入口（`VideoPreview` 文件浏览、`MediaPreviewBody` 快捷预览/停靠窗格/触屏抽屉）都带 `autoplay muted playsinline`——浏览器只自动播放静音媒体，`playsinline` 阻止移动端被系统接管成全屏；换文件时若上一段被用户取消静音，会重新置为静音，否则下一段会被自动播放策略拦成暂停。尺寸上播放器不再停在原始分辨率：文件查看器里 `width/height: 100%` + `object-fit: contain` 铺满窗格（原生控件随窗格宽度铺开，黑边由 `contain` 产生）；快捷预览浮卡是内容撑高的，`height: 100%` 在其中不可解析，故 `MediaPreviewBody` 在加载后按卡片自身的框（用户拖拽过的内联高度，否则摆放逻辑给的上限）减去上方行高，把播放器封顶在那里——竖屏视频因此留黑边而不是被卡片裁掉上下两截；停靠窗格与触屏抽屉本身高度确定，走纯 CSS 即可
- **HTML 预览靠文档自身 URL 解析相对引用，代价是必须放开 `allow-same-origin`**：HTML 文件经 `/api/fs/raw/` 以真实 URL 载入 iframe（项目内文件为 `/api/fs/raw/<目录>/x.html`），浏览器便以该文档的 URL 为基准解析它的相对引用，从而正确加载同目录的 CSS/JS/图片/字体。此前用 `srcdoc` 内联，`about:srcdoc` 没有自己的 URL、继承父页面的 base，所有相对引用都打到应用根目录而 404。**该方案必须同时给 sandbox 加 `allow-same-origin`**：否则 iframe 是不透明 origin，子资源请求算跨站，`SameSite=Lax` 的会话 Cookie 不下发——文档本身仍能加载（顶层导航算 same-site），但它的资源全部失败。**代价是预览的 HTML 以用户会话运行**（可调任意鉴权接口、读写父页面 DOM），而预览内容不可信（AI 生成或下载而来）。这是主动取舍，`web/src/components/__tests__/fileViewerSandbox.test.ts` 记录该决策及其成本（该测试原先断言相反的行为）。两个配套约束：①网页资源 MIME（`.html/.css/.js/.woff2` 等）**绝不进基础表**——基础表被未沙箱化的公开端点（`/api/share/{token}/local/`、`/download/`）复用，在那里返回 `text/html` 会让已登录访客同源执行被分享的 HTML（实测可读取鉴权接口并外传）。**分享页的 HTML 渲染因此走另一条路**：`{token}/doc/{dirKey}/{rel}` 按**路径**寻址（`dirKey` 是文档所在目录的 base64url），iframe 用 `src` 而非 `srcdoc`，浏览器就能从 URL 直接推导 base，`css/x.css` / `img/y.png` / `js/z.js` 全部正确解析；该端点是**唯一**返回 `text/html` 的公开端点，安全边界改由 `Content-Security-Policy: sandbox allow-scripts`（**不含** `allow-same-origin`）承担——文档处于不透明源，读不到读者 Cookie、不能以其身份调鉴权接口、也够不到父页面，与原先 iframe 的 `sandbox="allow-scripts"` 等价（浏览器实测父页面 `contentDocument === null`）。`dirKey` 只是提示，实际以分享范围校验为准（编码 `/` 或项目外目录一律 404），并仍走 `ValidatePath` 解符号链接。**`srcdoc` 不能用于分享页**：`about:srcdoc` 没有自己的 URL、继承分享页的 base，所有相对引用都打到 `/share/...` 而 404，带样式的页面会渲染成白底裸 HTML；②**项目外（绝对路径）HTML 回退到 `srcdoc`**，因为其 URL 形如 `/api/fs/raw/?target=/abs/x.html`，浏览器取 base 时会丢掉查询串，相对引用会解析成 `<项目根>/pic.png`——同名文件存在时静默加载错误文件，比 404 更危险。**URL 规则（含 srcdoc 回退）由 `web/src/utils/htmlPreview.ts` 的 `buildHtmlPreviewSrc` 单点实现**，全屏查看器与快捷预览窗格共用，避免两处漂移
- **快捷预览窗格对 HTML 与 Markdown 一视同仁地提供「渲染预览 / 源码」双视图**：无行号标注时默认进渲染预览（眼睛图标切源码）。HTML 的渲染态复用全屏查看器的沙箱 iframe 方案（见上条），**显示完整文件、不做行过滤**——iframe 整篇载入文档；源码态仍走与其它代码文件一致的行窗口懒加载与字节上限截断。Markdown 的渲染态走共享 markdown 管线。实现上：composable 的 `canRenderDocument`（= Markdown ∨ HTML）取代原先仅 Markdown 的判定，渲染分支按类型分派 `HtmlPreviewBody`（iframe）或 `MarkdownPreviewBody`。**只有「项目外（绝对路径）」的 HTML 整文件拉取**（该路径经 srcdoc 渲染，需要完整文档，行窗口会截断它）；项目内 HTML 由 iframe 按自身 URL 载入，源码态保持常规行窗口分片。**iframe 高度必须取「被预览文档自己量出来的高度」**：浮卡与移动端 BottomSheet 都是内容撑开的容器，`height: 100%` 在高度不确定的父级上会退回替换元素的默认 150px，整页文档因此只露出一小截（Chromium 实测：1123px 文档 → 卡片 207px）。故 `HtmlPreviewBody` 在 `load` 时读文档高度写成 iframe 的内联高度（`body.scrollHeight` 优先，`documentElement` 兜底——后者被视口高度托底，短文档会量成整帧高度），再由卡片的 `max-height` 封顶、文档在框内滚动。两个配套约束：①iframe 的 flex 简写必须是 `flex: 1 1 auto`，`flex: 1` 展开为 `1 1 0%`，零 basis 会忽略内联高度、重新退回 150px；②渲染态卡片要带 `is-page-content` 修饰类拿到与媒体相同的 88vh 高度上限（`.is-media` 不适合复用：它还带 220px 内容下限与灰底），Markdown 渲染态与 HTML 源码态仍用代码的 `min(65vh, 480px)` 紧凑上限
- **快捷预览的类型覆盖与全屏查看器一致（含漂移守卫）**：CSV/TSV 走共享 `TablePreviewBody`（整文件拉取后解析成表格，可切源码）、Office 文档（docx/xlsx/pptx/xls）直接从 `/api/fs/raw/` 交给 `OfficePreview`（不走 JSON 内容接口，否则二进制会被判成 `isBinary`）、Excalidraw/draw.io 整文件拉取后以只读模式挂载各自编辑器、OpenAPI 规范经后端 subtype 识别后整文件升级为 Swagger UI（行窗口是截断文档，解析不了；YAML 还需要整文件路径做的 JSON 转换）。分类收敛在 `web/src/utils/filePreviewKind.ts` 的 `filePreviewKind()`（扩展名 + 后端 subtype），`FileType` 的每个渲染标志在 `FILETYPE_FLAG_KINDS` 里有唯一对应 kind；`web/src/utils/__tests__/filePreviewKind.test.ts` 遍历 `FILE_TYPES` 校验「新增 `isX` 标志却没登记」「扩展名的标志与 kind 不一致」，`CodeLinkPreview.test.ts` 的 “quick-preview type coverage” 再逐 kind 挂载确认渲染出对应 body 而不是退回代码切片。表格/Office/图表/Swagger 这些「自己拥有盒子」的 body 需要确定高度，浮卡带 `is-fill-view`（`height: min(88vh, 560px)`）、触屏抽屉给同等下限，否则内部滚动容器没有可溢出高度、卡片只会裁掉尾部
- **Office 预览必须观察容器尺寸，不能只在挂载时量一次**：拖拽分隔条、切换 dock 面板都是纯布局变化，不触发 `window.resize`，只测一次的预览会保持挂载时的宽度（pptx 溢出裁切、xlsx 画布不变）。改用 `ResizeObserver` 观察预览容器，同时覆盖分隔条拖拽、dock 切换、真实窗口缩放，以及挂载时容器为 0 宽的隐藏态。**docx 与 pptx 的自适应方式不同**：pptx 是整体缩放（画布不变），而 docx 的每一页由库按 Word 纸张宽度（A4 约 21cm）排版，比手机屏还宽——窄屏下改成**按容器宽度重排**而非缩放或横向滚动，正文字号与页边距等比缩小，所以文字仍然清晰、可选中；容器够宽时回到文档自己的页面尺寸。库在渲染完成之后还会再刷一遍（字体、编号图片），会覆盖掉刚做的自适应，因此调宽之后要再校一次。改容器宽度、切换文件、隐藏后重新显示，都不能留下上一个宽度的排版
- **符号提取有文件大小限制**：超过 1MB 的文件跳过符号提取，避免大文件拖慢响应。Markdown 文件特殊处理，提取标题层级而非代码符号
- **CodeMirror 浏览/编辑双模式**：同一组件通过 `editable` prop 切换浏览与编辑模式。编辑模式使用特殊引用管理避免 Vue reactive proxy 破坏 CodeMirror 的 undo/redo；未保存时退出触发确认对话框。代码编辑是文件查看的自然延伸——用户看完代码后直接修改，无需切换工具
- **Markdown 标题锚定滚动同步**：在 Markdown 渲染预览与源码编辑之间切换时，通过最近 TOC 标题锚定滚动位置。标题对齐为主策略，百分比比率为降级方案——解决切换视图后丢失阅读位置的问题
- **Markdown 代码预览的单例与事件委托设计**：全屏范围内至多维持一个活动预览实例，避免多浮层重叠消耗 DOM 与内存。在 Markdown body 根节点使用事件代理监听 `mouseout`/`focusin`/`focusout`/`click`，零侵入 marked 渲染产物；仅针对经过验证的 `data-path-type="file"` 目标触发预览。4 象限智能锚定（`placeNearAnchor`）结合 CSS zoom 自适应边界计算，确保任何视口尺寸与缩放比例下弹窗不溢出
- **目录树下载使用 File System Access API**：选择本地目标目录后逐文件写入，无需后端打包，支持任意大小目录
- **文件夹上传使用 webkitGetAsEntry**：递归遍历拖放的目录项，提取所有文件（含相对路径）和空目录，回退到扁平模式
