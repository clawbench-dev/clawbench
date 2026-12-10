/**
 * 工作流功能的视觉巡览：把每个新页面/新状态截一遍图，供设计走查。
 *
 *   # 先准备一个独立实例（目录里放 config/config.yaml、agents/acp-mock.yaml、
 *   # acp-mock 与 clawbench 二进制、.clawbench-web/），默认端口 20301、密码 demo-pass：
 *   cd /tmp/wf-demo && ./clawbench --port 20301 --data-dir /tmp/wf-demo/.clawbench
 *   # 然后从仓库根运行（用 @playwright/test 的浏览器与依赖）：
 *   node e2e/workflow-tour.mjs
 *
 * 截图输出到 /tmp/wf-shots。脚本会先清空流程库再播种演示数据；
 * 升级/欢迎弹层与计划条（mock agent 每回合都会发一个三步计划，挤在运行
 * 底部提示下面）会用常驻样式隐藏。
 */
import { chromium } from '@playwright/test'
import { mkdirSync } from 'node:fs'

const BASE = 'http://localhost:20301'
const SHOTS = '/tmp/wf-shots'
mkdirSync(SHOTS, { recursive: true })

const agent = (id, name, x, y, prompt, extra = {}) => ({
  id, type: 'agent', name, x, y, agentId: 'acp-mock', model: 'mock-pro', prompt,
  allowQuestion: false, maxRetries: 0, retryDelaySec: 2, timeoutSec: 1800,
  confirm: { enabled: false, rejectTo: '', maxReworks: 2 }, ...extra,
})
const script = (id, name, x, y, sh) => ({
  id, type: 'script', name, x, y, scriptLanguage: 'shell', script: sh,
  allowQuestion: false, maxRetries: 0, retryDelaySec: 2, timeoutSec: 120,
  confirm: { enabled: false, rejectTo: '', maxReworks: 2 },
})
const edge = (id, from, to, extra = {}) => ({
  id, from, to, when: 'success', condition: { type: 'none' }, default: false, label: '', maxLoops: 3, ...extra,
})

const LINEAR = { version: 1, nodes: [
  agent('n1', '收集需求', 40, 160, '整理这次需求的背景、目标与约束。\n\n{{input}}'),
  agent('n2', '方案设计', 320, 160, '基于需求给出技术方案与取舍。\n\n{{prev}}'),
  agent('n3', '评审收尾', 600, 160, '检查方案是否覆盖需求，列出待办。\n\n{{prev}}'),
], edges: [edge('e1','n1','n2'), edge('e2','n2','n3')] }

const BRANCH = { version: 1, nodes: [
  agent('b1', '选题', 40, 160, '判断这个选题值不值得写。\n\n[mock:route:pass]\n\n{{input}}'),
  agent('b2', '撰写', 320, 60, '按选题写一篇完整的稿子。\n\n{{prev}}'),
  script('b3', '重试', 320, 280, 'echo retry'),
  script('b4', '发布检查', 600, 60, 'echo publish-ok'),
], edges: [
  edge('e1','b1','b2',{ condition:{type:'route',values:['pass']}, label:'值得写' }),
  edge('e2','b1','b3',{ condition:{type:'route',values:['fail']}, label:'换选题' }),
  edge('e3','b2','b4'),
] }

const PARALLEL = { version: 1, nodes: [
  agent('p0','准备材料',40,160,'整理待评审的材料。\n\n{{input}}'),
  agent('p1','评审 · 正确性',320,40,'只看正确性。\n\n{{prev}}'),
  agent('p2','评审 · 完整性',320,160,'只看完整性。\n\n{{prev}}'),
  agent('p3','评审 · 可维护性',320,280,'只看可维护性。\n\n{{prev}}'),
  agent('p4','汇总意见',600,160,'汇总三路意见，按优先级排序。\n\n{{prev}}'),
], edges: [
  edge('e0a','p0','p1'),edge('e0b','p0','p2'),edge('e0c','p0','p3'),
  edge('e1','p1','p4'),edge('e2','p2','p4'),edge('e3','p3','p4'),
] }

