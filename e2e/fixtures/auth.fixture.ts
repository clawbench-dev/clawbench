import { test as base, expect } from '@playwright/test'

const E2E_PASSWORD = process.env.E2E_PASSWORD || 'e2e-test-password'
const E2E_PORT = process.env.E2E_PORT || '20100'

/**
 * Auth fixture: automatically logs in before each test.
 *
 * Strategy:
 * 1. Navigate to the app root
 * 2. If login page is shown (401 or redirect to /login), fill password and submit
 * 3. If already authenticated (session cookie present), skip login
 * 4. Wait for the project cookie to be set (frontend calls /api/project on load)
 *
 * The session cookie (clawbench_session) persists across navigations within
 * the same browser context, so subsequent tests reuse the same session.
 *
 * The server no longer bypasses auth for localhost requests (that bypass also
 * exposed the API through the FRP tunnel, which dials in from 127.0.0.1), so
 * this login path is now reachable and exercised on every fresh context.
 *
 * CRITICAL: Many API endpoints (sessions, chat, tasks, files) require the
 * project cookie (clawbench_project) to be set, otherwise they return 403.
 * The frontend sets this cookie via a call to /api/project on initial load,
 * but there's a race condition — API calls can fire before the project cookie
 * is established. This fixture waits for the project to be ready before
 * yielding the page to the test.
 */
export const test = base.extend({
  page: async ({ page }, use) => {
    // Dismiss the first-run Welcome overlay BEFORE the page loads.
    // Every test gets a fresh browser context (empty localStorage), so without
    // this flag WelcomeOverlay.show() renders the full-screen overlay and
    // intercepts pointer events on the send button etc. (the overlay is a
    // first-run UX; real users dismiss it via "Don't show again").
    // addInitScript runs before each navigation, covering page.reload() too.
    await page.addInitScript(() => {
      localStorage.setItem('clawbench_welcome_dismissed', 'true')
      // The pinned session sidebar now ships CLOSED (panelState
      // DEFAULT_SESSION_SIDEBAR.open = false), but a dozen specs (session rows,
      // other-project cards, cross-project jump, drop targets) read the list
      // straight off the desktop sidebar without opening it first. Seed it open
      // so those specs keep the layout they were written against — the default
      // change is a product decision, not something each spec should re-prove.
      localStorage.setItem('clawbench-panel.session-sidebar', JSON.stringify({ open: true, width: 280 }))
    })

    // Block the upgrade check so the "New Version Available" overlay never
    // appears and cannot intercept clicks. The E2E binary is a dev build
    // (IsDevBuild=true, version is a git SHA), so the backend unconditionally
    // reports has_upgrade=true whenever the registry is reachable — which
    // would make UpgradePromptOverlay render over the app and block clicks.
    await page.route('**/api/upgrade/**', (route) => {
      route.fulfill({ status: 200, contentType: 'application/json', body: '{"has_upgrade":false,"latest_version":""}' })
    })

    // Navigate to the app root
    const response = await page.goto('/')

    // The SPA renders NOTHING until its async /api/me check resolves (App.vue's
    // `isAuthenticated === null` branch renders an empty, display:none div), and
    // the server serves the SPA shell with 200 whether or not the request is
    // authenticated. Probing for .login-page immediately after goto() therefore
    // races that request: on a machine where the round-trip loses, the probe
    // reads false, the fixture skips login entirely, and the test then runs
    // against the login screen. Wait for the app to settle into one of its two
    // terminal states first.
    await page
      .locator('.login-page, .app-container')
      .first()
      .waitFor({ state: 'visible', timeout: 20000 })
      .catch(() => {})

    // Check if we need to log in
    // The server returns 401 for unauthenticated requests, or the SPA
    // shows the LoginView component when not authenticated
    const needsLogin =
      response?.status() === 401 ||
      page.url().includes('/login') ||
      await page.locator('.login-page').isVisible().catch(() => false)

    if (needsLogin) {
      // Make sure we're on the login page
      if (!page.url().includes('/login') && !await page.locator('.login-page').isVisible().catch(() => false)) {
        await page.goto('/')
        await page.waitForLoadState('networkidle')
      }

      // Fill password and submit. The password-change spec rotates the server
      // password and may leave it as NEW_PASSWORD if it crashes mid-test, so try
      // the known alternates before giving up.
      const candidates = [E2E_PASSWORD, 'new-e2e-password-123456']
      let loggedIn = false
      for (const candidate of candidates) {
        await page.locator('.login-page input[type="password"]').fill(candidate)
        await page.locator('.login-btn').click()
        loggedIn = await page.locator('.login-page')
          .waitFor({ state: 'hidden', timeout: 10000 })
          .then(() => true)
          .catch(() => false)
        if (loggedIn) break
      }
      if (!loggedIn) {
        throw new Error('E2E auth fixture: login failed with every known password')
      }
    }

    // Wait for the project to be ready.
    // The frontend calls /api/project on load which sets the clawbench_project
    // cookie. Many API endpoints return 403 without this cookie, causing
    // flaky failures in Firefox/WebKit where API calls race ahead of project init.
    // We poll /api/ai/sessions (a project-scoped endpoint) until it returns 200.
    await waitForProjectReady(page)

    await use(page)
  },
})

/**
 * Wait until the project cookie is set by polling a project-scoped API endpoint.
 * Times out after 15 seconds.
 */
async function waitForProjectReady(page: import('@playwright/test').Page): Promise<void> {
  const baseURL = `http://localhost:${E2E_PORT}`
  const timeout = 15_000
  const interval = 500
  const start = Date.now()

  while (Date.now() - start < timeout) {
    try {
      const resp = await page.evaluate(async (url) => {
        const r = await fetch(`${url}/api/ai/sessions`)
        return { status: r.status }
      }, baseURL)
      if (resp.status === 200) return
    } catch {
      // Network error — server might not be fully ready
    }
    await new Promise(r => setTimeout(r, interval))
  }
  // Don't throw — let the test proceed and fail naturally if the project isn't ready.
  // This avoids masking other errors with a confusing "project not ready" message.
}

export { expect }
