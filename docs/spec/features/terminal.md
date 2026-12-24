# Web 终端

Web 终端让用户在浏览器中直接访问服务器命令行——不需要 SSH 客户端，在手机上也能执行 `git status`、`docker ps` 等操作。后端通过 PTY 创建真实 shell 会话，前端用 xterm.js 渲染终端界面，WebSocket 双向传输输入输出。支持多标签页、手势操作、虚拟修饰键和自定义键位配置，适配移动端的交互限制。还支持 TUI 应用（如 vim、htop、OpenCode），提供完整的终端仿真体验。

## 流程图

### 终端多标签生命周期

```mermaid
sequenceDiagram
    participant 前端
    participant ws.Manager
    participant terminal.Manager
    participant PTY

    前端->>ws.Manager: WS 连接 /api/terminal/ws (tab1)
    ws.Manager->>terminal.Manager: 创建 Session
    terminal.Manager->>PTY: 启动 shell (cmd + pty)
    PTY-->>terminal.Manager: 输出 -> RingBuffer

    前端->>ws.Manager: WS 连接 (tab2)
    ws.Manager->>terminal.Manager: 创建 Session
    terminal.Manager->>PTY: 启动 shell

    Note over 前端: 切换到 tab1
    Note over 前端: tab2 的 WS 保持存活

    Note over 前端: 关闭 tab2
    前端->>ws.Manager: WS close
    ws.Manager->>terminal.Manager: 关闭 Session
    terminal.Manager->>PTY: 关闭 shell
```

### 断线重连与输出抑制

```mermaid
sequenceDiagram
    participant 前端
    participant terminal.Manager
    participant PTY

    Note over 前端: 连接断开
    前端->>terminal.Manager: 重新连接 (带 sessionID)
    terminal.Manager-->>前端: 发送 RingBuffer 回放
    terminal.Manager->>terminal.Manager: suppressOutput = true
    前端->>terminal.Manager: fit() → HandleResize
    terminal.Manager->>PTY: SIGWINCH（触发重绘）
    Note over terminal.Manager: 50ms 后清除 suppressOutput
    terminal.Manager-->>前端: 正常输出（无重复提示符）
```

## 功能与设计要点

### 功能清单

- **多标签 PTY 会话**：支持同时打开多个终端标签页，每个标签页对应独立的 PTY 会话，最多 10 个并发会话。用户可以在不同标签页执行不同任务，切换时不丢失状态。终端命令以独立进程组启动（`Setsid:true`），避免 sudo 等命令阻塞在 `/dev/tty` 密码提示。非活跃标签页在后台产生新输出时显示未读圆点，用户无需逐个切换就能发现哪个终端有新输出
- **可配置空闲超时**：空闲超时可配置（默认 0 = 永不超时），超时后自动关闭 PTY 释放资源。用户可根据需要选择"一直开着"或"自动清理"
- **断线重连与回放**：终端输出存储在 RingBuffer（2000 行、4MB 上限），WebSocket 重连后自动回放断线期间的输出，用户不会丢失已执行命令的结果
- **切换项目 / 刷新页面都不杀会话**：PTY 活在服务端，本地只持有它的会话 id。切换项目会销毁整个前端组件树（App 按项目路径 `:key` 重建），刷新则连卸载钩子都不会跑，所以终端面板把每个标签的 `{sessionId, cwd, title}` **在每次变化时同步写进浏览器 localStorage**（`utils/terminalProjectTabs`，按项目路径分键），挂载时读回来按 id 重连——服务端回放离开期间积累的输出，正在跑的命令继续跑。四条边界：显式关标签（含「全部关闭」）仍然真的杀 PTY；记录里**空的标签列表是有效状态**（用户关光了所有标签，回来应看到空状态而不是自动新建一个）；**没有记录同样不建标签**——首次进入某个项目的终端只显示空状态，标签一律由用户点「新建会话」显式创建（打开面板绝不替用户起 shell）；记录**不能只在卸载时写**（刷新没有卸载），所以是同步 watcher 在标签/会话号/当前标签变化时写，且卸载时先停掉 watcher 再清空标签列表，否则会把"空"写回去；记录的 key 必须在 setup 时取——`switchProject` 先写 `store.setProject()` 再换树 key，卸载时读到的已经是「要切去的那个项目」。**切项目时左栏页签必须在换树 key 之前先落到目标项目的页签**：`leftTab` 是模块级状态、会跨 key 存活，晚一步（Phase 6 才 `applyProjectPanel`）会让新树先挂上「上一个项目」的面板——终端面板一旦挂上就会恢复标签并连接，等于在目标项目里凭空起了 shell。**为什么不放服务端**：服务端会把它交给所有登录同一台服务器的设备，而一个 PTY 同一时刻只接受一个客户端（新连接踢掉旧的），手机和电脑会互相踢；这份「这台设备开了哪几个标签」本来就属于设备本地，localStorage 也能跨刷新、跨应用重启

