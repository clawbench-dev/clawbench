import { mkdirSync, readFileSync, rmSync, writeFileSync } from 'fs'
import { join } from 'path'
import { test, expect } from '../fixtures/prod-auth.fixture'

/**
 * 生产库副本上的真实端到端演练。
 *
 * 这不是 mock 环境：数据库是生产 ClawBench.db 的在线备份（`sqlite3 .backup`），
 * 项目表、会话、技能、提供商都来自真实数据；配置是生产 config.yaml 的副本，
 * 只改了端口/密码，并把 TLS / SSH / FRP / 端口转发 / 推送 / proxy 关掉。
 *
 * 服务不由此 spec 启停（生产库很大，必须由人显式起）：
 *   ./clawbench --port 20556 --data-dir /tmp/clawbench-prod-e2e
 *
 * 运行：
 *   E2E_BASE_URL=http://127.0.0.1:20556 E2E_PASSWORD=prod-e2e-pass \
 *     npx playwright test prod-self-improve.spec.ts --config e2e/playwright-prod.config.ts
 *
 * 注意：副本配置里必须把 `chat.auto_continue_enabled` 设为 false。否则启动时
 * 「重启恢复」会把备份里正在跑的那一轮当成中断回合，自动续跑，派生出一个
 * 真智能体（实测会真的执行命令）。
 */

// This walkthrough needs a prepared copy of the production data dir AND a
// running instance on E2E_BASE_URL. It must not run in the normal suite (it
// would hit a port nobody started) — run it explicitly, see the header above.
test.skip(!process.env.E2E_BASE_URL, 'set E2E_BASE_URL to run the production-copy walkthrough')

const DATA_DIR = process.env.PROD_E2E_DATA_DIR || '/tmp/clawbench-prod-e2e'
const PROJECT = process.env.PROD_E2E_PROJECT || '/home/xulongzhe/projects/clawbench'
const PROJECT_ID = Number(process.env.PROD_E2E_PROJECT_ID || '1')

const SKILL = `---
name: prod-e2e
description: ClawBench 开发约定（生产库演练）
---

# ClawBench 开发约定

## 构建

- 前端产物必须叫 .clawbench-web/

## 测试

- 跑全量测试前先评估成本
- 单元测试文件放在代码旁边
`

/** Re-seed the four review states so the suite is repeatable after a run. */
function seed(): void {
  const root = join(DATA_DIR, 'self-improve')
  rmSync(join(root, 'skills', `p${PROJECT_ID}`, 'prod-e2e'), { recursive: true, force: true })
  rmSync(join(root, 'history', `p${PROJECT_ID}`, 'prod-e2e'), { recursive: true, force: true })
  for (const id of ['prod-e2e-pending', 'prod-e2e-guess', 'prod-e2e-agreed', 'prod-e2e-rejected']) {
    rmSync(join(root, 'suggestions', `${id}.json`), { force: true })
  }
  mkdirSync(join(root, 'skills', `p${PROJECT_ID}`, 'prod-e2e'), { recursive: true })
  mkdirSync(join(root, 'history', `p${PROJECT_ID}`, 'prod-e2e'), { recursive: true })
  mkdirSync(join(root, 'suggestions'), { recursive: true })

  const older = SKILL.replace('- 单元测试文件放在代码旁边\n', '')
  writeFileSync(join(root, 'skills', `p${PROJECT_ID}`, 'prod-e2e', 'SKILL.md'), SKILL)
  const versions = [
    { id: '20261201-030000-aaaaaa', at: '2026-12-01T03:00:00Z', summary: '最初创建', kind: 'initial', content: older },
    { id: '20261210-030000-bbbbbb', at: '2026-12-10T03:00:00Z', summary: '补了测试文件放置的规则', kind: 'apply', content: SKILL },
  ]
  for (const v of versions) {
    writeFileSync(join(root, 'history', `p${PROJECT_ID}`, 'prod-e2e', `${v.id}.md`), v.content)
    writeFileSync(join(root, 'history', `p${PROJECT_ID}`, 'prod-e2e', `${v.id}.json`), JSON.stringify({
      id: v.id, skill: 'prod-e2e', scope: 'project', projectId: PROJECT_ID, at: v.at, summary: v.summary, kind: v.kind,
    }, null, 2))
  }

  const suggestions = [
    {
      id: 'prod-e2e-pending', projectId: PROJECT_ID, scope: 'project', skill: 'prod-e2e',
      section: '测试', problem: '没写测试文件放在哪', desired: '单元测试文件放在代码旁边，不要集中到单独的 test 目录',
      evidence: '12/13 的对话里说过两次', confidence: 'fact', status: 'pending', createdAt: '2026-12-12T03:10:00Z',
    },
    {
      id: 'prod-e2e-guess', projectId: PROJECT_ID, scope: 'project', skill: 'prod-e2e',
      section: '沟通', problem: '解释太长', desired: '先给结论再解释', evidence: '只是推断',
      confidence: 'guess', status: 'pending', createdAt: '2026-12-11T03:11:00Z',
    },
    {
      id: 'prod-e2e-agreed', projectId: PROJECT_ID, scope: 'project', skill: 'prod-e2e',
      section: '发布', problem: '没写发布前要跑什么', desired: '发布前先跑 pre-push 检查',
      evidence: '12/10 的对话', confidence: 'fact', status: 'agreed',
      createdAt: '2026-12-10T03:10:00Z', decidedAt: '2026-12-10T09:00:00Z',
    },
    {
      id: 'prod-e2e-rejected', projectId: PROJECT_ID, scope: 'project', skill: 'prod-e2e',
      section: '环境', problem: '项目里别用 pnpm', desired: '一律用 npm',
      evidence: '没有证据', confidence: 'fact', status: 'rejected',
      createdAt: '2026-12-09T03:10:00Z', decidedAt: '2026-12-09T09:00:00Z',
      rejectReason: '环境问题，不是经验',
    },
  ]
  for (const s of suggestions) {
    writeFileSync(join(root, 'suggestions', `${s.id}.json`), JSON.stringify(s, null, 2))
  }
  writeFileSync(join(root, 'state.json'), JSON.stringify({
    at: '2026-12-13T03:12:00Z', status: 'ok', suggestions: 4, applied: 0, durationMs: 12000,
  }, null, 2))
}

