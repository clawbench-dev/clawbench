# 未推送提交的 review 计划

- 日期：2026-12-27
- 基线：`origin/main` = `daca39b83` → `main` = `690e6c92e`
- 范围：194 个未推送提交，785 个文件，+56862 / -14158 行（2026-12-22 ~ 2026-12-27）
- 方式：每轮在独立 worktree 里只读审，跑该轮相关包的测试（`go test ./internal/<pkg>/ -run ...`、`npx vitest run <file>`），不碰主工作区、不跑全量、不做任何远端写操作。一轮一份中文分级报告（问题按 严重 / 中等 / 轻微 分级，带 `文件:行号`，逐条列实际跑过的测试与未跑到的部分）。

## 不在范围内

- `ai/docs/doc-sync` 分支 4 个纯文档提交（其余 190 个已在 main 里）
- `backup/orphan-chain-20261224` 分支 3 个已被 main 吸收的旧提交
- 工作区未提交改动（10 文件 +218 行 + 3 个新测试文件），主题是「会话模型 / 思考深度解析值统一」，单独挂到 R1 一起看

## 轮次总览

R1 是「跨轮前置」，从各功能轮里挑出 10 个碰到全局影响面的提交先看一遍；它们仍会留在各自的功能轮里，从功能视角再审一次（所以 R1 的 10 个与 R2~R11 有重叠，R2~R11 合计正好 194 个）。

| 轮次 | 范围 | 提交数 | 重点看什么 |
|---|---|---|---|
| R1 | 基础面（跨轮前置） | 10（子集） | `dbschema` / `schema_init.go` 迁移、`cfgmerge` 配置快照、`grouprouting` ↔ `groupRouting.ts` 镜像对、`openapi.yaml`、工作区未提交改动 |
| R2 | 工作流引擎与运行态 | 32 | `internal/plugin/workflow/service.go`：节点一次执行一条会话、交互式/无人值守、`cb-schedule` 调度、交接卡、轮次收尾、并发竞态、取消钩子锁序 |
| R3 | 运行概览页 / 时间轴 / 只读快照页 | 15 | 时间轴排序与自动跟随、快照页状态只取打开的那条运行、用户输入卡片、底部命令栏 |
| R4 | 节点视图（当单聊用、分叉） | 12 | 节点会话历史分页、分叉复制记录、返回栈、只读权限 |
| R5 | 画布编辑器 | 36 | 撤销/重做、连线校验、回边、变量清单、脚本/提示词编辑 |
| R6 | 命名 / 会话列表 / 标题 | 15 | 自动改名触发点、标题同步、会话列表节点子行、WebSocket 广播 |
| R7 | 端口映射 / 桥接器（功能与语义） | 9 | protocol 收窄、服务端探测、forward/reverse 语义、删除连带清理、改名、扫描 |
| R8 | 端口映射 / 桥接器（界面与下载页） | 21 | 四个页签、卡片布局、下载页模板、发布包带桥接器 |
| R9 | AI 后端 / 内置专家 / 确认卡 | 12 | 参数 schema 校验、无人值守直接拒绝、流式参数、acp 后台任务、上下文压缩 |
| R10 | 待办模块 | 8 | 全新插件：表结构、MCP 工具、到期提醒、拖拽引用 |
| R11 | 桌面端 + 杂项（chat/设置/文件/安装/文档） | 34 | 截图浮层、新客户端初始化、会话定稿取数据库、文件树、PowerShell 安装 |

---

## R1 基础面（跨轮前置，先看）

这 10 个提交改到了全局影响面，先确认没踩红线，再看各功能轮。

- `d2f7b0ce9` feat(connections): 桥接器改名 + 各端上报主机名/设备名作为默认名
- `c25907e63` refactor(engine): 调度信号改用 cb-schedule 围栏 JSON 块
- `698db2d37` feat(workflow): 节点一次执行一条会话 + 交互式/无人值守两模式
- `d7868ef31` feat(workflow): 第一次带输入的运行自动按输入给流程改名
- `ec8a3a75a` fix(workflow): 撤掉「自动改流程名」，改成运行会话按用户输入自动起名
- `02ba8c4d0` chore(workflow): 删掉退役列里的 name_source 兼容条目
- `6750bdb8a` feat(todo): 待办模块（独立插件 + MCP 工具 + 到期提醒 + 拖拽引用）
- `5364e18cb` feat(workflow): 交接卡提交时运行已跑完就从该节点重跑
- `8e8aff57c` Merge main into feat/todo-module
- `70214fa3a` refactor(todo): 删掉待办里的来源会话字段（表列、接口字段、面板入口）

