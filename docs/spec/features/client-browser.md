# 内嵌浏览器（客户端页签 + AI 通过 MCP 驱动）

客户端左栏的「浏览器」页签：网页在客户端里渲染（桌面端是 Electron 的 `<webview>`，安卓端是原生盖上去的一块 WebView），AI 通过内置 MCP 的 `browser_*` 工具驱动它，用户能在页签里看着每一步。**浏览器只在客户端跑，服务端只做中转**——认领、转发、把结果交回去。完整设计见 [`docs/plans/2026-12-17-client-browser-design.md`](../../plans/2026-12-17-client-browser-design.md)。

## 流程图

### 一次工具调用的完整链路

```mermaid
sequenceDiagram
    participant AI as 专家
    participant MCP as clawbench --mcp-server
    participant S as 服务端（internal/plugin/browser）
    participant W as 渲染层（页签里的 <webview>）
    participant P as 浏览器页面

    AI->>MCP: browser_click {ref: "r7"}
    MCP->>S: POST /api/browser/exec（MCP 令牌）
    S->>S: 解析目标设备 → 排进那台的串行队列 → 推 WS 事件
    S->>W: browser_command {id, name, args}
    W->>P: executeJavaScript（注入的点击脚本）
    P-->>W: 结果
    W->>P: 再取一次快照
    W-->>S: POST /api/browser/result {id, ok, text}
    S-->>MCP: 200 {text}
    MCP-->>AI: 工具结果
```

结果走 HTTP 回、不走 WS 回：与危险动作确认（`internal/confirm`）、缺凭证申请（`internal/secretrequest`）同一个形状。命令走 WS 且**不缓冲**（`ws.Manager.SendToClientEphemeral`）——命令被重放等于再点一次。

### 哪台设备接这条命令

```mermaid
flowchart TD
    A[AI 调 browser_* 工具] --> B{显式 client_id?}
    B -->|是| T[目标 = 那台]
    B -->|否| C{这次会话选过?}
    C -->|是| T2[目标 = 选中的那台<br/>离线就报 409，不换台]
    C -->|否| D{在线客户端几台?}
    D -->|0| N[409 BrowserNoClient<br/>没有在线的客户端]
    D -->|1| T3[目标 = 那一台]
    D -->|多台| S[409 没选定设备<br/>文本里列出可用设备]
    T --> E{目标页签开着?}
    T2 --> E
    T3 --> E
    E -->|是| G[推 browser_command<br/>等结果或超时]
    E -->|否| L[只请这一台开页签<br/>browser_open_tab]
    L --> M{等它认领（最多 8 秒）}
    M -->|认领了| G
    M -->|没等到| X[409 它没开页签]
    G --> H{交回结果?}
    H -->|是| I[200 交还给模型]
    H -->|超时| J[409 BrowserTimeout<br/>文案写明「可能已经执行了」]
```

## 功能与设计要点

### 功能清单

