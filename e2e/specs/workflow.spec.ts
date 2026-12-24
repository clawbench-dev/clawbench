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
    allowQuestion: false,
    maxRetries: 0,
    retryDelaySec: 2,
    timeoutSec: 1800,
    confirm: { enabled: false },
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

function scriptNode(id: string, name: string, x: number, script: string) {
  return {
    id,
    type: 'script',
    name,
    x,
    y: 120,
    scriptLanguage: 'shell',
    script,
    allowQuestion: false,
    maxRetries: 0,
    retryDelaySec: 2,
    timeoutSec: 120,
    confirm: { enabled: false },
  }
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
    await page.locator('[data-action="workflow-run"]').click()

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
      .toMatch(/succeeded|failed/)

    // The run is a normal session row, tagged as a workflow.
    await page.goto('/')
    await expect(page.locator('.session-item-workflow').first()).toBeVisible({ timeout: 15000 })
  })
})

/**
 * Workflow P2: a route branch plus a script node.
 *
 * n1 emits the route tag `pass`; only the `pass` edge should fire, the `fail`
 * branch (a script node) must be skipped, and the script on the winning branch
 * must actually run (its system message carries the exit code).
 */
const BRANCH_GRAPH: Graph = {
  version: 1,
  nodes: [
    agentNode('n1', '分诊', 80, '判断走哪条路。\n\n[mock:route:pass]\n\n{{input}}'),
    agentNode('n2', '通过', 360, '继续处理。\n\n{{prev}}'),
    scriptNode('n3', '失败分支', 360, 'echo should-not-run'),
    scriptNode('n4', '收尾脚本', 640, 'echo e2e-script-ok'),
  ],
  edges: [
    edge('e1', 'n1', 'n2', { condition: { type: 'route', values: ['pass'] }, label: 'pass' }),
    edge('e2', 'n1', 'n3', { condition: { type: 'route', values: ['fail'] }, label: 'fail' }),
    edge('e3', 'n2', 'n4'),
  ],
}

