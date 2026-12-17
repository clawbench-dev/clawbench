import type { Page } from '@playwright/test'

/**
 * Create a share link for a fresh acp-mock conversation; returns its path.
 *
 * The share endpoint rejects a session with no FINALIZED message yet (the reply
 * is still streaming), so poll instead of sleeping a fixed amount: the mock
 * agent's delay is configurable via ACP_MOCK_REPLY_DELAY_MS.
 */
export async function createSessionShare(page: Page, probe = 'share_probe'): Promise<string> {
  const sessionId = await page.evaluate(async (probe) => {
    const created = await fetch('/api/ai/sessions', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ agentId: 'acp-mock' }),
    })
    if (!created.ok) throw new Error(`create session: ${created.status}`)
    const createdBody = await created.text()
    const sessionId = (JSON.parse(createdBody) as { sessionId?: string }).sessionId
    if (!sessionId) throw new Error(`create session returned no id: ${createdBody}`)
    const sent = await fetch('/api/ai/chat', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ sessionId, message: `${probe}_${Date.now()}` }),
    })
    if (!sent.ok) throw new Error(`send: ${sent.status}`)
    return sessionId
  }, probe)

  let sharePath = ''
  const deadline = Date.now() + 15000
  let lastError = ''
  while (Date.now() < deadline) {
    const res = await page.evaluate(async (sid) => {
      const resp = await fetch('/api/share/session', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ sessionId: sid }),
      })
      const text = await resp.text()
      return { status: resp.status, text }
    }, sessionId)
    if (res.status === 200) {
      sharePath = (JSON.parse(res.text) as { path: string }).path
      if (sharePath) break
    }
    lastError = `${res.status} ${res.text}`
    if (!/ShareSessionNoContent/.test(lastError)) {
      throw new Error(`share failed: ${lastError} (sessionId=${sessionId})`)
    }
    await page.waitForTimeout(200)
  }
  if (!sharePath) throw new Error(`share failed: ${lastError} (sessionId=${sessionId})`)
  return sharePath
}
