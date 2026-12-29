# 统一返回与跨界面导航

ClawBench 是无路由的 Vue 3 单页应用——没有 Vue Router，返回导航由前端自建的状态机统一裁决。系统将「界面内的文件深度历史」「跨界面的跳转来源」「目录游历事务」组织为两级分层栈，由一个同步状态机按确定性优先级阶梯调度；文件顶栏后退、左右两缘内滑手势与 Android 物理返回键全部汇入同一个状态机。这套体系解决的是无路由 SPA 的核心难题：从对话/任务点开文件后，返回为什么能精准回到触发上下文而不是误退目录顶层或丢失来源。

## 流程图

### 两级分层栈

```mermaid
flowchart TD
    subgraph 第一级: 界面内深度历史
        S1[useFileNavStack<br/>文件预览前进/后退栈] --> S1a[行内编辑退出]
        S1 --> S1b[useFileScrollRestore<br/>滚动位置/阅读位置还原]
    end

    subgraph 第二级: 跨界面穿梭来源
        S2[useNavigationContext<br/>全局 jump origin] --> S2a[来源界面 surface]
        S2 --> S2b[页签 tab / 标签 label]
        S2 --> S2c[初始文件状态 filePath/line/scroll]
    end

    S1 --> |历史出栈后仍剩来源| S2
    S2 --> |返回后消费 origin| S1
```

### 目录游历事务

```mermaid
sequenceDiagram
    participant 用户
    participant 文件查看
    participant 目录浏览
    participant useDirectoryReturn

    用户->>文件查看: 正在查看文件 A
    用户->>目录浏览: 从文件 A 打开目录（游历目录）
    文件查看->>useDirectoryReturn: enter() 挂起文件 A 上下文
    useDirectoryReturn->>useDirectoryReturn: 快照文件栈 + origin + 目录
    用户->>目录浏览: 浏览目录并查看文件 B
    用户->>目录浏览: 返回
    目录浏览->>useDirectoryReturn: restore() 复原文件 A
    useDirectoryReturn->>文件查看: 还原原文件 A 与其阅读位置
```

### 返回状态机裁决

```mermaid
flowchart TD
    A[back press 请求<br/>header / android / edge-swipe / close] --> B{顶层弹层/抽屉?}
    B -->|是| C[关闭最顶层浮层]
    B -->|否| D{行内编辑中?}
    D -->|是| E[退出编辑]
    D -->|否| F{reason=close?}
    F -->|是| G[仅关闭动作<br/>不回退历史/目录]
    F -->|否| H{界面内历史?}
    H -->|是| I[fileNav.goBack 恢复上一文件]
    H -->|否| J{跨界面 origin?}
    J -->|是| K[returnToOrigin 回来源]
    J -->|否| L{当前目录非根?}
    L -->|是| M[返回父目录]
    L -->|否| N[其他页面级处理器<br/>settings/git-history/tasks]
```

图后关键信息：`canHandleBack` 是零副作用的同步探测——Android 原生 `onBackPressed` 通过 `evaluateJavascript` 同步读取 `window.__clawbenchBackHandled`，因此「判定能否处理」必须与「执行导航」解耦，判定在事件同一 tick 内完成，导航异步执行。`reason='close'` 有独立语义守卫：关闭按钮触发时不降级为历史/目录返回，避免"关闭弹层变成跳回上一文件"。

## 功能与设计要点

### 功能清单