- **输出抑制**：重连后回放 buffer 期间自动抑制新输出，避免因 SIGWINCH 触发的重复提示符。50ms 后自动清除抑制，500ms 安全兜底防止永久抑制
- **TUI 应用支持**：设置 `TERM=xterm-256color` 和 `COLORTERM=truecolor` 环境变量，初始 PTY 尺寸 80x24，确保 vim、htop、OpenCode 等 TUI 应用正常渲染
- **布局变化自动重排**：容器尺寸变化（拖动分隔条改宽度、宽屏布局切换、窗口缩放）会触发 xterm `fit()` 并把新尺寸经 `HandleResize` 送给后端 → `SIGWINCH`，PTY 按新宽度重新换行。没有这条链路时，拖动分隔条后 xterm 的 `cols` 仍是旧值，PTY 会一直按旧宽度折行，长输出在视觉上错位
- **字号必须自己乘界面缩放**：xterm 把字形画进 canvas，读不到 CSS 变量，所以它是整套字号驱动缩放里唯一不会自动跟随的表面——界面放大后终端仍保持原物理字号。做法是**设置里存的永远是设计值**（100% 下的字号，设置滑块的「12」在任何倍率下都还是 12），交给 xterm 时才乘 `uiScale`。**手势步进的也必须是设计值**：传已缩放的值会把 scale 乘进存储设置（150% 下一次捏合 12→18→27），一步就失控。缩放变化经 `UI_SCALE_EVENT` 通知（rem 缩放不触发 `resize`），收到后对**所有**标签重新 `fit()`——字号变了 PTY 被告知的 cols/rows 已过期，且隐藏标签的 xterm 选项也要先正确，否则切过去才暴露。设置里改字号同理，只影响之后新开终端是不够的，必须对已打开的全部标签重排
- **手势交互**：三模式手势系统（浏览/手势/选择），支持双指捏合缩放字体、双指滑动 PgUp/PgDn、左右滑动切换终端。选择模式下拖拽选择文本，浮动复制栏显示字符数和复制按钮。浏览模式为默认态，手势操作不干扰终端交互
- **虚拟修饰键**：Ctrl/Alt/Shift 三态状态机（inactive → once → locked），发送对应转义序列。解决移动端缺少物理修饰键的问题
- **选择模式复制**：选择模式下通过触摸坐标映射到 xterm 单元格，拖拽选择文本后浮动复制栏提供一键复制和字符计数。移动端终端文本选取的体验瓶颈被解决
- **选中即复制**：默认开启（设置 → 终端可关）。拖选结束、双击选词、三击选行时自动把选区写入剪贴板，与主流终端语义一致；复制后保留高亮便于确认。开启后移动端的悬浮复制栏不再弹出（已自动复制，再弹一次是多余的第二道确认）
- **键盘避让**：`useTerminalKeyboard` 跟踪 Android 软键盘高度，键盘关闭时自动复位为 0；`useTerminalViewport` 检测 adjustResize 模式（`innerHeight` 缩小时 `fullScreenHeight - currentInnerHeight` 为正），此模式下浏览器自动调整 `position:fixed` 容器，无需额外 CSS 补偿。视口调整使用 `visualViewport` 高度，PC 端跳过键盘检测避免将窗口缩放误判为键盘弹出。焦点切换时通过 `shouldAutoRefocusTerminal` 判断是否重新聚焦 xterm，避免 Android WebView 键盘闪烁
- **键位与符号配置**：自定义虚拟键盘的按键和符号布局，配置持久化到数据库。用户可以添加常用的特殊符号，调整修饰键的排列
- **快捷指令**：预设常用命令一键发送（如 `git status`、`docker ps`），通过 `useCrudList` 管理 CRUD。与聊天快捷发送共享基础设施
- **命令历史**：自动记住执行过的命令，和快捷指令住在同一个抽屉的两个页签里（「收藏」是手挑的，「最近」是自动收集的）——分成两个抽屉会逼用户记住某条命令在哪一边。同一命令只留一行并累计 `use_count`（不是按时间排的流水账），按项目隔离、最近的排前面，上限 2000 条 / 90 天。点一行是**填到命令行但不执行**（历史命令引用的目录或分支可能已经不在了），按回车才提交；输入抽屉打开时顶部直接列最近 5 条。数据有两个来源，见下方设计要点
- **终端主题切换**：内置 15 套精选 xterm-theme 主题（Dracula、Gruvbox Dark、One Half Dark/Light、Monokai Soda、Solarized Dark 高对比版/Light、Tomorrow Night/Tomorrow、ayu、Cobalt2、JetBrains Darcula、SpaceGray、Material、Terminal Basic），支持 `auto` 模式跟随 App 深色/浅色主题自动切换（Catppuccin Mocha/Latte 为默认值）。主题选择持久化到 localStorage，懒加载 xterm-theme 模块避免首屏体积膨胀。选择入口有两个：终端工具栏的主题按钮（带各主题 bg/fg/accent 实时配色预览）和 Settings → 终端面板的"配色主题"下拉。**列表是人工精选的经典款，不是包里的全量**：包里 156 套全列出来挑不过来，且不少配色本身看不清——只收录通过 `isReadableTheme` 的（正文与背景 ≥ 4.5:1，且红/绿/黄/蓝/紫/青任一色与背景 ≥ 1.6:1，否则 `ls`、`git diff` 的彩色输出会消失）。同一判据也用于 `auto` 模式挑主题，否则「跟随应用」会把未收录的低对比度主题自动选回来。`terminalThemeContrast.test.ts` 对着真实 xterm-theme 数据校验每条都过门槛、且列表保持精简
- **终端输入抽屉**：移动端多行文本输入的 BottomSheet，支持从剪贴板粘贴填充、清空和发送。解决移动端虚拟键盘在 xterm 中输入长命令的体验问题
- **终端帮助抽屉**：`TerminalHelpDrawer` 展示手势操作、快捷键和符号输入的完整说明，按分类组织（手势、快捷键、修饰键、符号），触摸设备仅显示手势相关条目。帮助入口嵌入终端工具栏，一键查看无需记忆
- **拖拽文件上传到当前目录**：把系统文件管理器里的文件（含整个文件夹，保留嵌套结构与空目录）拖到终端面板上，即上传到 shell **当前所在目录**。复用文件管理器的上传逻辑与 UI（`useFileUpload` 的目录上传模式 + 共享的 `DropOverlay`/`UploadProgressBar` 组件），上传不会附加到聊天会话。同名文件走 `/api/upload/check` 预检后由用户选择覆盖或保留两者；**覆盖时保留目标文件的权限位**——`os.Create` 原地截断本身保住 rwx，但内核会在非特权写入时清掉 setuid/setgid，故上传前后显式 stat + chmod 还原（`existingFileMode`）。覆盖失败（内容没拷完）时不删除已存在的文件，只清理本次新建的半成品
- **打开当前目录**：工具栏按钮，点击后在文件管理器中打开 shell 的**实时** cwd——反向于文件管理器的「在终端打开此目录」。复用既有的 `open-directory-from-context` 事件（与代码链接预览同一管道），`source: 'terminal'` 让返回栈能回到终端。按钮门控严格判 `cwdProbeSupported === true`（该 ref 初值为 null，真值判断会让按钮在 macOS 上闪一下再消失）；cwd 为空（会话尚未连接）时提示而非派发——派发空串会让文件管理器误开项目根
- **SSH 标签（连任意机器）**：终端面板的「+」弹菜单（本地终端 / SSH 连接…）。服务端自己当 SSH 客户端
  （`internal/sshclient`，用 `golang.org/x/crypto/ssh`），填主机/端口/用户名 + 密码或私钥就能连；
  连上之后就是一个普通终端标签（`kind=ssh`），环形缓冲、断线回放、主题、手势、xterm 渲染全部复用。
  凭据不进 URL：先 `POST /api/terminal/ssh/connect`（body 带凭据）→ 返回 `sessionId` → 前端再连
  `/api/terminal/ws?session=<id>&kind=ssh`。**`kind=ssh` 且会话已不在时回 `ssh_session_ended` 并关闭，
  绝不回落成服务端本机 shell**（前端也不自动重连、不显示重连按钮）。SSH 标签的两处降级：没有本地 PTY，
  所以「打开当前目录」隐藏、拖放上传禁用（都靠本机 `/proc` 探测）；命令历史不记 SSH 的输入
  （判断不了远端前台是不是 shell）。**只有登录用户能建/连**，不提供任何 MCP 工具（AI 不能拨任意地址）。