- **左栏「浏览器」页签**（`order: 45`，在 git 历史与自动化任务之间）。两端界面各按自己那一套：**桌面端保持原来的桌面布局**（标签条在最上面、工具条跟着当前标签），**安卓端是顶部两行**（第一行 Tab 页签条、第二行工具条——以用户给的参考图为准，见下面那条）。
- **桌面端（`BrowserPanel.vue`）**：**标签条**恒显示、标签固定宽度放不下就横向滚、每个标签带网页图标与加载转圈，关闭按钮触屏上一直可见；「+」钉在标签条末尾（滚动区外，始终靠右）；**搜索标签页**的入口在「更多」菜单里（打开后工具条下方出现一条输入框，与页内查找同一条样式，标签条按标题或网址实时筛）。这一行同时就是**面板的页头行**（外层 `.browser-header` 在共享页头名单里，删掉这个类就丢掉 36dp 行高 / 底色 / 分隔线；最左是该页签的图标 `Globe`，然后才是可横向滚动的 `.browser-tabs` 标签条，图标在滚动区外不会被滚走。宽屏时这个图标由面板上方的页签栏 `PanelTitleBar` 显示，这里的副本被全局规则隐藏；窗口控制也不在这行上，在 `PanelTitleBar` 里）。第二行是**工具条**（后退 / 前进 / 刷新（加载中变「停止」）/ 地址栏（**收藏本页的星标嵌在地址框里**，有地址才出现，收藏了变实心强调色）/ AI 状态 / **更多**），地址栏输入时下方掉出**联想**（历史命中 + 一条「搜索」）。**「更多」菜单**从工具条那个 ⋮ 掉下来：新建标签页 / 历史记录 / 书签 / 最近打开的标签页 / 标签页切换器（卡片预览、搜索、关闭全部）/ 搜索标签页 / 复制当前页链接 / 页内查找 / 清除浏览数据。**菜单顶部没有一排圆形快捷按钮**（后退 / 前进 / 收藏 / 刷新）——那四颗工具条和地址栏里本来就有，双端一起删了。**历史记录 / 书签 / 最近打开的标签页共用一个列表弹窗**（全站共享的 `ModalDialog`：居中卡片，标题栏里「清空」，每行一个 ×）——**底部滑出的抽屉是移动端那一套**（安卓端 `BrowserActivity` 自己的），桌面端不要自绘贴底边的面板。**页内查找**（Ctrl+F，菜单里也有）在工具条下方展开一条查找栏（上一个 / 下一个 / 关闭）；网页右键菜单有复制 / 粘贴 / 全选 / 复制链接 / 复制图片；加载失败给一页带「重试」。AI 状态只在真的在操作时出现，平时不显示。**没有「暂停 AI」按钮**：要中止就在对话里停（AI 的命令是一条一条来的，停了就不会有下一条）。
- **安卓端（`BrowserActivity`）顶部两行布局**（界面以用户给的参考图为准，可交互 demo 是 `.clawbench/generated/browser-top-tabs-demo.html`）：**第一行是 Tab 页签条**（面板色底、**常显，不按屏宽隐藏**）：每个标签 = 站点图标 + 标题（放不下省略）+ 加载小圈，**只有选中的那张带关闭 ×**、底色换成页面色、上圆角（和下面工具条连成一片），放不下整条横向滚，末尾钉一个「+」新建标签；**第二行是工具条**（页面色底，与网页区同色）：首页 / 后退 / 前进 / 刷新 / 地址栏（胶囊里左边放大镜、中间只显示域名的网址、**右边一颗收藏星标**——未收藏空心、已收藏实心强调色，点它只切换收藏、不展开搜索页）/ AI 状态 / 标签数 / 更多；**「+」在页签条上、不在工具条上**。**底部一条 Footer**（只有一个「返回主应用」的胶囊按钮，随主题上色；没有它想回主界面只能按返回键一路退网页历史/回到最初的新标签页），没有其它底部工具条；**工具条现在有后退、前进、刷新**（后退 / 前进没有历史时置灰；**没有自绘的边缘滑动返回**——以前那套按屏宽 15% 起手、横向位移过 80dp 就 `goBack`，宽过系统手势一倍多，手指从边上起手顺着往下滚就会被判成返回；现在改由网页区向系统申请左右两缘各一条 24dp 窄带不再抢返回手势（`setSystemGestureExclusionRects`，安卓 10+，系统每侧只认 200dp 高度））。**地址栏平时只显示域名**（`shortHost`，不显示 `https://` 与长路径），点开是**整页的搜索页**：空输入时显示「当前页卡片」（站点首字 + 标题 + 域名 + 复制链接 / 编辑两个按钮）与常用站点（前 4 个），输入时变成联想列表（历史命中 + 一条「搜索」）；新标签页上地址栏（连里面那颗星标）整条收起（那一页自己中间有搜索框；「+」在页签条上一直在）。**加载中「更多」换成「停止」**（点一下就不等了），顶部有一条细进度线。**标签切换器**（点「标签数」那个方框数字，或「更多」菜单里的「标签页」那一项）：卡片网格（**列数跟着宽度走**：每张卡片至少 150dp 宽，手机 2 列、平板 / 横屏按宽度多排几列，最多 8 列；屏宽变了——横竖屏、分屏——会按新列数重画；不会永远两列把卡片拉大）、**带缩略图**（抓不到用站点图标或首字占位）、卡片下方是标题 + ×、顶部有**「搜索标签页」**输入框（按标题或网址筛）、网格最后一张是「打开新标签页」、顶栏右边有「关闭全部 / 完成」。**菜单是右上角弹出的卡片**：直接是分组菜单（新建标签 / 历史记录 / 书签 / 最近打开的标签页 / 标签页 / 页内查找 / 清除浏览数据），**顶部那排圆形快捷按钮已删**（后退 / 前进 / 星标 / 刷新与工具条、地址栏里的重复；收藏走地址栏里那颗星标）。菜单每一项的图标与文字同一个颜色（次级文字色已不再用于图标，「关闭」那行图标与文字都是红色）。**历史记录 / 书签 / 最近打开的标签页共用一个底部列表抽屉**（标题 + 「清空」+ 每行一个 ×）。**尺寸向主应用看齐、收紧后又回补一档**（先按 44/32/30 收过后用户觉得太紧凑，现回到原来的大小略小一点：工具条一行 50dp；上面的按钮 36dp、地址栏 34dp、标签数角标 26dp；菜单宽 244dp、每项 38dp；列表行、卡片、新标签页的间距与字号同步回补一档）——布局结构与控件位置一律不变，只改大小。**下拉刷新只在网页停在最顶上时才认**：SwipeRefreshLayout 默认拿它的直接子视图（网页容器那个 FrameLayout）去问「还能再往上滚吗」，FrameLayout 永远滚不动、答案恒是「不能」，于是网页滚到哪一段往下拉都刷新——现在经 `setOnChildScrollUpCallback` 自己回答（当前标签的 WebView 滚下去了就不许刷新）。**地址栏搜索页一导航就收起**：提交输入、点联想、点常用站点（最近浏览）都走 `navigateToAddress`，统一在那里收起搜索页（校验不过——空输入、没 host——不收，留给人接着改；以前点常用站点那条漏了，页面在下面打开了、搜索页还盖着）。**桌面模式那一项文案跟着模式走**：移动端时写「桌面模式」（点了切到桌面模式），桌面模式时写「移动端模式」（点了切回来），不再是写死的一项。**四个输入框都有一键清空**：地址栏搜索页、新标签页搜索、标签搜索、页内查找——输入框**外框**是那颗胶囊底（`*InputBox`，底色也刷在外框上，叉才在框「内部」），里面右侧嵌一颗 `ic_browser_clear_circle`（lucide `circle-x`），**有字才出现**，点一下清空、焦点留在框里（键盘不收）。**图标不再安卓端自己手绘**：`res/drawable/ic_browser_*`、`ic_copy`、`ic_select_all` 的图形数据全部抄自项目的 `lucide-vue-next`（与 Web 前端同一套图标，描边风格照 lucide 默认），名字写在每个文件的注释里；`BrowserActivityChromeMobileTest.browserChromeIconsComeFromLucide` 钉住这一条。
- **两套「网页」**：桌面端用 Electron 的 `<webview>` 元素（要主窗口打开 `webviewTag` 开关）；安卓端是 `BrowserActivity` 里的原生 WebView（前端这份面板不出现在安卓上；`useBrowserPanel` 只认同一组方法，`web/src/utils/androidBrowserBridge.ts` 把原生桥包成 `<webview>` 的形状给 AI 的转发视图用）。纯浏览器里页签消失（`available()` 判桌面壳或安卓壳）。
- **安卓端与桌面端的新标签页**（空白标签时盖在网页区上，不再是 `EmptyState`）：搜索框（回车按地址栏那套归一化走）+ **常用站点**（按访问次数排，同一 host 只算一个，最多 8 个）+ **「继续使用此标签页」卡片**（最近访问的那一页：站点首字 + 标题 + 域名，点一下打开；右上「查看更多」打开历史抽屉）。页面一打开就撤掉。桌面端与安卓端的空白标签都显示搜索框、常用站点和「继续使用此标签页」卡片；桌面端维持原有顶栏布局。
- **历史记录**（本机 `localStorage`，不往服务端存）：访问过的页，同一网址只留最近一次、最多 300 条；「更多」/菜单 →「历史记录」打开列表（桌面端是居中的列表弹窗，安卓端是底部抽屉），点一条打开、点 × 删一条、「清空」清全部。**书签**（桌面端是工具条上的星标，安卓端是**地址栏胶囊里那颗星标** + 菜单顶部那排 + 「书签」列表）：点星标收藏 / 取消收藏（收藏了星标变实心、强调色），同一网址只留一条、最多 200 条；「书签」列表里点一条打开、× 删、清空全删。**最近打开的标签页**：关掉的标签记一条（同网址只留最近一次、最多 20 条），列表里点一条 = 新开一个标签打开它并从列表里移走。**地址栏联想**（桌面端在地址栏下方，安卓端在搜索页里）：标题或网址里包含输入内容的历史（最多 5 条）+ 一条「搜索」，搜索那条永远排最后；输入为空时不给联想（点开地址栏就掉一串列表很吵）。**清除浏览数据**默认不动书签（与 Chrome 一致），会清「最近打开的标签页」。**列表行、常用站点、标签卡片都显示站点图标**：页面把自己的 favicon 交给浏览器（桌面端 `page-favicon-updated` → `tab.favicon`；安卓端 `onReceivedIcon` 压成 data URL），历史 / 书签 / 最近打开的标签页的每条记录各带一份 `favicon`（老数据没有这个字段也没关系：空着就退回首字母占位）；图标往往比页面晚到一点，收到之后补进已有的记录（`setHistoryFavicon` / `setBookmarkFavicon`，安卓同名方法）并重画已开着的列表；图标地址打不开（img `error`）同样退回首字母，不留碎图。
- **会话恢复**：标签清单存 `localStorage`（只存 http/https，最多 8 个，带「哪个是当前」），面板下次挂载时恢复——关掉客户端再打开还能接着看上次那些页。标签一变就存一次，卸载与 `pagehide` 时也存。安卓端同一套（`BrowserTabs` 存偏好）。
- **清除浏览数据**（菜单 → 全站那个确认框 `useDialog().confirm()`，危险样式；桌面端不自己画确认框）：清浏览器分区的 Cookie / 本地存储 / 缓存（主进程 `native:browser-clear-data`，渲染层拿不到 `session`）+ 本机历史与存下来的标签。**只清浏览器分区，不碰 `session.defaultSession`**（那里是 ClawBench 自己的登录 Cookie，清掉等于把用户踢回登录页）。老壳没有那个桥时只清本机历史，并把这件事如实写进提示。
- **标签快捷键**（桌面端，只在浏览器页签激活时接管）：Ctrl+T 新标签、Ctrl+W 关当前标签、Ctrl+Tab / Shift+Ctrl+Tab 切标签、Ctrl+F 查找、Esc 收浮层、Alt+← / Alt+→ 后退 / 前进。Ctrl+Shift+T / Ctrl+Shift+W 不接管（那是「恢复关闭的标签 / 关窗口」）。
- **地址栏容错**：输入先经 `normalizeAddressInput`（`web/src/utils/browserAddress.ts`）——带 `http(s)://` 原样用；本机/内网地址补 `http://`；看起来像域名补 `https://`；带空格或不像网址就按搜索词走 Bing。导航失败在页面上给一句话（`did-fail-load` → `browserErrorReason` → 文案），不是静默吞掉。
- **24 个 MCP 工具**：`browser_clients`（列出可跑浏览器的客户端：短编号 / 名字 / 平台 / 页签是否开着，以及哪台是本次会话选中的）与 `browser_use_client`（`client`：短编号或名字；把本次会话的目标定为那台）——这两个是多客户端之后新增的；另有 `browser_set_mode`（`mode`: client / server，切浏览器网络模式）；其余 21 个签名不变、行为变成「发给本次会话选中的那台」：`browser_navigate` / `browser_back` / `browser_snapshot` / `browser_screenshot` / `browser_click` / `browser_type` / `browser_press` / `browser_scroll`，加上 `browser_hover`（悬停展开的菜单）/ `browser_select`（下拉框按值或文字选）/ `browser_find`（按文字找元素，返回一个 ref）/ `browser_wait`（等文字出现、消失、元素出现，或等一段时间）/ `browser_dialog`（回答 alert / confirm / prompt 弹窗）/ `browser_tabs`（列出所有标签：编号、标题、网址、哪个是当前）/ `browser_tab`（按编号切标签，返回那一页的快照）/ `browser_new_tab`（新开标签，可带网址）/ `browser_close_tab`（按编号关标签，返回新当前标签的快照）/ `browser_evaluate`（在页面里跑一段脚本，返回它的值）/ `browser_cookies`（读浏览器页签当前站点的 Cookie——**按域名查、所有 path 都算**，**含 HttpOnly**（`document.cookie` 读不到的那些）；是浏览器分区自己的 Cookie，不是 ClawBench 的登录会话；按浏览器的口径算「这个站点的」：页面 host 等于 Cookie 域或是它的子域（`.example.com` 的会话 Cookie 在 `www.example.com` 上也读得到）；可按 domain 再收窄；非 http(s) 页面直接拒绝，输出封顶 4000 字；**不是只读工具**——交出的 HttpOnly 会话 Cookie 能顶替登录，与 `browser_evaluate` 同一口径，「只选只读」不放它出去）/ `browser_network_requests`（列出页面发出的网络请求：方法、状态码、网址；**从 CDP attach 那一刻起才记**，之前的不抓；最多留最近 200 条、列表封顶 8000 字）/ `browser_network_request`（按编号看一条请求的详情：请求头、响应头、响应体文本；URL 截到 300 字、单条 header 值截到 1000 字、响应体截到 4000 字、整份截到 12000 字，都带截断说明；响应体取不到时写明「已被浏览器回收」而不是干脆不写这一行）。后三个**只有桌面端能做**（安卓回一句「只有桌面客户端能做」）：HttpOnly Cookie 与接口的状态码 / 请求头 / 响应体都是 `browser_evaluate` 拿不到的，只有主进程（存储分区 / CDP 的 Network 域）能读。标签动作只认当前标签：AI 点了 `target="_blank"` 的链接之后页面在**新标签**里，`browser_click` 的返回会写明「新开了标签 N，当前已切过去」，AI 用 `browser_tabs` 看编号、`browser_tab` 切回去。动作类工具把最新页面快照一起带回来（省一个来回）。**`browser_wait` 不是多余的**：每个动作只等「页面停稳」，异步渲染的页面（点完等接口回来才出表格）停稳时旧页面还在，模型会对着一张旧快照反复重试。本机地址（回环地址）的端口映射见下文。
- **快照（桌面端）是无障碍树**（`ariaSnapshotInPage`，照 Playwright 的规则写的）：整页转成一棵带缩进的树，每行是一个角色 + 名字 + 状态，比如 `- button "提交" [ref=r3]`。四条与旧版的差别，就是换它的全部理由：
  1. **不再靠选择器白名单。** 旧快照只认 10 类元素（`a[href]` / `button` / `input` …），页面上 `div role="tab"` 这类自定义组件根本进不去——实测三个标签页在旧快照里一个都没有。现在遍历整棵 DOM，角色按无障碍规范推（显式 `role` 优先，否则按标签与 input type）。
  2. **带层级。** 旧快照是一串平铺清单，两个都叫「查看」的按钮长得一模一样；现在能看出「这个按钮在第 2 行、那一行是订单 A-1001」。
  3. **带状态。** `[selected]` / `[checked]` / `[expanded]` / `[disabled]` / `[level=2]`，外加 `/url:`（链接指向）与 `/placeholder:`（输入框提示）。旧快照只有 value / checked / disabled 三个。
  4. **不按屏幕过滤。** 旧快照把零尺寸的元素全跳过，屏幕外的按钮因此不在快照里、模型只能靠 `browser_scroll` 去找。现在按「读屏软件会不会忽略」判断（`display:none` / `visibility:hidden` / `aria-hidden`），整页一次遍历。**仍然有封顶**，而且是三份独立的预算：200 个可操作元素（`refBudget`）、800 行输出（`lineBudget`）、2000 字正文（`textBudget`）；另有 8000 次遍历的上限防整页几万个节点。任何一份用尽都在树尾写一行「快照已截断」。
  - **三份预算必须分开，且「交互元素不占行配额」。** 混成一份时，一个 200 行的表格（每行 `tr` + 3×`td` = 4 行 = 800）就把配额吃光，表格下面那个「翻到下一页」按钮连编号带名字一起消失（实测）；200 段的文章页同理。反过来，被丢掉（配额用尽）的元素也**不能**先把文本预算扣掉——先扣 120 字名字预算再发现整行不输出，5 个长 `aria-label` 按钮就能把后面整段正文的预算吃光。
  - **编号仍是 `r1`/`r2`**（不是 Playwright 的 `e1`）：动作脚本认的就是 `data-clawbench-ref` 里那个值，换了要连点击/输入一起改。只有模型能对它「做点什么」的元素才发编号（交互角色，或自己可聚焦）；标题与正文不发。**`cursor: pointer` 要同时满足三条才算数**：没有角色、祖先里没有可点区域、里面没有带角色的子元素。`cursor` 是继承属性，容器一设里面每个 `<p>`/`<h2>`/`<span>` 都会中招——实测列表页 50 行 `<div style=cursor:pointer><span>…</span></div>` 的每个 span 都拿编号，200 个编号被吃光、底部「加载更多」按钮点不到。
  - **`contenteditable` 当 textbox，但只认编辑器自己那一层**：富文本编辑器（评论框、CMS、Notion 类）没有 role 也没有标签可推，不补这一条整块编辑器会被当透明容器穿过去、模型输入不了。**后代不再算 textbox**——真浏览器里 `isContentEditable` 对每个后代都是 true，一个编辑器里 200 个 `<span>` 会变成 200 个 textbox 把编号吃光（实测）。属性只认 `""` / `"true"` / `"plaintext-only"`：`"inherit"` 与 `"yes"` 在浏览器里都不可编辑。
  - **可点 div 自己的名字要取**（`nameOf(el, 'generic')`）：`<div style="cursor:pointer" aria-label="点我打开详情">` 曾输出成没有名字的 generic——传 `'generic'` 是因为 `NAME_FROM_CONTENT` 里没有它，内容不会被当名字，只有 `aria-label`/`title` 会进来。
  - **深嵌套要有上限**：透明容器分支必须把 `depth` +1（原样传下去的话 `depth > MAX_DEPTH` 永远碰不到，1800 层 `<div>` 链会递归到栈溢出）；`nameFromContent` 的 `depth` 也要真的往下传（曾是死代码，2500 层嵌套 `<span>` 的按钮名字会抛 `RangeError`）。
  - **`<input type=submit value="提交">` 的名字取 value**：不读它，页面上每个提交按钮都是无名 button，模型分不清哪个是提交哪个是取消。
  - **可访问名**按规范算：`aria-labelledby` → `aria-label` → `<label for>` / 包裹的 `<label>` → `alt` → `title` → `placeholder` → 内容。**内容只在角色允许时才用**（照 Playwright 的 `allowsNameFromContent`）——不加这条，`<main>` 会把整棵子树的文字都塞进自己的名字里（实测过）。
  - **与 Playwright 有意不同的一处**：`aria-hidden="true"` 的整棵子树直接跳过。它的 ai 模式是 `ariaOrVisible`，会把「看得见但 aria-hidden」的元素也列出来（实测：装饰用的假按钮在树里），对模型那是点错的来源。
  - **重复的文字不列**：名字本来就是从这段文字推出来的，再列一遍纯属浪费上下文（照它的 `textContributesInfo`：去掉与名字重合的那段后不到 10% 才算信息）。连续的文字并成一句（`共 2 条订单。` 不是三行）。
  - 守卫：`browserScripts.test.ts` 的三组测试——`aria snapshot (desktop)`（基础形状：层级 / 状态 / 不按屏幕过滤 / 名字算法 / 文字去重 / 上限）、「aria snapshot — review 抓出来的坑」（第一轮：勾选状态、元素配额、id 含换行、contenteditable、submit 名字、超长 aria-label、预算重复扣、cursor 继承、隐藏文字泄漏、option 重复、深嵌套不重扫、截断提示、aria-labelledby、img alt、value、listbox）、「aria snapshot — 第三轮 review 的回归」（前两轮的修法互相打架：编辑器的后代不再是 textbox、可点行只给一个编号、201 字标题也要去重、被丢掉的节点不扣文本预算、可点 div 保留自己的 aria-label、200 行表格下面的按钮仍可达、文本预算用尽要提示截断、深嵌套链与深嵌套 span 不爆栈）。
