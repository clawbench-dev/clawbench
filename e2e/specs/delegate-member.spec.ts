import type { Page } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test as base, expect } from '../fixtures'
import type { ServerState } from '../helpers/server'
import { NON_BLOCKING_MODE } from '../helpers/agent-mode'
import { waitPastTouchGuard } from '../helpers/group'
import { ChatPage } from '../pages/chat.page'

type Conversation = { name: string; leadId: string; memberId: string }

async function postFromUI(page: Page, path: string, action: () => Promise<unknown>) {
  const [response] = await Promise.all([
    page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === path, { timeout: 20_000 }),
    action(),
  ])
  expect(response.ok(), `${path} returned ${response.status()}`).toBe(true)
  return response
}

async function queueMemberMessage(chat: ChatPage, memberId: string, message: string) {
  // The UI only reads response.ok. Chromium can leave the unread fetch body
  // pending, so inspect the real server response while forwarding it.
  let result: unknown
  await chat.page.route(url => url.pathname === '/api/ai/queue' && url.searchParams.get('session_id') === memberId, async route => {
    const response = await route.fetch()
    result = await response.json()
    await route.fulfill({ response })
  }, { times: 1 })
  const queued = await postFromUI(chat.page, '/api/ai/queue', () => chat.sendMessage(message))
  expect(new URL(queued.url()).searchParams.get('session_id')).toBe(memberId)
  const body = queued.request().postDataJSON()
  expect(body.message).toBe(message)
  expect(result).toMatchObject({ ok: true, started: false })
  return body
}

async function expectMockReply(chat: ChatPage) {
  await expect(chat.getLastAssistantMessage()).toContainText('processed it successfully', { timeout: 30_000 })
  await expect(chat.stopButton).toBeHidden()
}

async function selectMember(page: Page) {
  const panel = page.locator('.delegate-panel')
  const header = panel.locator('.delegate-header')
  if (await header.getAttribute('aria-expanded') !== 'true') await header.click()
  await panel.locator('.delegate-row .delegate-member').filter({ hasText: 'Teammate' }).click()
}

async function expectMemberBar(page: Page) {
  await expect(page.locator('.member-bar')).toBeVisible()
  await expect(page.locator('.chat-input-row .chat-attach-btn')).toBeVisible()
  await expect(page.locator('.chat-input-row .chat-textarea')).toBeVisible()
  await expect(page.locator('.chat-input-row .chat-send-btn')).toBeVisible()
  await expect(page.locator('.chat-top-actions, .chat-schedule-btn, .chat-session-info')).toHaveCount(0)
  await expect(page.locator('.member-bar .member-settings')).toBeVisible()
  await expect(page.locator('.member-bar .fbtn')).toBeVisible()
}

async function history(page: Page, sessionId: string) {
  const response = await page.request.get('/api/ai/chat', { params: { session_id: sessionId } })
  await expect(response).toBeOK()
  const data = await response.json()
  expect(data.sessionId).toBe(sessionId)
  return data
}

async function backToLead(page: Page, { name, leadId, memberId }: Conversation) {
  await page.locator('.member-bar .fbtn').click()
  await expect(page.locator('.delegate-panel .delegate-title')).toHaveText(name)
  await expect(page.locator('.member-bar')).toHaveCount(0)
  await expect(page.locator('.chat-message.user, .chat-message.assistant, .queued-bar')).toHaveCount(0)

  // A direct conversation must leave no task, queued report or turn on the lead.
  const state = await page.request.get(`/api/delegate/sessions/${leadId}`)
  await expect(state).toBeOK()
  expect(await state.json()).toMatchObject({ tasks: [], members: [{ sessionId: memberId }] })
  expect(await history(page, leadId)).toMatchObject({ running: false, total: 0, queue: [] })
}

