import { chromium } from '@playwright/test'
import { mkdirSync } from 'node:fs'
const OUT = '/tmp/wf-picker-shots'
mkdirSync(OUT, { recursive: true })
const b = await chromium.launch()
const ctx = await b.newContext({ baseURL: 'http://localhost:20301', viewport: { width: 1440, height: 900 } })
const page = await ctx.newPage()
page.on('pageerror', (e) => console.log('PAGEERROR', e.message.slice(0, 200)))
await page.route('**/api/upgrade/**', (r) => r.fulfill({ status: 200, contentType: 'application/json', body: '{"has_upgrade":false}' }))
await page.addInitScript(() => localStorage.setItem('clawbench_welcome_dismissed', 'true'))
await page.addInitScript(() => { const inject = () => { const st = document.createElement('style'); st.textContent = '.up-overlay,.welcome-overlay,.ug-overlay{display:none!important}'; document.head.appendChild(st) }; if (document.head) inject(); else document.addEventListener('DOMContentLoaded', inject) })
await page.goto('/'); await page.waitForTimeout(1200)
if (await page.locator('input[type=password]').count()) { await page.locator('input[type=password]').fill('demo-pass'); await page.keyboard.press('Enter'); await page.waitForTimeout(1500) }

await page.locator('[data-action="create"]:visible').first().click()
await page.waitForTimeout(800)
await page.screenshot({ path: `${OUT}/01-picker-single.png`, animations: 'disabled' })
await page.locator('[data-mode="workflow"]').click()
await page.waitForTimeout(1300)
await page.screenshot({ path: `${OUT}/02-picker-workflow.png`, animations: 'disabled' })

// 一条没配智能体的流程：说明原因并留在原地
await page.locator('.wf-pick-row[data-workflow-id]').filter({ hasText: '执行 + 评审' }).first().click()
await page.waitForTimeout(1300)
const toast = await page.locator('[class*="toast"]').first().textContent().catch(() => null)
console.log('TOAST:', (toast || '').trim().slice(0, 80))
console.log('STILL OPEN:', await page.locator('[data-mode="workflow"]').isVisible().catch(() => false))
await page.screenshot({ path: `${OUT}/03-pick-unconfigured.png`, animations: 'disabled' })

// 配好的流程：直接进入运行会话
await page.locator('.wf-pick-row[data-workflow-id]').filter({ hasText: '需求评审' }).first().click()
await page.locator('.wf-run-panel').waitFor({ state: 'visible', timeout: 20000 })
await page.waitForTimeout(2500)
console.log('STATUS:', (await page.locator('.wf-run-status-text').textContent())?.trim())
await page.screenshot({ path: `${OUT}/04-run-from-picker.png`, animations: 'disabled' })

// 新建流程 → 工作流页签直接弹模板
await page.locator('[data-action="create"]:visible').first().click()
await page.waitForTimeout(800)
await page.locator('[data-mode="workflow"]').click()
await page.waitForTimeout(900)
await page.locator('[data-action="workflow-pick-create"]').click()
await page.locator('.workflow-template-card').first().waitFor({ state: 'visible', timeout: 15000 })
await page.waitForTimeout(600)
await page.screenshot({ path: `${OUT}/05-create-flow-from-picker.png`, animations: 'disabled' })

// 普通单聊仍然正常（消息列表没被面板吞掉）
await page.keyboard.press('Escape')
await page.waitForTimeout(600)
await page.locator('[data-action="create"]:visible').first().click()
await page.waitForTimeout(800)
await page.locator('.agent-option').first().click()
await page.waitForTimeout(1500)
const ta = page.locator('textarea').first()
await ta.fill('你好')
await ta.press('Enter')
await page.waitForTimeout(3000)
console.log('USER BUBBLES:', await page.locator('.chat-message.user').count())
console.log('ASSISTANT BUBBLES:', await page.locator('.chat-message.assistant').count())
await page.screenshot({ path: `${OUT}/06-single-chat-ok.png`, animations: 'disabled' })
await b.close()
console.log('done')