- **快照（安卓端）仍是旧那套清单**：安卓的 WebView 拿不到无障碍树，页面里的脚本也读不到它（那是给读屏软件的，不给页面）。封顶 200 个元素 / 2000 字正文；元素带 `data-clawbench-ref` 标记，后续动作按它找元素，每次快照前清旧的。两边的 `[ref=rN]` 取值方式是同一份（同一个属性、同一套编号），所以动作脚本两边都能用。
- **服务端总开关 `browser.enabled`**：缺键默认开；关掉后页签消失、`/api/browser/*` 一律 409、工具调不动。
- **多客户端（多台设备同时开着浏览器页签）**：认领不再互相接管——每台设备认领就进名单（`Broker.claims`），谁也抢不走谁；「被接管」事件 `browser_owner_changed` 与那句提示已经整个删掉。认领时客户端顺带上报 `label`（桌面端主机名 / 安卓机型，桥的 `getDeviceName`，可选）与 `platform`；老壳不报时用 `client_id` 前 8 位兜底，两台撞名（同一台机器开两个窗口、两台同型号手机）在清单里自动补短编号。AI 用 `browser_clients` 看有哪些台、`browser_use_client` 选定本次会话的目标（认短编号、完整 id、名字）；多台在线且这次会话没选过时**不猜**，报 409 并列出设备，让模型先选或去问用户（多台设备由用户挑：模型自己写 `ask` 卡片，选项就是清单里的设备名——不做服务端植入的选设备卡）。选中的那台离线报 409 并列出此刻可用的设备，**绝不自动换台**（`ref` 编号全对不上，还可能点错东西）。选中的那台没开页签时只请它开。选中的状态只记在服务端内存里、按会话分开（MCP 的 `X-ClawBench-Session-ID`，没有会话头时退回全局最近一次选中），重启清空。`/api/browser/exec` 也认可选的 `client_id`（只影响这一条命令，不改会话选中）。`/api/browser/state` 返回 `{clients: [...]}`（`client_id` / 短编号 `id` / `name` / `platform` / `tab_open`），不再有 `owner`。`/api/browser/clients`（GET）与 `/api/browser/select`（POST）是给 AI 的两个入口，**只认 MCP 令牌**。设计见 [`docs/plans/2026-12-21-browser-multi-client-design.md`](../../plans/2026-12-21-browser-multi-client-design.md)。