- **服务器列表（一键连接所有已保存连接）**：终端页签栏「+」右侧有一个服务器按钮（`data-action="conn-list"`），
  弹出 `ConnectionListMenu`：上半是已保存的 SSH 连接（`/api/ssh-connections`），下半是已启用的串口映射
  （`/api/proxy/ports` 里 `protocol=serial` 且启用的条目，显示 `127.0.0.1:<localPort>` 与串口目标），
  点一条就 `POST /api/terminal/ssh/connect`（`{connection_id}`）或 `POST /api/terminal/serial/connect`
  （`{local_port}`）并开一个标签；底部是「新建 SSH 连接 / 打开串口 / 管理 SSH 连接…」。
  **「管理 SSH 连接…」从「+」菜单挪到了这里**（「+」菜单只剩本地终端 / SSH 连接… / 串口…）。
- **空状态有最近连接和快捷操作**：没有标签时除主按钮「创建本地会话」外，还显示「最近的连接」（本机 localStorage
  `clawbench-terminal-recent-connections`，按设备记 SSH + 串口的最近成功连接，最多 6 条，点一下重连；
  串口记录带 `mappingLocalPort` 才能重连）和四个快捷按钮（新建 SSH / 打开串口 / 管理 SSH 连接 / 本地终端）。
  空状态 header 右侧也带新建标签（`data-action="new-tab"`）与服务器列表（`data-action="conn-list"`）两个图标按钮，
  与标签栏上那两个入口一致（无终端能力的平台不显示）。连接对话框和连接管理抽屉挂在页签 `v-else` 之外，空状态才能打开它们。
