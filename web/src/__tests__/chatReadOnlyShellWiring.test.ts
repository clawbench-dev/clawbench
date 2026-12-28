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