const test = base.extend<{ conversation: Conversation }>({
  conversation: async ({ page }, use) => {
    const name = `Member chat ${Date.now()}`
    const config = { model: 'mock-pro', modeId: NON_BLOCKING_MODE, autoApprove: true }
    const saved = await page.request.post('/api/delegate/groups', {
      data: {
        name,
        lead: { ...config, agentId: 'acp-mock' },
        members: [{ ...config, name: 'Teammate', agentId: 'acp-mock-b', zone: 'execute', uses: [] }],
      },
    })
    await expect(saved).toBeOK()
    const group = await saved.json()
    let leadId = ''
    try {
      expect(group.issues).toEqual([])
      const chat = new ChatPage(page)
      await chat.openSessionList()
      await page.locator('.session-drawer-sheet [data-action="create"]').click()
      await page.locator('.agent-mode-slot [data-mode="delegate"]').click()
      await waitPastTouchGuard(page)
      const created = await postFromUI(page, '/api/delegate/sessions', () =>
        page.locator('.delegate-pick-row .delegate-pick').filter({ hasText: name }).click())
      leadId = (await created.json()).sessionId
      expect(leadId).toBeTruthy()
      await expect(page.locator('.delegate-panel .delegate-title')).toHaveText(name)

      // No task has ever run. The first click creates the hidden member session.
      const opened = await postFromUI(page, `/api/delegate/sessions/${leadId}/member`, () => selectMember(page))
      expect(opened.request().postDataJSON()).toEqual({ id: group.members[0].id })
      const { sessionId: memberId } = await opened.json()
      expect(memberId).toBeTruthy()
      expect(memberId).not.toBe(leadId)
      await expectMemberBar(page)
      await expect(chat.textarea).toBeEditable()
      await use({ name, leadId, memberId })
    } finally {
      if (leadId) await page.request.delete(`/api/ai/session/archive?session_id=${leadId}&backend=acp-mock`)
      await page.request.delete(`/api/delegate/groups/${group.id}`)
    }
  },
})

test.setTimeout(90_000)

// The mock speaks ACP but doesn't call tools. Submit through the isolated
// server's MCP route so the scheduler, queue, WS and history all run for real.
async function dispatchTask(page: Page, leadId: string) {
  const state: ServerState = JSON.parse(readFileSync(join(tmpdir(), 'clawbench-e2e-state.json'), 'utf8'))
  expect(new URL(page.url()).origin).toBe(`http://localhost:${state.port}`)
  const gateway = JSON.parse(readFileSync(join(state.tempDir, '.clawbench', 'mcp-gateway.json'), 'utf8'))
  const response = await page.request.post('/api/delegate/tasks', {
    headers: { 'X-ClawBench-MCP-Token': gateway.token, 'X-ClawBench-Session-ID': leadId },
    data: { tasks: [{ member: 'Teammate', kind: 'execute', task: 'Check the mock project' }] },
  })
  await expect(response).toBeOK()
  const { batchId } = await response.json()
  expect(batchId).toBeTruthy()
  await expect.poll(async () => {
    const state = await page.request.get(`/api/delegate/sessions/${leadId}`)
    return (await state.json()).tasks.find((t: { batchId: string }) => t.batchId === batchId)?.status
  }, { timeout: 25_000 }).toBe('done')
  return batchId
}

test('an idle lead displays only the result marker throughout live delivery', async ({ page, conversation }) => {
  await backToLead(page, conversation)
  // A subsequent history reload could hide a transient queue entry or user bubble.
  const flashes = await page.evaluateHandle(() => {
    const seen = new Set<string>()
    const observer = new MutationObserver(() => {
      for (const selector of ['.queued-bar', '.chat-message.user .msg-card']) {
        if (document.querySelector(selector)) seen.add(selector)
      }
    })
    observer.observe(document.body, { subtree: true, childList: true })
    return { seen, observer }
  })
  const batch = await dispatchTask(page, conversation.leadId)
  await expect(page.locator('.chat-message .chat-system-row')).toHaveCount(1, { timeout: 25_000 })
  await expectMockReply(new ChatPage(page))
  await expect.poll(() => history(page, conversation.leadId)).toMatchObject({
    running: false, queue: [], total: 2, messages: [
      { role: 'user', source: 'delegate', content: expect.stringContaining(batch) },
      { role: 'assistant' },
    ],
  })
  expect(await flashes.evaluate(({ seen, observer }) => {
    observer.disconnect()
    return Array.from(seen)
  })).toEqual([])
  await flashes.dispose()
})