- **串口标签**：选一条已启用的串口映射（服务端在 `127.0.0.1:<local_port>` 监听并直推桥接器的串口），
  `POST /api/terminal/serial/connect` 只收 `{local_port}`，返回 `sessionId` 后接
  `/api/terminal/ws?session=<id>&kind=serial`；映射停用/桥接器离线/串口被占用时通过错误码或错误行报回。
- **SSH 连接保存与主机指纹 TOFU**：设置 → 功能 →「SSH 连接」一页管理（新建 / 编辑 / 测试 / 删除 /
  从 `~/.ssh/config` 导入）；终端面板的 SSH 对话框顶部有「已保存的连接」列表，选一条直接连。
  保存的连接还可选一条**桥接器映射作为出口**（`via_mapping_local_port`）：服务端经该映射拨号，用来连服务端自己到不了的内网；出口离线或不可用直接报错，**不回落直连**。
  记录在 `ssh_connections` 表（**安装实例全局、无 `project_id`**），凭据加密存 `secretstore`
  （名字 `SSH_CONN_<ID>`），接口只写不回显，删连接一并删凭据。**主机指纹 TOFU**：首次连上记下指纹，
  之后不一致就拒绝并返回 `ssh_host_key_changed` + 两个指纹（上次记下的 / 这次看到的），
  用户确认（`accept_new_host_key` + `accept_host_key_fingerprint`，确认值必须等于服务端此刻呈现的）
  后才改记录（对话框与设置页的「测试连接」都会显示两个指纹；指纹不匹配时对话框锁住已保存连接的下拉）；**测试连接不记指纹**（测试不等于信任）。`~/.ssh/config` 导入只导 Host / HostName /
  Port / User / IdentityFile（跳过 `Host *` 通配块——但通配块里的 User / Port / IdentityFile
  会当全局默认套到命名主机上，块内自己的值优先；忽略 ProxyJump / ProxyCommand / 端口转发），
  用户勾选后才导入，同名跳过不覆盖；`CLAWBENCH_SSH_CONFIG` 可覆盖配置文件路径。
  `identity_file` 限定在服务端 `~/.ssh` 目录下（不能读任意路径）。
  **经桥接器出口**：保存的连接可选一条已启用的桥接器映射作出口（`via_mapping_local_port`，0 = 直连），
  连接时拨 `127.0.0.1:<该端口>`，而不是直接连目标地址；非桥接器或已停用的映射会被拒绝。