const CONFIRM = { version: 1, nodes: [
  agent('c0','起草',40,160,'起草发布说明。\n\n{{input}}'),
  agent('c1','发布',320,160,'按发布说明执行发布。\n\n{{prev}}', { confirm:{ enabled:true, rejectTo:'c0', maxReworks:1 } }),
  agent('c2','收尾',600,160,'记录发布结果。\n\n{{prev}}'),
], edges: [edge('e0','c0','c1'),edge('e1','c1','c2')] }

const ASK = { version: 1, nodes: [
  agent('q1','澄清需求',40,160,'先确认目标再动手。\n\n[mock:ask]\n\n{{input}}',{ allowQuestion:true }),
  agent('q2','执行',320,160,'按确认后的目标执行。\n\n{{prev}}'),
], edges: [edge('e1','q1','q2')] }

const SLOW = { version: 1, nodes: [
  agent('s1','长任务',40,160,'[mock:slow-reply:9000] 慢慢处理。\n\n{{input}}'),
  agent('s2','收尾',320,160,'收尾。\n\n{{prev}}'),
], edges: [edge('e1','s1','s2')] }

const BROKEN = { version: 1, nodes: [
  agent('x1','未配置的步骤',40,160,'',{ agentId:'' }),
  agent('x2','另一个步骤',320,160,'',{ agentId:'' }),
], edges: [edge('e1','x1','x2')] }

const browser = await chromium.launch()
const ctx = await browser.newContext({ baseURL: BASE, viewport: { width: 1440, height: 900 } })
const page = await ctx.newPage()
page.on('pageerror', e => console.log('PAGEERROR', e.message.slice(0, 200)))

const shot = async (name) => {
  await page.waitForTimeout(400)
  await page.screenshot({ path: `${SHOTS}/${name}.png`, animations: 'disabled' })
  console.log('SHOT', name)
}
const step = (s) => console.log('STEP', s)

await page.route('**/api/upgrade/**', r => r.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ has_upgrade: false }) }))
await page.addInitScript(() => localStorage.setItem('clawbench_welcome_dismissed', 'true'))
// 升级/欢迎/新手引导遮罩：每次导航都是新文档，用 init script 注入常驻样式，
// 否则 step 19 的 page.goto 之后弹层又会盖住按钮。
await page.addInitScript(() => {
  const inject = () => {
    const st = document.createElement('style')
    st.textContent = '.up-overlay,.welcome-overlay,.ug-overlay,.plan-panel{display:none!important}'
    document.head.appendChild(st)
  }
  if (document.head) inject()
  else document.addEventListener('DOMContentLoaded', inject)
})
await page.goto('/')
await page.waitForTimeout(1200)
if (await page.locator('input[type=password]').count()) {
  await page.locator('input[type=password]').fill('demo-pass')
  await page.keyboard.press('Enter')
  await page.waitForTimeout(1500)
}
const clearOverlays = async () => {
  await page.evaluate(() => {
    for (const sel of ['.up-overlay', '.welcome-overlay', '.ug-overlay', '.plan-panel']) {
      document.querySelectorAll(sel).forEach(e => e.remove())
    }
  })
}
await clearOverlays()
await page.addStyleTag({ content: '.plan-panel,.up-overlay,.welcome-overlay,.ug-overlay,.plan-panel{display:none!important}' })

// seed
const seed = async (name, graph) => {
  const r = await page.evaluate(async ({ name, graph }) => {
    const resp = await fetch('/api/workflows', { method:'POST', headers:{'Content-Type':'application/json'}, body: JSON.stringify({ name, graph }) })
    return { ok: resp.ok, status: resp.status, text: await resp.text() }
  }, { name, graph })
  if (!r.ok) throw new Error(`seed ${name} ${r.status} ${r.text}`)
  return JSON.parse(r.text).id
}
step('seed')
// 清掉上一轮留下的流程，截图里不要出现重复卡片
await page.evaluate(async () => {
  const list = await (await fetch('/api/workflows')).json()
  for (const wf of list.workflows || []) {
    await fetch(`/api/workflows/${wf.id}`, { method: 'DELETE' })
  }
})
for (const [name, g] of [['需求评审',LINEAR],['内容生产',BRANCH],['并行评审',PARALLEL],['发布确认',CONFIRM],['需求澄清',ASK],['长任务演示',SLOW],['待配置流程',BROKEN]]) {
  await seed(name, g)
}

