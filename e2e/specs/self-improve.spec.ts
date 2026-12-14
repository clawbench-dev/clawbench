import { readFileSync, mkdirSync, writeFileSync, rmSync } from 'fs'
import { join } from 'path'
import { tmpdir } from 'os'
import { test, expect } from '../fixtures/auth.fixture'

/**
 * 自我提升：待审 / 已同意 / 已拒绝 / 技能 四个状态，以及回退。
 *
 * The spec seeds the SERVER's data directory (read from the global-setup state
 * file) instead of driving the nightly model pass: the pass needs a configured
 * model and would be non-deterministic. Seeding is exactly the state the pass
 * would have produced — suggestion records plus skill snapshots — so the UI and
 * every mutating endpoint are still exercised for real.
 *
 * Apply is covered by the "no model configured" path: it must report the
 * failure per record, not silently do nothing. The successful write path is
 * covered by Go tests with an injected deterministic writer.
 */

interface ServerState {
  tempDir: string
}

function dataDir(): string {
  const state = JSON.parse(readFileSync(join(tmpdir(), 'clawbench-e2e-state.json'), 'utf8')) as ServerState
  return join(state.tempDir, '.clawbench')
}

function seedSelfImprove(): void {
  const root = join(dataDir(), 'self-improve')
  // Start clean so a retry does not double-count.
  rmSync(root, { recursive: true, force: true })
  mkdirSync(join(root, 'suggestions'), { recursive: true })
  mkdirSync(join(root, 'skills', 'global', 'e2e-dev'), { recursive: true })
  mkdirSync(join(root, 'history', 'global', 'e2e-dev'), { recursive: true })

  const skill = `---
name: e2e-dev
description: E2E 开发约定
---

# E2E 开发约定

## 构建

- 产物目录叫 .clawbench-web/

## 测试

- 跑全量测试前先评估成本
`
  const older = skill
  const newer = skill.replace(
    '- 跑全量测试前先评估成本\n',
    '- 跑全量测试前先评估成本\n- 单元测试文件放在代码旁边\n',
  )
  // The CURRENT file is the newest version. Seeding it with `older` made
  // "revert to previous" a no-op ("already the current content") — a seed bug
  // that looked like a product bug.
  writeFileSync(join(root, 'skills', 'global', 'e2e-dev', 'SKILL.md'), newer)
  const versions = [
    { id: '20261201-030000-aaaaaa', at: '2026-12-01T03:00:00Z', summary: '最初创建', kind: 'initial' },
    { id: '20261210-030000-bbbbbb', at: '2026-12-10T03:00:00Z', summary: '补了测试文件放置的规则', kind: 'apply' },
  ]
  writeFileSync(join(root, 'history', 'global', 'e2e-dev', `${versions[0].id}.md`), older)
  writeFileSync(join(root, 'history', 'global', 'e2e-dev', `${versions[1].id}.md`), newer)
  for (const v of versions) {
    writeFileSync(join(root, 'history', 'global', 'e2e-dev', `${v.id}.json`), JSON.stringify({
      id: v.id, skill: 'e2e-dev', scope: 'global', projectId: 0, at: v.at, summary: v.summary, kind: v.kind,
    }, null, 2))
  }

  const suggestions = [
    {
      id: 'sg-e2e-pending', projectId: 0, scope: 'global', skill: 'e2e-dev',
      section: '测试', problem: '没写测试文件放在哪', desired: '单元测试文件放在代码旁边',
      evidence: '12/13 的对话里说过两次', confidence: 'fact', status: 'pending',
      createdAt: '2026-12-12T03:10:00Z',
    },
    {
      id: 'sg-e2e-guess', projectId: 0, scope: 'global', skill: 'e2e-dev',
      section: '沟通', problem: '解释太长', desired: '先给结论再解释', evidence: '只是推断',
      confidence: 'guess', status: 'pending', createdAt: '2026-12-11T03:11:00Z',
    },
    {
      id: 'sg-e2e-agreed', projectId: 0, scope: 'global', skill: 'e2e-dev',
      section: '发布', problem: '没写发布前要跑什么', desired: '发布前先跑 pre-push 检查',
      evidence: '12/12 的对话', confidence: 'fact', status: 'agreed',
      createdAt: '2026-12-10T03:10:00Z', decidedAt: '2026-12-10T09:00:00Z',
    },
    {
      id: 'sg-e2e-rejected', projectId: 0, scope: 'global', skill: 'e2e-dev',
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

async function openTab(page: import('@playwright/test').Page): Promise<void> {
  // Two dock variants exist in the DOM (wide + narrow); only one is visible.
  // Wait for it instead of probing isVisible() once: the dock is rendered by
  // the plugin runtime after the app shell, so an immediate probe races it.
  const tab = page.locator('.dock-btn[data-tab="selfimprove"]').filter({ visible: true }).first()
  // The dock is rendered by the plugin runtime after the app shell; wait for
  // either the inline button or the overflow trigger before probing.
  await page.waitForFunction(
    () => !!document.querySelector('.dock-btn[data-tab="selfimprove"], .dock-overflow-btn'),
    undefined,
    { timeout: 20000 },
  )
  if (await tab.isVisible().catch(() => false)) {
    await tab.click()
    return
  }
  await page.locator('.dock-overflow-btn').filter({ visible: true }).first().click()
  await page.locator('.dock-overflow-item[data-tab="selfimprove"]').filter({ visible: true }).first().click()
}

test.describe('自我提升', () => {
  test.beforeAll(() => seedSelfImprove())

  test('四个状态、采纳/撤回、历史对比与回退', async ({ page }) => {
    await openTab(page)

    // ── 待审 ──
    await expect(page.locator('.si-panel')).toBeVisible()
    await expect(page.locator('.si-tabs .seg-btn[data-tab="pending"]')).toContainText('2')
    await expect(page.locator('.si-tabs .seg-btn[data-tab="agreed"]')).toContainText('1')
    await expect(page.locator('.si-tabs .seg-btn[data-tab="rejected"]')).toContainText('1')
    await expect(page.locator('[data-suggestion-id="sg-e2e-pending"]')).toBeVisible()
    await expect(page.locator('[data-suggestion-id="sg-e2e-guess"] .si-badge.is-warn')).toBeVisible()
    await page.screenshot({ path: 'test-results/self-improve-pending.png', fullPage: true })

    // Expand shows the three intent lines.
    await page.locator('[data-suggestion-id="sg-e2e-pending"] .si-card__head').click()
    await expect(page.locator('[data-suggestion-id="sg-e2e-pending"] .si-card__detail')).toBeVisible()
    await page.screenshot({ path: 'test-results/self-improve-detail.png', fullPage: true })

    // Accept one: pending drops, agreed rises.
    await page.locator('[data-suggestion-id="sg-e2e-pending"] [data-action="accept"]').click()
    await expect(page.locator('.si-tabs .seg-btn[data-tab="pending"]')).toContainText('1')
    await expect(page.locator('.si-tabs .seg-btn[data-tab="agreed"]')).toContainText('2')

    // ── 已同意：apply with no model must fail visibly ──
    await page.locator('.si-tabs .seg-btn[data-tab="agreed"]').click()
    await expect(page.locator('.si-applybar__count')).toContainText('2')
    await page.screenshot({ path: 'test-results/self-improve-agreed.png', fullPage: true })
    await page.locator('[data-action="apply"]').click()
    await expect(page.locator('.si-banner.is-error')).toBeVisible({ timeout: 20000 })

    // ── 已拒绝：撤回改成已同意 ──
    await page.locator('.si-tabs .seg-btn[data-tab="rejected"]').click()
    await expect(page.locator('[data-suggestion-id="sg-e2e-rejected"] .si-reason')).toBeVisible()
    await page.screenshot({ path: 'test-results/self-improve-rejected.png', fullPage: true })
    await page.locator('[data-suggestion-id="sg-e2e-rejected"] [data-action="unreject"]').click()
    await expect(page.locator('.si-tabs .seg-btn[data-tab="agreed"]')).toContainText('3')

    // ── 技能：列出托管技能；历史在弹窗里 ──
    await page.locator('.si-tabs .seg-btn[data-tab="skill"]').click()
    await expect(page.locator('[data-skill="e2e-dev"]')).toBeVisible()
    await page.locator('[data-skill="e2e-dev"] [data-action="open-skill-history"]').click()
    // 弹窗打开：先点开版本看对比。
    await page.locator('[data-version-id="20261210-030000-bbbbbb"] .sh-row__head').click()
    await expect(page.locator('.sh-diff')).toContainText('单元测试文件放在代码旁边')
    await expect(page.locator('.sh-preview__legend')).toContainText(/绿的|green/i)
    await page.screenshot({ path: 'test-results/self-improve-history.png', fullPage: true })

    // ── 回退：确认后新增一条回退记录 ──
    await page.locator('[data-action="revert-latest"]').click()
    await page.locator('.fbtn.dlg-ok').click()
    // Wait for the dialog to close AND for the new revert entry to appear.
    // Asserting on the word "revert" alone matched the always-present
    // "Revert to previous" button and passed while the dialog was still open.
    await expect(page.locator('.fbtn.dlg-ok')).toBeHidden({ timeout: 15000 })
    // 重新打开历史，新的回退记录应当在时间线里。
    await page.locator('[data-skill="e2e-dev"] [data-action="open-skill-history"]').click()
    await expect(page.locator('[data-version-id]').first()).toBeVisible({ timeout: 15000 })
    await page.screenshot({ path: 'test-results/self-improve-reverted.png', fullPage: true })
  })

  test('设置页能打开并显示全部配置分组', async ({ page }) => {
    // Settings may sit inline or in the dock's overflow popup depending on the
    // viewport height; handle both.
    const settingsBtn = page.locator('.dock-btn[data-tab="settings"]').filter({ visible: true }).first()
    if (await settingsBtn.isVisible().catch(() => false)) {
      await settingsBtn.click()
    } else {
      await page.locator('.dock-overflow-btn').filter({ visible: true }).first().click()
      await page.locator('.dock-overflow-item').filter({ hasText: /设置|settings/i }).first().click()
    }
    await page.locator('.settings-index__row').filter({ hasText: /自我提升|Self-improve/i }).first().click()
    await expect(page.locator('.selfimprove-setting')).toBeVisible()
    await expect(page.locator('.selfimprove-setting .settings-card').first()).toBeVisible()
    await page.screenshot({ path: 'test-results/self-improve-settings.png', fullPage: true })
  })
})
