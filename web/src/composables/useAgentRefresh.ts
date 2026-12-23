import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { apiPost } from '@/utils/api'
import { useToast } from '@/composables/useToast'
import { applyRefreshedACPState, applyRefreshedModelList, useAgents } from '@/composables/useAgents'
import type { ModelPrice } from '@/utils/modelPrice'

/** Response of POST /api/harnesses/{id}/refresh-models. */
interface AgentRefreshResponse {
  models?: Array<{ id: string; name: string; default?: boolean; price?: ModelPrice }>
  /** ACP agents also return the lists they just reported. */
  acpState?: unknown
}

/** Shape of the errors apiPost rejects with (localized msgKey + optional detail). */
interface RefreshError {
  msgKey?: string
  detail?: { detail?: string }
}

/**
 * Client-side budget for one "refresh everything the agent offers" probe. It
 * covers the agent process starting, the session handshake (which starts MCP
 * servers) and the window in which the agent pushes its command list — far
 * beyond the 10s default, which would abort a probe that is still working and
 * report a failure for a healthy agent.
 */
export const AGENT_REFRESH_TIMEOUT_MS = 180_000

/**
 * The one "refresh everything this agent offers" action, shared by the chat
 * session sheet and the agent settings page so the two entry points cannot
 * drift apart.
 *
 * The backend answers with the resolved model list and, for an ACP agent, the
 * mode / thinking-level / slash-command lists the agent just reported. Both
 * halves are written into the shared agent cache; neither is a SELECTION — a
 * refresh never moves the user's current model/mode/effort.
 */
export function useAgentRefresh(agentId: () => string) {
  const { t } = useI18n()
  const toast = useToast()
  const { canRefreshAgentState, getAgent } = useAgents()
  const refreshing = ref(false)
  const canRefresh = computed(() => canRefreshAgentState(agentId()))

  /**
   * `silent` is for the automatic probe that runs right after a backend switch:
   * the user already got a "switched to X" confirmation, so a second toast
   * minutes later (when a CLI takes its time to start) would read as an
   * unrelated event. It suppresses the success toast and the "this backend has
   * no list to report" outcome; real failures still speak — a silent failure
   * would leave empty pickers with no explanation.
   */
  async function refresh(opts: { silent?: boolean } = {}) {
    if (refreshing.value) return
    const id = agentId()
    if (!id) return
    refreshing.value = true
    try {
      // The refresh moved to the HARNESS the agent runs on: the model list and
      // the capability snapshot belong to that row (agents only point at it).
      const harnessId = getAgent(id)?.harnessId || ''
      if (!harnessId) {
        toast.show(t('chat.sessionSetting.refreshFailed'), { icon: 'warning', type: 'error', duration: 3000 })
        return
      }
      const data = await apiPost<AgentRefreshResponse>(`/api/harnesses/${harnessId}/refresh-models`, {}, { timeoutMs: AGENT_REFRESH_TIMEOUT_MS })
      // Apply even an empty list: the backend resolves it against the agent's
      // own report, and "the agent offers nothing" is a real answer (a model
      // the user picked may have been removed). A truthiness guard would
      // silently ignore that case.
      if (data && Array.isArray(data.models)) {
        // The backend answers with the resolved list (same shape as GET
        // /api/agents), so the ACP view is not downgraded to the raw
        // discovered list.
        applyRefreshedModelList(id, data.models)
      }
      if (data?.acpState) {
        applyRefreshedACPState(id, data.acpState)
      }
      if (!opts.silent) {
        toast.show(t('chat.sessionSetting.refreshSuccess'), { icon: 'success', type: 'success', duration: 2000 })
      }
    } catch (err) {
      const e = err as RefreshError | undefined
      const msgKey = e?.msgKey
      if (msgKey === 'CLINotFound') {
        toast.show(t('chat.sessionSetting.cliNotFound'), { icon: 'warning', type: 'error', duration: 4000 })
      } else if (msgKey === 'ModelDiscoveryNotSupported') {
        // A silent probe (right after a backend switch) treats "this backend has
        // no list to report" as an answer, not a failure: nothing is broken and
        // there is nothing to do, so a red toast would read as "the switch
        // failed". A manual refresh still says why it did nothing.
        if (!opts.silent) {
          toast.show(t('chat.sessionSetting.discoveryNotSupported'), { icon: 'warning', type: 'error', duration: 4000 })
        }
      } else if (msgKey === 'ModelDiscoveryFailed') {
        // Show the backend's reason (e.g. which paths were probed) when
        // available, so users can tell an unsupported install layout from a
        // transient failure.
        const detail = e?.detail?.detail
        toast.show(
          detail
            ? t('chat.sessionSetting.discoveryFailedWithDetail', { detail })
            : t('chat.sessionSetting.discoveryFailed'),
          { icon: 'warning', type: 'error', duration: 6000 },
        )
      } else {
        toast.show(t('chat.sessionSetting.refreshFailed'), { icon: 'warning', type: 'error', duration: 3000 })
      }
    } finally {
      refreshing.value = false
    }
  }

  return { refreshing, canRefresh, refresh }
}
