import { describe, expect, it } from 'vitest'
import { parseMessages, buildMessageSnapshot } from '@/utils/chatSessionUtils'

describe('delegate member session wiring', () => {
  it('keeps the native composer and routes member messages through the group lock and queue', async () => {
    const { default: src } = await import('../ChatPanelContent.vue?raw')
    expect(src).toContain("identity.currentSessionType.value === 'delegate_member'")
    expect(src).toMatch(/<ChatInputBar\s+v-if="agentsList[^"]*"\s+:isDelegateMember="isDelegateMember"/)
    expect(src).toContain('if (loading.value || isDelegateMember.value)')
    expect(src).toContain('const delegateLocked = computed(() => !!delegateSession.state.value?.paused')
    expect(src).toMatch(/async function sendMessageNow\([^)]*\) \{[\s\S]*?if \(effectiveInputDisabled\.value\) return false/)
    expect(src).toMatch(/async function handleToolSendMessage\(text\) \{\s*if \(!text \|\| delegateLocked\.value\) return/)
    expect(src).toContain('<DelegateMemberBar v-if="isDelegateMember"')
    expect(src, 'a member finishing is not a reply to the user').toContain('if (!replayed && !isDelegateMember.value) playNotificationSound()')
    expect(src).toContain('if (!isDelegateMember.value) notification.show(title, opts)')
  })
})
// ── parseMessages ──

describe('parseMessages', () => {
  const mockParser = (content: string) => {
    const blocks = content ? [{ type: 'text', text: content }] : []
    return { blocks, metadata: null, cancelled: false }
  }

  it('parses assistant messages with blocks and metadata', () => {
    const raw = [{ id: '1', role: 'assistant', content: 'Hello' }]
    const result = parseMessages(raw, mockParser)
    expect(result[0].blocks).toEqual([{ type: 'text', text: 'Hello' }])
  })




  it('strips streaming flag when session is not running', () => {
    const raw = [{ id: '1', role: 'assistant', content: 'Hello', streaming: true }]
    const result = parseMessages(raw, mockParser, false)
    expect(result[0].streaming).toBeUndefined()
    expect(result[0].fromDB).toBeUndefined()
  })

  it('keeps streaming flag and sets fromDB when session is running', () => {
    const raw = [{ id: '1', role: 'assistant', content: 'Hello', streaming: true }]
    const result = parseMessages(raw, mockParser, true)
    expect(result[0].streaming).toBe(true)
    expect(result[0].fromDB).toBe(true)
  })

  it('strips streaming flag from user messages', () => {
    const raw = [{ id: '1', role: 'user', content: 'Hi', streaming: true }]
    const result = parseMessages(raw, mockParser)
    expect(result[0].streaming).toBeUndefined()
  })

  it('parses user message with block-format content', () => {
    // parseMessages calls onParseAssistantContent for {"blocks":...} content,
    // then recursively unwraps nested JSON serializations inside text blocks
    // so a block-format string never renders as a literal JSON string.
    const raw = [{ id: '1', role: 'user', content: '{"blocks":[{"type":"text","text":"Hi"}]}' }]
    const result = parseMessages(raw, mockParser)
    // mockParser wraps the raw string as a text block; unwrapTextBlocks then
    // extracts the real text "Hi" instead of showing the JSON string.
    expect(result[0].blocks).toEqual([{ type: 'text', text: 'Hi' }])
  })

  it('creates text block for plain user message', () => {
    const raw = [{ id: '1', role: 'user', content: 'Hello' }]
    const result = parseMessages(raw, mockParser)
    expect(result[0].blocks).toEqual([{ type: 'text', text: 'Hello' }])
  })

  it('creates empty blocks for user message with no content', () => {
    const raw = [{ id: '1', role: 'user', content: '' }]
    const result = parseMessages(raw, mockParser)
    expect(result[0].blocks).toEqual([])
  })

  it('preserves existing blocks on user message if already present', () => {
    const existingBlocks = [{ type: 'text', text: 'existing' }]
    const raw = [{ id: '1', role: 'user', content: 'Hello', blocks: existingBlocks }]
    const result = parseMessages(raw, mockParser)
    expect(result[0].blocks).toBe(existingBlocks)
  })
})

// ── buildMessageSnapshot ──

describe('buildMessageSnapshot', () => {
  it('builds a fingerprint from message fields', () => {
    const msgs = [
      { id: '1', role: 'user', content: 'Hi', createdAt: '2024-01-01' },
      { id: '2', role: 'assistant', content: 'Hello', createdAt: '2024-01-02', streaming: true },
    ]
    const snapshot = buildMessageSnapshot(msgs)
    expect(snapshot).toBe('1:user:2:2024-01-01:0|2:assistant:5:2024-01-02:1')
  })

  it('handles missing fields gracefully', () => {
    const msgs = [{}]
    const snapshot = buildMessageSnapshot(msgs)
    // role is undefined, so the template literal produces "undefined"
    expect(snapshot).toBe(':undefined:0::0')
  })

  it('returns empty string for empty array', () => {
    expect(buildMessageSnapshot([])).toBe('')
  })
})

// ── Failed-send input restore ──
// When a message send fails (network disconnected / HTTP 5xx), the input box
// must NOT stay cleared — the text is restored so the user can retry.

// ── Group sessions always use "interrupt and send" ──
//
// The queued bubble's action must be "interrupt and send" in a group, never
// "insert into the current reply": a group turn has no single running reply to
// join, and the inject endpoint resolves the connection by the group id, which
// never exists (members run on connections keyed by their own row ids). The
// rule lives in resolveMidTurnSupported so it is unit tested; this pins the
// WIRING so the component cannot drift back to reading only the agent flag.
describe('ChatPanelContent — group forces interrupt mode', () => {
  async function source(): Promise<string> {
    const mod = await import('@/components/chat/ChatPanelContent.vue?raw')
    return typeof mod.default === 'string' ? mod.default : ''
  }

  /** Slice the arrow-function body of a `const X = computed(() => ...)` by
   *  brace depth, so the region is exactly that expression. A fixed-string
   *  terminator is fragile: a looser one (`\n)` vs `\n})`) silently widens the
   *  window into unrelated code and lets a regression hide behind an unrelated
   *  `isGroupSession.value` elsewhere in the component. */
  function computedBody(src: string, header: string): string {
    const start = src.indexOf(header)
    if (start < 0) return ''
    const open = src.indexOf('(', start)
    if (open < 0) return ''
    let depth = 0
    for (let i = open; i < src.length; i++) {
      const ch = src[i]
      if (ch === '(') depth++
      else if (ch === ')') {
        depth--
        if (depth === 0) return src.slice(open, i + 1)
      }
    }
    return ''
  }

  it('routes midTurnSupported through resolveMidTurnSupported with the group flag', async () => {
    const src = await source()
    const region = computedBody(src, 'const midTurnSupported = computed(')
    expect(region, 'midTurnSupported must exist').not.toBe('')
    expect(region, 'the group flag must gate insert').toMatch(/isGroupSession\.value/)
    expect(region, 'the shared rule must be used').toMatch(/resolveMidTurnSupported\(/)
  })
})

// ── Concurrency switch IS plumbed through the chat panel ──
// The free-mode concurrency switch has two entry points that read one
// server-authoritative value: the group settings sheet (GroupSettingsSheet) and
// the chip in the chat input's session-info bar. The chip lives in
// ChatInputBar, so this component must forward the value down and the toggle
// back up. It must NOT call setGroupParallelDefault itself — App owns the PATCH
// and the roster refresh, exactly like the cruise switch next to it.
//
// The markers are the SWITCH's plumbing (groupParallelDefault / toggle-parallel),
// NOT `groupMode`: the mode string ("host" | "free") has an independent consumer
// here — ChatMessageList's group empty-state copy selects on it — so the two
// are asserted separately.
describe('ChatPanelContent — concurrency switch plumbing', () => {
  async function source(): Promise<string> {
    const mod = await import('@/components/chat/ChatPanelContent.vue?raw')
    return typeof mod.default === 'string' ? mod.default : ''
  }

  it('forwards the value down and the toggle back up', async () => {
    const src = await source()
    // Value: a prop declaration AND a binding onto ChatInputBar. Asserting only
    // the prop would pass with the binding deleted (the chip would then be
    // permanently off).
    expect(src).toMatch(/groupParallelDefault:\s*\{\s*type:\s*Boolean/)
    expect(src).toContain(':groupParallelDefault="props.groupParallelDefault"')
    // Toggle: declared in defineEmits AND re-emitted upward.
    expect(src).toContain("'toggle-group-parallel'")
    expect(src).toContain('@toggle-group-parallel="$emit(\'toggle-group-parallel\', $event)"')
  })

  it('does not call the PATCH itself (App owns it)', async () => {
    expect(await source()).not.toContain('setGroupParallelDefault')
  })
})

// ── Queued message edit ──
// The edit must SAVE IN PLACE. A "recall to input + resend" would put the
// message back at the END of the queue, costing the user exactly the wait the
// edit was meant to avoid.
describe('ChatPanelContent — queued message edit', () => {
  async function sourceRegion(start: string, end: string) {
    const mod = await import('@/components/chat/ChatPanelContent.vue?raw')
    const source = typeof mod.default === 'string' ? mod.default : ''
    return source.slice(source.indexOf(start), source.indexOf(end))
  }

  it('saves through editQueuedMessage instead of recalling and resending', async () => {
    const region = await sourceRegion('function handleEditPending(queueId)', '/** Merge every queued message')
    expect(region).toMatch(/manager\.editQueuedMessage\(/)
    // Recall-and-resend is the rejected design: it would re-queue the message.
    expect(region).not.toMatch(/recallQueuedMessage|prefillInput|sendMessage\(/)
  })

  it('opens the sheet on the entry instead of prompting for text alone', async () => {
    // The edit must carry ATTACHMENTS too, so a text-only prompt cannot express
    // it: the sheet is seeded from the entry and owns the draft.
    const region = await sourceRegion('function handleEditPending(queueId)', '/** Merge every queued message')
    expect(region).toMatch(/getQueue\(sessionId\)/)
    // The session is captured WITH the entry: the save is addressed by it.
    expect(region).toMatch(/editEntry\.value = \{ sessionId, entry \}/)

    const mod = await import('@/components/chat/ChatPanelContent.vue?raw')
    const source = typeof mod.default === 'string' ? mod.default : ''
    expect(source, 'the sheet must receive the entry being edited').toMatch(/:entry="editEntry \? editEntry\.entry : null"/)
    expect(source, 'and be closed through the same state').toMatch(/:open="editEntry !== null"/)
  })

  it('saves into the session the draft was opened from', async () => {
    // The queueId only exists in the session the entry was QUEUED IN. Re-reading
    // the active session here is the bug: a programmatic switch (deep link,
    // notification) retargets the PATCH, the server finds no such row and 409s,
    // and the user's edit is silently dropped with a wrong "already sent" toast.
    const region = await sourceRegion('async function handleEditSave({ text, files })', '/** Merge every queued message')
    expect(region).not.toMatch(/identity\.currentSessionId/)
    expect(region).toMatch(/manager\.editQueuedMessage\([^)]*,\s*sessionId\)/)
  })

  it('drops the draft when the active session changes', async () => {
    // Belt to the braces above: a draft that is bound to another session's
    // queue must not stay open over this one.
    const mod = await import('@/components/chat/ChatPanelContent.vue?raw')
    const source = typeof mod.default === 'string' ? mod.default : ''
    const at = source.indexOf('setActiveQueueSession(sid')
    expect(at, 'the queue-following watcher must exist').toBeGreaterThan(-1)
    const watcher = source.slice(
      source.lastIndexOf('watch(', at),
      source.indexOf('const stream = useChatStream', at),
    )
    expect(watcher, 'a draft must not survive a session switch').toMatch(/editEntry\.value = null/)
  })

  it('skips the request when neither the text nor the attachments changed', async () => {
    const region = await sourceRegion('function handleEditPending(queueId)', '/** Merge every queued message')
    expect(region).toMatch(/textChanged = text !== entry\.text\.trim\(\)/)
    // Identity, not structure: the same notion the send path dedupes by.
    expect(region).toMatch(/fileEntryKey\(f\) !== fileEntryKey\(currentFiles\[i\]\)/)
    expect(region).toMatch(/if \(!textChanged && !filesChanged\)/)
  })

  it('sends attachments only when they actually changed', async () => {
    // An absent `files` key means "keep the stored attachments" server-side, so
    // an unchanged list must not be sent: re-validating paths could fail a
    // text-only edit if a file was deleted from disk meanwhile.
    const region = await sourceRegion('function handleEditPending(queueId)', '/** Merge every queued message')
    expect(region).toMatch(/filesChanged \? files : undefined/)
  })

  it('keeps a dedicated editBusy so other rows stay usable', async () => {
    const mod = await import('@/components/chat/ChatPanelContent.vue?raw')
    const source = typeof mod.default === 'string' ? mod.default : ''
    expect(source).toMatch(/const editBusy = ref\(''\)/)
    // Passing it separately (not OR-ed into `busy`) is what keeps the other
    // rows' insert buttons enabled during a save.
    expect(source).toMatch(/:editBusy="editBusy"/)
  })
})

// ── Session switch ──
// Switching away must leave nothing of the old session running: its read-aloud
// (handled inside useAutoSpeech, at module scope) and its 语音对话 loop. The
// microphone staying open in a conversation the user is no longer looking at is
// the worse outcome — the loop would keep sending the user's words into a chat
// they left.
describe('ChatPanelContent — switching sessions tears down the previous one', () => {
  async function switchWatchRegion() {
    const mod = await import('@/components/chat/ChatPanelContent.vue?raw')
    const source = typeof mod.default === 'string' ? mod.default : ''
    const start = source.indexOf('watch(() => identity.currentSessionId.value, (sid) => {')
    expect(start, 'the session-switch watcher should exist').toBeGreaterThanOrEqual(0)
    return source.slice(start, source.indexOf('})', start))
  }

  it('stops 语音对话 when the user opens another session', async () => {
    const region = await switchWatchRegion()
    expect(region).toMatch(/freeDialog\.stop\(\)/)
  })

  it('keeps the loop when the id did not actually change', async () => {
    // A same-session reload (history refresh, reconnect) re-assigns the same id;
    // tearing the loop down there would stop the user's conversation for no
    // reason.
    const region = await switchWatchRegion()
    expect(region).toMatch(/sid === freeDialogSessionId\(\)/)
    expect(region).toMatch(/return/)
  })

  it('leaves read-aloud teardown to useAutoSpeech', async () => {
    // Deliberate: the panel can be unmounted while a switch happens (a
    // notification deep link), and the audio singleton must stop regardless of
    // who is on screen. Stopping it here too would be a second owner of the
    // same resource.
    const region = await switchWatchRegion()
    expect(region).not.toMatch(/autoSpeech\.stopAudio\(\)/)
  })
})

// ── Rewind does not put the removed question back into the input box ──
// The rewind truncates history and restarts the AI session; the question it
// deleted must NOT be pre-filled into the composer. A prefill would overwrite
// whatever the user had typed, and the removed text is already gone from the
// transcript — re-reading it in the input box is not something the user asked
// for. Guarded as source wiring because the panel is too heavy to mount.
describe('ChatPanelContent — rewind does not prefill the input', () => {
  async function rewindBody() {
    const mod = await import('@/components/chat/ChatPanelContent.vue?raw')
    const source = typeof mod.default === 'string' ? mod.default.replace(/\r\n/g, '\n') : ''
    const start = source.indexOf('async function handleRewindFromMessage')
    expect(start, 'handleRewindFromMessage must exist').toBeGreaterThanOrEqual(0)
    const end = source.indexOf('\n}\n', start)
    expect(end).toBeGreaterThan(start)
    return source.slice(start, end)
  }

  it('calls rewindSession and nothing else on the input bar', async () => {
    const body = await rewindBody()
    expect(body).toMatch(/manager\.rewindSession\(sid, msg\.id\)/)
    // No prefill / restore of the removed text into the composer.
    expect(body, 'rewind must not touch the input bar').not.toMatch(/inputBarRef/)
    expect(body, 'rewind must not prefill the removed question').not.toMatch(/prefillInput|restoredText|restoreInput/)
  })

  it('keeps the input bar free of a prefill entry point', async () => {
    // The helper existed only for the rewind prefill; leaving it exported would
    // invite the behaviour back without a test noticing.
    const mod = await import('@/components/chat/ChatInputBar.vue?raw')
    const source = typeof mod.default === 'string' ? mod.default : ''
    expect(source).not.toMatch(/function prefillInput/)
    expect(source).not.toMatch(/^\s*prefillInput,$/m)
  })
})

// ── 「输出完毕后朗读」：点一下要用一句话说明刚才那一下做了什么 ──
//
// 按钮只有一个闹钟图标，光看图形猜不出「点了会等这轮写完再读」。所以点下去
// 要把说明弹成 toast（待读时和取消时各一句），否则用户只能靠猜。
// 源码级校验：面板太重，不在这里挂载。
describe('ChatPanelContent — 待读朗读点击有提示', () => {
  async function toggleBody() {
    const mod = await import('@/components/chat/ChatPanelContent.vue?raw')
    const source = typeof mod.default === 'string' ? mod.default.replace(/\r\n/g, '\n') : ''
    const start = source.indexOf('function toggleStreamingSpeech')
    expect(start, 'toggleStreamingSpeech must exist').toBeGreaterThanOrEqual(0)
    const end = source.indexOf('\n}\n', start)
    expect(end).toBeGreaterThan(start)
    return source.slice(start, end)
  }

  it('排上「输出完毕后朗读」时弹出说明', async () => {
    const body = await toggleBody()
    expect(body).toMatch(/toast\.show\(t\('chat\.speech\.afterPending'\)/)
  })

  it('取消待读时也弹一句', async () => {
    const body = await toggleBody()
    expect(body).toMatch(/toast\.show\(t\('chat\.speech\.afterCancelled'\)/)
  })

  it('两句文案中英文都有', async () => {
    const zh = (await import('@/i18n/locales/zh')).default as any
    const en = (await import('@/i18n/locales/en')).default as any
    for (const loc of [zh, en]) {
      expect(loc.chat.speech.afterPending).toBeTruthy()
      expect(loc.chat.speech.afterCancelled).toBeTruthy()
    }
  })
})

// ── 工作流节点视图：分叉那条节点会话（不是运行会话） ──
// 节点视图里消息来自那条隐藏的节点会话；分叉必须拿它的 id 去请求，拿运行会话
// 的 id 会被后端 409（运行会话是聚合视图，不能分叉）。
describe('ChatPanelContent — 节点视图分叉的是节点会话', () => {
  async function forkBody() {
    const mod = await import('@/components/chat/ChatPanelContent.vue?raw')
    const source = typeof mod.default === 'string' ? mod.default : ''
    const start = source.indexOf('async function handleForkFromMessage')
    expect(start, 'handleForkFromMessage must exist').toBeGreaterThanOrEqual(0)
    const end = source.indexOf('\nasync function ', start + 1)
    expect(end, 'handleForkFromMessage body must have a following function').toBeGreaterThan(start)
    return source.slice(start, end)
  }

  it('takes the session id from composerSessionId (node session), not the run session', async () => {
    const body = await forkBody()
    expect(body).toMatch(/const sid = composerSessionId\.value/)
    expect(body).not.toMatch(/const sid = identity\.currentSessionId\.value/)
  })

  it('passes allowFork so the message bar offers fork in the node view', async () => {
    const mod = await import('@/components/chat/ChatPanelContent.vue?raw')
    const source = typeof mod.default === 'string' ? mod.default : ''
    expect(source).toMatch(/:allowFork="nodeViewActive"/)
  })
})
