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

  it('ChatPanelContent 挂上只读壳提示条，并传归档 / 定时任务两种模式', () => {
    expect(panelCode).toContain('<ChatReadOnlyBanner')
    expect(panelCode).toContain("identity.currentSessionArchived.value ? 'archived' : 'scheduled'")
    expect(panelCode).toContain(':task-name="identity.currentSessionTask.value?.taskName || \'\'"')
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
    const bannerStart = panelCode.indexOf('<ChatReadOnlyBanner')
    const bannerBlock = panelCode.slice(bannerStart, panelCode.indexOf('/>', bannerStart))
    expect(bannerBlock).not.toContain('@back-to-task')
    expect(bannerBlock).not.toContain('@resume')
    expect(bannerBlock).not.toContain('@continue')
    // 底栏在输入栏之后（整块面板最底部）
    expect(panelCode.indexOf('<ChatReadOnlyFooter')).toBeGreaterThan(panelCode.indexOf('<ChatInputBar'))
  })

  it('只读壳的纹理铺在助手气泡 + 系统行 + 用户气泡上：定时任务 = 点阵、归档 = 斜纹，色相跟主题走', () => {
    // 面板根节点只留钩子（类 + data-readonly-mode），斜纹不在面板背景上
    expect(panelCode).toContain("'chat-readonly-shell': isReadOnlySession")
    expect(panelCode).toContain(':data-readonly-mode="isReadOnlySession ? readOnlyMode : null"')
    expect(panelCode).not.toContain('repeating-linear-gradient')
    // 竖线只在顶部条（ChatReadOnlyBanner）上
    expect(panelCode).not.toContain('--readonly-edge')

    const itemCode = stripComments(readWebFile('src/components/chat/ChatMessageItem.vue'))
    // 三种表面都铺
    expect(itemCode).toContain('.chat-readonly-shell .chat-message.assistant .msg-card')
    expect(itemCode).toContain('.chat-readonly-shell .chat-system-row')
    expect(itemCode).toContain('.chat-readonly-shell .chat-message.user .msg-card')
    // 色相来自主题：定时任务 = --accent-color，归档 = --text-muted（不再写死琥珀）
    expect(itemCode).toContain('--readonly-stripe-hue: var(--accent-color')
    expect(itemCode).toContain('.chat-readonly-shell[data-readonly-mode="archived"]')
    expect(itemCode).toContain('--readonly-stripe-hue: var(--text-muted')
    expect(itemCode).not.toContain('--color-warning')
    // 用户气泡底色深：色相先混白提亮再铺，否则对比度 1.0 看不见
    expect(itemCode).toContain('--readonly-stripe-on-user: color-mix(in srgb, var(--readonly-stripe-hue) 20%, white)')
    // 两种只读用不同纹理（不只靠颜色）：定时任务 = 点阵，归档 = 斜纹
    expect(itemCode).toContain('radial-gradient(')
    expect(itemCode).toContain('--readonly-texture-size: 8px 8px')
    expect(itemCode).toContain('repeating-linear-gradient')
    // 顶部条不带纹理：只有色条 + 淡底
    const bannerCode = stripComments(readWebFile('src/components/chat/ChatReadOnlyBanner.vue'))
    expect(bannerCode).not.toContain('repeating-linear-gradient')
    expect(bannerCode).not.toContain('radial-gradient')
    expect(bannerCode).toContain('box-shadow: inset 3px 0 0 var(--readonly-edge)')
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