- **`browser_evaluate`（在页面里跑模型给的脚本）**：参数 `function`（`() => {…}` 或 `(element) => {…}` 字符串）+ 可选 `ref`（传了就按快照编号找到元素、作为第一个参数交给函数）。**不附快照**（它是取值用的，再塞一张快照会把上下文撑爆——要看页面就自己调 `browser_snapshot`），结果封顶 8000 字（`EVALUATE_MAX_TEXT`）。脚本**原样拼成表达式**（`(${code})`）执行，不用 `eval`——带 CSP 禁 eval 的站点上 `eval` 会直接抛 `EvalError`。四条实测过的边界：**必须是一个表达式或函数**（语句块是 SyntaxError，桌面端报错会带上 `exception.description`，不是只有一句 `Uncaught`）；**只交 JSON 能表示的东西**（DOM 节点单独给标签 + 文字，不然模型拿到 `{}`；循环引用报「结果没法转成 JSON」）；**字符串不加引号**（`return document.title` 得到 `标题`）；**桌面端等 Promise，安卓端不等**——安卓的 `evaluateJavascript` 拿不到 Promise 的结果，脚本碰到 thenable 明确回一句「安卓端只支持同步脚本，先用 browser_wait 等」，不能静默返回 `{}` 骗模型；**函数要一个元素却没传 `ref`** 也提前说清（不然模型看到的是 `Cannot read properties of undefined`，与真正的原因无关）。**它是非只读工具**（能改页面、能用站点登录态发请求，「只留只读」不放它出去），**不走确认闸**：靠工具开关控制（设置里不勾就不暴露给模型），没有单开接口路径（`/api/browser/exec` 是所有动作共用的，按路径拦会把点个按钮也变成确认题）。Playwright 的另一个 `browser_run_code_unsafe`（在工具进程里跑任意代码）**不做**：我们这边没有 Playwright 那样的 `page` 对象，抄要另造一套等价 API，且等于把客户端进程（渲染层的 `ClawBenchNative` 桥 / 主进程的 Node）交给模型。