### 设计要点

- **单 WS 连接竞争**：每个 PTY 会话同一时刻只允许一个 WS 连接，新连接踢掉旧连接——PTY 不支持多路输入，多连接会导致输入混乱
- **RingBuffer 是有界环形缓冲**：固定容量，旧数据自动覆盖。这不是持久化方案，而是重连回放的临时缓冲——终端输出的历史价值随时间快速衰减
- **存入前必须拷贝，不能保留调用方的子切片**：PTY 读取循环在**循环外只分配一次** 4096 字节读缓冲并复用，`RingBuffer` 若直接把传入的子切片存进环形缓冲，下一次 `Read` 就会覆盖已缓存的行——回放数据变成新旧字节拼接，ANSI 转义序列还会被从中间劈开。切换 dock 标签会断开 WS、返回时重连（`TerminalPanelContent` 的 active watcher 走 `disconnectAll`），重连回放走的正是这条有损路径，因此表现为「有输出后切标签再回来格式错乱」；标签内切换不重连，不受影响。回归测试**必须模拟同一 buf 两次 Write**——单次 Write 的用例发现不了别名问题
- **虚拟修饰键三态设计**：inactive（未激活）→ once（单次生效，发送后回到 inactive）→ locked（持续生效直到再次点击）。once 模式适合偶发的 Ctrl+C，locked 模式适合连续的 Ctrl 组合操作
- **三模式手势设计**：浏览模式（默认）下终端交互不干扰，双指缩放和滑动切换标签正常工作；手势模式启用双指操作（缩放、PgUp/PgDn、滑动切换）；选择模式将触摸坐标映射到 xterm 单元格进行文本选取。模式通过工具栏按钮循环切换，解决移动端终端文本选取与手势操作的冲突
- **选中即复制要收敛手势、并留好降级出口**：触摸选区模式每次 `touchmove` 都调 `term.select()`，而程序化 `select()` 同样触发 `onSelectionChange`——直接复制会在一次拖拽中写几十次剪贴板，故加 150ms 沉降延迟把整段手势收敛为一次复制。空选区永不复制（清空选区不得把剪贴板写成空串），指纹归一化（去 CR / 首尾空白）避免右键重锚同一段文本时重复复制。开启后移动端隐藏悬浮复制栏，但**延迟写入落在手势之外，WebView 可能因缺少用户激活而拒绝写剪贴板**，此时必须把复制栏放回来，否则移动端将完全失去复制入口
- **输出抑制解决重连重复提示**：重连后发送 replay buffer + resize 会触发 shell 重绘提示符，导致用户看到重复的提示符行。抑制机制在 resize 后 50ms 内丢弃输出，既避免了重复又不丢失后续正常输出
- **标签页数受后端限制**：最大标签数由服务端 `terminal.max_sessions` 配置控制，前端据此禁用"新建标签"按钮——终端标签页的 PTY 是服务端资源，不能无限制创建
- **尺寸重排挂在容器观察者上，而非只挂键盘**：键盘避让与布局重排都会改变可用尺寸，但触发源不同。观察者回调必须同时覆盖"高度变（键盘）"与"宽度变（分隔条/布局）"两种情形，且观察目标要在 xterm 挂载后才存在——观察者先于挂载创建、或回调只处理高度，都会让重排静默失效（无报错，只是 PTY 一直按旧宽度折行）
- **cwd 是实时探测的，不是启动目录**：`Session.cwd` 只在 `NewSession` 时写入一次，若直接返回它就永远停在启动目录，`cd` 之后拖入会把文件传到错误位置。`Session.Cwd()` 改为读取 PTY **前台进程组** leader 的 `/proc/<pid>/cwd`（`TIOCGPGRP` + `readlink`），因此能跟随 `cd`，包括在嵌套子 shell（`bash`、`sudo -i`）里的 `cd`——读 PTY 的直接子进程做不到这一点。探测失败（含 macOS 无 `/proc`）时回退启动目录。探测在锁外做：`Cwd()` 内部先取 `ptmx` 快照再 ioctl，调用方不得在持有 `s.mu` 时调用它（会死锁）
- **拖入上传的 cwd 必须在 dragover 阶段预取**：`expandDataTransfer` 只在**同步段**快照 `dataTransfer.items[].webkitGetAsEntry()`，一旦 drop 处理器 `await` 过（例如先取 cwd），DataTransfer 已被浏览器清空，上传会拿到空文件列表。所以 `useTerminalFileDrop` 在 dragover 时就去查 `/api/terminal/status?session=<id>`（带 in-flight 去重，dragover 每 50–350ms 触发一次），drop 时同步调用上传。缓存按 drag 重置，保证两次拖入之间的 `cd` 能被捕捉
- **cwd 探测能力由服务端声明**：`/api/terminal/status` 返回 `cwd_probe_supported`（仅 Linux/Android 为 true）。前端**不能**用 `navigator.userAgent` 推断——浏览器可能在 macOS 而服务端在 Linux（SSH 隧道），反之亦然。该值为 false 时前端完全不挂 drop 监听：没有正确的目标目录，拦截拖放只会把文件传到错的地方
- **终端与文件管理器互斥，故只支持 OS 文件拖入**：两者都是左侧 dock 标签页（单一 `leftPanelActive` 驱动 `v-show`），无法同屏，所以不存在"从应用内文件管理器拖到终端"的路径。终端只接受浏览器外的文件拖入
- **命令历史的两个来源，各管一段**：① **读 shell 自己的 history 文件**（`~/.bash_history`、`~/.zsh_history`、fish 的，只读不写）——准确、跨会话、包含在别处跑的命令，负责「昨天那条还在吗」；② **前端从按键流重建当前行**，提交时发一条 `command` 消息——负责「刚才那条」，因为 bash 默认退出才写盘，实时性靠文件拿不到。**写历史只能走 ①**：前端重建的行会被 vim 的 `:wq`、ssh 里敲的东西污染，脏数据比缺一条更烦
- **`command` 消息必须早于换行发出**：服务端收到它时会检查 PTY 前台进程组是不是 shell（`TIOCGPGRP` + `/proc/<pid>/comm`），以此拒绝程序内部的输入；一旦换行先到、shell 开始执行，前台就不是 shell 了。这台机器上唯一准确的判据，macOS 没有 `/proc`，那边只靠命令形态启发式（首词能在 PATH 解析、不以 `:`/`/`/`?` 开头）
- **前端重建行宁可丢也不要记错**：方向键、Home/End、Tab 补全都让「前端以为的行」和「shell 实际的行」分叉，遇到就整行作废（不是猜测性地修补）。前导空格同样不记录，尊重 `HISTCONTROL=ignorespace` 的约定
- **命令提示只在输入抽屉里做，不浮在终端上**：xterm 是 canvas，字符旁边插不进东西，只能浮一条会挡住输出的层；而且桌面端 shell 自己的上箭头和 Ctrl-R 更快，Tab 又被 shell 占着（我们提示了也接不了）。所以实时匹配只在输入抽屉里做——手机打字才是真实痛点，那里也有位置。列表随输入收窄：空着时是最近 5 条，打 `git` 就只留 git 的历史命令；前缀匹配排在子串匹配前面。纯前端计算，不发请求
- **危险命令拦在回车那一刻，不是打字的时候**：`detectDangerousCommand` 只在提交时判断（此时拿到的是 shell 真正要执行的那一行，含 `sudo`、管道的全貌），命中就**不把换行发给 PTY**——命令行原样留在 shell 的输入行上，弹出确认卡让用户看清整条命令再决定。取消什么都不用恢复（行本来就没发出去），确认后按来源分别补发：直接敲的补一个换行（tracker 必须清掉，否则下一次回车会再跑一遍），输入抽屉来的补整条命令加换行。**规则刻意窄**：只拦 `rm -rf` 指向根/家/通配符、`dd`/重定向写裸设备、`mkfs`、fork bomb、`git push --force`（`--force-with-lease` 不算）、关机重启、`DROP DATABASE/TABLE`。`git reset --hard`、`rm -rf build/` 这类日常命令**故意不拦**——误报一次，用户就学会不看弹窗了
- **含凭据的命令一律不落库**：按**变量名**匹配（`*_KEY=`、`*TOKEN=`、`*PASSWORD=`、`--password`），不靠值——`export OPENAI_KEY=sk-...` 和 `GH_TOKEN=ghp_...` 没有任何共同字面量。历史面板会被人看到、会被截图，而这类命令没有复用价值。`-p` 形式刻意不匹配（`mkdir -p`、`ssh -p 22` 远比 `mysql -p<密码>` 常见）
