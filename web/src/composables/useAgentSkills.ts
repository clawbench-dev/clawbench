import { computed, ref, watch, type Ref } from 'vue'
import { patchAgentFields } from '@/composables/useSettingsConfig'
import { canonicalSkillName } from '@/composables/useSkillsState'
import { appLog } from '@/utils/appLog'

/** One row of GET /api/agents/{id}/skills. */
export interface AgentSkillRow {
  name: string
  description: string
  path: string
  source_kind: 'own' | 'user' | 'project' | 'git' | 'market' | 'other' | 'app' | 'shipped'
  source_label: string
  shared?: boolean
  selected?: boolean
  locked?: boolean
}

export interface AgentSkillOwner {
  id: string
  /** Names explicitly ticked (canonical). */
  skillAllow?: string[]
  /** Names explicitly unticked (canonical). */
  skillUnpicked?: string[]
}

/**
 * The per-agent skill catalogue, owned once by the detail page.
 *
 * The server returns each row's tick state (`selected`) using the one decision
 * rule (skill.SkillPicked): explicit tick → on, explicit untick → off, neither
 * → default by source. The drawer and the summary therefore read the same
 * field, and saving writes both lists (skill_allow / skill_unpicked).
 */
export function useAgentSkills(agent: Ref<AgentSkillOwner | null | undefined>) {
  const builtin = ref<AgentSkillRow[]>([])
  const others = ref<AgentSkillRow[]>([])
  const projectPath = ref('')
  const loaded = ref(false)
  const loading = ref(false)
  const saving = ref(false)
  const error = ref('')

  const rows = computed<AgentSkillRow[]>(() => others.value)

  const selectedCount = computed(() => rows.value.filter((s) => s.selected).length)

  async function load(): Promise<void> {
    const id = agent.value?.id
    if (!id) return
    loading.value = true
    error.value = ''
    try {
      const res = await fetch(`/api/agents/${encodeURIComponent(id)}/skills`)
      // Switching agents while the request is in flight: the old response must
      // not paint the new agent's drawer.
      if (agent.value?.id !== id) return
      if (!res.ok) {
        error.value = `HTTP ${res.status}`
        return
      }
      const data = await res.json()
      if (agent.value?.id !== id) return
      builtin.value = Array.isArray(data?.builtin) ? data.builtin : []
      others.value = Array.isArray(data?.others) ? data.others : []
      projectPath.value = typeof data?.project_path === 'string' ? data.project_path : ''
      loaded.value = true
    } catch (err) {
      if (agent.value?.id !== id) return
      error.value = err instanceof Error ? err.message : String(err)
      appLog.w('useAgentSkills', 'load failed', error.value)
    } finally {
      // A newer load owns the flag now; it will clear it when it finishes.
      if (agent.value?.id === id) loading.value = false
    }
  }

  /** Apply a tick / untick to the two explicit lists and persist both. */
  async function apply(names: string[], checked: boolean): Promise<void> {
    const id = agent.value?.id
    if (!id || saving.value || names.length === 0) return
    const picked = new Set((agent.value?.skillAllow ?? []).map(canonicalSkillName))
    const unpicked = new Set((agent.value?.skillUnpicked ?? []).map(canonicalSkillName))
    for (const name of names) {
      const key = canonicalSkillName(name)
      if (!key) continue
      if (checked) {
        picked.add(key)
        unpicked.delete(key)
      } else {
        unpicked.add(key)
        picked.delete(key)
      }
    }
    saving.value = true
    error.value = ''
    try {
      await patchAgentFields(id, {
        skill_allow: [...picked].sort(),
        skill_unpicked: [...unpicked].sort(),
      })
      await load()
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
      appLog.w('useAgentSkills', 'save failed', error.value)
      // The checkbox already flipped in the DOM. Re-read so the row shows what
      // the server actually stores instead of a tick that was never saved.
      await load()
    } finally {
      saving.value = false
    }
  }

  function toggle(name: string, checked: boolean): Promise<void> {
    return apply([name], checked)
  }

  function bulk(names: string[], checked: boolean): Promise<void> {
    return apply(names, checked)
  }

  // Reload on agent switch; an in-flight result for a previous agent must not
  // paint this one, so load() captures the id before its first await.
  watch(
    () => agent.value?.id,
    () => {
      error.value = ''
      builtin.value = []
      others.value = []
      projectPath.value = ''
      loaded.value = false
      void load()
    },
    { immediate: true },
  )

  return {
    builtin,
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
