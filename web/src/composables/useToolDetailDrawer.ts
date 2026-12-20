import { ref, computed, nextTick, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useTabDrawer } from '@/composables/useTabDrawer'
import { shouldRetryToolFetch, resolveEffectiveMsgId, type ContentBlock } from '@/utils/chatStreamUtils.ts'
import { formatToolOutput, verifyToolOutputAnnotations } from '@/utils/renderToolDetail.ts'
import { askCardKey } from '@/utils/askQuestionState.ts'
import { appLog } from '@/utils/appLog'
import { getShareToolCall } from '@/share/shareMode'

const TAG = 'ToolDetailDrawer'

interface ToolBlock {
  msgId?: string | number
  blockIdx?: number
  /** Tool call id (the backend's `ask-<uuid>` for AskUserQuestion cards).
   *  Preferred over tool_id for the answer-state key: it is the same value the
   *  chat list keys its card by, so both views share one answer. */
  id?: string | number
  name?: string
  display_name?: string
  summary?: string
  input?: Record<string, unknown>
  output?: unknown
  status?: string
  done?: boolean
  tool_id?: string | number
  duration_ms?: number
  /**
   * A card block whose declaration says `expand`: the drawer's body is the card
   * module, mounted by `CardHost` inside the drawer, and this block carries
   * what the host needs (the block itself plus the chat helpers a built-in card
   * reads). The shell — icon, name, summary, status — is the drawer's header.
   */
  card?: {
    block: Record<string, unknown>
    sessionId?: string
    taskEntry?: Record<string, unknown> | null
    icon?: string
    getAgentBackend?: (agentId: string) => string
    getAgentName?: (agentId: string) => string
    getAgentAvatar?: (agentId: string) => string
  } | null
}

interface ChatRenderRef {
  formatToolInput: (input: Record<string, unknown>, name: string, opts: Record<string, unknown>) => string
  toolCallSummary: (block: ToolBlock) => string
  [key: string]: unknown
}

interface ToolDetailDrawerOptions {
  chatRender: ChatRenderRef
  /** Tab ID this drawer belongs to (e.g. 'chat', 'tasks'). The drawer auto-hides
   *  when the user switches away and auto-restores when switching back. */
  tabId: string
  onFileOpen?: (path: string, lineStart?: number, lineEnd?: number, lineRanges?: string) => void
  findLiveBlock?: (ids: { msgId: string | number; blockIdx: number }) => ToolBlock | null
  /** Optional session ID for tool-call API fallback. When the session has
   *  multiple assistant messages (e.g. ACP sessions), the tool call may
   *  be stored under a different message_id. Passing session_id enables the backend
   *  to fall back to tool_id+session_id lookup. */
  sessionId?: () => string | undefined
}

/**
 * Shared tool detail drawer logic for ChatPanelContent and TaskExecDetail.
 * Uses useTabDrawer so the BottomSheet (teleported to <body>) is visually
 * hidden when the owning tab is deactivated, and auto-restores on return.
 */
