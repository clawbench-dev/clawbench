# 前端重复样式/重复组件归一（第一批：纯样式去重）

## 背景

对 `web/src/components` 下 405 个组件做了一次「重复度」扫描（跨文件同名样式类 + 外壳结构比对），
发现同一件事被重复写了好几份。**没有两套一模一样的功能组件**，重复集中在样式层面：

| 重复项 | 份数 | 涉及文件 |
|---|---|---|
| 会议面板外壳 | 4~5 份 | `live/MeetingList` `MeetingDetail` `MeetingCreate` `MeetingJoin` `MeetingStage` 的 `.meeting-header / __title / __spacer / .meeting-body / .meeting-icon-btn / .meeting-footer` |
| Git 管理列表骨架/错误/重试 | 3 份 | `git/GitBranchList` `GitTagList` `GitWorktreeList` 的 `.section-skeleton / .section-error / .retry-btn` |
| Git 历史加载/错误/空/徽章 | 3 份 | `git/GitCommitList` `GitHistoryContent` `GitHistoryDrawer` 的 `.git-history-loading* / -error / -empty / .drilldown-item`，以及 `badge-A/M/D/R/U/staged` `git-file-type-badge` |
| 统计面板 | 3 份（14 个类完全相同） | `stats/ClocStatsPanel` `GitCodeStatsPanel` `UsageStatsPanel` 的 `.stats-card-panel / -card-title* / -error / -total* / -table* / -sort-arrow / -td-num` |
| 聊天附件卡片 | 3 份 | `chat/AttachmentTags` `FileAttachmentList` `ChatInputBar` 的 `.chat-file-attachment / .attachment-file-icon / .attachment-filename / .attachment-thumb-img` |
| 任务概览行 | 4 份 | `task/TaskEventCard` `TaskMailCard` `TaskScheduleCard` `TaskOverviewTab` 的 `.overview-row / -label / -value / -divider`（`highlight` 还是硬编码 `rgba(0,102,204,0.05)`） |
| 工作流检查器字段 | 3 份 | `workflow/NodeInspector` `EdgeInspector` `PromptVarList` 的 `.wf-field / .wf-label`（`gap: 3px` 裸 px） |
| 面板页头按钮 `.header-btn` | 10 份 | 其中 `todo/TodoPanel.vue` 用 `28px` 裸 px 重写了本该由 `.ab--header button` 提供的几何 |

## 决策

- **样式下沉到 `web/src/assets/<域>.css`（全局、按需 import），不在 `web/css/components.css` 里堆**：
  components.css 已经 2000+ 行，按域拆文件与 `meeting-form.css` / `task-overview-card.css` 的既有做法一致。
  例外：聊天附件卡属于「跨组件共享的全局类」（已有 `.chat-file-attachment.attachment-quote` 规则在 `components.css`），放回 `components.css`。
- **组件里只删不增**：把逐字重复的规则删掉，改为 `import '@/assets/<x>.css'`（与 `task-overview-card.css` 的用法一致）。
  有差异的（附件卡 padding、会议 header 的 `container-type`）用基规则 + 修饰类表达，不许保留第二份声明。
- **守卫测试跟着走**：几个守卫测试是**逐文件读 `<style>`** 来找规则的（`meetingFooterButtons`、`panelSkeletonInsetCalibration`、`taskOverviewCard.css.test`）。
  规则搬到共享表后，守卫改为**优先读共享表**，并保持断言强度（不是删断言）。**保留在组件里的规则**：`.meeting-panel`（`panelPageSurface.test.ts` 逐文件钉 `--panel-page-bg`）、各列表的"行"规则（骨架校准要对照行 padding）。
- **顺手修两处违规**：`todo/TodoPanel.vue` 的 `header-btn` 裸 px 几何（删掉，交给 `.ab--header button`）；`overview-row.highlight` 的硬编码 `rgba(0,102,204,0.05)` → `color-mix(in srgb, var(--accent-color) 5%, transparent)`；`wf-field` 的 `gap: 3px` → `calc(3 * var(--dp))`。

## 不在这一批

- 外壳组件抽取（`CollapsibleSection` / `PanelHeader` / `StatsCard`）—— 会动结构，留第二批。
- 语义合并（`AttachmentTags` + `FileAttachmentList`、`SearchDrawer` + `ContentSearchDialog`）、同名 `SessionDrawer` 改名 —— 留第三批。

## 实施拆分（并行）

| # | 目录 | 内容 | 新增/改动文件 |
|---|---|---|---|
| A | `web/src/components/live/` | 会议面板外壳 6 类 × 5 份 → 共享表 | 新增 `web/src/assets/meeting-panel.css`；改 5 个组件 + `live/__tests__/meetingFooterButtons.test.ts` |
| B | `web/src/components/git/` | Git 列表 section-* 3 份 + Git 历史 git-history-*/drilldown/badge 3 份 → 共享表 | 新增 `web/src/assets/git-lists.css`、`web/src/assets/git-history.css`；改 6 个组件 + 相关守卫 |
| C | `web/src/components/stats/` | 统计面板 14 类 × 3 份 → 共享表 | 新增 `web/src/assets/stats-panel.css`；改 3 个组件 |
| D | `web/src/components/task/` + `web/src/components/workflow/` | 任务 overview-row 4 份并入 `task-overview-card.css`；工作流 wf-field 3 份 → 共享表 | 改 `web/src/assets/task-overview-card.css` + 4 个 task 组件 + `task/__tests__/taskOverviewCard.css.test.ts`；新增 `web/src/assets/workflow-inspector.css` + 3 个 workflow 组件 |
| E | `web/src/components/chat/` | 附件卡基础样式 3 份 → `web/css/components.css` | 改 `components.css` + 3 个组件 |

主控自己收口：`todo/TodoPanel.vue` 的裸 px 修复、设计指南补一条「重复样式下沉」、全量守卫测试 + `npm run typecheck` + `npm run build` + 浏览器截图核对。

## 风险与约束

- 并发：工作区里还有其他未提交改动（`web/css/components.css`、`web/css/base.css`、`task/`、`chat/` 等）。**只做定向 `edit`，不整文件重写**，不提交，不动别人改的内容。
- 全局样式表必须被**每个使用者自己 import**（`import '@/assets/x.css'`），不能依赖祖先恰好导过。
- `web/src/assets/*.css` 会被 `fontDrivenScaling.test.ts` / `designTokens.css.test.ts` 等全仓扫描：不许出现字面 px 字号、`letter-spacing: Npx`、`max(0, …)` 混裸 0、未定义的 `var(--x)`。
- 每处改动后跑对应目录的 vitest + 那 3 个逐文件读样式的守卫；主控再跑全仓守卫。

## 验收

1. 上表 8 项重复均只剩一份声明（`grep` 可验证：同一类名只在共享表出现一次）。
2. 所有守卫测试绿：`meetingFooterButtons`、`panelSkeletonInsetCalibration`、`taskOverviewCard.css.test`、`gitHistoryChrome.css.test`、`headerBtnIconLabelAlignment.css.test`、`actionBarVisualContract.test`、`fontDrivenScaling.test`、`designTokens.css.test`、`countBadge/wrapCheck/sharedRing/settingsControls` 等。
3. `npm run typecheck`、`npx eslint web/src`、`npx stylelint`、`npm run build` 通过。
4. 浏览器里打开 `/gallery.html` 与受影响面板（会议、统计、Git、任务详情、聊天附件），外观与改动前一致。
