import { test, expect } from '../fixtures'
import { ChatPage } from '../pages/chat.page'
import { getSessionCookie, apiFetch } from '../helpers/auth'
import { getServerURL } from '../helpers/server'
import { mkdtempSync, rmSync } from 'fs'
import { join } from 'path'
import { tmpdir } from 'os'

/**
 * Cross-project session jump: the clicked session must be loaded EXACTLY ONCE.
 *
 * Reproducing the reported flicker needs the target NOT to be the project's most
 * recently updated session. `hotSwitchProject` clears identity, rebuilds the
 * chat subtree, and the remounted panel's first `loadHistory()` runs with an
 * empty id — which used to take the recovery branch (`GET /api/ai/chat` with no
 * session_id) and render whatever `GetLatestSessionID` returned (the DECOY) for
 * one frame, before Phase 7 cleared it and refetched the clicked one.
 *
 * So this spec seeds two sessions in a second project and makes the DECOY the
 * most recent, then clicks the OTHER one from the "other projects" tab. The
 * assertion is on the wire: during the jump there must be no unnamed history
 * request at all. Before the fix there was one — which is the whole bug, and is
 * invisible to a UI-only assertion because the wrong conversation only survives
 * a frame.
 *
 * The read-marking side effect is asserted too: the jump no longer goes through
 * `switchSession` (which used to mark read), so the adopt path has to do it
 * itself or the row's unread badge never clears — the only reason to open a
 * session from that tab.
 */
