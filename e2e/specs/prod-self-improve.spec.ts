import { mkdirSync, rmSync, writeFileSync } from 'fs'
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

/**
 * Re-seed a managed skill so the suite is repeatable after a run.
 *
 * NOTE: the panel's review queue (pending / agreed / rejected tabs) is gone —
 * the learner writes as it goes — so this spec no longer seeds suggestion
 * records. It only asserts what still exists (panel opens, skill tab lists the
 * managed skill, settings page). Extend against the 记忆 / 技能 panel (grouped
 * lists, edit one line, delete → restore, clear) when the walkthrough is next
 * run against a production copy.
 */
function seed(): void {
  const root = join(DATA_DIR, 'self-improve')
  rmSync(join(root, 'skills', `p${PROJECT_ID}`, 'prod-e2e'), { recursive: true, force: true })
  mkdirSync(join(root, 'skills', `p${PROJECT_ID}`, 'prod-e2e'), { recursive: true })
  writeFileSync(join(root, 'skills', `p${PROJECT_ID}`, 'prod-e2e', 'SKILL.md'), SKILL)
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

  test('真实项目：记忆与技能两个页签', async ({ page }) => {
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
    // Only the 记忆 and 技能 tabs remain (the review queue was removed).
    await expect(page.locator('.si-tabs .seg-btn')).toHaveCount(2)
    await expect(page.locator('.si-tabs .seg-btn[data-tab="memory"]')).toBeVisible()
    await page.screenshot({ path: 'test-results/prod-self-improve-memory.png', fullPage: true })

    await page.locator('.si-tabs .seg-btn[data-tab="skill"]').click()
    await expect(page.locator('[data-skill="prod-e2e"]')).toBeVisible()
    // 历史功能已下线：卡片上没有「看历史」入口。
    await expect(page.locator('[data-action="open-skill-history"]')).toHaveCount(0)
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