检查项：
- 迁移是否可重复执行、老数据是否会被清坏（项目测试阶段可清旧数据，但迁移本身不能崩）
- `cfgmerge` / `config_keys.txt` 快照与 `ConfigVersion` 是否同步
- 镜像对两侧是否都改、`parity_corpus.json` 测试是否通过
- `openapi.yaml` 字段是否从 handler 抄的、`openapi_drift_test.go` 是否通过
- 工作区未提交改动（10 文件 +218 行 + 3 个新测试）：`fillResolvedTurnSelection` 只填空不写回、`userPicked` 不能被 agent 默认值污染

---

## R2 工作流引擎与运行态（32）

- `6139742b4` fix(workflow): 确认类弹窗改用全站统一的简洁确认卡
- `d2013de35` fix(mcpserver): 网关错误文本带上 details 逐条问题；新增出厂技能 workflow-authoring
- `994e86827` feat(workflow): 运行中节点动效、已执行节点状态外观，去掉无信息量的进度条
- `04863eba2` fix(workflow): 列表页头图标包进圆形底色 span，不再把 26dp 圆圈套在 svg 上
- `dd0f10db7` fix(workflow): 运行会话只读——隐藏会破坏运行的会话级入口，服务端同步拒绝
- `47e11e9cb` refactor(workflow): 运行会话整块隐藏 composer 动作区，只留输入框
- `9649fac02` fix(workflow): 运行底栏移到输入框下面（拆出 WorkflowRunFooter）
- `c25907e63` refactor(engine): 调度信号改用 cb-schedule 围栏 JSON 块
- `c18987e16` fix(engine): 补齐调度块改造遗漏的四处改动
- `afab74b50` ui(chat): 无人值守标签图标改为机器人图标
- `698db2d37` feat(workflow): 节点一次执行一条会话 + 交互式/无人值守两模式
- `1375dc92a` fix(service): 删除/硬删会话先放写锁再调工作流取消钩子，避免自锁死
- `7a7daf63e` feat(workflow): 提问改为交互模式固定行为（删节点级 allowQuestion），无人值守追加「不要提问」
- `003b1e655` feat(workflow): 去掉节点「允许提问」开关，点「运行」先弹输入弹窗
- `1f032b485` fix(chat): 工作流会话发送前先清空输入框，与单聊共用一套
- `395065d61` fix(workflow): 打回/继续/取消时按各自轮次收尾节点记录，不再留下幽灵等待行
- `5f2305a3a` fix(workflow): 走通的边重新激活已跳过的目标节点
- `3c7c0b82d` feat(workflow): 恢复节点级「允许提问」开关，定时执行按无人值守跑
- `4f987a66e` refactor(workflow): 删掉「重跑这一步」（节点重跑按钮与接口）
- `1053c5940` docs(workflow): 补 nodeAsked 的注释（「允许提问」关着时不算等待）
- `ff5b08279` feat(workflow): 节点间交接改由 AI 写的交接卡（handoff）完成
- `80994f903` feat(workflow): 初始输入改在运行会话里填；交接卡说明说死「下一步只看卡里内容」
- `a761361d9` fix(workflow): 只读能力抽屉底部只留「关闭」，不再是像保存的橙色主按钮
- `4de62f0d0` fix(ui): 统一 context-menu 视口夹取，修复工作流卡片菜单溢出屏幕
- `ec8a3a75a` fix(workflow): 撤掉「自动改流程名」，改成运行会话按用户输入自动起名
- `02ba8c4d0` chore(workflow): 删掉退役列里的 name_source 兼容条目
- `c1c74eec3` feat(workflow): 交接卡下一步标签带跳转图标并显示步骤名
- `4ef5802e9` feat(workflow): 交接卡下一步改叫「下一步」并挪到底部条，做成文字链接
- `5364e18cb` feat(workflow): 交接卡提交时运行已跑完就从该节点重跑
- `5be1dc6de` 底部无人值守标签：关着显示「交互式」，开着显示「无人值守中」
- `8a59ee2cc` fix(workflow): 提交交接卡后下游没跑——补上就绪判定
- `f55dd1d45` fix(workflow): 审查修复——StartRun 状态闸门、并行流式序号竞态、回归用例加固

