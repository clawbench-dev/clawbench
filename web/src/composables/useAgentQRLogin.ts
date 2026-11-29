import { onBeforeUnmount, ref } from 'vue'
import { apiDelete, apiGet, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'

const TAG = 'AgentQRLogin'

export type AgentQRLoginState =
  | 'idle'
  | 'starting'
  | 'waiting'
  | 'success'
  | 'failed'
  | 'cancelled'
  | 'expired'

export interface AgentQRLoginStatus {
  backend: string
  state: AgentQRLoginState
  /** PNG data URL, present from `waiting` onwards. */
  image?: string
  /** Failure reason, or a note for cancelled/expired. */
  message?: string
}

/** How often the dialog asks the server whether the scan landed. */
const POLL_INTERVAL_MS = 1500

function endpoint(backendId: string): string {
  return `/api/backends/${encodeURIComponent(backendId)}/login/qr`
}

/**
 * In-app sign-in for a backend whose CLI prints a QR code.
 *
 * The server owns the child process (`BackendSpec.QRLoginCmd`) and the image;
 * this side only starts it, polls the state, and cancels when the dialog goes
 * away. The command itself is never sent from here — the server looks it up in
 * its registry.
 */
export function useAgentQRLogin(backendId: string) {
  const state = ref<AgentQRLoginState>('idle')
  const image = ref('')
  const message = ref('')
  const error = ref('')
  const starting = ref(false)

  let timer: ReturnType<typeof setInterval> | null = null
  let disposed = false

  function stopPolling() {
    if (timer !== null) {
      clearInterval(timer)
      timer = null
    }
  }

  function apply(status: AgentQRLoginStatus | null | undefined) {
    if (!status) return
    state.value = status.state
    if (status.image) image.value = status.image
    message.value = status.message || ''
    if (['success', 'failed', 'cancelled', 'expired', 'idle'].includes(status.state)) {
      stopPolling()
    }
  }

  async function poll() {
    try {
      const status = await apiGet<AgentQRLoginStatus>(endpoint(backendId))
      if (!disposed) apply(status)
    } catch (err) {
      if (disposed) return
      stopPolling()
      error.value = err instanceof Error && err.message ? err.message : String(err)
      appLog.w(TAG, `poll failed for ${backendId}`, err)
    }
  }

  async function start() {
    if (starting.value) return
    starting.value = true
    error.value = ''
    image.value = ''
    message.value = ''
    try {
      const status = await apiPost<AgentQRLoginStatus>(endpoint(backendId), {})
      if (disposed) return
      apply(status)
      if (state.value !== 'success' && state.value !== 'failed') {
        stopPolling()
        timer = setInterval(poll, POLL_INTERVAL_MS)
      }
    } catch (err) {
      // The server's message is actionable (no QR command, unknown backend);
      // a network failure has none, so fall back to the raw text.
      error.value = err instanceof Error && err.message ? err.message : String(err)
      appLog.w(TAG, `start failed for ${backendId}`, err)
    } finally {
      starting.value = false
    }
  }

  async function cancel() {
    stopPolling()
    try {
      await apiDelete(endpoint(backendId))
    } catch (err) {
      appLog.w(TAG, `cancel failed for ${backendId}`, err)
    }
  }

  onBeforeUnmount(() => {
    disposed = true
    stopPolling()
    // Closing the dialog while the CLI is still blocked must end the process;
    // otherwise it sits there until the server's 5-minute deadline.
    if (state.value === 'starting' || state.value === 'waiting') {
      void cancel()
    }
  })

  return { state, image, message, error, starting, start, cancel }
}