### 设计要点

- **点击/输入走 DOM 事件，不走 `sendInputEvent`**：后者要求 webContents 拿到焦点，AI 一操作就把用户正在打字的输入框焦点抢走。填输入框用**原生 value setter + input/change 事件**——React/Vue 的受控输入只认这个，直接改 `.value` 会被框架改回去。
- **命令串行按设备**：同一台设备同一时刻只有一条在飞，后来的排队（两个会话同时点同一个页面，结果谁也说不清是哪一步造成的）。**不同设备各走各的通道**，互不阻塞（多客户端之后从全局一条改成每台一条）。
- **没人开着页签时自动开**：AI 一调浏览器工具，只要**目标那台**设备连着 WS 而页签没开，服务端就请它把页签打开（`browser_open_tab`）并等它认领（最多 8 秒，`browser.ClaimWait`），然后再发命令。用户不必先去点那个页签。**只请目标那一台**——请多台会让用户所有设备的页签都弹出来。连一台设备都没有才报 `BrowserNoClient`。
- **认领的生命周期 = 那张页面的生命周期**（三条一起才成立，缺一条就退化成「AI 命令等满 60 秒超时」）：
  1. **socket 一断，服务端就清掉那台设备的认领**（`ws.OnClientDisconnected` → `broker.Release`，接线在 `cmd/server/main.go`）。这是主路：认领只是面板挂载时的一条 `POST /api/browser/claim`，而撤销由面板卸载时发——**页面刷新 / 关闭时 Vue 的卸载钩子根本不跑**（整个应用没有 `app.unmount()`），撤销一次都发不出去。服务端于是留着一条已经不存在的认领，跳过「请客户端开页签」，把命令推给空气直到超时（模型原话：`timed out waiting for the browser`）。
  2. **页面离开时另外发一条带 `keepalive` 的撤销**（面板的 `pagehide` 监听 → `useBrowserPanel.releaseBrowser`）：socket 还没断、页面先走的情况由它清。普通 fetch 会随文档销毁被浏览器取消，所以必须是 `keepalive`。
  3. **重连后补回认领**（面板监听 `clawbench-reconnect` → `claimBrowser`，**且只在本地 `claimed` 仍为 true 时**）：第 1 条让「网络抖一下」也会掉认领，不补回来 AI 会白切一次浏览器页签；无条件补会把一台根本没开页签的设备塞进可用名单，AI 选中它之后要白等一次「请开页签」。**安卓上没有面板**（内置浏览器不出现），这一条由 `installAndroidBrowserChannel` 装的那条通道补（同一条规矩、同一个事件）。
  3a. **安卓上认领的判据是原生浏览器页面还活着**（`isBrowserPageOpen()`，`MainActivity.WebAppInterface` 报 `currentBrowserPage() != null`）：`installAndroidBrowserChannel` 在装上、收到原生 `browser_page_state`（`BrowserActivity` 的 `onCreate` 推 true、`onDestroy` 推 false）、`clawbench-reconnect` 三个时机对齐一次——页开着就认领，页没了就释放。**早先是通道一装上就认领**：App 刚启动、浏览器页根本没开，这台手机却已在服务端名单里，AI 选中它之后每条命令都回 `notReady`，用户不把浏览器页呼到前台就操作不了。老壳没有这个桥时按「没开」处理（宁可等一次「请开页签」）。
  3b. **安卓上「打开浏览器页面」不算进后台**：浏览器是独立的一页（`BrowserActivity`），打开它会让主界面走 onPause、`visibilitychange` 变 hidden，但整个 App 还在前台。照「进后台就断 WebSocket」那条规则断连的代价很实在——服务端随即清掉认领（第 1 条），AI 的 `browser_*` 命令再没人接，等 8 秒后报 `BrowserNoClient`。所以前端断之前先问原生壳一句 `isAppInForeground()`（主界面在前台 / 浏览器页在眼前或正在被打开 / 主界面刚 `startActivity` 那一刻都算），回答「还在前台」就留着连接。
  3c. **请客户端开页签时不挑安卓后台通知连接**（`native-bg-*`）：那条原生 WS 只收会话 / 任务通知，不认识 `browser_open_tab` / `browser_command`——挑中它等于把请求发给空气，用户那边什么都不发生，服务端白等满 `ClaimWait`。`browserCapableClients` 过滤掉它（`internal/plugin/browser/broker.go`）。
  4. **命令在飞时页面没了，立刻收场**：`Release` 会把推给那台设备、还没等到结果的命令用 `ErrPageGone` 结束掉（措辞同样写「可能已经执行了」），模型不必等满 30/60 秒才拿到一句「超时」。
  守卫：`TestEventsHandler_CallsOnClientDisconnected`（`internal/ws/events_test.go`）、`TestMainWiring_ClientDisconnectReleasesBrowserClaim`（`cmd/server/main_wiring_guard_test.go`）、`TestExec_PageGoneWhileCommandInFlight`（`internal/plugin/browser/broker_test.go`）、`browserTabStrip.css.test.ts` 的「the browser claim follows the page that made it」。