重点：运行态只有一份归属；并发竞态（并行流式序号、StartRun 闸门）；锁序（会话删除放写锁再调取消钩子）；幽灵等待行；交接卡就绪判定。

---

## R3 运行概览页 / 时间轴 / 只读快照页（15）

- `2024cb36f` fix(workflow): 运行节点卡片正文占满宽度、卡片留白与行内按钮加大；窄屏标题栏补会话列表入口
- `1a35b55ee` feat(workflow): 运行底部栏加会话列表胶囊，继续/停止改用任务页同款 .fbtn 胶囊
- `81893ee12` feat(workflow): 运行缩略流程图只留图标+节点名，按层级紧凑排版
- `3853e6f7a` fix(workflow): 运行状态只留顶部一处，节点产出改 Markdown 可折叠
- `e7a403432` fix(workflow): 执行概要详情不再列出没跑到的节点
- `a4062e5d4` feat(workflow): 删掉运行详情的小地图，改为工作流页签的只读快照页与历史快照列表
- `caaac31f5` feat(workflow): 运行总览改成一条按真实执行顺序的节点时间轴
- `e9483dce4` feat(workflow): 「等你回答」的节点与卡片呼吸闪烁，只读快照页按打开的那条运行显示节点状态
- `d295ef9df` feat(workflow): 运行概览时间轴随执行自动跟随到底部
- `7f8ef9608` feat(workflow): 快照页里可查看节点的 MCP/技能/知识库配置（只读抽屉）
- `8c1f4a009` feat(workflow): 运行总览加「用户输入」卡片；入口节点限制为恰好一个
- `33b1363d0` feat(workflow): 运行概览卡片右上角「进入会话」改成纯图标按钮
- `0a6e784e1` feat(workflow): 运行概览按类别编排控件（状态条 / 时间轴工具行 / 底部命令栏 / 输入卡片）
- `482c87a06` feat(workflow): 概览页会话列表入口移到底部命令栏最左侧，与聊天输入栏共用同一胶囊组件
- `2a4028fe4` fix(chat): 会话列表胶囊支持强制保留文字标签，工作流运行概览底栏用桌面端样式

重点：环路重复列节点时时间轴排序；快照页状态不合并同一快照的其他运行；入口节点唯一校验（保存 400）。

---

## R4 节点视图（当单聊用、分叉）（12）

- `4091b7d18` fix(workflow): 一个节点在一次运行里只建一条节点会话
- `2a8931847` fix(workflow): 节点会话与画布下钻页注册返回处理，内滑/安卓返回可逐层退回
- `c7f16dd4f` fix(workflow): 提问卡片答案回到消息所属节点会话，运行停在提问时输入框才当回答
- `7f4d7e608` fix(workflow): 节点视图按节点会话自己拉历史分页，路由值随确认点落账本
- `6551c2694` feat(workflow): 节点视图当普通单聊用——工具栏、模型/模式、附件、定时、停止都指向节点会话
- `cc71eaf9c` feat(workflow): 节点视图去掉「第几次执行」下拉，点进哪次就只看哪次
- `3d2a9f428` fix(workflow): 流程改名时运行会话与节点会话标题一起换新名
- `3661a777a` feat(workflow): 节点视图放开分叉，基于某个节点分出一条普通单聊接着干
- `4f0862aed` docs(chat): 节点视图分叉选择器默认智能体的注释
- `7acec3c0c` feat(workflow): 节点视图放开分叉——复制节点会话记录 + 首轮背景与「别再写交接卡」提示
- `1c6ce7169` feat(workflow): 节点会话阶段头——横向阶段条替换一行小字，模式 chip 抽出共用
- `690e6c92e` fix(workflow): 阶段条连线改模板渲染 path，scoped 样式才能命中

重点：分叉复制会话记录是否污染原会话；返回栈与导航；历史分页归属；只读/可写边界。

---

## R5 画布编辑器（36）

