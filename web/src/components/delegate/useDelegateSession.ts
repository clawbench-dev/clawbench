import { ref, watch, type Ref } from 'vue'
import { appLog } from '@/utils/appLog'
import { getDelegateSession, isActiveTask, type SessionState } from './api'

export function useDelegateSession(sessionId: Ref<string>, enabled: Ref<boolean>, leadRunning: Ref<boolean>, isMember: Ref<boolean> = ref(false)) {
  const state = ref<SessionState | null>(null)
  const parentId = ref('')
  let refreshCurrent: (() => void) | undefined

  watch([sessionId, enabled, isMember], ([id, on, member], _, onCleanup) => {
    state.value = null
    parentId.value = id && member ? sessionStorage.getItem(`clawbench_delegate_parent:${id}`) || '' : ''
    refreshCurrent = undefined
    if (!id || !on) return

    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout> | undefined
    let checking = false
    let ordinary = false
    let refreshPending = false

    async function refresh() {
      if (ordinary || controller.signal.aborted) return
      if (checking) {
        refreshPending = true
        return
      }
      clearTimeout(timer)
      checking = true
      try {
        let data = await getDelegateSession(parentId.value || id, controller.signal)
        if (controller.signal.aborted) return
        if (member && !data.delegate && data.parentId) {
          parentId.value = data.parentId
          data = await getDelegateSession(parentId.value, controller.signal)
        }
        if (controller.signal.aborted) return
        ordinary = !member && !data.delegate
        state.value = data.delegate && (!member || data.members.some(m => m.sessionId === id)) ? data : null
      } catch (err) {
        if (!controller.signal.aborted) appLog.w('Delegate', 'session refresh failed', err)
      } finally {
        checking = false
        if (!controller.signal.aborted && !ordinary) {
          if (refreshPending) {
            refreshPending = false
            void refresh()
          } else if (leadRunning.value || (member && !state.value) || state.value?.tasks.some(isActiveTask)
            || state.value?.members.some(m => m.direct && !state.value?.paused)) {
            timer = setTimeout(refresh, 3000)
          }
        }
      }
    }

    refreshCurrent = () => { void refresh() }
    void refresh()
    onCleanup(() => {
      controller.abort()
      clearTimeout(timer)
    })
  }, { immediate: true })

  // The lead can delegate at any point of its reply.
  watch(leadRunning, running => { if (running) refreshCurrent?.() })

  return {
    state,
    parentId,
    refresh: () => refreshCurrent?.(),
  }
}