test('the lead receives a result once, behind the user, without a queue action or user bubble', async ({ page, conversation }) => {
  const chat = new ChatPage(page)
  const { leadId } = conversation
  await backToLead(page, conversation)
  const first = 'hold the lead [mock:slow-reply:60000]'
  const mine = `my follow-up ${leadId}`
  await chat.sendMessage(first)
  await expect(page.locator('.chat-message.assistant[data-streaming="true"]')).toBeVisible()
  const batch = await dispatchTask(page, leadId)
  const bar = page.locator('.queued-bar')
  const badge = page.locator('.chat-message .chat-system-row')
  await expect(bar).toHaveCount(0)
  expect(await history(page, leadId)).toMatchObject({ running: true, queue: [], total: 2 })

  // Even a stale client must not be able to interrupt with the background result.
  const stale = await page.request.post('/api/ai/queue/interrupt', {
    params: { session_id: leadId, queueId: `delegate-${batch}` },
  })
  expect(stale.status()).toBe(409)
  const sent = await postFromUI(page, '/api/ai/queue', () => chat.sendMessage(mine))
  const { queueId } = sent.request().postDataJSON()
  await expect(bar.locator('.queued-bar-preview')).toHaveText(mine)
  await expect(bar.locator('.queued-bar-count')).toHaveCount(0)
  const action = await postFromUI(page, '/api/ai/queue/interrupt', () =>
    bar.locator('.queued-bar-header-action').click())
  expect(new URL(action.url()).searchParams.get('queueId')).toBe(queueId)
  expect(await action.json()).toMatchObject({ interrupted: true })
  await expect(bar).toHaveCount(0)
  await expect(badge).toHaveCount(1, { timeout: 25_000 })
  await expect(page.locator('.chat-message.user .msg-card')).toHaveCount(2)
  await expect(page.locator('.chat-message.user').filter({ hasText: batch })).toHaveCount(0)
  await expectMockReply(chat)
  expect(await history(page, leadId)).toMatchObject({
    running: false, queue: [], messages: [
      { role: 'user', content: first }, { role: 'assistant' },
      { role: 'user', content: mine }, { role: 'assistant' },
      { role: 'user', source: 'delegate', content: expect.stringContaining(batch) },
      { role: 'assistant', content: expect.stringContaining('processed it successfully') },
    ],
  })
  await chat.textarea.press('ArrowUp')
  await expect(chat.textarea).toHaveValue(mine)
  await chat.textarea.press('ArrowDown')
  await selectMember(page)
  await page.locator('.member-bar .fbtn').click()
  await expect(badge).toHaveCount(1)
  await expect(page.locator('.chat-message.user .msg-card')).toHaveCount(2)
  await expect(bar).toHaveCount(0)
})

