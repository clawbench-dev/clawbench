import { ref, onUnmounted, watch, type Ref } from 'vue'
import { appLog } from '@/utils/appLog'
import { useGlobalEvents } from './useGlobalEvents'
import { appendThinkingDelta, findLastBlockOfType, isAskQuestionTool, isElicitationRequest, closeToolAsInterrupted, type ContentBlock } from '@/utils/chatStreamUtils.ts'
import type { ChatStreamEventData } from '@/utils/chatStreamUtils.ts'
import { ToolUseWatchdog } from '@/utils/toolUseWatchdog'

const TAG = 'TaskExecStream'

interface StreamingMsg {
  id?: number
  role: string
  content: string
  blocks: Array<Record<string, unknown>>
  streaming?: boolean
  cancelled?: boolean
  metadata?: unknown
  createdAt: string
}

export interface UseTaskExecStreamOptions {
  /** Session ID of the running execution */
  sessionId: Ref<string | null>
  /** Current execution status — when 'running', preview is active */
  status: Ref<string>
  /** Called when execution completes (status transitions away from 'running') */
  onComplete?: () => void
}

/**
 * Composable for live preview of a running task execution.
 *
 * Connects to the WS chat_stream channel for the session.
 * Auto-cleanup on unmount or when execution completes.
 */
