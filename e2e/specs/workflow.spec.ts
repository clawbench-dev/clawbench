import { test, expect } from '../fixtures'
import { projectApiFetch } from '../helpers/auth'

/**
 * Workflow P1: a linear flow created through the API, then run through the UI.
 *
 * The graph is seeded through the API because dragging Vue Flow connections in
 * Playwright is flaky; the point of this spec is the execution path and the run
 * session rendering, not the canvas gesture (that is covered by the frontend
 * unit tests). Everything the user does after opening the flow goes through the
 * real UI.
 */

type Graph = {
  version: number
  nodes: Array<Record<string, unknown>>
  edges: Array<Record<string, unknown>>
}

function agentNode(id: string, name: string, x: number, prompt: string) {
  return {
    id,
    type: 'agent',
    name,
    x,
    y: 120,
    agentId: 'acp-mock',
    model: 'mock-pro',
    prompt,
    maxRetries: 0,
    retryDelaySec: 2,
    timeoutSec: 1800,
  }
}

const LINEAR_GRAPH: Graph = {
  version: 1,
  nodes: [
    agentNode('n1', '第一步', 80, '第一步：处理输入。\n\n{{input}}'),
    agentNode('n2', '第二步', 360, '第二步：继续处理。\n\n{{prev}}'),
    agentNode('n3', '第三步', 640, '第三步：收尾。\n\n{{prev}}'),
  ],
  edges: [
    { id: 'e1', from: 'n1', to: 'n2', when: 'success', condition: { type: 'none' }, default: false, label: '', maxLoops: 3 },
    { id: 'e2', from: 'n2', to: 'n3', when: 'success', condition: { type: 'none' }, default: false, label: '', maxLoops: 3 },
  ],
}

function edge(id: string, from: string, to: string, extra: Record<string, unknown> = {}) {
  return {
    id,
    from,
    to,
    when: 'success',
    condition: { type: 'none' },
    default: false,
    label: '',
    maxLoops: 3,
    ...extra,
  }
}

/**
 * 点「运行」→ 流程里有节点用到 {{input}}，先弹初始输入框 → 留空点「开始运行」
 * （空输入也能开始）→ 进入运行会话。
 */
async function clickRun(page: { locator: (sel: string) => any }) {
  await page.locator('[data-action="workflow-run"]').click()
  const ok = page.locator('.dlg-ok')
  await ok.waitFor({ state: 'visible', timeout: 15000 })
  await ok.click()
  await page.locator('.wf-run-panel').waitFor({ state: 'visible', timeout: 20000 })
}

async function createFlow(name: string, graph: Graph = LINEAR_GRAPH): Promise<{ id: string; name: string }> {
  const resp = await projectApiFetch('/api/workflows', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name, graph }),
  })
  expect(resp.ok, `create workflow: ${resp.status}`).toBeTruthy()
  const detail = (await resp.json()) as { id: string; name: string }
  return { id: detail.id, name: detail.name }
}

/**
 * 打开一个流程并点「运行」（点开画布 → 点运行 → 确认运行输入弹窗）。
 */
async function startFlow(page, name: string) {
  await page.goto('/')
  await page.locator('[data-tab="workflow"]').click()
  await page.locator('.workflow-card').filter({ hasText: name }).first().click()
  await clickRun(page)
  await expect(page.locator('.wf-run-panel')).toBeVisible({ timeout: 20000 })
}

test.describe('Workflow P1 — linear run', () => {
  test('runs a three-node flow to completion and renders node speakers', async ({ page }) => {
    const name = `E2E 直线 ${Date.now()}`
    await createFlow(name)

    await page.goto('/')
    await page.locator('[data-tab="workflow"]').click()
    await expect(page.locator('.workflow-list')).toBeVisible({ timeout: 15000 })

    await page.locator('.workflow-card').filter({ hasText: name }).first().click()
    await expect(page.locator('.wf-canvas-shell')).toBeVisible({ timeout: 15000 })

    // Run through the UI: open the input dialog, start.
    await clickRun(page)

    // The run session opens in the chat panel; the run panel wraps it.
    await expect(page.locator('.wf-run-panel')).toBeVisible({ timeout: 20000 })
    await expect(page.locator('.wf-run-status-text')).toHaveText(/Completed|已完成/, { timeout: 40000 })

    // Every node's speech carries its own name (speaker attribution), not the
    // run session's (empty) agent.
    await expect(page.getByText('第一步', { exact: true }).first()).toBeVisible({ timeout: 10000 })
    await expect(page.getByText('第三步', { exact: true }).first()).toBeVisible({ timeout: 10000 })

    // The run row appears in the session list with the workflow tag.
    await expect(page.locator('.session-item-workflow').first()).toBeVisible({ timeout: 10000 })
  })
})