- **界面内文件历史栈**：`useFileNavStack` 维护文件预览的前进/后退栈（上限 20 条），支持行内编辑退出、Markdown rendered/raw 视图模式与行范围记录。返回出栈时携带上一文件的视图状态，浏览器式的分支语义——回退后再打开新文件会截断当前分支
- **滚动/阅读位置精准还原**：`useFileScrollRestore` 拥有文件查看器全部滚动状态存取的裁决权——跨文件/重开恢复用按路径缓存的像素 scrollTop（`fileScrollCache` 模块级共享，跨 FileViewer 卸载存活），rendered↔raw 与编辑切换用**单一 sourceLine 锚**（rendered 块带 `data-source-line`，CodeMirror 有真实行号，单行即共享坐标）。锚阶梯收敛为 3 级（sourceLine → 像素 → 比例），块内偏移用 `sourceOffset` 吸收——多套坐标锚（heading/block/sourceLine）叠加会在接缝处互相打架。两个守卫防丢位置：隐藏容器（display:none 重置 scrollTop）读到的偏移一律不写入；内容异步渲染导致目标超出当前最大滚动时延后到内容真正能承载为止；行号不可达时正确回退到像素/比例而非把用户丢回顶部
- **跨界面跳转来源追踪**：`useNavigationContext` 模块级单例追踪 jump origin——记录来源界面（surface：chat/task/file/browse/history）、应激活页签（tab）、标签与初始文件状态。所有来源界面 / 页签白名单 / 文案 / 推断链统一收在 `navigationSurfaces.ts` 一张表里；协调器按职责拆成 `useFileVisit`（文件访问与阅读位置还原）、`useOriginJump`（跨界面跳转来源）与接线三块。`start`/`replace`/`consume`/`clear` 管理生命周期，快照/恢复支撑项目热切换时保留未消费的返回目标
- **目录游历事务**：`useDirectoryReturn` 在「文件查看 → 游历目录 → 查看新文件」场景下挂起原文件上下文（文件栈 + origin + 所在目录全部快照），离开目录时精准复原。模块级单例存储保证同一时刻只有一次可挂起的文件访问——被挂起的状态是全局的，per-call 栈会让两个调用者对"谁被挂起"产生分歧
- **统一返回状态机**：`useNavigationStateMachine` 以注入的 hooks 接口实现裁决——判定（纯谓词）与执行分离。返回步骤优先级阶梯：顶层弹层/抽屉 > 行内编辑 > Browse 瞬态层（搜索/多选）> 界面内历史 > 跨界面来源 > 关闭覆盖层 > 父目录 > 其他页面级处理器。`reason='close'` 时严格限定为关闭动作，命中 origin/overlay 之外直接返回
- **覆盖层关闭顺序必须等于层叠顺序**：返回派发按**层级**（`dialog` > `drawer` > `inFlow` > `page`，同层内后登记的优先）排序，`useBackHandler.ts` 的 `registerBackHandler({ id, canGoBack, goBack, tier, rank? })` 是唯一入口。弹窗/菜单/灯箱是 `dialog`、抽屉壳是 `drawer`、页内浮层（文件内搜索、宽屏 TOC 停靠、浏览器面板的标签切换器/菜单、画布检查列表）是 `inFlow`、下钻页是 `page`。抽屉与弹窗都是**打开时登记、关闭时注销**，所以同层内的登记序就是打开序——这同时就是 `utils/drawerStack` 的 z-index 顺序，两者不会漂移（旧实现给每个抽屉算 `1000 + 实例号 * 0.001`，实例号是挂载序、z-index 是打开序，先挂载后打开的抽屉会画在上面却先被返回关掉）。`App.vue` 不再维护覆盖层清单：`hasTopmostOverlay` / `closeTopmostOverlay` 直接取 `canNavigateBackOverlay()` / `handleBackNavigationOverlay()`，App 根级那几个没有自己组件的覆盖层（分享弹窗、文件内搜索、宽屏 TOC 停靠）在 `appOverlays` 里按 `tier` 登记。**任何 BottomSheet 都不许进 `appOverlays`**——它自己会登记，列进去就会遮蔽它、按数组位置而非"谁在上层"关闭（嵌套抽屉「滑一次没反应、滑两次两个都关」就是这么来的）。`rank` 只给「挂载时登记」的几处用（`inFlow` 里谁在上层、`PasswordChangeDialog` 压过抽屉壳），其余一律靠登记序。
- **导航调度出仓**：`useNavigationCoordinator` 收敛全局文件打开唯一入口 `openFileInViewer()`，统一 Markdown 渲染模式判定、目录跳转协调与来源记录；`switchTab` 内嵌 origin 结算（用户未用返回键即手动到达来源界面时清掉过期返回目标）。App.vue 只负责接线不再承载导航逻辑。跨项目热切换时 origin 快照按项目路径入 Map，切回时恢复
- **多端自适应返回入口**：
  - **文件顶栏导航簇**：文件顶栏左上角常驻导航簇（ArrowLeft/ArrowRight，与顶栏其他图标按钮同尺寸），**任意宽度都渲染**——窄屏不另设一套底部悬浮条，两处维护同一组动作只会漂移
  - **手势与物理键**：左右两缘**向内**滑动（右缘向左、左缘向右；web 模式）与 Android 物理/预测返回键全部汇入状态机；Android App 模式下边缘手势跳过 dispatch 防重复（原生 onBackPressed 已派发）。两缘都支持是为了让弹层/抽屉无论从哪侧被够到都能收起
