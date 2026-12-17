import { test, expect } from '../fixtures'
import { cpSync, readFileSync, rmSync } from 'fs'
import { join } from 'path'
import { tmpdir } from 'os'
import { ChatPage } from '../pages/chat.page'

/**
 * The todo sample is the "everything at once" demo: hosted backend, page,
 * MCP, skill, two cards and an app-provided agent. This spec verifies the
 * agent half (the rest is covered by the sample's own Go tests and the card
 * unit tests): install → the butler exists with the app's MCP/skill → the page
 * lists it and openChat opens its conversation → uninstall removes it.
 */
const STATE_FILE = join(tmpdir(), 'clawbench-e2e-state.json')
const SAMPLE_APP = join(process.cwd(), 'hosted-apps-dev', 'todo-app')

test.describe.serial('Todo sample: app-provided agent', () => {
  test.skip(({ browserName }) => browserName !== 'chromium', 'mutates shared server state; Chromium only')
  test.setTimeout(180000)

  let appsDir = ''

  test.beforeAll(async () => {
    const state = JSON.parse(readFileSync(STATE_FILE, 'utf8')) as { tempDir: string }
    appsDir = join(state.tempDir, '.clawbench', 'apps')
    rmSync(join(appsDir, 'todo-app'), { recursive: true, force: true })
    cpSync(SAMPLE_APP, join(appsDir, 'todo-app'), { recursive: true })
  })

  test.afterAll(async () => {
    rmSync(join(appsDir, 'todo-app'), { recursive: true, force: true })
    // The file.write demo writes into the E2E project root (the repo); clean it.
    rmSync(join(process.cwd(), 'todo-list.md'), { force: true })
  })

  test('the todo app brings one butler bound to its MCP and skill', async ({ page }) => {
    const appsResp = await page.request.get('/api/apps')
    const apps = await appsResp.json() as {
      apps: Array<{ id: string; agents?: Array<{ id: string; name: string }>; agentTools?: string[] }>
    }
    const app = apps.apps.find(a => a.id === 'todo-app')
    expect(app).toBeTruthy()
    expect(app!.agents?.map(a => a.id)).toEqual(['butler'])
    expect(app!.agentTools).toEqual(['fs.read'])

    const agentsResp = await page.request.get('/api/agents')
    const body = await agentsResp.json() as {
      agents: Array<{
        id: string
        name: string
        sourceApp?: string
        sourceKey?: string
        mcpServers?: { picked?: string[]; unpicked?: string[] }
        skillAllow?: string[]
      }>
    }
    const butler = body.agents.find(a => a.sourceApp === 'todo-app' && a.sourceKey === 'butler')
    expect(butler).toBeTruthy()
    expect(butler!.name).toBe('待办管家')
    // The app's MCP and skill are scoped to this agent only: the manifest's
    // mcp[] / skills are its initial checklist (picked), the rest of the app's
    // resources are unpicked.
    expect(butler!.mcpServers?.picked).toContain('todo')
    expect(butler!.skillAllow).toContain('todo-tasks')
  })

  test('the page shows the butler and openChat starts its conversation', async ({ page }) => {
    let appTab = page.locator('[data-tab="app:todo-app"]').first()
    if (!(await appTab.isVisible().catch(() => false))) {
      await page.locator('.dock-overflow-btn').first().click()
      appTab = page.locator('.dock-overflow-item[data-tab="app:todo-app"]').first()
    }
    await expect(appTab).toBeVisible({ timeout: 15000 })
    await appTab.click()

    await expect(page.locator('#agentName')).toHaveText('待办管家', { timeout: 30000 })
    await page.locator('#askAgent').click()

    const chat = new ChatPage(page)
    await expect(chat.textarea).toBeVisible({ timeout: 15000 })
    await expect(chat.textarea).toHaveValue('看看我现在有哪些待办，帮我挑一件最该先做的。')
    await expect(page.getByText('待办管家').first()).toBeVisible({ timeout: 10000 })

    // The script.run demo: the backend runs a command in its workspace and the
    // page shows the timestamp it wrote into last-backup.txt.
    await page.locator('#backup').click()
    await expect(page.locator('#hint')).toContainText('last-backup.txt', { timeout: 15000 })

    // The file.write demo: the page writes todo-list.md into the project root.
    await page.locator('#writeProject').click()
    await expect(page.locator('#hint')).toContainText('todo-list.md', { timeout: 15000 })
    const written = readFileSync(join(process.cwd(), 'todo-list.md'), 'utf8')
    expect(written).toContain('# 待办')
  })

  test('the detail page renders both card demos and has a working auto-restart switch', async ({ page }) => {
    await page.locator('.dock-overflow-btn').first().click().catch(() => {})
    await page.locator('.dock-overflow-item').filter({ hasText: /settings|设置/i }).first().click()
    await expect(page.locator('.settings-page')).toBeVisible({ timeout: 15000 })
    await page.locator('.settings-index__row').filter({ hasText: /app center|应用中心/i }).first().click()
    await page.locator('[data-app-detail="todo-app"]').click()

    // Both declared cards are previewed with the manifest's demo data. The
    // first one only carries an id, so this also proves readCard() is served
    // from demo.data rather than hitting the app backend (which may be down).
    const todoDemo = page.locator('[data-card-demo="todo"]')
    await expect(todoDemo.locator('.todo-card')).toBeVisible({ timeout: 15000 })
    await expect(todoDemo).toContainText('整理本周发布清单')

    const statsDemo = page.locator('[data-card-demo="todo-stats"]')
    await expect(statsDemo.locator('.todo-stats')).toBeVisible({ timeout: 15000 })
    await expect(statsDemo).toContainText('5 / 8')

    const cell = page.locator('.acd-switch-cell')
    const track = cell.locator('.settings-item__switch-track')
    await expect(cell.locator('input')).toBeChecked({ timeout: 10000 })
    await track.click()
    await expect(cell).toContainText(/关|Off/)
    await track.click()
    await expect(cell).toContainText(/开|On/)
  })

  test('uninstalling removes the butler', async ({ page }) => {
    const del = await page.request.delete('/api/apps/todo-app')
    expect(del.ok()).toBeTruthy()

    const agentsResp = await page.request.get('/api/agents')
    const body = await agentsResp.json() as { agents: Array<{ sourceApp?: string }> }
    expect(body.agents.filter(a => a.sourceApp === 'todo-app')).toHaveLength(0)
  })
})
