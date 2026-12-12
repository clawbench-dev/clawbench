import { test, expect } from '../fixtures'
import { cpSync, readFileSync, rmSync, writeFileSync } from 'fs'
import { join } from 'path'
import { tmpdir } from 'os'
import { ChatPage } from '../pages/chat.page'

/**
 * App-provided agents, end to end:
 *
 *   install an app with two experts → they appear as real agents → the app page
 *   lists them and opens a chat → the settings page shows the app banner and
 *   read-only fields → changing the AI backend keeps the id/name/source and the
 *   conversation → uninstalling removes them.
 *
 * SERIAL and Chromium-only: it installs/uninstalls a shared app and switches a
 * shared agent's backend, so cross-browser or parallel runs would fight.
 */
const STATE_FILE = join(tmpdir(), 'clawbench-e2e-state.json')
const SAMPLE_APP = join(process.cwd(), 'hosted-apps-dev', 'expert-app')

test.describe.serial('App-provided agents', () => {
  test.skip(({ browserName }) => browserName !== 'chromium', 'mutates shared server state; Chromium only')
  test.setTimeout(120000)

  let appsDir = ''

  test.beforeAll(async () => {
    const state = JSON.parse(readFileSync(STATE_FILE, 'utf8')) as { tempDir: string }
    appsDir = join(state.tempDir, '.clawbench', 'apps')
    rmSync(join(appsDir, 'expert-app'), { recursive: true, force: true })
    cpSync(SAMPLE_APP, join(appsDir, 'expert-app'), { recursive: true })
  })

  test.afterAll(async () => {
    rmSync(join(appsDir, 'expert-app'), { recursive: true, force: true })
  })

  test('installing the app materializes its two experts', async ({ page }) => {
    const appsResp = await page.request.get('/api/apps')
    expect(appsResp.ok()).toBeTruthy()
    const apps = await appsResp.json() as {
      apps: Array<{
        id: string
        agents?: Array<{ id: string; name: string }>
        agentTools?: string[]
      }>
    }
    const app = apps.apps.find(a => a.id === 'expert-app')
    expect(app).toBeTruthy()
    expect(app!.agents?.map(a => a.id).sort()).toEqual(['copywriter', 'reviewer'])
    // fs.read is requested by both agents; write/exec are not.
    expect(app!.agentTools).toEqual(['fs.read'])

    const agentsResp = await page.request.get('/api/agents')
    const body = await agentsResp.json() as {
      agents: Array<{ id: string; name: string; backend: string; sourceApp?: string; sourceKey?: string; toolPolicy?: { allow?: string[] } }>
    }
    const mine = body.agents.filter(a => a.sourceApp === 'expert-app')
    expect(mine).toHaveLength(2)
    expect(mine.map(a => a.sourceKey).sort()).toEqual(['copywriter', 'reviewer'])
    // The default AI in the E2E config is acp-mock, so the experts inherit it.
    for (const a of mine) expect(a.backend).toBe('acp-mock')
    // The manifest asks for read only; write/exec must not be granted.
    for (const a of mine) expect(a.toolPolicy?.allow).toEqual(['fs.read'])
  })

  test('the app page lists its experts and opens a chat', async ({ page }) => {
    let appTab = page.locator('[data-tab="app:expert-app"]').first()
    if (!(await appTab.isVisible().catch(() => false))) {
      // The runtime app row is appended after the compiled tabs; on a narrow
      // dock it lands in the overflow menu.
      await page.locator('.dock-overflow-btn').first().click()
      appTab = page.locator('.dock-overflow-item[data-tab="app:expert-app"]').first()
    }
    await expect(appTab).toBeVisible({ timeout: 15000 })
    await appTab.click()

    const cards = page.locator('.expert-app__card')
    await expect(cards).toHaveCount(2, { timeout: 15000 })
    await expect(page.locator('.expert-app__name').first()).toHaveText('文案专家')

    await cards.first().click()

    const chat = new ChatPage(page)
    await expect(chat.textarea).toBeVisible({ timeout: 10000 })
    await expect(chat.textarea).toHaveValue('你好，请用一句话介绍你能帮我做什么。')
    // The chat header/session is the app's agent, not the default one.
    await expect(page.getByText('文案专家').first()).toBeVisible({ timeout: 10000 })
  })

  test('settings shows the app banner, read-only persona and changes the backend', async ({ page }) => {
    // Find the current app agent so the assertions below can prove the switch
    // kept its identity.
    const beforeResp = await page.request.get('/api/agents')
    const before = await beforeResp.json() as {
      agents: Array<{ id: string; name: string; backend: string; acpCommand?: string; sourceApp?: string; sourceKey?: string }>
    }
    const agent = before.agents.find(a => a.sourceApp === 'expert-app' && a.sourceKey === 'copywriter')
    expect(agent).toBeTruthy()

    const settingsBtn = page.locator('.dock-btn[data-tab="settings"]').first()
    if (await settingsBtn.isVisible().catch(() => false)) {
      await settingsBtn.click()
    } else {
      await page.locator('.dock-overflow-btn').first().click()
      await page.locator('.dock-overflow-item').filter({ hasText: /settings|设置/i }).first().click()
    }
    await expect(page.locator('.settings-page')).toBeVisible({ timeout: 15000 })
    await page.locator('.settings-index__row').filter({ hasText: /agent|智能体/i }).first().click()
    await expect(page.locator('.settings-agents-index__row').first()).toBeVisible({ timeout: 10000 })
    await page.locator('.settings-agents-index__row').filter({ hasText: '文案专家' }).first().click()

    await expect(page.locator('.settings-agent-detail__app-banner')).toBeVisible({ timeout: 10000 })
    await expect(page.locator('.settings-agent-detail__app-banner')).toContainText('专家工作室')

    await page.locator('[data-action="agent-switch-backend"]').click()
    await expect(page.locator('.switch-backend-dialog__body')).toBeVisible()
    // The built-in backend is not in /api/backends (it has no CLI to install);
    // the dialog synthesises its own row for it, which this click also covers.
    await page.locator('.switch-backend-dialog__row').filter({ hasText: /ClawBench Agent/ }).first().click()
    await page.getByRole('button', { name: /确认更换|Switch backend/ }).last().click()

    await expect(page.locator('.switch-backend-dialog__body')).toBeHidden({ timeout: 15000 })

    const afterResp = await page.request.get('/api/agents')
    const after = await afterResp.json() as {
      agents: Array<{ id: string; name: string; backend: string; sourceApp?: string; sourceKey?: string; toolPolicy?: { allow?: string[] } }>
    }
    const switched = after.agents.find(a => a.sourceApp === 'expert-app' && a.sourceKey === 'copywriter')
    expect(switched).toBeTruthy()
    expect(switched!.id).toBe(agent!.id)
    expect(switched!.name).toBe('文案专家')
    expect(switched!.backend).toBe('builtin')
  })

  test('upgrading the app updates app-owned fields but keeps the chosen backend', async ({ page }) => {
    const manifestPath = join(appsDir, 'expert-app', 'manifest.json')
    const manifest = JSON.parse(readFileSync(manifestPath, 'utf8')) as {
      agents: Array<{ id: string; name: string; prompt?: string }>
    }
    const writer = manifest.agents.find(a => a.id === 'copywriter')!
    writer.name = '文案专家（升级）'
    writer.prompt = '升级后的提示词'
    writeFileSync(manifestPath, JSON.stringify(manifest, null, 2))

    // The app list is what triggers Reload + Sync.
    await page.request.get('/api/apps')

    const agentsResp = await page.request.get('/api/agents')
    const body = await agentsResp.json() as {
      agents: Array<{ name: string; backend: string; customSystemPrompt?: string; sourceApp?: string; sourceKey?: string }>
    }
    const updated = body.agents.find(a => a.sourceApp === 'expert-app' && a.sourceKey === 'copywriter')
    expect(updated).toBeTruthy()
    expect(updated!.name).toBe('文案专家（升级）')
    expect(updated!.customSystemPrompt).toBe('升级后的提示词')
    // The backend was changed by the user, so the app upgrade must not reset it.
    expect(updated!.backend).toBe('builtin')
  })

  test('the app center shows the experts and the tools they request', async ({ page }) => {
    await page.locator('.dock-overflow-btn').first().click().catch(() => {})
    await page.locator('.dock-overflow-item').filter({ hasText: /settings|设置/i }).first().click()
    await expect(page.locator('.settings-page')).toBeVisible({ timeout: 15000 })
    await page.locator('.settings-index__row').filter({ hasText: /app center|应用中心/i }).first().click()
    const row = page.locator('.ac-row[data-app-id="expert-app"]')
    await expect(row).toBeVisible({ timeout: 10000 })
    await expect(row).toContainText(/2 (个智能体|agents)/)
    await expect(row).toContainText(/读取文件|Read files/)
    await expect(row).toContainText('文案专家')

    // The detail page shows the app's built-in agents too, not just the row.
    await page.locator('[data-app-detail="expert-app"]').click()
    await expect(page.locator('.acd-agent__name').first()).toContainText('文案专家', { timeout: 10000 })
    await expect(page.locator('.acd-agent__name').nth(1)).toHaveText('审稿专家')
    await expect(page.locator('.acd-agent__tools')).toContainText('fs.read')

    // Clicking an agent opens its own configuration page.
    await page.locator('.acd-agent--link').first().click()
    await expect(page.locator('.settings-agent-detail')).toBeVisible({ timeout: 10000 })
    await expect(page.locator('.settings-agent-detail')).toContainText('文案专家')
  })

  test('uninstalling removes the experts', async ({ page }) => {
    const del = await page.request.delete('/api/apps/expert-app')
    expect(del.ok()).toBeTruthy()

    const agentsResp = await page.request.get('/api/agents')
    const body = await agentsResp.json() as { agents: Array<{ sourceApp?: string }> }
    expect(body.agents.filter(a => a.sourceApp === 'expert-app')).toHaveLength(0)
  })
})