- `440d080a7` fix(workflow): 去掉画布右下角重复的适应画布按钮
- `211c40eb4` feat(workflow): 画布属性面板可拖拽并默认收起，头部统一为 ActionBar，节点创建改为悬浮加号
- `1ea7bd5cd` feat(workflow): 画布右下角控件条里加小地图开关
- `0e0c33f8c` fix(workflow): 画布头部工具栏去掉外框只留竖线分隔，加号按钮缩小并降低层级
- `65c6f944a` feat(workflow): 步骤面板的能力区加知识库一行，复用专家设置的知识库抽屉
- `a75a28b99` feat(workflow): 连线配置面板把名称挪到字段最顶部
- `d66049419` feat(workflow): 连线条件改成常驻文本框，脚本步骤的出边不显示条件
- `48f3d897b` feat(workflow): Ctrl/Cmd+S saves the canvas
- `967be3799` feat(workflow): 步骤面板宽度收紧、分段控件换成主题色实心、脚本改用独立弹窗编辑
- `34cdc187b` fix(workflow): 脚本编辑面板改用抽屉（移动端抽屉 / 桌面端居中卡片），编辑区改成直角矩形
- `29fde8b3c` feat(workflow): 提示词默认渲染 Markdown，点开抽屉用 Markdown 语法高亮编辑
- `e7ee4bcd5` fix(workflow): 编辑提示词/脚本时按退格不再弹「删除节点」
- `e7324375b` workflow: 提示词变量清单收敛成抽屉底部的统一列表
- `f1d187da4` fix(workflow): 画布线段选中后描边换主题色并加粗，标签一起高亮
- `cc44756b0` fix(workflow): 脚本节点预览框加高，从三四行扩到十几行
- `8c75fa325` fix(workflow): 回边走节点下方绕行，不再拧成一团
- `4f94225aa` fix(workflow): 同一对节点同方向只允许一条连线
- `34ee2d660` feat(workflow): 连线终点加箭头，方向随目标句柄走
- `ac55cf629` feat(workflow): 确认点开关进基础页签、说明收进问号气泡、打回目标当场选
- `f333b0191` feat(file): 把 .mdc / .mdx 也当作 Markdown 文件
- `cb92aa384` fix(workflow): 宽屏并排时右侧配置面板也压住画布悬浮加号按钮
- `3df6c1fa9` feat(workflow): 新增 {{now}}/{{round}}/{{trigger}}/{{project.path}} 变量，变量行点整行看说明与例子
- `d64bebd49` fix(workflow): 回边不再用橙色，改成同色虚线；往下的普通连线不再被误画成回边
- `b6457f513` fix(workflow): 工作流列表不显示运行状态、画布不再因运行锁编辑、归档/删除会话时取消对应运行
- `3f36e6957` web(workflow): 列表页头新建按钮改用共享 ActionBar 图标行
- `f2bfe5c8d` feat(workflow): 流程支持项目/全局作用域，卡片与画布可一键切换
- `62c4dba4e` feat(workflow): 节点提示词折成系统样式一行，点开模态框看全文
- `68ce295f5` feat(workflow): 删掉脚本节点，节点只剩专家一种；画布「+」直接建节点
- `5b2ab4eff` feat(workflow): 画布支持 Ctrl+Z 撤销 / Ctrl+Shift+Z、Ctrl+Y 重做
- `fd42eb76c` fix(workflow): 撤销/重做后连线不再被重复边校验误删
- `6313a969f` fix(chat): 提示词详情模态框改为平铺渲染，不套消息气泡壳
- `af3bd079c` fix(workflow): 打开画布不再自动最大化面板，保持用户自己调好的宽度
- `a29348bde` refactor(ui): 统一「项目级 / 全局级」作用域文案与胶囊样式
- `e7ce950c3` feat(workflow): 流程列表页头加上刷新按钮
- `ea009b043` 工作流节点面板：模型/思考深度/模式移到高级页签
- `a4996af32` style(chat): 节点提示词弹窗正文区底色对齐助手气泡（--bg-tertiary）

重点：撤销/重做与重复边校验打架（`fd42eb76c`）；回边判定与画法；删脚本节点后遗留引用；作用域切换是否动到运行中的流程。

---

## R6 命名 / 会话列表 / 标题（15）