- **双击退出保护**：无可处理状态时返回 false——第一按提示"再按一次退出"，2 秒窗口内第二按放行原生退出；这是 Android 误退出的最后防线
- **弹层优先级倒挂修复**：抽屉/弹窗返回优先级高于文件内导航，边缘滑动与 Android 返回先收起最顶层浮层，再退文件栈——旧实现里浮层返回会被页面级处理器截获
- **新增下钻层必须注册页面级返回**：任何「列表 → 详情 / 画布 / 节点会话」这类下钻页，组件挂载时用 `usePanelBack(id, { active, canGoBack, goBack })` 注册。`active`（本页是否可见）由钩子自己折进判定——页签是 `v-show` 常驻挂载的，不带就会出现隐藏页签抢走上层浮层的返回，或宽屏两栏同时声称能返回；这个条件以前是每个组件手写在 `canGoBack` 里的，漏写全靠自觉，所以现在由钩子统一要求。`goBack` 复用页面自己的返回按钮动作（如画布走 `requestBack` 的未保存守卫），不要另写一条离开路径。抽屉**内部**的下钻（历史抽屉退一级、搜索抽屉退结果、专家表单退视图、创建专家向导退一步、令牌/模型来源抽屉退视图）不用登记：给 `<BottomSheet back-event="back" @back="…">` 即可，由抽屉壳把返回转出来。漏注册的后果就是内滑 / 安卓返回直接落到「再滑一次退出应用」，工作流节点会话与画布、知识库窄屏下钻都踩过这个坑（补丁见 `web/src/components/workflow/__tests__/workflowNodeBackNavigation.test.ts`、`web/src/components/kb/__tests__/KnowledgePanel.test.ts`）
- **一次性的跳转来源要显式记**：从别的界面跳到会话（任务执行 → 会话）窄屏下必须 `beginExternalJump` 记来源，否则跳完 `activeTab` 变了、来源面板的页面级 handler 不命中，返回直接落到退出应用；宽屏下不要记——来源面板还在左栏，记了反而让 `returnToOrigin` 变成空操作、白吃一次返回

### 设计要点

- **判定与执行解耦是 Android 兼容的前提**：原生侧必须在同一 tick 内读到「此按是否被消费」，`canHandleBack` 因此是同步纯谓词，`navigateBack` 才异步执行。若在 async 回调里写 `__clawbenchBackHandled`，微任务晚于原生读取，App 就会误退出
- **两级分层栈而非单一返回栈**：界面内文件历史与跨界面来源性质不同——前者属于当前这次文件访问，出栈应优先；后者属于"用户从哪来"，历史耗尽才轮到。分层让「文件内链接跳转」与「从对话跳文件」两种返回语义天然区分，不会互相污染
- **来源只记录必要信息**：非 file 来源的 origin 会剥离文件恢复数据（normalize）——把旧文件的 scrollTop 挂在 chat/task 来源上会导致 returnToOrigin 错开一个全局缓存的无关文件
- **手动到达即结算 origin**：用户不用返回键、直接手动切回来源界面，说明返回目标已过期——`shouldSettleOrigin` 判定并清掉。唯一例外是挂起的目录游历事务：它把整次文件访问停泊在 `view` 页签，切到文件 Tab 不代表回到被挂起的文件
- **目录游历与返回去重**：`browse` 返回优先级高于 origin——解开「文件 A → 目录 → 文件 C」时必须先退回目录再退回 origin 文件，跳过目录会让用户失去中间上下文
- **跨项目导航状态保留**：项目热切换会重建整个组件树，但导航快照按项目路径持久化，切回项目后返回目标依然有效