test.describe.serial('Cross-project session jump', () => {
  test.describe.configure({ timeout: 150_000 })

  const repoRoot = process.cwd()
  let projectB = ''
  let decoyId = ''
  let targetId = ''
  /**
   * A second throwaway project for the bottom-tabs test.
   *
   * It exists so that test does not depend on which project the page happens to
   * open in: that one is whatever the previous test last switched to (a project
   * switch is persisted server-side), and a card is only rendered for OTHER
   * projects. Seeding a fresh project with an unread reply guarantees a card to
   * click no matter where the page lands.
   */
  let projectC = ''
  let tabTargetId = ''

  /** Cookie header scoped to one project, built without touching the server default. */
  async function projectCookie(path: string): Promise<string> {
    const session = await getSessionCookie()
    const name = `cb${process.env.E2E_PORT || '20100'}_clawbench_project`
    return `${session}; ${name}=${encodeURIComponent(path)}`
  }

  /** Create a session in `projectPath` and give it one finished reply (⇒ unread). */
  async function seedSessionIn(projectPath: string, message: string): Promise<string> {
    const cookie = await projectCookie(projectPath)
    const createResp = await fetch(`${getServerURL()}/api/ai/sessions`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', Cookie: cookie },
      body: JSON.stringify({ agentId: 'acp-mock' }),
    })
    if (!createResp.ok) throw new Error(`seed session failed: ${createResp.status}`)
    const { sessionId } = (await createResp.json()) as { sessionId: string }

    // An assistant row is what makes the session unread (and thus visible in the
    // "other projects" tab) — an empty session never appears there.
    //
    // `session_id` goes in the QUERY STRING, not the body: AIChat resolves the
    // target via getSessionID(r), which reads only the query param and the
    // cookie. A body field is silently ignored and the request 400s.
    const sendResp = await fetch(
      `${getServerURL()}/api/ai/chat?session_id=${encodeURIComponent(sessionId)}`,
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Cookie: cookie },
        body: JSON.stringify({ message, agentId: 'acp-mock' }),
      },
    )
    if (!sendResp.ok) {
      throw new Error(`seed message failed: ${sendResp.status} ${await sendResp.text()}`)
    }

    // Wait for the turn to finish: a still-streaming row is not counted as
    // unread, so the tab would not list it yet.
    const deadline = Date.now() + 90_000
    while (Date.now() < deadline) {
      const listResp = await fetch(`${getServerURL()}/api/ai/sessions`, { headers: { Cookie: cookie } })
      if (listResp.ok) {
        const data = (await listResp.json()) as { sessions?: Array<{ id: string; running?: boolean }> }
        const row = (data.sessions || []).find((s) => s.id === sessionId)
        if (row && !row.running) return sessionId
      }
      await new Promise((r) => setTimeout(r, 500))
    }
    throw new Error(`session ${sessionId} never finished its seeded turn`)
  }

  /** Convenience: seed into the project the jump tests use. */
  function seedSession(message: string): Promise<string> {
    return seedSessionIn(projectB, message)
  }

  test.beforeAll(async () => {
    projectB = mkdtempSync(join(tmpdir(), 'clawbench-cross-project-'))

    // The DECOY is seeded second, so it is the project's most recently updated
    // session — exactly what the old recovery branch would have rendered.
    targetId = await seedSession('cross target ' + Date.now())
    decoyId = await seedSession('cross decoy ' + Date.now())
    expect(targetId).not.toBe(decoyId)

    projectC = mkdtempSync(join(tmpdir(), 'clawbench-cross-project-tab-'))
    tabTargetId = await seedSessionIn(projectC, 'tab target ' + Date.now())
  })

  test.afterAll(async () => {
    // The jump persists the target project as the server-side default (POST
    // /api/project writes `is_default`), and that is GLOBAL: every later spec's
    // fresh browser context would resolve its project to a temp directory.
    // Restore first, then drop the registry rows so the project list keeps no
    // dead entries.
    await apiFetch('/api/project', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: repoRoot }),
    }).catch(() => {})

    try {
      const listResp = await apiFetch('/api/projects/list')
      if (listResp.ok) {
        const data = (await listResp.json()) as { projects?: Array<{ id: number; path: string }> }
        for (const path of [projectB, projectC]) {
          const entry = (data.projects || []).find((p) => p.path === path)
          if (entry) {
            await apiFetch(`/api/projects/detail?id=${entry.id}`, { method: 'DELETE' }).catch(() => {})
          }
        }
      }
    } catch {
      // Best effort — a leftover registry row for a deleted temp dir is inert.
    }
    for (const path of [projectB, projectC]) {
      if (!path) continue
      try { rmSync(path, { recursive: true, force: true }) } catch { /* best effort */ }
    }
  })

  test('clicking a session in another project loads it in one request and marks it read', async ({ page }) => {
    // Record every chat-history read issued during the jump. Only GET
    // /api/ai/chat is the history endpoint (POST is a send); the sub-routes
    // (read/cancel/quote) are excluded.
    const chatGets: string[] = []
    page.on('request', (req) => {
      if (req.method() !== 'GET') return
      const url = req.url()
      if (!url.includes('/api/ai/chat')) return
      if (/\/api\/ai\/chat\/(read|cancel|quote)/.test(url)) return
      chatGets.push(url)
    })

    await page.goto('/')
    const chat = new ChatPage(page)
    await expect(chat.textarea).toBeVisible({ timeout: 20000 })
    await chat.showSessionSidebar()

    // The "other projects" strip only exists while some other project has an
    // active session — wait for it rather than assuming it is there. The strip
    // is always on screen (no tab to click), so the row itself is the hook.
    const targetRow = page.locator(`.pcard-row[data-session-id="${targetId}"]`)
    await expect(targetRow, 'seeded session never surfaced in the other-projects cards').toBeVisible({ timeout: 30000 })

    chatGets.length = 0 // ignore anything the initial load did
    await targetRow.click()

    // The clicked conversation must actually be on screen…
    await expect(page.locator('.chat-message.user').filter({ hasText: /cross target/ }).first())
      .toBeVisible({ timeout: 30000 })
    // …and nothing else may have been fetched on the way there. The decoy is
    // this project's most recent session, so an unnamed request here means the
    // old recovery branch ran and rendered the decoy first.
    const recoveryGets = chatGets.filter((u) => !u.includes('session_id='))
    expect(recoveryGets, 'the jump issued a recovery request and rendered another conversation first')
      .toHaveLength(0)
    expect(chatGets.filter((u) => u.includes(encodeURIComponent(targetId))).length,
      'the clicked session was never loaded').toBeGreaterThan(0)

    // Read-marking is the adopt path's job now (the jump no longer goes through
    // switchSession). Without it the row keeps its unread badge forever.
    await expect.poll(async () => {
      const cookie = await projectCookie(projectB)
      const resp = await fetch(`${getServerURL()}/api/ai/sessions/overview`, { headers: { Cookie: cookie } })
      if (!resp.ok) return -1
      const data = (await resp.json()) as {
        projects?: Array<{ sessions?: Array<{ id: string; unreadCount: number }> }>
      }
      for (const p of data.projects || []) {
        for (const s of p.sessions || []) {
          if (s.id === targetId) return s.unreadCount
        }
      }
      // Absent from the overview means "not unread" — the badge cleared.
      return 0
    }, { timeout: 30000, intervals: [500, 1000] }).toBe(0)
  })
  /**
   * Same jump, with 设置 → 聊天 → 其他项目卡片 set to the bottom tabs. The cards
   * are the same component in both layouts, so what needs proving is the
   * LAYOUT contract: the bar exists, the project pane holds no cards, and the
   * other pane is reachable and still jumps.
   *
   * This test seeds its OWN throwaway project (`projectC`) instead of reusing
   * the one above. Which project a fresh page opens in is decided server-side
   * by the last project switch, so reusing project B would make the outcome
   * depend on test order: if the page happens to open IN project B, there is no
   * "other project" card for it at all (the current project is excluded).
   */
  test('tab mode separates the panes and still jumps', async ({ page }) => {
    await page.addInitScript(() => {
      localStorage.setItem('clawbench-settings-sessionOtherProjectMode', JSON.stringify('tabs'))
    })
    await page.goto('/')
    const chat = new ChatPage(page)
    await expect(chat.textarea).toBeVisible({ timeout: 20000 })
    await chat.showSessionSidebar()

    // Both mounted SessionList instances (pinned sidebar + mobile drawer) carry
    // the bar; only the sidebar's is on screen in this desktop viewport.
    await expect(page.locator('.session-tabs:visible'), 'tab bar must appear in tab mode')
      .toBeVisible({ timeout: 30000 })

    await page.locator('[data-session-tab="cross"]:visible').first().click()
    const crossPane = page.locator('.session-list-pane--cross:visible')
    await expect(crossPane).toBeVisible()

    const card = crossPane.locator(`.pcard[data-project="${projectC}"]`)
    await expect(card).toBeVisible({ timeout: 30000 })
    if (await card.locator('.pcard-row').count() === 0) {
      await card.locator('.pcard-head').click()
    }
    const row = card.locator(`.pcard-row[data-session-id="${tabTargetId}"]`)
    await expect(row).toBeVisible({ timeout: 30000 })
    await row.click()

    await expect(page.locator('.chat-message.user').filter({ hasText: /tab target/ }).first())
      .toBeVisible({ timeout: 30000 })
  })
})