test.describe('Workflow P2 — branch + script', () => {
  test('takes the matching route, skips the other branch and runs the script', async ({ page }) => {
    const name = `E2E 分支 ${Date.now()}`
    await createFlow(name, BRANCH_GRAPH)

    await page.goto('/')
    await page.locator('[data-tab="workflow"]').click()
    await page.locator('.workflow-card').filter({ hasText: name }).first().click()
    await page.locator('[data-action="workflow-run"]').click()

    await expect(page.locator('.wf-run-panel')).toBeVisible({ timeout: 20000 })
    await expect(page.locator('.wf-run-status-text')).toHaveText(/Completed|已完成/, { timeout: 60000 })

    // The losing branch is skipped, not failed, and the skipped row names it.
    await expect(page.getByText(/第 \d+ 步 · 失败分支 已跳过/).first()).toBeVisible({ timeout: 10000 })
    // The script on the winning branch ran (exit code 0 in its system message).
    await expect(page.getByText(/脚本「收尾脚本」退出码 0/).first()).toBeVisible({ timeout: 10000 })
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
    await page.locator('[data-action="workflow-run"]').click()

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
 * The node runs interactive (allowQuestion) and the mock ends its turn on a
 * native AskUserQuestion card; the run parks in waiting_input, the answer goes
 * back through the run API, and the node reruns to completion.
 */
const QUESTION_GRAPH: Graph = {
  version: 1,
  nodes: [
    { ...agentNode('q1', '澄清', 80, '先问清楚再动手。\n\n[mock:ask]\n\n{{input}}'), allowQuestion: true },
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
    await page.locator('[data-action="workflow-run"]').click()

    await expect(page.locator('.wf-run-panel')).toBeVisible({ timeout: 20000 })
    // Parked on the question: status text flips to waiting, card is on screen.
    await expect(page.locator('.wf-run-status-text')).toHaveText(/等你回答|Waiting/i, { timeout: 40000 })
    const card = page.locator('.ask-question-view')
    await expect(card.first()).toBeVisible({ timeout: 15000 })
    await expect(page.getByText('What should I do with this?').first()).toBeVisible()

    // Answer through the card UI: pick an option and submit.
    await card.first().locator('.ask-question-option').first().click()
    await card.first().locator('.ask-question-submit').click()

    // The node reruns with the answer and the run completes.
    await expect(page.locator('.wf-run-status-text')).toHaveText(/Completed|已完成/, { timeout: 60000 })
    await expect(page.getByText('Write it up', { exact: true }).first()).toBeVisible({ timeout: 10000 })
  })
})

/**
 * Workflow P3 — confirmation point.
 *
 * A node with `confirm.enabled` parks the run in waiting_approval and writes a
 * WorkflowConfirm card. Approving records the decision on the card and lets the
 * run continue; rejecting picks an upstream step right on the card and sends the
 * flow back to it, which reruns and asks for confirmation again.
 */
const CONFIRM_GRAPH: Graph = {
  version: 1,
  nodes: [
    agentNode('c1', '执行', 80, '做一步。\n\n{{input}}'),
    { ...agentNode('c2', '收尾', 360, '收尾。\n\n{{prev}}'), confirm: { enabled: false } },
  ],
  edges: [edge('e1', 'c1', 'c2')],
}
CONFIRM_GRAPH.nodes[0].confirm = { enabled: true }

const REWORK_GRAPH: Graph = {
  version: 1,
  nodes: [
    agentNode('r0', '准备', 80, '准备材料。\n\n{{input}}'),
    { ...agentNode('r1', '评审', 360, '评审材料。\n\n{{prev}}'), confirm: { enabled: true } },
    agentNode('r2', '收尾', 640, '收尾。\n\n{{prev}}'),
  ],
  edges: [edge('e1', 'r0', 'r1'), edge('e2', 'r1', 'r2')],
}

async function startFlow(page, name: string) {
  await page.goto('/')
  await page.locator('[data-tab="workflow"]').click()
  await page.locator('.workflow-card').filter({ hasText: name }).first().click()
  await page.locator('[data-action="workflow-run"]').click()
  await expect(page.locator('.wf-run-panel')).toBeVisible({ timeout: 20000 })
}

test.describe('Workflow P3 — confirm point', () => {
  test('approving continues the run and the card shows the decision', async ({ page }) => {
    const name = `E2E 确认 ${Date.now()}`
    await createFlow(name, CONFIRM_GRAPH)
    await startFlow(page, name)

    await expect(page.locator('.wf-run-status-text')).toHaveText(/待你确认|Waiting for approval/i, { timeout: 40000 })
    const card = page.locator('[data-role="workflow-confirm-card"]').first()
    await expect(card).toBeVisible({ timeout: 15000 })
    await expect(card.getByText('「执行」完成，等你确认').first()).toBeVisible()

    await card.locator('[data-action="workflow-confirm-approve"]').click()
    // The card must flip to the handled state without a reload (the panel
    // reloads history after a confirm submit).
    await expect(card.locator('[data-action="approve"]')).toBeVisible({ timeout: 15000 })
    await expect(page.locator('.wf-run-status-text')).toHaveText(/Completed|已完成/, { timeout: 60000 })
    await expect(page.getByText('收尾', { exact: true }).first()).toBeVisible({ timeout: 10000 })
  })

  test('rejecting with a comment sends the flow back and asks again', async ({ page }) => {
    const name = `E2E 打回 ${Date.now()}`
    await createFlow(name, REWORK_GRAPH)
    await startFlow(page, name)

    await expect(page.locator('.wf-run-status-text')).toHaveText(/待你确认|Waiting for approval/i, { timeout: 40000 })
    const card = page.locator('[data-role="workflow-confirm-card"]').first()
    await expect(card).toBeVisible({ timeout: 15000 })

    await card.locator('[data-action="workflow-confirm-reject"]').click()
    // 打回目标由用户当场选：候选是上游专家步骤，默认选中第一个（这里只有「准备」）。
    await expect(card.locator('.menu-select')).toContainText('准备')
    await card.locator('[data-role="workflow-confirm-comment"]').fill('请补充测试')
    await card.locator('[data-action="workflow-confirm-reject-submit"]').click()

    // The comment lands as a user message, the upstream node reruns and the
    // confirm point parks the run again.
    await expect(page.getByText('请补充测试').first()).toBeVisible({ timeout: 20000 })
    await expect(page.locator('.wf-run-status-text')).toHaveText(/待你确认|Waiting for approval/i, { timeout: 60000 })
    await expect(page.locator('[data-role="workflow-confirm-card"]')).toHaveCount(2, { timeout: 20000 })

    // Approve the second round and finish.
    await page.locator('[data-role="workflow-confirm-card"]').last().locator('[data-action="workflow-confirm-approve"]').click()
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
    agentNode('l2', '返工', 640, '再来一轮。\n\n[mock:route:again]\n\n{{prev}}'),
  ],
  edges: [
    edge('e0', 'l0', 'l1'),
    edge('e1', 'l1', 'l2'),
    edge('e2', 'l2', 'l1', { condition: { type: 'route', values: ['again'] }, label: 'again', maxLoops: 1 }),
  ],
}

test.describe('Workflow P3 — loop cap', () => {
  test('a back edge over its maxLoops fails the run with the cap message', async ({ page }) => {
    const name = `E2E 循环 ${Date.now()}`
    await createFlow(name, LOOP_GRAPH)
    await startFlow(page, name)

    await expect(page.locator('.wf-run-status-text')).toHaveText(/Failed|失败/, { timeout: 60000 })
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
    { ...agentNode('q1', '澄清', 80, '先问清楚要做什么。\n\n[mock:clarify]\n\n{{input}}'), allowQuestion: true },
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
    await expect(page.locator('.wf-run-status-text')).toHaveText(/等你回答|Waiting for your answer/i, { timeout: 40000 })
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
  })
})
