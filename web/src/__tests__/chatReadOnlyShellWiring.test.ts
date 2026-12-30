import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 会话只读壳的接线（docs/plans/2026-12-27-session-readonly-shell-design.md）。
 *
 * 只读壳要同时成立几件事：顶部提示条挂上、输入栏与队列/计划/群面板不渲染、
 * 消息列表拿到 readOnly + hideSessionActions + allowLocalActions、拖放不收。
 * ChatPanelContent 与 App.vue 没有可挂载的单测（需要活的会话与整套 provide），
 * 所以这里钉源码；提示条自身的行为由 ChatReadOnlyBanner.test.ts 覆盖，
 * 归档会话可读由后端 handler 测试覆盖。
 */
describe('chat read-only shell wiring', () => {
  const panel = readWebFile('src/components/chat/ChatPanelContent.vue')
  const app = readWebFile('src/App.vue')
  const list = readWebFile('src/components/chat/ChatMessageList.vue')

  function stripComments(text: string): string {
    return text.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^[ \t]*\/\/.*$/gm, '')
  }

  const panelCode = stripComments(panel)

  it('只读壳的顶栏内容是会话顶栏的第二/第三种状态，不是另挂一条提示条', () => {
    // 顶栏（App.vue 的 .chat-title-bar）按 data-state 三态换样式/内容；
    // 只读两态里换上的内容是 ChatReadOnlyBanner。
    expect(app).toContain('<div class="chat-title-bar" :data-state="titleBarState">')
    expect(app).toContain("const titleBarState = computed(() => (isReadOnlySession.value ? readOnlyMode.value : 'normal'))")
    expect(app).toContain('<ChatReadOnlyBanner')
    expect(app).toContain(':task-name="sessionIdentity.currentSessionTask.value?.taskName || \'\'"')
    // 面板里不再自己挂一条提示条（顶栏在 App.vue，只此一处）
    expect(panelCode).not.toContain('<ChatReadOnlyBanner')
    expect(panelCode).not.toContain("import ChatReadOnlyBanner")
  })

  it('只读壳的按钮在底部命令栏里（继续对话 / 返回任务 / 恢复会话），顶栏只留文案', () => {
    expect(panelCode).toContain('<ChatReadOnlyFooter')
    expect(panelCode).toContain(':can-continue="canContinueFromReadOnly"')
    expect(panelCode).toContain('@continue="continueFromReadOnly"')
    expect(panelCode).toContain('@back-to-task="backToTaskFromReadOnly"')
    expect(panelCode).toContain('@resume="resumeArchivedSession"')
    expect(panelCode).toContain('@destroy="destroyArchivedSession"')
    expect(panelCode).toContain(':destroying="destroyingArchived"')
    expect(panelCode).toContain('@open-session-list="identity.openSessionTab()"')
    // 归档的「删除」带确认弹窗（不可恢复）
    expect(panelCode).toContain("t('sessionSearch.destroyConfirm', { title })")
    // 顶栏不再带按钮：ChatReadOnlyBanner 标签块里没有事件监听
    const bannerStart = app.indexOf('<ChatReadOnlyBanner')
    expect(bannerStart).toBeGreaterThan(-1)
    const bannerBlock = app.slice(bannerStart, app.indexOf('/>', bannerStart))
    expect(bannerBlock).not.toContain('@back-to-task')
    expect(bannerBlock).not.toContain('@resume')
    expect(bannerBlock).not.toContain('@continue')
    // 右侧的「展开会话侧栏」按钮三态都在：它在只读内容块之外
    expect(app.indexOf('data-action="open-session-sidebar"')).toBeGreaterThan(bannerStart)
    // 底栏在输入栏之后（整块面板最底部）
    expect(panelCode.indexOf('<ChatReadOnlyFooter')).toBeGreaterThan(panelCode.indexOf('<ChatInputBar'))
  })

  it('只读壳的底纹：归档会话铺在消息气泡与系统行上，定时任务不铺纹理', () => {
    // 面板根节点只留钩子（类 + data-readonly-mode），纹理不在面板背景上
    expect(panelCode).toContain("'chat-readonly-shell': isReadOnlySession")
    expect(panelCode).toContain(':data-readonly-mode="isReadOnlySession ? readOnlyMode : null"')
    expect(panelCode).not.toContain('repeating-linear-gradient')
    // 左缘色条只在会话顶栏（App.vue 的 .chat-title-bar[data-state]）上
    expect(app).toContain('.chat-title-bar[data-state="scheduled"]')
    expect(app).toContain('.chat-title-bar[data-state="archived"]')
    expect(app).toContain('box-shadow: inset 3px 0 0 color-mix(in srgb, var(--titlebar-state-accent) 70%, transparent)')

    // 归档：45° 斜纹只挂在归档模式的助手气泡 / 系统行 / 用户气泡上
    const itemCode = stripComments(readWebFile('src/components/chat/ChatMessageItem.vue'))
    expect(itemCode).toContain('.chat-readonly-shell[data-readonly-mode="archived"] .chat-message.assistant .msg-card')
    expect(itemCode).toContain('.chat-readonly-shell[data-readonly-mode="archived"] .chat-system-row')
    expect(itemCode).toContain('.chat-readonly-shell[data-readonly-mode="archived"] .chat-message.user .msg-card')
    expect(itemCode).toContain('repeating-linear-gradient(')
    expect(itemCode).toContain('45deg')
    expect(itemCode).toContain('--text-muted')
    // 定时任务不在气泡上铺纹理（靠消息区纯色淡底）
    expect(itemCode).not.toContain('radial-gradient')
    expect(itemCode).not.toContain('data-readonly-mode="scheduled"')
    // 顶栏内容本身不带纹理
    const bannerCode = stripComments(readWebFile('src/components/chat/ChatReadOnlyBanner.vue'))
    expect(bannerCode).not.toContain('repeating-linear-gradient')
    expect(bannerCode).not.toContain('radial-gradient')
  })

  it('只读两态的消息区：定时任务 = 纯色淡底（8%），归档不铺消息区背景', () => {
    // 定时任务：只在 scheduled 模式下铺纯色 8%，不带纹理
    const schedStart = list.indexOf('.chat-readonly-shell[data-readonly-mode="scheduled"] .chat-messages {')
    expect(schedStart).toBeGreaterThan(-1)
    const schedBlock = list.slice(schedStart, list.indexOf('}', schedStart))
    expect(schedBlock).toContain('color-mix(in srgb, var(--accent-color, #4a90d9) 8%, var(--bg-primary))')
    expect(schedBlock).not.toContain('background-image')
    expect(schedBlock).not.toContain('gradient(')
    // 归档不再铺消息区背景（底纹在气泡上）
    expect(list).not.toContain('.chat-readonly-shell[data-readonly-mode="archived"] .chat-messages')
    expect(list).not.toContain('repeating-linear-gradient')
  })

  it('只读会话不渲染输入栏、队列条、计划/团队/群面板', () => {
    expect(panelCode).toMatch(/<ChatInputBar[^>]*v-if="agentsList\.length > 0[^"]*&& !isReadOnlySession"/)
    expect(panelCode).toMatch(/<ScheduledMessageBar\s+v-if="!isReadOnlySession"/)
    expect(panelCode).toMatch(/<QueuedMessageBar\s+v-if="!isReadOnlySession"/)
    expect(panelCode).toContain('<PlanPanel\n      v-if="!isWorkflowSession && !isReadOnlySession"')
    expect(panelCode).toContain('<TeamPanel v-if="!isReadOnlySession" />')
    expect(panelCode).toContain('v-if="isGroupSession && !isReadOnlySession"')
  })

  it('只读会话给消息列表传 readOnly / hideSessionActions / allowLocalActions', () => {
    expect(panelCode).toContain(':readOnly="isReadOnlySession"')
    expect(panelCode).toContain(':allowLocalActions="isReadOnlySession"')
    expect(panelCode).toContain(':hideSessionActions="isWorkflowSession || isReadOnlySession"')
  })

  it('只读会话不弹「需确认卡」', () => {
    expect(panelCode).toContain('<CardDialogOverlay v-if="identity.currentSessionId.value && !isReadOnlySession"')
  })

  it('ChatMessageList 把 readOnly / allowLocalActions 透传给每条消息', () => {
    expect(list).toContain(':readOnly="readOnly"')
    expect(list).toContain(':allowLocalActions="allowLocalActions"')
  })

  it('只读壳下不接拖进来的附件 / 引用', () => {
    expect(app).toContain('const isReadOnlySession = computed(() => sessionIdentity.currentSessionReadOnly.value)')
    expect(app).toContain('if (isWorkflowSession.value || isReadOnlySession.value) return')
  })

  it('归档会话的「查看」走 includeArchived，不先恢复', () => {
    const start = app.indexOf('function handleOpenFromSearch')
    expect(start).toBeGreaterThan(-1)
    const body = app.slice(start, app.indexOf('\n}', start) + 2)
    expect(body).toContain('if (session.archived)')
    expect(body).toContain('switchSession(session.session_id, undefined, { includeArchived: true })')
  })
})
