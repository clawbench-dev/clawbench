import { readFileSync, mkdirSync, writeFileSync, rmSync } from 'fs'
import { join } from 'path'
import { tmpdir } from 'os'
import { test, expect } from '../fixtures/auth.fixture'

/**
 * 自我提升：记忆 / 技能两个页签（已删除区、恢复、清空），以及设置页入口。
 *
 * NOTE: the panel was reworked (the review queue — pending / agreed / rejected
 * tabs — is gone; the learner writes as it goes, leaving only 记忆 and 技能).
 * This spec was trimmed to the parts that are still true instead of being
 * rewritten blind: it does NOT cover the edit / delete / restore flows yet.
 * Re-extend it against the new panel before adding new cases:
 *   - 记忆：全局/本项目分组 + 改一句话 + 删除→已删除→恢复 + 清空
 *   - 技能：分组 + 改简介/改名 + 删除→已删除→恢复 + 清空
 *   - 页脚「现在处理一遍」禁用态；聊天框「总结经验」按钮
 *
 * The spec seeds the SERVER's data directory (read from the global-setup state
 * file) instead of driving the nightly model pass: the pass needs a configured
 * model and would be non-deterministic.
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
  mkdirSync(join(root, 'memory'), { recursive: true })
  mkdirSync(join(root, 'skills', 'global', 'e2e-dev'), { recursive: true })

  const skill = `---
name: e2e-dev
description: E2E 开发约定
---

# E2E 开发约定

## 构建

- 产物目录叫 .clawbench-web/
`
  writeFileSync(join(root, 'skills', 'global', 'e2e-dev', 'SKILL.md'), skill)

  // One live global memory (the memory file format is owned by the backend's
  // memory_store.go; keep this minimal — id/scope/kind/subject/content/status).
  writeFileSync(join(root, 'memory', 'global.json'), JSON.stringify([
    {
      id: 'e2e-memory-1', scope: 'global', project_id: 0, kind: 'fact',
      subject: 'E2E 产物目录', content: '前端产物必须叫 .clawbench-web/',
      sources: [], confidence: 'fact', status: 'applied', version: 1,
      confirmed_count: 1, created_at: '2026-12-12T03:10:00Z', updated_at: '2026-12-12T03:10:00Z',
    },
  ], null, 2))

  writeFileSync(join(root, 'state.json'), JSON.stringify({
    at: '2026-12-13T03:12:00Z', status: 'ok', suggestions: 0, applied: 0, durationMs: 12000,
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

  test('记忆与技能两个页签', async ({ page }) => {
    await openTab(page)

    await expect(page.locator('.si-panel')).toBeVisible()
    // Only two tabs remain: 记忆 and 技能 (the review queue tabs are gone).
    await expect(page.locator('.si-tabs .seg-btn')).toHaveCount(2)
    await expect(page.locator('.si-tabs .seg-btn[data-tab="memory"]')).toBeVisible()
    await expect(page.locator('.si-tabs .seg-btn[data-tab="skill"]')).toBeVisible()
    await page.screenshot({ path: 'test-results/self-improve-memory.png', fullPage: true })

    await page.locator('.si-tabs .seg-btn[data-tab="skill"]').click()
    await expect(page.locator('[data-skill="e2e-dev"]')).toBeVisible()
    await expect(page.locator('[data-action="open-skill-history"]')).toHaveCount(0)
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