- **命令到达时等网页视图就绪**：刚被叫起来的页签，命令可能比 `<webview>` 的 ref 回调来得早，前端先等它挂上（最多 2 秒）再跑，别把「还没准备好」当执行失败。
- **截图只编码一次**：客户端交回的 base64 先解码成原始字节再交给 MCP SDK（SDK 会对 `[]byte` 再编一次；编两次的结果网关解不出图，整轮对话 400）。交回的不是合法 base64 时只退回文字并说明图片没发出去，不让一次截图带死整轮。
- **CDP 按键前先让网页拿到焦点**（从宿主页面调 `webview.focus()`），否则用户在别的输入框打字时按键全被吞掉；视口外的元素先滚进视口再点，滚完还在视口外就报错不猜坐标。
- **认领还在但设备离线**：按「没有客户端」处理——与确认通道「人不在线就直接拒绝」同一条规则（选中的那台离线则报 `ErrTargetOffline`，不换台）。
- **超时文案必须写「可能已经执行了」**：一次点击超时多半是页面没停下来而不是没点出去；写成「超时，没执行」会让模型放心重试，同一处被点两遍。
- **失败一律 409 而不是 403**：403 会被模型读成「我没权限」于是不再尝试，用户也看不到该做的那一步（去开页签）。
- **安卓端的下载 / 上传 / 长按菜单（P0 补上的三样）**：网页里点下载链接交给系统 DownloadManager（`BrowserDownloads.enqueue`，带上网页 Cookie，文件名先看 `Content-Disposition` 再退回网址最后一段，**再清洗**——名字是对方站点给的，`../x` 会拼出 `ClawBench/../x`；与主界面那条下载共用同一份解析）——以前**没有装 `setDownloadListener`，点了什么都不发生**；网页里的 `<input type="file">` 由 `onShowFileChooser` 起系统选择器、`onActivityResult` 把结果交回——以前同样没有回调，点上传按钮没反应；长按链接 / 图片由 `onCreateContextMenu` 弹我们自己那几项（复制链接 / 在新标签打开 / 复制图片地址）——WebView 的长按在链接上本来不弹任何菜单；**`registerForContextMenu(wv)` 不能少**（`showContextMenu()` 只回调注册过的监听，少了它菜单永远不出现，而长按监听返回 true 还把默认的选文字吞了）。**加载中能停**：菜单里那一项在加载时写「停止」、点了 `stopLoading()`（以前只有刷新）。**标签上限 8 个**（与桌面端同一个数，超了给一句提示；满额时 `openTab` 返回 null——返回当前标签会让 AI 以为真开了新标签）。**桌面模式对所有标签生效并记进偏好**（以前只改当前那个、退出就没了）。**加载失败给一页带「重试」**（以前只有一句 Toast）。
- **安卓端的历史 / 新标签页 / 会话恢复 / 联想 / 书签 / 最近关闭**：与桌面端同一套数据形状——`BrowserHistory`（存偏好里一行一条，最多 300 条、同网址只留最近一次；常用站点按访问次数排、同 host 只算一个；联想最后一条永远是「搜索」）、`BrowserBookmarks`（星标收藏，同网址一条、最多 200 条）、最近关闭（`RECENT_CLOSED_MAX = 20`，关标签时记一条，复用 `BrowserTabs` 的行列格式）、标签清单存偏好下次恢复（`BrowserTabs`：每条自带 `active` 标记——**不能靠数组下标**，恢复时跳过某个不合法网址之后下标就对不上号；只留 http/https）。**地址栏是胶囊框 `urlBarBox`，里头的 `urlBar` 是 TextView 只显示域名（前面放大镜、后面收藏星标）**，点开是整页搜索页（`overlayInput` + 当前页卡片 + 常用站点 + 联想）；新标签页是搜索框 + 常用站点 + 「继续使用此标签页」。**地址栏输入先经 `BrowserAddress.normalize`**（与前端 `normalizeAddressInput` 同一套口径：不像网址的按搜索词走 Bing）。记录里带站点图标（`BrowserHistory` 的行格式多第 4 段、`BrowserBookmarks` / `BrowserTabs` 的 JSON 多 `favicon` 字段；`BrowserFavicon.clean` 只收 `data:image/` 开头且不超 8KB 的值，老数据照样读），标签切换器卡片、列表抽屉、常用站点、「继续使用此标签页」、搜索页的当前页卡片都用 `decodeFavicon` 解出来画图标（解不出 / 没有才画首字母）。
- **安卓端浏览器是独立的一页**（`BrowserActivity`，与 `MainActivity` 并列）：安卓的 WebView 里放不了第二个 WebView，早先是把网页当原生视图盖在主界面上——盖在最上层的后果是页面里任何浮层都盖不住它（逐个打补丁没完没了）。改成两个并列 Activity 后遮挡问题从根上消失。界面（**顶部页签条 + 工具条两行** / 底部返回主应用 Footer / 查找条 / 标签切换器 / 右上角菜单 / 列表抽屉 / 搜索页 / 日志面板）是原生控件画的，**按用户给的参考图**（第一行是 Tab 页签条、末尾钉「+」；第二行工具条是首页 / 后退 / 前进 / 刷新 / 地址栏（内嵌收藏星标）/ AI 状态 / 标签数 / 更多；地址栏只显示域名、点开是搜索页；标签切换器带缩略图 + 搜索标签页，入口是「标签数」方框或菜单「标签页」；菜单在右上角弹出（顶部那排圆形快捷按钮已删）；历史/书签/最近关闭共用一个列表抽屉）；颜色跟着 Web 的主题走（`ThemePalette`，切主题时主界面发广播通知这一页）。一个标签一个 WebView，全都摆在页面里那块网页容器中，切标签只是换显示哪一个。**AI 的 `browser_*` 命令**由主界面的桥接入口转发给当前开着的那一页（`BrowserActivity.current()`）；那一页没开着时回落到主界面自己盖的那块网页，所以前端点开页签不会空白。这一页跑在主进程（不是 `:browser`）——两个 WebView 同进程是允许的，这样命令链路不用跨进程绕。返回键先退网页历史，没有历史可退时回到主界面（这一页不销毁，回来还是原来那个标签）。**安卓上主界面里没有浏览器页签**：那个入口（`externalSurface()`）直接打开这一页，内置浏览器永不出现；从这一页返回时直接落回聊天界面（`light` 那次 resume）。AI 的 `browser_*` 命令因此走一条不经过前端面板的路——认领与监听由主界面装（`installAndroidBrowserChannel`），标签命令问原生页面（`browserTabs` / `browserTabSwitch` / `browserNewTab`），网页动作由一块转发到原生桥的替身视图执行。**结果回传走 `FrontendBridge` 那个登记处**（弱引用指向「正在收前端 JS 调用的那个 WebView」，`MainActivity.setupWebView` 登记、`destroyWebView` 只注销自己）——以前是读 `MainActivity.instance`，那个静态引用被任意实例的 `onDestroy` 一清就丢结果（日志 `dispatchBrowserResult: no main activity to deliver`），前端那个等结果的 Promise 永远不 resolve，AI 的命令只能等满 30 秒超时；`MainActivity.onDestroy` 现在只清自己那一个（`clearInstanceIfSelf`）并打一行日志。**被主界面盖住时不暂停网页**：暂停从 `onPause` 挪到 `onStop`，判据是 `!MainActivity.isForeground`（切页顺序是「浏览器页 onPause → 主界面 onResume → 浏览器页 onStop」，到 onStop 才判得准）——网页在系统眼里不可见时定时器降频、动画帧停摆，截图是 `view.draw(canvas)` 画的，可能画成空白；只有整个 App 退到后台（按 Home / 切到别的 App / 锁屏）才暂停。地址栏回车与网页里的 http/https 链接一律在**这一页**打开（以前只认本机地址，别的交给系统浏览器）。
- **`<webview>` 开关的连带风险**：开关一开，页面里任何脚本都能造 `<webview>`——托管应用页面与主界面同页执行，写几行代码就能拿到它。主进程拦不住（`will-attach-webview` 分不出是谁创建的）。兜底是**强制改写每个 webview 的 webPreferences**（关 node、开隔离与沙箱、剥 preload）+ **按分区装规则**（权限全拒、只允许 http/https、下载拦截），不是堵住。见 `desktop/src/main/browser.ts`。
- **`about:blank` 必须放行**：新标签的 `<webview>` 创建时 src 就是 `about:blank`。白名单只认 http/https 会把这次挂载直接拒掉（`will-attach-webview` 里 `preventDefault()`），容器没挂上之后 `loadURL` 一律抛错——「地址栏回车没反应」「新标签永远是空白」都是这个原因。`isAllowedBrowserSrc` 在 http/https 之外放行 `about:blank`（它是个本地空文档，不取网络也不读文件），其余 `about:` 仍然拒。
- **`target="_blank"` 开新标签而不是丢给系统浏览器**：主进程的 `setWindowOpenHandler` 一律 `deny` 弹窗，但把网址经 `clawbench-open-browser-tab`（带 `newTab: true`）转回渲染层，由面板新开一个标签。`<webview>` 必须带 `allowpopups`——不开时新窗口请求连主进程都到不了（实测 `setWindowOpenHandler` 根本不触发）。它不代表会弹窗：处理器永远 deny。
- **分区独立（`persist:clawbench-browser`）**：拿不到 ClawBench 自己的会话 cookie；规则装在分区上而不是某一个标签上，否则应用自己造的 webview 换个 partition 就绕过去了。
- **桌面桥只增可选成员**：早期只用 `<webview>` 渲染层接口，后来 CDP 执行层需要主进程介入，桌面桥加了 `browserAction` / `browserAttach` / `browserDetach` / `browserDialog` 四个**可选**成员——老壳没有它们时前端按 `undefined` 走回渲染层的注入脚本路径，所以不改协议号。
- **工具描述说清「这是给用户看页面的，不是用来验证你写的页面」**：`browser_navigate` 的描述开头点明用途，并指明要验证服务端上的页面应改用跑在服务端的无头浏览器 MCP（Playwright、agent-browser）；这条边界只写在 MCP 工具描述里（共享系统提示词里原先的 `## Browser Tools` 段已删除——对所有专家都说一遍是对没开浏览器工具的专家的噪音）。另外 `browser_navigate` 打开回环地址（`127.0.0.1` / `localhost` / `::1`）失败时，在原始报错后面补一句原因（`browserNavigateError`），免得模型只看到 `ERR_CONNECTION_REFUSED` 反复重试。
- **本机地址（回环地址）**：浏览器有两个**网络模式**（见下文「服务端模式」）。**客户端模式**下 `127.0.0.1` / `localhost` 指用户这台设备；**服务端模式**下指服务端（请求经 WS 隧道从服务端发出）。地址一律原样打开，**不做改写、不弹横幅**：桌面端原来那套「已有映射就改写到本机监听端口、没有就弹横幅问要不要建端口映射」的 `useBrowserLoopback` / 回环横幅已整块删除——要看服务端上的服务就切到服务端模式。安卓端没有服务端模式，那条回环横幅保留（`androidOnly`）。**聊天里点 localhost 链接**（`usePortForward`）自动建映射那条不受影响；**AI 的 `browser_navigate`** 导航到回环 / 内网地址且目标在客户端模式时会自动切到服务端模式（见下文）。**安卓端「等隧道」只看映射**：`BrowserActivity.loadOrWaitForTunnel` 的判据是「本机地址 + 这个端口在映射表里」（`BackgroundService.hasForwardedPort`），没映射的本机端口与普通地址一样直接加载；端口从本次要打开的网址里取（`loopbackPortOf`）。
- **双端特性清单（防分叉）**：`testdata/browser-parity.json` 是桌面端（`BrowserPanel.vue`）与安卓端（`BrowserActivity.java` + `activity_browser.xml`）浏览器特性的唯一清单，`web/src/components/browser/__tests__/browserParity.test.ts` 与 `android/app/src/test/java/com/clawbench/app/BrowserParityTest.java` 各钉一遍：`both` 里每项两端都必须有锚点（缺一端即红）；两端菜单项与菜单快捷操作必须全部登记（新加一个只在一端有的按钮而不补另一端就红）；`desktopOnly` / `androidOnly` 必须写明理由。**加浏览器功能：两端一起做，再登记进这份清单。**

