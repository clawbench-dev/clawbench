import { expect, test as base } from '@playwright/test'

/**
 * 生产库副本演练用的登录夹具。
 *
 * 和 fixtures/auth.fixture.ts 的区别：baseURL 可以是本机任意端口（生产副本跑在
 * 20556），密码通过 E2E_PASSWORD 传。沿用那套演练过的顺序：先拦截升级检查
 * 和欢迎层，再等 App 进入「登录页 / 主界面」其中之一，最后登录并等项目就绪。
 */
const BASE_URL = process.env.E2E_BASE_URL || 'http://127.0.0.1:20556'
const PASSWORD = process.env.E2E_PASSWORD || 'prod-e2e-pass'

export const test = base.extend({
  baseURL: async ({}, use) => {
    await use(BASE_URL)
  },
  page: async ({ page }, use) => {
    await page.addInitScript(() => {
      localStorage.setItem('clawbench_welcome_dismissed', 'true')
      // Pinned session sidebar ships closed now; specs here expect the list on
      // screen. Same seed as auth.fixture.ts.
      localStorage.setItem('clawbench-panel.session-sidebar', JSON.stringify({ open: true, width: 280 }))
    })
    await page.route('**/api/upgrade/**', (route) => {
      route.fulfill({ status: 200, contentType: 'application/json', body: '{"has_upgrade":false,"latest_version":""}' })
    })

    await page.goto('/')
    await page
      .locator('.login-page, .app-container')
      .first()
      .waitFor({ state: 'visible', timeout: 30000 })
      .catch(() => {})

    if (await page.locator('.login-page').isVisible().catch(() => false)) {
      await page.locator('.login-page input[type="password"]').fill(PASSWORD)
      await page.locator('.login-btn').click()
      await page.locator('.login-page').waitFor({ state: 'hidden', timeout: 20000 })
    }

    // 等前端把项目 cookie 设好（生产库里有 29 个项目，首次解析会慢一点）。
    const start = Date.now()
    while (Date.now() - start < 30000) {
      const { status } = await page.evaluate(async () => {
        const r = await fetch('/api/ai/sessions')
        return { status: r.status }
      })
      if (status === 200) break
      await new Promise((r) => setTimeout(r, 500))
    }

    await use(page)
  },
})

export { expect }