export function useToolDetailDrawer(options: ToolDetailDrawerOptions) {
  const { chatRender, onFileOpen, findLiveBlock, sessionId, tabId } = options
  const { t } = useI18n()

  const drawer = useTabDrawer(tabId)
  const toolDetailData = ref({
    name: '' as string,
    subagentType: '' as string,
    summary: '' as string,
    inputHtml: '' as string,
    outputHtml: '' as string,
    /** Ask-card key for the drawer body (same key the chat list uses). */
    askKey: '' as string,
    // The tool call as a render module sees it (`ctx.item`): the input object
    // and the raw result text, which the string path only has as HTML. An app
    // module draws from these; both may arrive late (the detail fetch).
    input: {} as Record<string, unknown>,
    output: '' as string,
    toolCallId: '' as string,
    status: '' as string,
    done: true as boolean,
    duration: 0 as number,
    displayNameOverride: '' as string,
    // Set when the body is a card module rather than rendered HTML (a card
    // declared `expand`). The drawer mounts the module instead of showing HTML.
    card: null as ToolBlock['card'],
    _fetchIds: null as { toolId: string | number; msgId: string | number } | null,
  })

  // Tracks which tool block is being shown for reactive updates
  const activeToolOverlay = ref<{ msgId: string; blockIdx: number } | null>(null)

  /**
   * Ask-card identity for the answer-state store.
   *
   * Must match the key ContentBlocks.vue builds for the same card, so an answer
   * typed in the drawer and one typed in the list are the same answer rather
   * than two divergent copies. Uses the tool call id (the backend's
   * `ask-<uuid>`, persisted to chat_tool_calls), which is stable across reloads.
   *
   * Callers MUST pass `sessionId`. Omitting it silently keys every card under
   * the 'no-session' fallback, which the chat list (which has the real session)
   * will never match — the two views would then hold separate answers.
   */
  function askKeyForToolBlock(block: ToolBlock | null | undefined): string {
    const id = block?.id ?? block?.tool_id
    return askCardKey(sessionId?.() || '', 'tool', String(id ?? 'unknown'))
  }
  // Fetch-in-flight guard: prevents concurrent fetchToolCallDetail calls from polling timer
  let _fetchInFlight = false
  // If user clicks retry while a fetch is in flight, flag to re-fetch after current one completes
  let _retryRequested = false

  /**
   * `done` only ever moves FORWARD (running → finished); a tool never starts
   * running again. Every source of it here is a lagging copy of that one
   * transition — the live block (WS events) and the API record
   * (chat_tool_calls, written by the ~500 ms streaming flush) — so assigning it
   * verbatim let a stale copy undo a newer fact:
   *
   *  - the detail of a tool that had just finished opened its fetch while the
   *    row still said done=false; the response landed AFTER the live block's
   *    done=true, and the drawer spun forever on a tool the transcript already
   *    showed as completed;
   *  - a settled row whose tool never reported a result (cancelled turn, crashed
   *    agent, steer split) keeps done=false in chat_tool_calls for the rest of
   *    its life, while the transcript renders it as done (parseAssistantContent
   *    cannot know, so it does not leave a spinner).
   *
   * Both showed up as "详情还在执行，收起状态下却是已完成". Only raise it, never
   * lower it.
   */
  function markDone(done: unknown) {
    if (done === true) toolDetailData.value.done = true
  }

  /**
   * `status` is the verdict and it is just as sticky: the API record can be
   * older than the block the drawer opened on (a cancelled turn keeps an empty
   * status in that table for ever), and assigning its '' verbatim would erase
   * "interrupted"/"error" and fall back to the green check.
   */
  function applyStatus(status: unknown) {
    if (typeof status === 'string' && status !== '') toolDetailData.value.status = status
  }

  function toolCallEmptyState(msg: string) {
    return `<div class="tool-call-empty"><span class="tool-call-empty-msg">${msg}</span><button class="tool-call-retry-btn" onclick="this.closest('.tool-call-empty').dataset.retry='1'">${t('chat.contentBlocks.retry')}</button></div>`
  }

  /** After HTML is assigned to toolDetailData, verify file path and commit hash annotations. */
  function _verifyAnnotations() {
    nextTick(() => {
      // ToolDetailDrawer's BottomSheet is teleported to <body>, find it by its body class.
      // A mounted ToolRenderHost verifies its own body right after mounting
      // (and drains the adapter's accumulators), so only string-fallback nodes
      // are verified here — doing both would drain before the host mounts.
      const body = document.querySelector('.tool-detail-body') as HTMLElement | null
      if (!body) return
      if (!body.querySelector('.tool-render-host[data-tool-render-part="input"]')) {
        const inputEl = body.querySelector(':scope > div:not(.tool-output-section):not(.tool-render-source):not(.tool-render-host)') as HTMLElement | null
        if (inputEl) verifyToolOutputAnnotations('input', inputEl)
      }
      const outputBody = body.querySelector('.tool-output-body') as HTMLElement | null
      if (outputBody && !outputBody.querySelector('.tool-render-host')) {
        verifyToolOutputAnnotations('output', outputBody)
      }
    })
  }

  function handleShowToolDetail(block: ToolBlock) {
    const { formatToolInput, toolCallSummary } = chatRender

    // Reset fetch-in-flight guard for new tool detail
    _fetchInFlight = false
    _retryRequested = false

    // Store identifiers for reactive lookup (survives messages array replacement on loadHistory)
    if (block.blockIdx !== undefined) {
      activeToolOverlay.value = { msgId: String(block.msgId), blockIdx: block.blockIdx }
    } else {
      // Clear it: leaving the previous tool's coordinates in place made the
      // live-block watcher copy THAT tool's done/status/duration onto this one
      // (a summary card has no block index at all).
      activeToolOverlay.value = null
    }

    const hasInput = block.input && Object.keys(block.input).length > 0
    const hasOutput = !!block.output
    // A card's body is its module, not HTML: no input/output rendering, no
    // detail fetch. Its title comes from the declaration (which the chat side
    // resolved for the pill), and it is always a finished, successful row.
    const card = block.card || null
    const askKey = card ? '' : askKeyForToolBlock(block)

    drawer.open()
    toolDetailData.value = {
      name: block.name || '',
      subagentType: card
        ? ''
        : block.display_name || (block.input as Record<string, unknown>)?.subagent_type as string || (block.input as Record<string, unknown>)?.agent as string || '',
      summary: block.summary || (card ? '' : toolCallSummary(block)),
      inputHtml: card ? '' : (hasInput ? formatToolInput(block.input!, block.name || '', { done: block.done, status: block.status, output: block.output, askKey }) : ''),
      outputHtml: card ? '' : (hasOutput ? formatToolOutput(block.output as string, block.name || '', { annotate: !!block.done, input: block.input }) : ''),
      askKey,
      status: block.status || '',
      done: !!block.done,
      duration: block.duration_ms || 0,
      displayNameOverride: card
        ? block.display_name || ''
        : (block.name === 'DeepThink' && !block.display_name ? t('chat.message.deepThinking') : ''),
      input: (block.input || {}) as Record<string, unknown>,
      output: block.output != null ? String(block.output) : '',
      toolCallId: String(block.id ?? block.tool_id ?? ''),
      card,
      _fetchIds: null,
    }

    // Verify file path and commit hash annotations after DOM update
    _verifyAnnotations()

    // Fetch tool call detail from API if input/output are missing
    if (!card && (!hasInput || !hasOutput) && block.tool_id && block.msgId) {
      const toolId = block.tool_id
      const msgId = block.msgId
      toolDetailData.value._fetchIds = { toolId, msgId }
      fetchToolCallDetail(toolId, msgId, block)
    }
  }

  function handleOverlayRetryClick(e: MouseEvent) {
    const empty = (e.target as HTMLElement).closest('.tool-call-empty') as HTMLElement | null
    if (!empty || empty.dataset.retry !== '1') return
    empty.dataset.retry = ''
    const ids = toolDetailData.value._fetchIds
    if (!ids) return
    if (_fetchInFlight) {
      _retryRequested = true
      return
    }
    let block: ToolBlock | null = null
    if (findLiveBlock && activeToolOverlay.value) {
      block = findLiveBlock(activeToolOverlay.value)
    }
    fetchToolCallDetail(ids.toolId, ids.msgId, block || { name: toolDetailData.value.name })
  }

  async function fetchToolCallDetail(toolId: string | number, msgId: string | number, block: ToolBlock, _retryCount = 0) {
    if (_fetchInFlight) return
    _fetchInFlight = true
    if (!toolDetailData.value.inputHtml) {
      toolDetailData.value.inputHtml = '<div class="tool-call-loading"><span class="li-spinner"></span></div>'
    }
    try {
      // Session-share mode inlines the tool payload, so render straight from the
      // snapshot instead of calling the authenticated detail endpoint.
      const shared = getShareToolCall(msgId, String(toolId))
      if (shared) {
        const { formatToolInput } = chatRender
        if (shared.input) {
          toolDetailData.value.input = shared.input as Record<string, unknown>
          toolDetailData.value.inputHtml = formatToolInput(shared.input as Record<string, unknown>, block.name || '', { done: shared.done ?? block.done, status: shared.status ?? block.status, output: shared.output || '', askKey: askKeyForToolBlock(block) })
        } else {
          toolDetailData.value.inputHtml = toolCallEmptyState(t('chat.contentBlocks.detailsUnavailable'))
        }
        if (shared.output) {
          toolDetailData.value.output = String(shared.output)
          // Share snapshots carry a finished tool, so annotate unconditionally.
          toolDetailData.value.outputHtml = formatToolOutput(shared.output, block.name || '', { input: shared.input as Record<string, unknown> | undefined })
        }
        if (shared.done !== undefined) markDone(shared.done)
        applyStatus(shared.status)
        if (shared.durationMs !== undefined && shared.durationMs > 0) toolDetailData.value.duration = shared.durationMs
        _verifyAnnotations()
        return
      }

      let url = `/api/ai/chat/tool-call?tool_id=${encodeURIComponent(toolId)}&message_id=${encodeURIComponent(msgId)}`
      const sid = sessionId?.()
      if (sid) url += `&session_id=${encodeURIComponent(sid)}`
      const resp = await fetch(url)
      if (!resp.ok) {
        // Retry on 404 (tool call may not yet be persisted during streaming)
        if (shouldRetryToolFetch(resp.status, _retryCount, drawer.isOpen.value)) {
          _fetchInFlight = false
          setTimeout(() => {
            if (!drawer.isOpen.value) return
            let liveBlock: ToolBlock | null = null
            if (findLiveBlock && activeToolOverlay.value) {
              liveBlock = findLiveBlock(activeToolOverlay.value)
            }
            const effectiveMsgId = resolveEffectiveMsgId(liveBlock as ContentBlock | undefined, activeToolOverlay.value?.msgId, msgId)
            fetchToolCallDetail(toolId, effectiveMsgId, liveBlock || block, _retryCount + 1)
          }, 800)
          return
        }
        if (resp.status !== 404) {
          toolDetailData.value.inputHtml = toolCallEmptyState(t('chat.contentBlocks.detailsUnavailable'))
        }
        return
      }
      const data = await resp.json()
      const { formatToolInput } = chatRender
      // Parsed once: the output renderer needs the same input (ViewImage loads
      // its preview from `image_path`).
      const fetchedInput: Record<string, unknown> | undefined = data.input
        ? (typeof data.input === 'string' ? JSON.parse(data.input) : data.input)
        : undefined
      if (fetchedInput) {
        toolDetailData.value.input = fetchedInput
        toolDetailData.value.inputHtml = formatToolInput(fetchedInput, block.name || data.name || '', { done: block.done, status: block.status, output: data.output || '', askKey: askKeyForToolBlock(block || data) })
      } else {
        toolDetailData.value.inputHtml = toolCallEmptyState(t('chat.contentBlocks.detailsUnavailable'))
      }
      if (data.output) {
        toolDetailData.value.output = String(data.output)
        // This fetch also runs while the tool is still streaming (the drawer's
        // 3 s poll), so annotation follows the same done-gate as the live path.
        const finished = data.done !== undefined ? !!data.done : !!block.done
        toolDetailData.value.outputHtml = formatToolOutput(data.output, block.name || data.name || '', { annotate: finished, input: fetchedInput })
      }
      // Verify file path and commit hash annotations after DOM update
      _verifyAnnotations()
      // Sync done/status from API response so the polling watcher can stop.
      // `done` may only be raised (see markDone) — this response can be older
      // than the live block it is being merged into.
      if (data.done !== undefined) markDone(data.done)
      applyStatus(data.status)
      if (data.duration_ms !== undefined && data.duration_ms !== null && data.duration_ms > 0) {
        toolDetailData.value.duration = data.duration_ms
      }
    } catch (e) {
      appLog.w(TAG, 'Failed to fetch tool call detail:', e)
      toolDetailData.value.inputHtml = toolCallEmptyState(t('chat.contentBlocks.detailsLoadFailed'))
    } finally {
      _fetchInFlight = false
      // If user clicked retry while a fetch was in flight, re-fetch immediately
      if (_retryRequested) {
        _retryRequested = false
        if (drawer.isOpen.value && toolDetailData.value._fetchIds) {
          const { toolId, msgId } = toolDetailData.value._fetchIds
          let block: ToolBlock | null = null
          if (findLiveBlock && activeToolOverlay.value) {
            block = findLiveBlock(activeToolOverlay.value)
          }
          fetchToolCallDetail(toolId, msgId, block || { name: toolDetailData.value.name })
        }
      }
    }
  }

  function handleFileOpenInOverlay(payload: string | { path: string; lineStart?: number; lineEnd?: number; lineRanges?: string }) {
    const { path, lineStart, lineEnd, lineRanges } = typeof payload === 'string' ? { path: payload, lineStart: undefined, lineEnd: undefined, lineRanges: undefined } : payload
    drawer.close()
    if (onFileOpen) {
      if (lineRanges) onFileOpen(path, lineStart, lineEnd, lineRanges)
      else onFileOpen(path, lineStart, lineEnd)
    }
  }

  function closeOverlay() {
    drawer.close()
    _fetchInFlight = false
    _retryRequested = false
  }

  const toolDetailOverlay = computed(() => ({ show: drawer.effectiveOpen.value, ...toolDetailData.value }))

  // Keep the drawer's done/status in sync with the live message block while the
  // drawer is open. The live block is the source of truth for streaming state;
  // the API-backed fetch (fetchToolCallDetail) only fills in input/output HTML.
  // Without this, the drawer would keep showing a spinner after the tool already
  // finished (or vice-versa) when the live block's done flips during streaming.
  if (findLiveBlock) {
    watch(
      () => {
        if (!activeToolOverlay.value) return null
        const block = findLiveBlock(activeToolOverlay.value)
        return block ? { done: !!block.done, status: block.status || '', duration: block.duration_ms || 0 } : null
      },
      (snap) => {
        if (!snap || !drawer.isOpen.value) return
        // done is monotonic (see markDone): the live block is the source of
        // truth for streaming state, but a response that already learned the
        // tool finished must not be walked back by a lagging live snapshot.
        markDone(snap.done)
        // Same rule for the verdict (see applyStatus), and duration only ever
        // grows.
        applyStatus(snap.status)
        toolDetailData.value.duration = snap.duration
      },
    )
  }

  return {
    drawer,
    isOpen: drawer.isOpen,
    effectiveOpen: drawer.effectiveOpen,
    toolDetailData,
    toolDetailOverlay,
    activeToolOverlay,
    handleShowToolDetail,
    handleOverlayRetryClick,
    fetchToolCallDetail,
    handleFileOpenInOverlay,
    closeOverlay,
    toolCallEmptyState,
  }
}