async function openSelfImprove(page: import('@playwright/test').Page): Promise<void> {
  await page.waitForFunction(
    () => !!document.querySelector('.dock-btn[data-tab="selfimprove"], .dock-overflow-btn'),
    undefined,
    { timeout: 30000 },
  )
  const tab = page.locator('.dock-btn[data-tab="selfimprove"]').filter({ visible: true }).first()
  if (await tab.isVisible().catch(() => false)) {
    await tab.click()
    return
  }
  await page.locator('.dock-overflow-btn').filter({ visible: true }).first().click()
  await page.locator('.dock-overflow-item[data-tab="selfimprove"]').filter({ visible: true }).first().click()
}

test.describe.configure({ mode: 'serial' })

test.describe('生产库副本 · 自我提升', () => {
  test.beforeAll(() => seed())

  test('真实项目：审阅、采纳/撤回、历史对比、回退', async ({ page }) => {
    await page.goto('/')

    // 把作用域切到真实项目；顺带确认这个库里真有历史会话（不是空库）。
    const project = await page.evaluate(async (path) => {
      const r = await fetch('/api/project', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ path }),
      })
      return { status: r.status, body: await r.json().catch(() => null) }
    }, PROJECT)
    expect(project.status, JSON.stringify(project)).toBe(200)
    expect(project.body?.path).toBe(PROJECT)

    const sessions = await page.evaluate(async () => {
      const r = await fetch('/api/ai/sessions')
      const body = await r.json().catch(() => null)
      return Array.isArray(body) ? body.length : (body?.sessions?.length ?? 0)
    })
    expect(sessions, '生产副本里应当有真实会话').toBeGreaterThan(0)

    await openSelfImprove(page)
    await expect(page.locator('.si-panel')).toBeVisible()

    // 计数来自真实项目作用域，而不是全局。
    await expect(page.locator('.si-tabs .seg-btn[data-tab="pending"]')).toContainText('2')
    await expect(page.locator('.si-tabs .seg-btn[data-tab="agreed"]')).toContainText('1')
    await expect(page.locator('.si-tabs .seg-btn[data-tab="rejected"]')).toContainText('1')
    await expect(page.locator('[data-suggestion-id="prod-e2e-pending"]')).toBeVisible()
    await expect(page.locator('[data-suggestion-id="prod-e2e-guess"] .si-badge.is-warn')).toBeVisible()
    await page.screenshot({ path: 'test-results/prod-self-improve-pending.png', fullPage: true })

    await page.locator('[data-suggestion-id="prod-e2e-pending"] .si-card__head').click()
    await expect(page.locator('[data-suggestion-id="prod-e2e-pending"] .si-card__detail')).toBeVisible()

    await page.locator('[data-suggestion-id="prod-e2e-pending"] [data-action="accept"]').click()
    await expect(page.locator('.si-tabs .seg-btn[data-tab="pending"]')).toContainText('1')
    await expect(page.locator('.si-tabs .seg-btn[data-tab="agreed"]')).toContainText('2')

    // 已同意：按钮可用即可，这里不点（应用会调用真实模型，额度留给手动验证）。
    await page.locator('.si-tabs .seg-btn[data-tab="agreed"]').click()
    await expect(page.locator('.si-applybar__count')).toContainText('2')
    await expect(page.locator('[data-action="apply"]')).toBeEnabled()
    await page.screenshot({ path: 'test-results/prod-self-improve-agreed.png', fullPage: true })

    await page.locator('.si-tabs .seg-btn[data-tab="rejected"]').click()
    await expect(page.locator('[data-suggestion-id="prod-e2e-rejected"] .si-reason')).toBeVisible()
    await page.locator('[data-suggestion-id="prod-e2e-rejected"] [data-action="unreject"]').click()
    await expect(page.locator('.si-tabs .seg-btn[data-tab="agreed"]')).toContainText('3')

    await page.locator('.si-tabs .seg-btn[data-tab="skill"]').click()
    await expect(page.locator('[data-skill="prod-e2e"]')).toBeVisible()
    await page.locator('[data-skill="prod-e2e"] [data-action="open-skill-history"]').click()
    await page.locator('[data-version-id="20261210-030000-bbbbbb"] .sh-row__head').click()
    await expect(page.locator('.sh-diff')).toContainText('单元测试文件放在代码旁边')
    await page.screenshot({ path: 'test-results/prod-self-improve-history.png', fullPage: true })

    await page.locator('[data-action="revert-latest"]').click()
    await page.locator('.fbtn.dlg-ok').click()
    await expect(page.locator('.fbtn.dlg-ok')).toBeHidden({ timeout: 20000 })
    // 重新打开历史，新的回退记录应当在时间线里。
    await page.locator('[data-skill="prod-e2e"] [data-action="open-skill-history"]').click()
    await expect(page.locator('[data-version-id]').first()).toBeVisible({ timeout: 20000 })
    await page.screenshot({ path: 'test-results/prod-self-improve-reverted.png', fullPage: true })

    // 回退真的改了磁盘上的文件。
    const skill = readFileSync(join(DATA_DIR, 'self-improve', 'skills', `p${PROJECT_ID}`, 'prod-e2e', 'SKILL.md'), 'utf8')
    expect(skill).not.toContain('单元测试文件放在代码旁边')
  })

  test('设置页：真实配置能读回，其它段没被吞', async ({ page }) => {
    await page.goto('/')
    const cfg = await page.evaluate(async () => {
      const r = await fetch('/api/config')
      return { status: r.status, body: await r.json() }
    })
    expect(cfg.status).toBe(200)
    for (const key of ['tls', 'skills', 'mail', 'kb', 'usage_meter', 'self_improve']) {
      expect(cfg.body, key).toHaveProperty(key)
    }
    expect(cfg.body.self_improve.enabled).toBe(true)

    const settingsBtn = page.locator('.dock-btn[data-tab="settings"]').filter({ visible: true }).first()
    if (await settingsBtn.isVisible().catch(() => false)) {
      await settingsBtn.click()
    } else {
      await page.locator('.dock-overflow-btn').filter({ visible: true }).first().click()
      await page.locator('.dock-overflow-item').filter({ hasText: /设置|settings/i }).first().click()
    }
    await page.locator('.settings-index__row').filter({ hasText: /自我提升|Self-improve/i }).first().click()
    await expect(page.locator('.selfimprove-setting')).toBeVisible()
    await page.screenshot({ path: 'test-results/prod-self-improve-settings.png', fullPage: true })
  })

  test('技能页：托管技能带「自我提升」来源', async ({ page }) => {
    await page.goto('/')
    const rows = await page.evaluate(async (path) => {
      await fetch('/api/project', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ path }),
      })
      const r = await fetch('/api/skills')
      return r.ok ? await r.json() : { error: r.status }
    }, PROJECT)
    const list = Array.isArray(rows) ? rows : (rows.skills ?? [])
    const managed = list.find((s: { name?: string }) => s.name === 'prod-e2e')
    expect(managed, JSON.stringify(rows).slice(0, 400)).toBeTruthy()
    expect(managed.source_label).toBe('self-improve')
  })
})
