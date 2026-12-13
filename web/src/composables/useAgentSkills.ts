import { computed, ref, watch, type Ref } from 'vue'
import { patchAgentField } from '@/composables/useSettingsConfig'
import { canonicalSkillName } from '@/composables/useSkillsState'
import { appLog } from '@/utils/appLog'

/** One row of GET /api/agents/{id}/skills. */
export interface AgentSkillRow {
  name: string
  description: string
  path: string
  source_kind: 'own' | 'user' | 'project' | 'git' | 'market' | 'other' | 'app'
  source_label: string
  shared?: boolean
  selected?: boolean
  locked?: boolean
}

export interface AgentSkillOwner {
  id: string
  skillAllow?: string[]
}

/**
 * The per-agent skill catalogue, owned once by the detail page.
 *
 * It used to live inside the inline skills card, which fetched on mount. The
 * card is now a drawer opened on demand, but the summary row still needs the
 * total ("已启用 3 / 12"), so the fetch stays on the page and the drawer only
 * renders it. One owner also means one source of truth for the tick state: it
 * is read from the AGENT, not from the fetched rows, because a save re-fetches
 * the agent list and the server canonicalizes the names.
 */
export function useAgentSkills(agent: Ref<AgentSkillOwner | null | undefined>) {
  const builtin = ref<AgentSkillRow[]>([])
  const others = ref<AgentSkillRow[]>([])
  const projectPath = ref('')
  const loaded = ref(false)
  const loading = ref(false)
  const saving = ref(false)
  const error = ref('')

  const allowSet = computed(() => new Set((agent.value?.skillAllow ?? []).map(canonicalSkillName)))

  const rows = computed<AgentSkillRow[]>(() =>
    others.value.map((s) =>
      // App skills are injected regardless of the whitelist and cannot be
      // switched off per agent. Re-deriving `selected` from the whitelist would
      // paint them as off while they are on.
      s.source_kind === 'app'
        ? { ...s, selected: true, locked: true }
        : { ...s, selected: allowSet.value.has(canonicalSkillName(s.name)) },
    ),
  )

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

  async function toggle(name: string, checked: boolean): Promise<void> {
    const id = agent.value?.id
    if (!id || saving.value) return
    const key = canonicalSkillName(name)
    const next = (agent.value?.skillAllow ?? []).map(canonicalSkillName)
    const updated = checked ? [...new Set([...next, key])] : next.filter((n) => n !== key)
    saving.value = true
    error.value = ''
    try {
      await patchAgentField(id, 'skill_allow', updated)
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
      appLog.w('useAgentSkills', 'save failed', error.value)
    } finally {
      saving.value = false
    }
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
  }
}
