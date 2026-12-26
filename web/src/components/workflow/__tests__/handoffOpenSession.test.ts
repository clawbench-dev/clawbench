import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 交接卡上的「查看下一步」与下一步名称（源码契约）。
 *
 * 卡片是内置卡（CardHost 用 render() 挂，inject 拿不到宿主的 provide），所以
 * 它要知道「下一步是哪几步」不能靠 provide：改走模块级表
 * `workflow/handoffTargets.ts`，由 ChatPanelContent 在运行详情变化时灌入。
 * 点击后的跳转仍然沿事件链一路冒到 ChatPanelContent 的 openWorkflowNodeSession
 * （按会话 id 找到那一次执行，走运行总览「进入会话」的同一条路）。
 */
const HANDOFF = readWebFile('src/components/chat/HandoffCard.vue')
const TARGETS = readWebFile('src/components/workflow/handoffTargets.ts')
const BUILTIN = readWebFile('src/utils/builtinCards.ts')
const CARD_HOST = readWebFile('src/components/chat/CardHost.vue')
const BLOCKS = readWebFile('src/components/chat/ContentBlocks.vue')
const ITEM = readWebFile('src/components/chat/ChatMessageItem.vue')
const LIST = readWebFile('src/components/chat/ChatMessageList.vue')
const PANEL = readWebFile('src/components/chat/ChatPanelContent.vue')

describe('handoff card → 查看下一步', () => {
  it('HandoffCard puts a next-step text link in the footer and jumps to THAT step', () => {
    // 下一步是底部条里的文字链接（不是胶囊按钮、也没有独立的箭头按钮）。
    expect(HANDOFF).toMatch(/class="handoff-next-link"[\s\S]{0,400}data-action="workflow-handoff-open-session"/)
    expect(HANDOFF).toMatch(/data-action="workflow-handoff-open-session"[\s\S]{0,400}class="handoff-next-jump"/)
    expect(HANDOFF).not.toMatch(/handoff-next-btn/)
    expect(HANDOFF).not.toMatch(/handoff-route-chip/)
    expect(HANDOFF).toMatch(/class="handoff-foot"/)
    // 说明文字在 aria-label 与 title（v-tip 取 title）；链接里显示的是下一步名字。
    expect(HANDOFF).toMatch(/:title="t\('workflow\.handoff\.openNext'\)"/)
    expect(HANDOFF).toMatch(/:aria-label="t\('workflow\.handoff\.openNext'\)"/)
    expect(HANDOFF).toMatch(/<span class="handoff-next-name">\{\{ s\.name \}\}<\/span>/)
    // 每条链接点了跳它自己那一步的会话（并行时各跳各的）。
    expect(HANDOFF).toMatch(/@click="openStep\(s\.sessionId\)"/)
    expect(HANDOFF).toMatch(/props\.onOpenSession\?\.\(sessionId\)/)
    // 下一步还没跑过（没有会话 id）/ 没接回调时只显示名字、不可点（灰字无下划线）。
    expect(HANDOFF).toMatch(/v-if="s\.sessionId && canOpen"/)
    expect(HANDOFF).toMatch(/const nextSteps = computed\(\(\) => handoffNextFor\(props\.sessionId, props\.routes\)\)/)
  })

  it('the next-step table maps a node session to its outgoing edges (node name, next session)', () => {
    expect(TARGETS).toMatch(/export function setWorkflowHandoffTargets/)
    expect(TARGETS).toMatch(/export function handoffNextFor/)
    // 名字取节点名，不是边 id。
    expect(TARGETS).toMatch(/name: nameOf\.get\(e\.to\) \|\| e\.to/)
    // 出边按 from 取；终点节点没有出边 → 空数组。
    expect(TARGETS).toMatch(/\(run\.graph\?\.edges \?\? \[\]\)\.filter\(\(e\) => e\.from === row\.nodeId\)/)
  })

  it('the panel feeds the run detail into the next-step table', () => {
    expect(PANEL).toMatch(/import \{ setWorkflowHandoffTargets \} from '@\/components\/workflow\/handoffTargets'/)
    expect(PANEL).toMatch(/setWorkflowHandoffTargets\(run\)/)
    // 旧的 provide 表（卡片拿不到、显示成边 id）已删除。
    expect(PANEL).not.toMatch(/provide\('workflowEdgeLabels'/)
  })

  it('the built-in card adapter hands the session id and the callback through', () => {
    expect(BUILTIN).toMatch(/sessionId: ctx\.sessionId \|\| ''/)
    expect(BUILTIN).toMatch(/onOpenSession: ctx\.openSession/)
    expect(CARD_HOST).toMatch(/sessionId: props\.sessionId \|\| ''/)
    expect(CARD_HOST).toMatch(/openSession: \(sessionId: string\) => emit\('open-session', sessionId\)/)
  })

  it('open-session is forwarded up from CardHost to ChatPanelContent', () => {
    expect(BLOCKS).toMatch(/@open-session="\$emit\('open-session', \$event\)"/)
    expect(ITEM).toMatch(/@open-session="\$emit\('open-session', \$event\)"/)
    expect(LIST).toMatch(/@open-session="\$emit\('open-session', \$event\)"/)
    expect(PANEL).toMatch(/@open-session="openWorkflowNodeSession"/)
  })

  it('the panel resolves the session id to its execution and reuses openWorkflowNode', () => {
    expect(PANEL).toMatch(/function openWorkflowNodeSession\(sessionId\)[\s\S]{0,600}find\(\(n\) => n\.sessionId === sessionId\)/)
    expect(PANEL).toMatch(/openWorkflowNode\(\{ nodeId: row\.nodeId, name: row\.nodeName \|\| graphName \|\| row\.nodeId, execId: row\.id \}\)/)
  })
})