test('a queued member message interrupts the current reply without waking the lead', async ({ page, conversation }) => {
  const chat = new ChatPage(page)
  const { memberId } = conversation
  const first = `member-first-${memberId} [mock:slow-reply:20000]`
  const second = `member-followup-${memberId}`
  await queueMemberMessage(chat, memberId, first)
  await expect(page.locator('.chat-message.assistant[data-streaming="true"]')).toBeVisible({ timeout: 20_000 })

  const { queueId } = await queueMemberMessage(chat, memberId, second)
  expect(queueId).toBeTruthy()
  const bar = page.locator('.queued-bar')
  await expect(bar.locator('.queued-bar-preview')).toHaveText(second)

  // The ACP mock uses interrupt-and-send. A natural drain would also deliver the second message.
  const action = await postFromUI(page, '/api/ai/queue/interrupt', () =>
    bar.locator('.queued-bar-header-action').click())
  const params = new URL(action.url()).searchParams
  expect(params.get('session_id')).toBe(memberId)
  expect(params.get('queueId')).toBe(queueId)
  expect(await action.json()).toMatchObject({ interrupted: true })
  await expect(bar).toHaveCount(0)
  await expect(page.locator('.chat-message.user').filter({ hasText: second })).toHaveCount(1)
  await expectMockReply(chat)
  await expectMemberBar(page)
  await backToLead(page, conversation)

  // Reopen the existing member and check both the UI and the persisted timeline.
  await selectMember(page)
  await expectMemberBar(page)
  await expect(page.locator('.chat-message.user')).toContainText([first, second])
  const member = await history(page, memberId)
  expect(member).toMatchObject({ sessionType: 'delegate_member', agentId: 'acp-mock-b', running: false, queue: [] })
  const messages: { role: string; content: string }[] = member.messages
  expect(messages.filter(m => m.role === 'user').map(m => m.content)).toEqual([first, second])
  expect(messages.at(-1)).toMatchObject({
    role: 'assistant', content: expect.stringContaining('processed it successfully'),
  })
  await backToLead(page, conversation)
})

test('a file uploaded in the member drawer stays on the private message after reopening', async ({ page, conversation }) => {
  const chat = new ChatPage(page)
  const { memberId } = conversation
  const fileName = `member-${memberId}.txt`
  const path = `.clawbench/uploads/${fileName}`
  const contents = `Private attachment for ${memberId}`
  const message = `member-file-${memberId}`

  await page.locator('.chat-input-row .chat-attach-btn').click()
  const drawer = page.locator('.bs-panel').filter({ has: page.locator('.ad-header') })
  await expect(drawer).toBeVisible()
  const upload = await postFromUI(page, '/api/upload/file', () =>
    drawer.locator('input[type="file"]:not([accept])').setInputFiles({
      name: fileName, mimeType: 'text/plain', buffer: Buffer.from(contents),
    }))
  expect(await upload.json()).toMatchObject({ ok: true, path })
  try {
    await expect(drawer.locator('.ad-footer .chat-file-attachment')).toContainText(fileName)
    await drawer.locator('[data-action="attach-ok"]').click()
    await expect(drawer).toBeHidden()
    const chip = page.locator('.chat-input-wrapper .chat-file-attachment')
    await expect(chip).toContainText(fileName)

    const { files } = await queueMemberMessage(chat, memberId, message)
    expect(files).toMatchObject([{ path }])
    await expect(chip).toHaveCount(0)
    const bubble = page.locator('.chat-message.user').filter({ hasText: message })
    await expect(bubble.locator('.chat-file-attachment')).toContainText(fileName)
    await expectMockReply(chat)
    await backToLead(page, conversation)
    await selectMember(page)
    await expectMemberBar(page)
    await expect(bubble.locator('.chat-file-attachment')).toContainText(fileName)

    const member = await history(page, memberId)
    expect(member.messages[0]).toMatchObject({ role: 'user', content: message, files: [{ isDir: false }] })
    // The queue resolves the project-relative upload to a native absolute path.
    expect(member.messages[0].files[0].path.replaceAll('\\', '/')).toContain(path)
    const saved = await page.request.get(`/api/fs/raw/${path}`)
    await expect(saved).toBeOK()
    expect(await saved.text()).toBe(contents)
  } finally {
    await expect(await page.request.delete('/api/upload/recent', { data: { path } })).toBeOK()
  }
})