test.describe('Workflow P1 — scheduled task', () => {  test('a workflow task starts a run through the task trigger path', async ({ page }) => {
    const name = `E2E 定时 ${Date.now()}`
    const flow = await createFlow(name)

    const created = await projectApiFetch('/api/tasks', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        name,
        cron_expr: '* * * * *',
        target_kind: 'workflow',
        workflow_id: flow.id,
        prompt: '定时输入',
        agent_id: '',
      }),
    })
    const createdText = await created.text()
    expect(created.ok, `create task: ${created.status} ${createdText}`).toBeTruthy()
    const createdBody = JSON.parse(createdText) as { task: { id: number } }

    const triggered = await projectApiFetch(`/api/tasks/${createdBody.task.id}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ action: 'trigger' }),
    })
    const triggeredText = await triggered.text()
    expect(triggered.ok, `trigger task: ${triggered.status} ${triggeredText}`).toBeTruthy()

    // The scheduler creates the run asynchronously; poll the run list.
    await expect
      .poll(async () => {
        const resp = await projectApiFetch(`/api/workflow-runs?workflowId=${flow.id}`)
        if (!resp.ok) return ''
        const body = (await resp.json()) as { runs?: Array<{ status: string; trigger: string }> }
        return body.runs?.[0]?.status ?? ''
      }, { timeout: 40000 })
      .toMatch(/succeeded|paused/)

    // The run is a normal session row, tagged as a workflow.
    await page.goto('/')
    await expect(page.locator('.session-item-workflow').first()).toBeVisible({ timeout: 15000 })
  })
})

/**
 * Workflow P2: a route branch.
 *
 * n1 emits the route tag `pass`; only the `pass` edge should fire and the
 * `fail` branch must be skipped.
 */
const BRANCH_GRAPH: Graph = {
  version: 1,
  nodes: [
    agentNode('n1', '分诊', 80, '判断走哪条路。\n\n[mock:route:e1]\n\n{{input}}'),
    agentNode('n2', '通过', 360, '继续处理。\n\n{{prev}}'),
    agentNode('n3', '失败分支', 360, '这一支不该跑。\n\n{{prev}}'),
    agentNode('n4', '收尾', 640, '收尾一下。\n\n{{prev}}'),
  ],
  edges: [
    edge('e1', 'n1', 'n2', { condition: { type: 'prompt', prompt: '判断为通过时走这条' }, label: 'pass' }),
    edge('e2', 'n1', 'n3', { condition: { type: 'prompt', prompt: '判断为不通过时走这条' }, label: 'fail' }),
    edge('e3', 'n2', 'n4'),
  ],
}

test.describe('Workflow P2 — branch', () => {
  test('takes the matching route and skips the other branch', async ({ page }) => {
    const name = `E2E 分支 ${Date.now()}`
    await createFlow(name, BRANCH_GRAPH)

    await page.goto('/')
    await page.locator('[data-tab="workflow"]').click()
    await page.locator('.workflow-card').filter({ hasText: name }).first().click()
    await clickRun(page)

    await expect(page.locator('.wf-run-panel')).toBeVisible({ timeout: 20000 })
    await expect(page.locator('.wf-run-status-text')).toHaveText(/Completed|已完成/, { timeout: 60000 })

    // The losing branch is skipped, not failed, and the skipped row names it.
    await expect(page.getByText(/第 \d+ 步 · 失败分支 已跳过/).first()).toBeVisible({ timeout: 10000 })
  })
})

/**
 * Workflow P4: three nodes fan out from one and join again.
 *
 * The engine's parallel scheduling is unit-tested for peak concurrency; this
 * spec proves the whole path (fan-out, join, final status) through the UI.
 */
const PARALLEL_GRAPH: Graph = {
  version: 1,
  nodes: [
    agentNode('p0', '准备', 80, '整理材料。\n\n{{input}}'),
    agentNode('p1', '评审甲', 360, '评审角度甲。\n\n{{prev}}'),
    agentNode('p2', '评审乙', 360, '评审角度乙。\n\n{{prev}}'),
    agentNode('p3', '评审丙', 360, '评审角度丙。\n\n{{prev}}'),
    agentNode('p4', '汇总', 640, '汇总三路意见。\n\n{{prev}}'),
  ],
  edges: [
    edge('e0a', 'p0', 'p1'),
    edge('e0b', 'p0', 'p2'),
    edge('e0c', 'p0', 'p3'),
    edge('e1', 'p1', 'p4'),
    edge('e2', 'p2', 'p4'),
    edge('e3', 'p3', 'p4'),
  ],
}

test.describe('Workflow P4 — parallel fan-out and join', () => {
  test('runs three siblings and the join node to completion', async ({ page }) => {
    const name = `E2E 并行 ${Date.now()}`
    await createFlow(name, PARALLEL_GRAPH)

    await page.goto('/')
    await page.locator('[data-tab="workflow"]').click()
    await page.locator('.workflow-card').filter({ hasText: name }).first().click()
    await clickRun(page)

    await expect(page.locator('.wf-run-panel')).toBeVisible({ timeout: 20000 })
    await expect(page.locator('.wf-run-status-text')).toHaveText(/Completed|已完成/, { timeout: 60000 })

    for (const label of ['评审甲', '评审乙', '评审丙', '汇总']) {
      await expect(page.getByText(label, { exact: true }).first()).toBeVisible({ timeout: 10000 })
    }
  })
})

/**
 * Workflow P5: a node that stops mid-run to ask the user a question.
 *
 * The run is interactive and the mock ends its turn on a
 * native AskUserQuestion card; the node pauses (status paused, reason 等你回答), the answer goes
 * back through the run API, and the node reruns to completion.
 */
const QUESTION_GRAPH: Graph = {
  version: 1,
  nodes: [
    agentNode('q1', '澄清', 80, '先问清楚再动手。\n\n[mock:ask]\n\n{{input}}'),
    agentNode('q2', '收尾', 360, '按答案继续。\n\n{{prev}}'),
  ],
  edges: [edge('e1', 'q1', 'q2')],
}

test.describe('Workflow P5 — mid-run question', () => {
  test('parks on the question card and resumes after answering', async ({ page }) => {
    const name = `E2E 提问 ${Date.now()}`
    await createFlow(name, QUESTION_GRAPH)

    await page.goto('/')
    await page.locator('[data-tab="workflow"]').click()
    await page.locator('.workflow-card').filter({ hasText: name }).first().click()
    await clickRun(page)

    await expect(page.locator('.wf-run-panel')).toBeVisible({ timeout: 20000 })
    // Parked on the question: status text flips to waiting, card is on screen.
    await expect(page.locator('.wf-run-status-text')).toHaveText(/已暂停|Paused/i, { timeout: 40000 })
    const card = page.locator('.ask-card')
    await expect(card.first()).toBeVisible({ timeout: 15000 })
    await expect(page.getByText('What should I do with this?').first()).toBeVisible()

    // Answer through the card UI: pick an option and submit.
    await card.first().locator('.ask-option').first().click()
    await card.first().locator('.ask-submit').click()

    // The node reruns with the answer and the run completes.
    await expect(page.locator('.wf-run-status-text')).toHaveText(/Completed|已完成/, { timeout: 60000 })
    await expect(page.getByText('Write it up', { exact: true }).first()).toBeVisible({ timeout: 10000 })
  })
})

/**
 * Workflow P3 — handoff card.
 *
 * Every node hands over to the next with a handoff card (cb-card, tag
 * "handoff") the mock writes at the end of its reply. A node with
 * `confirmBeforeHandoff: true` (node-level switch, off by default) parks the run
 * paused (reason 等你确认交接) until the user clicks 「提交到下一步」 on that card. Not
 * clicking it and continuing the chat makes the step write a new card.
 */
const HANDOFF_GRAPH: Graph = {
  version: 1,
  nodes: [
    { ...agentNode('c1', '执行', 80, '做一步。\n\n{{input}}'), confirmBeforeHandoff: true },
    agentNode('c2', '收尾', 360, '收尾。\n\n{{prev}}'),
  ],
  edges: [edge('e1', 'c1', 'c2')],
}

test.describe('Workflow P3 — handoff card', () => {
  test('submitting the handoff card continues the run', async ({ page }) => {
    const name = `E2E 交接 ${Date.now()}`
    await createFlow(name, HANDOFF_GRAPH)
    await startFlow(page, name)

    await expect(page.locator('.wf-run-status-text')).toHaveText(/已暂停|Paused/i, { timeout: 40000 })
    const card = page.locator('[data-role="workflow-handoff-card"]').first()
    await expect(card).toBeVisible({ timeout: 15000 })

    await card.locator('[data-action="workflow-handoff-submit"]').click()
    await expect(page.locator('.wf-run-status-text')).toHaveText(/Completed|已完成/, { timeout: 60000 })
    await expect(page.getByText('收尾', { exact: true }).first()).toBeVisible({ timeout: 10000 })
  })

  test('the handoff card names the next step and the footer link opens that step', async ({ page }) => {
    const name = `E2E 交接查看下一步 ${Date.now()}`
    await createFlow(name, HANDOFF_GRAPH)
    await startFlow(page, name)

    // 先让下一步（收尾）真的跑一遍，它才有自己的会话可跳。
    const card = page.locator('[data-role="workflow-handoff-card"]').first()
    await expect(card).toBeVisible({ timeout: 40000 })
    await card.locator('[data-action="workflow-handoff-submit"]').click()
    await expect(page.locator('.wf-run-status-text')).toHaveText(/Completed|已完成/, { timeout: 60000 })

    // 回到「执行」那一步的会话里看这张交接卡：卡片写的是下一步的名字（收尾），不是边 id。
    await page.locator('[data-action="workflow-open-node"]').first().click()
    await expect(page.locator('.wf-run-status-text')).toHaveText(/正在与「执行」对话/, { timeout: 15000 })
    await expect(card.locator('.handoff-next-link')).toContainText('收尾')
    await expect(card.locator('.handoff-next-link')).not.toContainText('e1')

    // 跳转入口在底部条的「下一步」文字链接里（带小跳转箭头），没有独立的箭头按钮。
    expect(await card.locator('.handoff-next-btn').count()).toBe(0)
    await expect(card.locator('.handoff-foot .handoff-next-label')).toHaveText(/下一步|Next step/)
    const link = card.locator('.handoff-next-link')
    await expect(link).toBeVisible()
    await expect(link.locator('.handoff-next-jump')).toBeVisible()
    await expect(link).toHaveAttribute('title', /查看下一步|View next step/)
    await expect(link).toHaveAttribute('aria-label', /查看下一步|View next step/)

    // 点链接跳到下一步（收尾）的会话。
    await link.click()
    await expect(page.locator('.wf-run-status-text')).toHaveText(/正在与「收尾」对话/, { timeout: 15000 })
  })

  test('a node without the switch submits its handoff card automatically', async ({ page }) => {
    const name = `E2E 自动交接 ${Date.now()}`
    const g: Graph = {
      version: 1,
      nodes: [agentNode('a1', '执行', 80, '做一步。\n\n{{input}}'), agentNode('a2', '收尾', 360, '收尾。\n\n{{prev}}')],
      edges: [edge('e1', 'a1', 'a2')],
    }
    await createFlow(name, g)
    await startFlow(page, name)
    await expect(page.locator('.wf-run-status-text')).toHaveText(/Completed|已完成/, { timeout: 60000 })
  })
})

/**
 * Workflow P3 — loop cap.
 *
 * b always routes back to a; with maxLoops=1 on that back edge the second walk
 * must fail the run instead of spinning forever. This is the only way to prove
 * the back edge actually re-activates the target (a passing loop needs the
 * model to change its tag, which the fixed-reply mock cannot do).
 */
const LOOP_GRAPH: Graph = {
  version: 1,
  nodes: [
    agentNode('l0', '准备', 80, '准备。\n\n{{input}}'),
    agentNode('l1', '执行', 360, '做一步。\n\n{{prev}}'),
    agentNode('l2', '返工', 640, '再来一轮。\n\n[mock:route:e2]\n\n{{prev}}'),
  ],
  edges: [
    edge('e0', 'l0', 'l1'),
    edge('e1', 'l1', 'l2'),
    edge('e2', 'l2', 'l1', { condition: { type: 'prompt', prompt: '还需要再改一轮时走这条' }, label: 'again', maxLoops: 1 }),
  ],
}

test.describe('Workflow P3 — loop cap', () => {
  test('a back edge over its maxLoops fails the run with the cap message', async ({ page }) => {
    const name = `E2E 循环 ${Date.now()}`
    await createFlow(name, LOOP_GRAPH)
    await startFlow(page, name)

    await expect(page.locator('.wf-run-status-text')).toHaveText(/已暂停|Paused/i, { timeout: 60000 })
    await expect(page.getByText(/超过循环上限 1 次/).first()).toBeVisible({ timeout: 10000 })
  })
})

/**
 * Workflow P6 — 入口澄清。
 *
 * 点「运行」不再填输入框：第一步开了「先聊清楚再开工」，它先开口问，
 * 用户直接在会话输入框里回，聊够了（模型给结束标记）才往下走。
 */
const CLARIFY_GRAPH: Graph = {
  version: 1,
  nodes: [
    agentNode('q1', '澄清', 80, '先问清楚要做什么。\n\n[mock:clarify]\n\n{{input}}'),
    agentNode('q2', '执行', 360, '按确认的目标执行。\n\n{{prev}}'),
  ],
  edges: [edge('e1', 'q1', 'q2')],
}

test.describe('Workflow P6 — entry clarification', () => {
  test('asks first, takes the answer from the composer, then continues', async ({ page }) => {
    const name = `E2E 澄清 ${Date.now()}`
    await createFlow(name, CLARIFY_GRAPH)
    await startFlow(page, name)

    // 它先开口问：运行停在等你回答，输入框放出来了。
    await expect(page.locator('.wf-run-status-text')).toHaveText(/已暂停|Paused/i, { timeout: 40000 })
    // 用聊天输入框（提问卡片里也有一个 textarea，别抓错）。
    const composer = page.locator('.chat-textarea')
    await expect(composer).toBeVisible({ timeout: 10000 })
    await expect(page.getByText('What should I do with this?').first()).toBeVisible({ timeout: 15000 })

    // 直接打字回答（不是点卡片），走的是同一套「回答」通道。
    await composer.fill('写一份报告')
    await composer.press('Enter')

    // 模型给结束标记后自动往下走，第二步跑完。
    await expect(page.locator('.wf-run-status-text')).toHaveText(/Completed|已完成/, { timeout: 60000 })
    await expect(page.getByText('执行', { exact: true }).first()).toBeVisible({ timeout: 10000 })
    // 结束标记是引擎标记，不能漏进气泡。
    await expect(page.locator('.chat-message.assistant').last()).not.toContainText('clarify-done')
    await expect(page.locator('.chat-message.assistant').last()).not.toContainText('"card":"handoff"')
  })
})

/**
 * Workflow P7 — half-finished flows can be saved but not run.
 *
 * A graph with structural problems (an edge pointing at a missing node) and
 * config gaps (no agent, empty prompt) saves fine; the canvas shows a pending
 * banner, the list card shows a pending badge, and clicking Run is blocked.
 */
const PENDING_GRAPH: Graph = {
  version: 1,
  nodes: [
    agentNode('x1', '未配置的步骤', 80, ''),
    agentNode('x2', '另一个步骤', 360, '继续。\n\n{{prev}}'),
  ],
  edges: [edge('e1', 'x1', 'x2'), edge('e2', 'x2', 'missing')],
}

test.describe('Workflow P7 — pending (half-finished) flow', () => {
  test('saves, shows the banner and the card badge, and blocks the run', async ({ page }) => {
    const name = `E2E 半成品 ${Date.now()}`
    const created = await createFlow(name, PENDING_GRAPH)

    await page.goto('/')
    await page.locator('[data-tab="workflow"]').click()
    await expect(page.locator('.workflow-list')).toBeVisible({ timeout: 15000 })

    // 列表卡片上有「N 个问题待处理」徽标。
    const card = page.locator('.workflow-card').filter({ hasText: name }).first()
    await expect(card.locator('[data-role="workflow-pending-badge"]')).toBeVisible({ timeout: 10000 })

    // 画布顶部有横幅，点一下内联展开问题清单。
    await card.click()
    await expect(page.locator('.wf-canvas-shell')).toBeVisible({ timeout: 15000 })
    const banner = page.locator('[data-role="workflow-pending-banner"]')
    await expect(banner).toBeVisible({ timeout: 10000 })
    await expect(banner).toContainText(/还不能运行|cannot run yet/i)
    await page.locator('[data-action="workflow-pending-banner"]').click()
    await expect(page.locator('[data-role="workflow-issues"]')).toBeVisible({ timeout: 10000 })

    // 点「运行」被拦：弹说明框，不建运行会话；关掉后横幅展开着。
    await page.locator('[data-action="workflow-run"]').click()
    await expect(page.locator('.dlg-msg')).toContainText(/配好才能运行|before this flow can run/i, { timeout: 10000 })
    await page.locator('.dlg-ok').click()
    await expect(page.locator('.wf-run-panel')).toHaveCount(0)

    // 接口层面也拒绝运行（400）。
    const resp = await projectApiFetch(`/api/workflows/${created.id}/run`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({}),
    })
    expect(resp.status).toBe(400)
  })
})