const openTab = async () => {
  if (await page.locator('.workflow-list').isVisible().catch(() => false)) return
  await page.locator('[data-tab="workflow"]:visible').first().click()
  await page.locator('.workflow-list').waitFor({ state: 'visible', timeout: 15000 })
}
const openFlow = async (name) => {
  await page.locator('.workflow-card').filter({ hasText: name }).first().click()
  await page.locator('.wf-canvas-shell').waitFor({ state: 'visible', timeout: 15000 })
  await page.waitForTimeout(900)
}
const startRun = async () => {
  await page.locator('[data-action="workflow-run"]').click()
  await page.locator('[data-action="workflow-run-start"]').click()
  await page.locator('.wf-run-panel').waitFor({ state: 'visible', timeout: 20000 })
}

try {
  step('01 list')
  await openTab()
  await shot('01-workflow-list')

  step('02 templates')
  await page.locator('[data-action="workflow-new"]').click()
  await page.locator('.workflow-template-card').first().waitFor({ state: 'visible' })
  await shot('02-template-picker')
  await page.keyboard.press('Escape')
  await page.waitForTimeout(500)

  step('03 canvas')
  await openFlow('内容生产')
  await shot('03-canvas-branch')
  const nodeCount = await page.locator('.wf-node').count()
  console.log('NODES', nodeCount, await page.locator('.wf-node').allTextContents())

  step('04 inspector agent')
  await page.locator('.wf-node').filter({ hasText: '选题' }).first().click()
  await page.locator('.wf-inspector').waitFor({ state: 'visible' })
  await shot('04-inspector-agent')

  step('05 inspector script')
  await page.locator('.wf-node').filter({ hasText: '发布检查' }).first().click()
  await shot('05-inspector-script')

  step('06 edge')
  await page.locator('.vue-flow__edge').first().click({ force: true }).catch(e => console.log('EDGE CLICK FAIL', e.message.slice(0,80)))
  await shot('06-edge-or-canvas')

  step('07 issues')
  await page.locator('[data-action="workflow-back"]').click()
  await page.locator('.workflow-list').waitFor({ state: 'visible', timeout: 15000 })
  await openFlow('待配置流程')
  await page.locator('[data-action="workflow-check"]').click()
  await page.locator('[data-role="workflow-issues"]').waitFor({ state: 'visible', timeout: 10000 })
  await shot('07-issues')
  await page.locator('.wf-issue-close').click()
  await page.waitForTimeout(300)
  await page.locator('[data-action="workflow-back"]').click()
  await page.locator('.workflow-list').waitFor({ state: 'visible', timeout: 15000 })

  step('08-11 run')
  await openFlow('长任务演示')
  await page.locator('[data-action="workflow-run"]').click()
  await page.locator('[data-action="workflow-run-start"]').waitFor({ state: 'visible' })
  await shot('08-run-dialog')
  await page.locator('[data-action="workflow-run-start"]').click()
  await page.locator('.wf-run-panel').waitFor({ state: 'visible', timeout: 20000 })
  await page.waitForTimeout(1200)
  await shot('09-run-running')
  await page.locator('.wf-run-status-text').filter({ hasText: /Completed|已完成/ }).waitFor({ timeout: 60000 })
  await shot('10-run-completed')
  await page.locator('[data-action="workflow-structure"]').click()
  await page.locator('.wf-structure').waitFor({ state: 'visible' })
  await shot('11-run-structure')
  await page.locator('[data-action="workflow-structure"]').click()
  await page.waitForTimeout(800)
  await shot('12-session-list')

  step('13-16 confirm')
  await openTab()
  await openFlow('发布确认')
  await startRun()
  await page.locator('.wf-run-status-text').filter({ hasText: /Waiting for approval|待你确认/ }).waitFor({ timeout: 60000 })
  const card1 = page.locator('[data-role="workflow-confirm-card"]').first()
  await card1.waitFor({ state: 'visible', timeout: 15000 })
  await shot('13-confirm-pending')
  await card1.locator('[data-action="workflow-confirm-reject"]').click()
  await card1.locator('[data-role="workflow-confirm-comment"]').waitFor({ state: 'visible' })
  await card1.locator('[data-role="workflow-confirm-comment"]').fill('发布说明里缺少回滚步骤，请补上。')
  await shot('14-confirm-reject-form')
  await card1.locator('[data-action="workflow-confirm-reject-submit"]').click()
  await page.waitForTimeout(1500)
  const titles = await page.locator('[data-role="workflow-confirm-card"] .wf-confirm-title').allTextContents()
  console.log('CARDS AFTER REJECT', titles)
  await page.locator('.wf-run-status-text').filter({ hasText: /Waiting for approval|待你确认/ }).waitFor({ timeout: 60000 })
  await page.waitForFunction(() => document.querySelectorAll('[data-role="workflow-confirm-card"]').length >= 2, null, { timeout: 20000 }).catch(()=>{})
  await shot('15-confirm-budget')
  const card2 = page.locator('[data-role="workflow-confirm-card"]').last()
  const card2Title = await card2.locator('.wf-confirm-title').textContent().catch(()=>null)
  console.log('CARD2 TITLE', card2Title)

  step('17-18 ask')
  await openTab()
  await openFlow('需求澄清')
  await startRun()
  await page.locator('.wf-run-status-text').filter({ hasText: /Waiting for your answer|等你回答/ }).waitFor({ timeout: 60000 })
  const ask = page.locator('.ask-question-view').first()
  await ask.waitFor({ state: 'visible', timeout: 15000 })
  await ask.locator('.ask-question-option').first().click()
  await shot('17-ask-card')
  await ask.locator('.ask-question-submit').click()
  await page.locator('.wf-run-status-text').filter({ hasText: /Completed|已完成/ }).waitFor({ timeout: 60000 })
  await shot('18-ask-answered')

  step('19 task form')
  await page.goto('/')
  await clearOverlays()
  await page.locator('[data-tab="tasks"]').first().click()
  await page.waitForTimeout(800)
  const createBtn = page.locator('[data-action="task-empty-create"], .create-btn').first()
  await createBtn.click()
  await page.waitForTimeout(800)
  // 首次进入任务页会先弹「用 AI 建任务」的引导；点「我要手动创建」才进表单。
  if (await page.locator('.tch-desc').count()) {
    await page.locator('.modal-footer .fbtn-primary').last().click()
    await page.waitForTimeout(1000)
  }
  const kindCount = await page.locator('[data-target-kind="workflow"]').count()
  console.log('KIND COUNT', kindCount, (await page.locator('body').innerText()).slice(0, 200))
  await shot('19a-task-page')
  if (kindCount) {
    await page.locator('[data-target-kind="workflow"]').click()
    await page.locator('.menu-select').first().click()
    await page.locator('.menu-select-item').filter({ hasText: '需求评审' }).first().click()
    await page.locator('input').first().fill('每日需求评审')
    await shot('19-task-form-workflow')
  }

  step('20 settings')
  await page.locator('[data-tab="settings"]').first().click()
  await page.waitForTimeout(800)
  const cat = page.locator('[data-category="workflow"]')
  console.log('CAT', await cat.count())
  if (await cat.count()) {
    await cat.click()
    await page.waitForTimeout(600)
    await shot('20-settings-workflow')
  }

  step('21-23 narrow')
  await page.setViewportSize({ width: 390, height: 844 })
  await openTab()
  await shot('21-narrow-list')
  await openFlow('内容生产')
  await shot('22-narrow-canvas')
  await page.locator('[data-action="workflow-back"]').click()
  await page.locator('.workflow-list').waitFor({ state: 'visible', timeout: 15000 })
  await openFlow('需求评审')
  await startRun()
  await page.waitForTimeout(5000)
  await shot('23-narrow-run')
} catch (e) {
  console.log('FAILED', e.message.slice(0, 400))
  await page.screenshot({ path: `${SHOTS}/zz-failed.png`, animations: 'disabled' }).catch(()=>{})
} finally {
  await browser.close()
}
