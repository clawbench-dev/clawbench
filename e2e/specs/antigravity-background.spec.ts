import { randomUUID } from 'node:crypto'
import { resolve } from 'node:path'
import { test, expect } from '@playwright/test'
import { projectApiFetch } from '../helpers/auth'

const scenarios = [
  { name: 'Antigravity command', fixture: 'antigravity-background', permission: 'follow-up', reply: /Waiting for the command\.[\s\S]*Received the command result\./ },
  { name: 'AIR async task', fixture: 'async-tasks', permission: 'worker-gate', reply: /Task dispatched\.[\s\S]*Receipt verified\./ },
]

for (const scenario of scenarios) {
  test(`${scenario.name} keeps a late permission and reply in the original turn`, async ({ browserName }) => {
    // Pure API/ACP scenario (no page interaction) — one browser is enough.
    test.skip(browserName !== 'chromium', 'backend-level spec')
    const send = (method: string, path: string, body?: unknown) => projectApiFetch(path, {
      method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
    })
    const agent = await send('POST', '/api/agents', {
      name: `Async ACP ${randomUUID()}`,
      acp_command: `node ${resolve(`e2e/fixtures/${scenario.fixture}.mjs`)}`,
    })
    expect(agent.ok).toBeTruthy()
    const { id: agentId } = await agent.json()
    let sessionId: string | undefined
    try {
      const session = await send('POST', '/api/ai/sessions', { agentId })
      expect(session.ok).toBeTruthy()
      const data = await session.json()
      sessionId = data.sessionId || data.id
      expect(sessionId).toBeTruthy()
      const chat = `/api/ai/chat?session_id=${sessionId}`
      expect((await send('POST', chat, { agentId, message: 'Run the background command' })).ok).toBeTruthy()
      // The late `session/request_permission` becomes a confirm card waiting on
      // the session (internal/ai/acp_client.go → RequestPermission) — it is no
      // longer answered through a dedicated endpoint. Poll until the card is
      // there, then answer it the way the dialog does.
      const pendingCards = async (): Promise<Array<{ cardId: string; tag: string }>> => {
        const resp = await projectApiFetch(`/api/cards/pending?session_id=${sessionId}`)
        const data = await resp.json()
        return (data.cards || []) as Array<{ cardId: string; tag: string }>
      }
      await expect.poll(async () => (await pendingCards()).length).toBeGreaterThan(0)
      const card = (await pendingCards()).find((c) => c.tag === 'confirm')
      expect(card).toBeTruthy()
      // It is a permission card (the fixture raises the `scenario.permission`
      // tool call). How the card id is built is an implementation detail —
      // "perm_" + that tool call id — and not worth pinning here: this spec is
      // about a late permission still being answerable.
      expect(card!.cardId).toMatch(/^perm_/)
      // The fixture sends exactly one option ("once"); answering it is the
      // card's single "decision" answer.
      const answered = await send('POST', '/api/cards/answer', {
        sessionId, cardId: card!.cardId, answers: [{ id: 'decision', selected: ['once'] }],
      })
      expect(answered.status).toBe(200)
      await expect.poll(async () => {
        const { messages } = await (await projectApiFetch(chat)).json()
        return messages.filter((m: { role: string }) => m.role === 'assistant')
          .map((m: { streaming: boolean; content: string }) => ({
            finalized: !m.streaming,
            text: JSON.parse(m.content).blocks.filter((b: { type: string }) => b.type === 'text')
              .map((b: { text: string }) => b.text).join(''),
          }))
      }).toEqual([{ finalized: true, text: expect.stringMatching(scenario.reply) }])
    } finally {
      if (sessionId) await send('DELETE', `/api/ai/session/destroy?session_id=${sessionId}`)
      await send('DELETE', '/api/agents', { id: agentId })
    }
  })
}