test('stopping a busy member cancels its reply and drops its pending message', async ({ page, conversation }) => {
  const chat = new ChatPage(page)
  const { memberId } = conversation
  const first = `member-stop-${memberId} [mock:slow-reply:60000]`
  const pending = `member-drop-${memberId}`
  await queueMemberMessage(chat, memberId, first)
  await expect(page.locator('.chat-message.assistant[data-streaming="true"]')).toBeVisible({ timeout: 20_000 })
  const { queueId } = await queueMemberMessage(chat, memberId, pending)
  await expect(page.locator('.queued-bar-preview')).toHaveText(pending)
  expect(await history(page, memberId)).toMatchObject({ running: true, queue: [{ queueId, text: pending }] })

  await chat.stopButton.click()
  await page.locator('.chat-stop-btn.primed').click()
  await expect(chat.stopButton).toBeHidden()
  await expect(page.locator('.queued-bar')).toHaveCount(0)
  // WS cancellation can clear the running flag before the assistant row is finalized.
  await expect(async () => {
    const stopped = await history(page, memberId)
    expect(stopped).toMatchObject({
      running: false, queue: [], messages: [{ role: 'user', content: first }, { role: 'assistant' }],
    })
    expect(stopped.messages[1].streaming).toBeFalsy()
    expect(JSON.parse(stopped.messages[1].content)).toMatchObject({ cancelled: true })
  }).toPass({ timeout: 15_000 })
  await expect(chat.textarea).toBeEditable()
  await expectMemberBar(page)
  await backToLead(page, conversation)
  await expect(chat.textarea).toBeEditable()
})

test('returning to the lead restores normal direct sending and leaves the member idle', async ({ page, conversation }) => {
  const chat = new ChatPage(page)
  const { leadId, memberId } = conversation
  await backToLead(page, conversation)
  await expect(chat.textarea).toBeEditable()
  const message = `lead-only-${leadId}`
  const sent = await postFromUI(page, '/api/ai/chat', () => chat.sendMessage(message))
  expect(new URL(sent.url()).searchParams.get('session_id')).toBe(leadId)
  expect(sent.request().postDataJSON()).toMatchObject({ message })
  expect(await sent.json()).toMatchObject({ sessionId: leadId, started: true })
  await expect(chat.getLastUserMessage()).toContainText(message)
  await expectMockReply(chat)
  // The collapsed group bar must leave the top of the transcript unobstructed.
  const barBottom = await page.locator('.delegate-panel').evaluate(el => el.getBoundingClientRect().bottom)
  expect(await page.locator('.chat-messages').evaluate(el => el.getBoundingClientRect().top)).toBeGreaterThanOrEqual(barBottom)
  await expect.poll(() => history(page, leadId)).toMatchObject({
    sessionType: 'chat', agentId: 'acp-mock', running: false, queue: [],
    messages: [
      { role: 'user', content: message },
      { role: 'assistant', content: expect.stringContaining('processed it successfully') },
    ],
  })

  await selectMember(page)
  await expectMemberBar(page)
  await expect(page.locator('.chat-message.user, .chat-message.assistant, .queued-bar')).toHaveCount(0)
  expect(await history(page, memberId)).toMatchObject({ running: false, total: 0, queue: [] })
})

test('group pause locks the member input until resume and keeps the return button', async ({ page, conversation }) => {
  const chat = new ChatPage(page)
  await backToLead(page, conversation)
  for (const action of ['pause', 'resume']) {
    const paused = action === 'pause'
    const panel = page.locator('.delegate-panel')
    const updated = await postFromUI(page, `/api/delegate/sessions/${conversation.leadId}/${action}`, () =>
      panel.locator('.delegate-control').click())
    expect(await updated.json()).toMatchObject({ paused })
    await expect(panel.locator('.delegate-metrics > svg')).toHaveCount(paused ? 1 : 0)
    await selectMember(page)
    await expectMemberBar(page)
    await expect(chat.textarea).toBeVisible()
    if (paused) {
      await expect(chat.textarea).toBeDisabled()
      expect(await history(page, conversation.memberId)).toMatchObject({ running: false, total: 0, queue: [] })
    } else {
      await expect(chat.textarea).toBeEditable()
      await queueMemberMessage(chat, conversation.memberId, 'member after resume')
      await expectMockReply(chat)
    }
    await backToLead(page, conversation)
  }
})