- `7eefcb915` feat(workflow): 流程列表加标题/描述搜索框，头部标题改用页签名「工作流」
- `13ee65e68` feat(web): 聊天标题栏改为工作流同款「标题+铅笔」按钮
- `dedae204a` feat(terminal): 空状态 header 补上新建/连接列表按钮，主按钮改名「创建本地会话」
- `143cd2883` web(workflow): 会话列表与头部改用群聊同款智能体头像堆叠
- `9bdd1e4c5` feat(workflow): 运行会话恢复会话级菜单（除分享），归档/删除/重命名/置顶/标签/移动项目放行
- `7dc430a34` fix(ui): 缩小模态框右上角关闭按钮至 24dp 与标题栏图标齐平
- `5b857e377` feat(workflow): 自动命名优先参考用户第一次运行时的输入
- `d7868ef31` feat(workflow): 第一次带输入的运行自动按输入给流程改名
- `0ebd96b15` feat(session): 工作流运行会话行补上运行状态动效
- `2d9515e1b` fix(workflow): 自动改名只认用户亲手选的名，AI/模板建的名都能被首次输入改名
- `881c81633` refactor(workflow): 自动改名收成单一触发点与统一收尾
- `3b0cf2b9b` feat(workflow): 运行会话标题就是流程名，重名才加序号
- `79a3b80ea` feat(session): 工作流运行会话的标题栏也带改名铅笔按钮
- `6008d6c7a` feat(workflow): 会话列表挂出正在执行的节点，运行状态改走 WebSocket 事件
- `ebe6cb1ec` fix(workflow): 运行行子行细节与广播健壮性（审查修复）

重点：自动改名只有一个触发点、用户手改名后不再被覆盖；WS 广播字段与 DB 一致（参照 `ws-event-payload`）；会话列表子行只列运行中/等待中。

---

## R7 端口映射 / 桥接器（功能与语义）（9）

- `d85998676` fix(bridge): 桥接器下载文件名各平台统一为 clawbench-bridge
- `7b844af97` feat(bridge): 配对命令自动带服务端证书指纹
- `d82ad031d` feat(scan): 局域网扫描改为扫设备所有网卡所在网段并合并结果
- `b3a2f697e` refactor(lanscan): 客户端代扫中转拆成子包 lanscan/broker，父包只留纯扫描
- `fe6717c42` chore(build): 桥接器交叉编译加 -ldflags "-s -w" 去符号
- `41fb13ca6` test(lanscan): 远端新增的 broker coverage 测试跟着搬到 lanscan/broker
- `d2f7b0ce9` feat(connections): 桥接器改名 + 各端上报主机名/设备名作为默认名
- `a54510b10` feat(proxy): 映射 protocol 收窄为 tcp/serial，目标服务改为服务端按需探测
- `4d0665e76` feat(proxy): 删除桥接器/客户端时连带删掉它的端口映射

重点：forward/reverse 语义（给客户端或桥接器内网的设备加映射必须 reverse）；protocol 收窄后的老数据；删除连带清理；改名只动 name 列不碰映射与通道；扫描 CIDR 必须落在设备自己网卡网段。

---

## R8 端口映射 / 桥接器（界面与下载页）（21）

- `6674677fb` fix(proxy): 桥接器下载页按钮改走 openExternalUrl
- `4eef78834` feat(release): 发布包带上五个平台桥接器，落地页页脚加低调下载链接
- `6ed10413b` feat(proxy): 当前传输方式挪进标题栏，跟在「端口映射」标题后做小胶囊标签
- `531a724cf` feat(proxy): 端口映射页收进服务端/客户端/桥接器 Tab，卡片类型改图标、能力位与报错中文化
- `b89e93aed` feat(bridge): 下载清单本地缺失时回退到 GitHub 发布镜像地址
- `7a663680c` feat(bridge): 重做桥接器下载页——与官网落地页同款暗色风格，模板独立成 HTML
- `208b73621` feat(proxy): 服务端/桥接器卡片的扫描按钮改为先选网卡再扫描
- `1be6b1d71` docs(proxy): 服务端卡片扫描按钮先弹选网卡再扫描
- `3a737c801` docs(proxy): 桥接器卡片改为默认展开并记住折叠名单
- `28948b693` fix(handler): 桥接器下载页平台图标改用强调色填充，避免深色背景下看不清
- `c4770bf1b` web(proxy): 卡片纵向放宽、图标统一主题色、在线状态改圆点、设备 id 交给 CSS 省略、桥接器按钮移到底部 footer
- `aefc776d9` 端口映射面板：标签栏不再重复显示 Header 已有的图标
- `ac36513ef` feat(proxy): 桥接器卡片支持扫描本机监听端口
- `f9437e1c9` web(proxy): 端口映射页签改四个（映射默认排第一、客户端与桥接器拆开），方向/对端选项改箭头配说明横幅
- `71b926236` fix(web): 端口映射卡片去掉重复的类型标签
- `93d13b5f5` web(proxy): 映射卡片改成「从哪访问 → 连到哪」两块式，协议标签挂到箭头下
- `df914ad42` feat(proxy): 方向文案改写、看例子弹窗、桥接器双向（正向+桥接器）
- `17a579d2c` web(proxy): 方向示例弹窗改成上下纵向排版，窄屏不再挤成一团
- `1990eb88d` web(proxy): 添加桥接器弹窗去掉无用的名字框与重复的生成按钮
- `8a1cbb1be` web(proxy): 隧道失败原因从页顶横幅挪到每条映射卡片上
- `addd67f89` web(proxy): 扫描按钮收成卡片底行纯图标，卡片不折叠，提示改走悬停 tooltip

