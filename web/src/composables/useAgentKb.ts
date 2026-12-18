import { computed, ref, watch, type Ref } from 'vue'
import { patchAgentFields } from '@/composables/useSettingsConfig'
import { appLog } from '@/utils/appLog'

/** One row of GET /api/agents/{id}/kb-collections. */
export interface AgentKBRow {
  id: number
  name: string
  scope: 'global' | 'project' | string
  description?: string
  doc_count: number
  failed_count?: number
  selected?: boolean
}

export interface AgentKBOwner {
  id: string
  /** Collection ids explicitly ticked. */
  kbCollections?: { picked?: number[]; unpicked?: number[] }
}

/**
 * The per-agent knowledge-base catalogue, owned once by the detail page.
 *
 * The server returns each row's tick state (`selected`) using the one decision
 * rule (model.CollectionPicked): explicit tick → on, explicit untick → off,
 * neither → on (a knowledge base added later reaches every agent). The drawer
 * and the summary therefore read the same field.
 */
export function useAgentKb(agent: Ref<AgentKBOwner | null | undefined>) {
  const rows = ref<AgentKBRow[]>([])
  const projectPath = ref('')
  const loaded = ref(false)
  const loading = ref(false)
  const saving = ref(false)
  const error = ref('')

  const selectedCount = computed(() => rows.value.filter((c) => c.selected).length)

  async function load(keepError = false): Promise<void> {
    const id = agent.value?.id
    if (!id) return
    loading.value = true
    if (!keepError) error.value = ''
    try {
      const res = await fetch(`/api/agents/${encodeURIComponent(id)}/kb-collections`)
      // Switching agents while the request is in flight: the old response must
      // not paint the new agent's drawer.
      if (agent.value?.id !== id) return
      if (!res.ok) {
        error.value = `HTTP ${res.status}`
        return
      }
      const data = await res.json()
      if (agent.value?.id !== id) return
      rows.value = Array.isArray(data?.collections) ? data.collections : []
      projectPath.value = typeof data?.project_path === 'string' ? data.project_path : ''
      loaded.value = true
    } catch (err) {
      if (agent.value?.id !== id) return
      error.value = err instanceof Error ? err.message : String(err)
      appLog.w('useAgentKb', 'load failed', error.value)
    } finally {
      if (agent.value?.id === id) loading.value = false
    }
  }

  /** Apply a tick / untick to the two explicit lists and persist both. */
  async function apply(ids: number[], checked: boolean): Promise<void> {
    const id = agent.value?.id
    if (!id || saving.value || ids.length === 0) return
    const picked = new Set(agent.value?.kbCollections?.picked ?? [])
    const unpicked = new Set(agent.value?.kbCollections?.unpicked ?? [])
    for (const cid of ids) {
      if (checked) {
        picked.add(cid)
        unpicked.delete(cid)
      } else {
        unpicked.add(cid)
        picked.delete(cid)
      }
    }
    saving.value = true
    error.value = ''
    try {
      await patchAgentFields(id, {
        kb_collections: {
          picked: [...picked].sort((a, b) => a - b),
          unpicked: [...unpicked].sort((a, b) => a - b),
        },
      })
      await load()
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
      appLog.w('useAgentKb', 'save failed', error.value)
      // The checkbox already flipped in the DOM. Re-read so the row shows what
      // the server actually stores instead of a tick that was never saved.
      // keepError: load() normally clears the error banner, which would wipe
      // the message we just set and leave the user with a silently reverting
      // checkbox and no explanation.
      await load(true)
    } finally {
      saving.value = false
    }
  }

  function toggle(id: number, checked: boolean): Promise<void> {
    return apply([id], checked)
  }

  function bulk(ids: number[], checked: boolean): Promise<void> {
    return apply(ids, checked)
  }

  watch(
    () => agent.value?.id,
    () => {
      error.value = ''
      rows.value = []
      projectPath.value = ''
      loaded.value = false
      void load()
    },
    { immediate: true },
  )

  return {
    rows,
    projectPath,
    loaded,
    loading,
    saving,
    error,
    selectedCount,
    load,
    toggle,
    bulk,
  }
}