### 二期（已实现）

- **端口映射接进来**：端口映射面板的「沙箱打开」不再开一个裸窗口，而是让浏览器页签打开那个地址（`clawbench-open-browser-tab` 深链 → 面板导航）。深链先「停放」网址（`useBrowserOpen`），所以页签还没挂载也能用；面板已挂载时靠 watch 接住。桌面端原来那个 `openSandboxWindow` 已删。
- **多标签**：每个标签一个 `<webview>`（`v-show` 保留，切标签不丢页面状态），共用同一个存储分区（标签之间共享登录态，就是一个普通浏览器的行为）。**桌面端标签条恒显示、贴在最上面**（跟普通浏览器一致），「+」钉在标签条末尾、「搜索标签页」在「更多」菜单里——早先标签条在只有一个标签时隐藏，关掉两个里的一个会让条整条消失，看起来像「两个都关了」；空白标签的标题用「新标签页」而不是跟加号提示语同词的「新建标签」（同词时点一次加号会看到两个一模一样的条目，像开重了）。带缩略图的标签切换器两端都有（桌面端从「更多」菜单打开，安卓端从「标签数」或菜单打开；都可搜索标签、关闭单个或全部标签，缩略图不可用时退回图标/首字母）。上限 8 个标签，关掉最后一个会留一个空白标签。
- **操作可见**：`browser_click` / `browser_type` 在动作前先在目标元素上闪一个高亮框（`highlightScript`，`position: fixed` 的空心框，1.2 秒后自己摘掉，**不改元素自身样式**——改 outline 会被站点样式覆盖，动画结束后还会残留）。
- **页面错误回传**：页面里装一个错误收集器（`error` + `unhandledrejection`，只留最近 10 条、每条 300 字），每次取快照时顺手读走并附在快照末尾（`page_errors:`）。没有它，页面报错时快照与上一张一模一样，模型只会反复重试同一个动作。收集器用 `window.__clawbenchErrors` 做幂等标记，只装一次。