重点：下载页是编译进二进制的静态 HTML（`internal/handler/assets/bridge_download.html`）；发布包是否带上桥接器；界面与 R7 语义一致。

---

## R9 AI 后端 / 内置专家 / 确认卡（12）

- `09e142a79` fix(acp): 上下文压缩不再显示为一直转圈的「深度思考」
- `c22a0d411` fix(builtin): 未绑定提供商的内置专家默认模型回落到已配提供商
- `1b1c7c7ff` feat(scan): 选择网卡后再扫描，AI 扫描确认卡加危险性说明
- `1640fb06c` docs(scan): 规格同步「先选网卡再扫描」与扫描确认卡的危险性提示
- `31a96125c` feat(confirm): 确认卡正文给全文而非一行预览，推送端自截 600 字
- `7ae4bf510` feat(chat): 确认卡正文按 Markdown 渲染
- `f002216cf` fix(acp): 后台任务运行期间释放单聊会话
- `5c4a97df8` fix(acp): 区分 agent 主动停止的后台回复并拦截重复 turn 公告
- `053a36d44` fix(agentcore): 流式期间就发工具参数，卡片不再空等整轮结束
- `ff3f8d37f` feat(chat): 需确认卡与凭证卡的作答按钮移进弹窗底部栏
- `a199aaf2a` feat(confirm): 无人值守时需确认的 MCP 动作一律直接拒绝
- `11b7da0e1` feat(agentcore): 工具执行前按声明的参数 schema 校验，拒绝未声明/缺失/类型不符的参数

重点：无人值守是最高约束（压过节点级开关）；参数校验不执行并回错误给模型；零值 = 全关（fail closed）；流式参数节流。

---

## R10 待办模块（8）

- `6750bdb8a` feat(todo): 待办模块（独立插件 + MCP 工具 + 到期提醒 + 拖拽引用）
- `a39eab56b` fix(todo): 审查修复（项目归属校验、提醒注入时序与竞态、前端令牌/高亮/角标/深链、测试补齐）
- `fe24a219e` fix(todo): 二轮审查修复（来源走 MCP 身份头、读路径不建项目行、去配置竞争；补文档与守卫测试、字号令牌化、高亮转义、深链重试）
- `8e8aff57c` Merge main into feat/todo-module
- `70214fa3a` refactor(todo): 删掉待办里的来源会话字段（表列、接口字段、面板入口）
- `36ddffef4` feat(todo): 卡片底部 Footer（作用域胶囊靠左、操作按钮靠右）、全局级待办、收起一行省略号、去掉项目筛选
- `87b76ab9c` fix(todo): 头部刷新/新建按钮靠右对齐，新建用主题色
- `73457feeb` fix(todo): 空状态换共享 EmptyState、截止日期换 DateTimeField；左栏页签在会话结束后自动重取

重点：全新插件按 `docs/plugin-dev/` 落地（`all.go` 注册、DB 表、MCP 工具组、总开关、到期通知复用 StoreNotification）；项目归属校验；读路径不建项目行。

---

## R11 桌面端 + 杂项（34）