export function useTaskExecStream(options: UseTaskExecStreamOptions) {
  const { sessionId, status, onComplete } = options

  const streamingMsg = ref<StreamingMsg | null>(null)
  const isStreaming = ref(false)
  /** Session this instance currently holds a subscription for. */
  let subscribedSid: string | null = null

  const ASK_CARD_FALLBACK_MS = 30000
  // Fallback for a native AskUserQuestion card only — see shouldArmAskFallback.
  const toolUseWatchdog = new ToolUseWatchdog()

  // A native AskUserQuestion never receives a tool_result (the answer arrives as
  // a chat message), so its card needs a fallback or it spins for the rest of the
  // execution. A live elicitation (AskUserQuestion with an elicitationId) is
  // exempt: the agent is blocked on that RPC and `done` only arrives once the
  // user answers — see isElicitationRequest.
  //
  // Every other tool either reports completion or is closed by the execution's
  // terminal path, so silence must not become a verdict: a long build that emits
  // no progress for 30s was shown as 已中断 and then flipped to success.
  function shouldArmAskFallback(name?: unknown, input?: unknown): boolean {
    return isAskQuestionTool(name as string | undefined) && !isElicitationRequest(input)
  }

  const { onEvent, sendWsMessage, connected } = useGlobalEvents()

  function ensureStreamingMsg(): StreamingMsg {
    if (!streamingMsg.value) {
      streamingMsg.value = {
        role: 'assistant',
        content: '',
        blocks: [],
        streaming: true,
        createdAt: new Date().toISOString(),
      }
    }
    return streamingMsg.value
  }

  function clearToolUseTimeouts() {
    toolUseWatchdog.clearAll()
  }

  function stopPreview() {
    const sid = sessionId.value
    if (sid) sendWsMessage({ type: 'unsubscribe', session_id: sid })
    subscribedSid = null
    clearToolUseTimeouts()
    isStreaming.value = false
    if (streamingMsg.value) {
      delete streamingMsg.value.streaming
    }
  }

  // ── WS event handler for chat_stream events ──

  const unsubscribeFromWs = onEvent((event: string, data: unknown) => {
    if (event !== 'chat_stream') return
    const csData = data as ChatStreamEventData
    if (csData.session_id !== sessionId.value) return

    const payload = csData.payload as Record<string, unknown>

    switch (csData.event_type) {
      case 'stream_start': {
        const sm = streamingMsg.value
        if (sm && payload.message_id) sm.id = payload.message_id as number
        break
      }

      case 'content_reset': {
        const sm = streamingMsg.value
        if (!sm) return
        sm.blocks = []
        sm.metadata = undefined
        break
      }

      case 'content': {
        const msg = streamingMsg.value
        if (!msg) return
        const blocks = msg.blocks as ContentBlock[]
        const existingText = findLastBlockOfType(blocks, 'text')
        if (existingText) {
          existingText.text += (payload.content as string) ?? ''
        } else {
          blocks.push({ type: 'text', text: (payload.content as string) ?? '' })
        }
        break
      }

      case 'thinking': {
        const msg = streamingMsg.value
        if (!msg) return
        const blocks = msg.blocks as ContentBlock[]
        // Shared with the chat reducer so the two cannot diverge: a bare
        // positional scan opens a SECOND block when a tool_use sits after the
        // thinking block (a sub-agent's tool_use interleaves on the wire), which
        // produced two blocks with one think_id — the reported frozen head block.
        appendThinkingDelta(
          blocks,
          (payload.text as string) ?? '',
          payload.think_id as string | undefined,
          undefined,
          () => findLastBlockOfType(blocks, 'thinking'),
        )
        break
      }

      case 'thinking_done': {
        const msg = streamingMsg.value
        if (!msg) return
        const blocks = msg.blocks
        for (let i = blocks.length - 1; i >= 0; i--) {
          if (blocks[i].type === 'thinking') {
            blocks[i].done = true
            break
          }
        }
        break
      }

      case 'tool_use': {
        const msg = streamingMsg.value
        if (!msg) return
        // eslint-disable-next-line @typescript-eslint/no-explicit-any -- tool_use block shape is dynamic
        const data = payload as any
        const blocks = msg.blocks
        const existing = blocks.find((b: Record<string, unknown>) => b.type === 'tool_use' && b.id === data.id)
        if (data.done) {
          if (existing) {
            existing.done = true
            if (data.status !== undefined) existing.status = data.status
            if (data.summary !== undefined) existing.summary = data.summary
            if (data.display_name !== undefined) existing.display_name = data.display_name
            if (data.file_path !== undefined) existing.file_path = data.file_path
            if (data.duration_ms !== undefined) existing.duration_ms = data.duration_ms
          }
          toolUseWatchdog.clear(data.id)
        } else {
          if (existing) {
            if (data.input && Object.keys(data.input).length > 0) existing.input = data.input
            if (data.name) existing.name = data.name
            if (data.status !== undefined) existing.status = data.status
            if (data.summary !== undefined) existing.summary = data.summary
            if (data.display_name !== undefined) existing.display_name = data.display_name
            if (data.file_path !== undefined) existing.file_path = data.file_path
            // Progress event: keep the tool running. Only the ask card's own
            // fallback is armed (see shouldArmAskFallback).
            if (shouldArmAskFallback(existing.name, existing.input)) {
              toolUseWatchdog.start(data.id, ASK_CARD_FALLBACK_MS, () => {
                if (!existing.done) {
                  // Stalled is not finished — see closeToolAsInterrupted.
                  appLog.w(TAG, `ask card ${data.id} still open after ${ASK_CARD_FALLBACK_MS}ms, closing it`)
                  closeToolAsInterrupted(existing)
                }
              })
            }
          } else {
            // eslint-disable-next-line @typescript-eslint/no-explicit-any -- tool_use block shape is dynamic
            const newBlock: any = {
              type: 'tool_use', name: data.name, id: data.id, done: false,
              status: data.status || '',
            }
            if (data.input && Object.keys(data.input).length > 0) newBlock.input = data.input
            if (data.summary) newBlock.summary = data.summary
            if (data.display_name) newBlock.display_name = data.display_name
            if (data.file_path) newBlock.file_path = data.file_path
            blocks.push(newBlock)
            if (shouldArmAskFallback(data.name, data.input)) {
              toolUseWatchdog.start(data.id, ASK_CARD_FALLBACK_MS, () => {
                if (!newBlock.done) {
                  // Stalled is not finished — see closeToolAsInterrupted.
                  appLog.w(TAG, `ask card ${data.id} still open after ${ASK_CARD_FALLBACK_MS}ms, closing it`)
                  closeToolAsInterrupted(newBlock)
                }
              })
            }
          }
        }
        break
      }

      case 'tool_result': {
        const msg = streamingMsg.value
        if (!msg) return
        // eslint-disable-next-line @typescript-eslint/no-explicit-any -- tool_result block shape is dynamic
        const data = payload as any
        const blocks = msg.blocks
        const existing = blocks.find((b: Record<string, unknown>) => b.type === 'tool_use' && b.id === data.id)
        if (existing) {
          if (data.name) existing.name = data.name
          if (data.status !== undefined) existing.status = data.status
          existing.done = true
          if (data.duration_ms !== undefined) existing.duration_ms = data.duration_ms
        }
        toolUseWatchdog.clear(data.id)
        break
      }

      case 'metadata': {
        const msg = streamingMsg.value
        if (!msg) return
        msg.metadata = payload
        break
      }

      case 'done': {
        clearToolUseTimeouts()
        stopPreview()
        onComplete?.()
        break
      }

      case 'cancelled': {
        const msg = streamingMsg.value
        if (msg) msg.cancelled = true
        stopPreview()
        onComplete?.()
        break
      }

      case 'error': {
        appLog.e(TAG, 'Stream error:', payload)
        stopPreview()
        onComplete?.()
        break
      }
    }
  })

  // Re-subscribe on WS reconnect
  const stopConnectedWatch = watch(connected, (isConnected) => {
    if (isConnected && isStreaming.value && sessionId.value) {
      appLog.i(TAG, 'WS reconnected, re-subscribing to session stream')
      subscribedSid = sessionId.value
      sendWsMessage({ type: 'subscribe', session_id: sessionId.value })
    }
  })

  // ── Start preview ──

  function startPreview() {
    const sid = sessionId.value
    if (!sid || status.value !== 'running') return
    ensureStreamingMsg()
    // The detail view re-fires this on every polled refresh (the execution
    // object is replaced every ~1.5s), which used to send a subscribe frame
    // each time — 966 in one day for a single execution.
    if (isStreaming.value && subscribedSid === sid) return
    isStreaming.value = true
    subscribedSid = sid
    sendWsMessage({ type: 'subscribe', session_id: sid })
  }

  // ── Cleanup ──

  onUnmounted(() => {
    stopPreview()
    unsubscribeFromWs()
    stopConnectedWatch()
  })

  return {
    /** Reactive streaming message with blocks for ChatMessageItem rendering */
    streamingMsg,
    /** Whether preview is active */
    isStreaming,
    /** Start live preview (WS subscribe) */
    startPreview,
    /** Stop preview and clean up (WS unsubscribe) */
    stopPreview,
  }
}