### 四期（已实现）：桌面端执行层换成 CDP

桌面端把动作交给**主进程**执行（`desktop/src/main/browserDriver.ts`），渲染层只保留
两件事——取快照（在页面里读 DOM）与把结果交回服务端。安卓端仍在页面里跑注入
脚本，两条路按 `ClawBenchNative.browserAction` 在不在选。

换来的：点击是**真实输入事件**（`isTrusted` 为真，网页分得出真假）；**点击前检查
遮挡**（`elementFromPoint` 问出是谁挡着，挡住就拒绝并说出是谁）；**页面弹窗能收
能答**（`browser_dialog`）；**等待**有真的语义（`browser_wait`）；**下拉框**按值或
文字选（`browser_select`）；**按文字找元素**（`browser_find`）；**悬停**（`browser_hover`）。

四条实测得来的、不要按直觉改回去的：

1. **attach 时必须发 `Page.enable`**——不发就收不到任何 `Page.*` 事件（弹窗弹着
   我们也不知道，动作挂到 30 秒超时）。
2. **弹窗是模态的**：`mouseReleased` 要等到弹窗被回答才返回。所以动作必须和弹窗
   事件**赛跑**（`Promise.race`）：弹窗一出现就把动作提前结束，把「页面弹了 X」
   交回给模型。
3. **绝不替模型按确认**：`confirm("确定删除吗")` 自动答 accept 就是替用户做了决定。
   弹窗只由显式的 `browser_dialog` 回答。
4. **只连 `<webview>`**（`wc.getType() === 'webview'`）：渲染层传的是一个 webContents
   编号，不校验就等于让渲染层能用 CDP 驱动应用自己的页面。

桌面桥新增 `browserAction` / `browserAttach` / `browserDetach` / `browserDialog`
四个**可选**成员（老壳没有，前端按 undefined 走回老路），不改协议号。

### 服务端模式（已实现，2027-01-02）

浏览器页签仍然是客户端里的 `<webview>`（渲染、快照、点击、查找、多标签、历史书签全不动），变的只有网络出口：**客户端模式**请求从用户这台设备发出；**服务端模式**请求经现有设备 WS 通道上的 `browser_tunnel_*` 帧送到服务端，由服务端发出。设计见 [`docs/plans/2027-01-02-browser-server-mode-design.md`](../../plans/2027-01-02-browser-server-mode-design.md)。

- **服务端 `internal/browserproxy`**：一张进程内的隧道表。设备发 `browser_tunnel_open {tunnel_id, host, port}` → 服务端 `net.Dial` 目标 → `browser_tunnel_ready {ok}` → 双向 `browser_tunnel_data`（base64，带 256KB credit 流控）+ `browser_tunnel_credit` / `browser_tunnel_close`。**与 `deviceaccess` 的 `stream_*` 分开一组帧**：`stream_*` 的硬约束是设备不能指定目标，浏览器隧道正好相反（客户端指定 host:port、服务端去拨），不能复用或放松原有约束。**只认登录会话认证的原生客户端**（看认证方式 `viaLogin`，不看 `device.Kind`——后者是配对时自报的，可伪造）且 `browser.enabled` 开着。**全部放行**（含回环、内网），因为这是用户自己的出口。并发上限每设备 128 / 全局 1024；隧道记**连接键**（`owner`），设备断线调 `CloseOwner` 只关那一次连接建的隧道（重连时旧连接的清理不能关掉新连接的隧道）；`Close()` 在服务退出时调。**拒绝帧必须显式带 `ok:false`**（`Frame.OK` 没有 `omitempty`——吞掉它桌面端会把被拒的隧道当成功）。
- **桌面主进程 `browserProxy.ts`**：在 `127.0.0.1` 起一个本地 HTTP 代理（`CONNECT` 做 HTTPS 隧道；普通 HTTP 请求用 `Duplex` 隧道流 + Node 的 `http.request`，让它自己成帧、剥逐跳头），把连接转成隧道帧经设备 WS 发出去。**只设在浏览器分区那个 session 上**：`session.fromPartition('persist:clawbench-browser').setProxy({ mode: 'fixed_servers', proxyRules: 'http=127.0.0.1:<port>;https=127.0.0.1:<port>', proxyBypassRules: '<-loopback>,<ClawBench 服务器地址>' })`。两条绕过规则少一条都不行：**`<-loopback>`** 删掉 Chromium 内置的「回环地址一律直连」（不加这条 `127.0.0.1` 根本不走代理）；**ClawBench 服务器自身地址**必须加回绕过规则（否则应用连服务端的请求也进隧道，自己代理自己死循环）。切回客户端模式 `setProxy({ mode: 'direct' })`。主界面 `session.defaultSession` 完全不动。
- **前端**：浏览器页签「更多」菜单里一项「网络：客户端 / 服务端」切换（`data-action="menu-network-mode"`，只在桌面桥有 `browserNetworkMode` 时出现，安卓没有）。切换调桌面桥 `native:browser-network-mode` → 主进程设代理 → 记 `localStorage`（`clawbench_browser_network_mode`）→ 报 `/api/browser/mode` → 刷新当前页（代理切换后已建立的连接不会自动改道）。认领时把 `mode` 一起报给服务端。**面板挂载时 `restoreNetworkMode()` 按 localStorage 回放一次**（主进程每次启动都是客户端模式，不回放的话界面与清单说服务端模式、实际是直连）。
- **AI 侧**：`browser_clients` 的清单每台设备多一列「客户端模式 / 服务端模式」；新增工具 `browser_set_mode {mode}`；`browser_navigate` 导航到**回环 / 内网地址**（`browserproxy.IsServerSideAddress`：localhost、127/8、::1、私网段、链路本地、不带点的主机名；只看字面不做 DNS 解析）而目标在客户端模式时，服务端先下发 `set_mode server` 再导航，并在返回文本里说明「已自动切换到服务端模式，页面已刷新」。公网地址不动用户的模式。
- **安卓**：WebView 没有单页签代理接口（`ProxyController` 是全 App 生效的），第一版不做；`browser_set_mode` 回「服务端模式只有新版桌面客户端能做」。`testdata/browser-parity.json` 里 `network-mode` 记在 `desktopOnly`、`loopback-offer` 记在 `androidOnly`。