- `8c803e385` feat(desktop): 登录页与重连遮罩补上最小化、最大化按钮
- `5a78ac289` fix(file): 路径标注打开压缩包时显示压缩包详情，不再直接进包内
- `58cf4419a` feat(server-switch): 合并切换与配置界面，加内嵌标识、启停重启与在线圆点
- `90cc1c5fa` feat(chat-rail): 收起后的聊天竖条加宽到 30dp、加竖排窗格名与浮起层次
- `3bddd4600` feat(desktop): 截图工具支持窗口与控件拾取（仅 Windows）
- `b6acb6b58` feat(desktop): 每个安装目录自带数据，复制目录即连配置一起复制
- `1146cd388` fix(ui): MenuSelect 的行样式也作用到 options 插槽传入的行，全部靠左对齐
- `050ddb58f` feat(download-bar): float at screen top above header, draggable with remembered position
- `74055622b` test(#850): 补上安装命令 Windows 端到端回归测试
- `1a4b2ab95` feat(ui): 下拉浮层宽度可选与触发器严格一致
- `9a7daff02` fix(opencode): 模型列表遵循 service.json 的免费模型开关
- `bf671c71b` fix(install): 显示 PowerShell 下载 Node.js 的进度和错误
- `471190aa8` fix(install): 输出 PowerShell 安装 npm 包的网络日志
- `bc6900a4a` fix(install): 补全 PowerShell 下载失败提示并收紧测试断言
- `650b10f6f` feat(forge): 议题/PR 与流水线详情头部加刷新按钮
- `edd2e95ce` docs: 文档同步更新 — 2026-12-22
- `3a42803fb` docs: 文档同步更新 — 2026-12-23
- `ca149b9d9` feat(desktop): 截图标注加编号徽章，修色块选中提示与数字居中
- `42f5b51e8` docs: 落地页/README/手册统一称「智能体」，去掉只做编程的措辞
- `c0f704b4e` fix(file): 项目外目录在树形模式下也能正常加载
- `ece850da7` fix(desktop): 新客户端升级时扫 appData 取最新旧配置，空 profile 也允许被接管
- `866a19865` fix(quote): 引用浮条算全局浮层，从它打开的选择框不再被浮条挡住
- `e4e2314b3` fix: 去掉重复搬运的提交后，补回真正缺失的修复
- `5b7d007ea` fix: 去掉重复搬运的提交后，补回真正缺失的修复与残留 lint
- `98bfb42e6` fix(terminal): 窗口缩放后终端重排滞后导致底部几行被工具栏盖住
- `68299afa8` fix(#866): 压缩伪工具不再把原始摘要显示为步骤 summary
- `2b71f51f1` fix(desktop): 截图选区确定后收尾、马赛克不盖标注、移除选控件
- `acd9bce40` fix(chat): 桌面壳切窗口回来不再整窗重建聊天记录
- `cfcd1abcd` fix(desktop): 布局每次启动回默认——从版本目录启动回到安装目录的 profile，localStorage 留镜像
- `0d9e312a6` fix(chat): 定稿卡片在 final_blocks 丢失时也能正确出卡
- `0793ab003` fix(chat): 定稿后一律以数据库消息块为准
- `7f4aca1c2` fix(settings): 没选过语言的浏览器不再按浏览器语言覆盖服务端 language
- `5ae2274cc` fix(ws): user_message/queue_added 载荷直接由结构体序列化，修实时气泡丢 source/speakerId
- `f8053c744` feat(self-improve): 记忆加图钉，钉住后 AI 不能删也不能改内容

重点：截图浮层状态机与绘制层级；新客户端初始化与 profile 选择；定稿后以数据库为准（参照 `chat-stream-db-reconcile`）；WS 载荷结构体直出（参照 `ws-event-payload`）；`e4e2314b3` / `5b7d007ea` 是「补回真正缺失的修复」，要核对是否还有漏搬。

---

## 执行约定

1. 顺序：R1 → R2 → R3 → R4 → R5 → R6 → R7 → R8 → R9 → R10 → R11。
2. 每轮在独立 worktree（`/tmp/clawbench-review-<轮次>`）只读审，结束后 `git worktree remove`。
3. 测试只跑该轮相关包与文件：`go test ./internal/<pkg>/ -run '<相关>' -count=1`、`npx vitest run <file>`；并发/锁相关加 `-race`。
4. 跑前先看 `ps -eo pid,ppid,etime,cmd | grep -E "vitest|go test|npm run build" | grep -v grep`，有别的 agent 在跑就等；不并行跑 `npm run build` 与全量 vitest。
5. 不构建前端、不跑全量、不做任何远端写操作、不改主工作区文件。
6. 报告结构固定：范围与基线 → 白话改动概述 → 问题（严重/中等/轻微，带 `文件:行号`）→ 已核对确认没问题的点 → 实际跑过的测试（逐条命令与结果，未跑到的明确说明）→ 建议的验证方式 → 结论。
