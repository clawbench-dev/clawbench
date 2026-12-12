<template>
  <!-- Per-agent skill whitelist.

       Two groups, deliberately shaped differently:
         - Built-in: the agent's OWN skills. Shown read-only, with a lock, and
           never injected — the agent already has them.
         - Other: every other global source. Ticked = injected into this agent's
           system prompt. Nothing is ticked by default, because a skill's
           description is copied verbatim into the prompt on every turn.

       A ticked entry in the shared directory the agent reads itself is locked:
       the agent loads it without ClawBench, so the checkbox would be a lie. -->
  <div class="agent-skills">
    <div class="agent-skills__hint">{{ t('settings.items.skillsAgentGlobalOffDesc') }}</div>
    <div v-if="loaded && !projectPath" class="agent-skills__hint">
      {{ t('settings.items.skillsAgentNoProjectHint') }}
    </div>

    <div class="agent-skills__toolbar">
      <span class="agent-skills__count">
        {{ t('settings.items.skillsAgentCount', { selected: selectedCount, total: others.length }) }}
      </span>
      <div class="agent-skills__search">
        <SearchInput v-model="query" :placeholder="t('settings.items.skillsAgentSearchPlaceholder')" />
      </div>
    </div>

    <div v-if="error" class="agent-skills__error">{{ t('settings.items.skillsAgentError', { message: error }) }}</div>

    <div v-if="loading" class="agent-skills__empty">
      <LoadingIndicator size="sm" inline />
    </div>

    <template v-else>
      <div class="agent-skills__list settings-scroll-list">
        <template v-if="filteredBuiltin.length">
          <div class="agent-skills__group">
            <span class="agent-skills__group-title">{{ t('settings.items.skillsAgentBuiltin', { count: builtin.length }) }}</span>
            <span class="agent-skills__group-hint">{{ t('settings.items.skillsAgentBuiltinHint') }}</span>
          </div>
          <div v-for="s in filteredBuiltin" :key="s.path" class="agent-skills__row agent-skills__row--off">
            <span class="agent-skills__mark">
              <Lock :size="13" />
            </span>
            <div class="agent-skills__body">
              <div class="agent-skills__name-line">
                <span class="agent-skills__name">{{ s.name }}</span>
                <span class="agent-skills__chip">{{ sourceLabel(s) }}</span>
                <span class="agent-skills__badge">{{ t('settings.items.skillsAgentLocked') }}</span>
              </div>
              <div class="agent-skills__desc">{{ s.description }}</div>
              <div class="agent-skills__path">{{ s.path }}</div>
            </div>
          </div>
        </template>

        <template v-if="filteredOthers.length">
          <div class="agent-skills__group">
            <span class="agent-skills__group-title">{{ t('settings.items.skillsAgentOthers', { count: others.length }) }}</span>
            <span class="agent-skills__group-hint">{{ t('settings.items.skillsAgentOthersHint') }}</span>
          </div>
          <label
            v-for="s in filteredOthers"
            :key="s.path"
            class="agent-skills__row"
            :class="{ 'agent-skills__row--off': !s.selected && s.locked }"
            :title="s.locked ? t('settings.items.skillsAgentLockedDesc') : undefined"
          >
            <span class="agent-skills__mark">
              <input
                type="checkbox"
                class="settings-item__choice"
                :checked="s.selected"
                :disabled="s.locked || saving"
                @change="toggle(s.name, ($event.target as HTMLInputElement).checked)"
              />
            </span>
            <div class="agent-skills__body">
              <div class="agent-skills__name-line">
                <span class="agent-skills__name">{{ s.name }}</span>
                <span class="agent-skills__chip">{{ sourceLabel(s) }}</span>
                <span v-if="s.locked" class="agent-skills__badge">{{ t('settings.items.skillsAgentLocked') }}</span>
              </div>
              <div class="agent-skills__desc">{{ s.description }}</div>
              <div class="agent-skills__path">{{ s.path }}</div>
            </div>
          </label>
        </template>

        <div v-if="!builtin.length && !others.length" class="agent-skills__empty">
          {{ t('settings.items.skillsAgentEmpty') }}
        </div>
        <div v-else-if="!filteredBuiltin.length && !filteredOthers.length" class="agent-skills__empty">
          {{ t('settings.items.skillsAgentNoneMatch', { query }) }}
        </div>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Lock } from 'lucide-vue-next'
import SearchInput from '@/components/common/SearchInput.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { canonicalSkillName } from '@/composables/useSkillsState'
import { appLog } from '@/utils/appLog'

/** One row of GET /api/agents/{id}/skills. */
interface AgentSkillRow {
  name: string
  description: string
  path: string
  source_kind: 'own' | 'user' | 'project' | 'git' | 'market' | 'other' | 'app'
  source_label: string
  shared?: boolean
  selected?: boolean
  locked?: boolean
}

const props = defineProps<{ agent: { id: string; skillAllow?: string[] } | null }>()
const { t } = useI18n()
const { patchAgentField } = useSettingsConfig()

const builtin = ref<AgentSkillRow[]>([])
const others = ref<AgentSkillRow[]>([])
const projectPath = ref('')
const loaded = ref(false)
const loading = ref(false)
const saving = ref(false)
const error = ref('')
const query = ref('')

/**
 * Tick state is read from the AGENT, not from the fetched rows: a save
 * re-fetches the agent list (patchAgentField does that for skill_allow), and
 * the server canonicalizes the names — so the agent is the one source of truth
 * and the card never shows a tick the server did not store.
 */
const allowSet = computed(() => new Set((props.agent?.skillAllow ?? []).map(canonicalSkillName)))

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

// The parameter is named `needle`, not `term`: a local variable with the same
// name as the `term` ref makes the bare-ref guard (noBareRefOperand) unable to
// tell the string parameter from the ref, and the shadowing is easy to misread
// by hand too.
function matches(s: AgentSkillRow, needle: string): boolean {
  if (!needle) return true
  return s.name.toLowerCase().includes(needle) || (s.description ?? '').toLowerCase().includes(needle)
}

const term = computed(() => query.value.trim().toLowerCase())
const filteredBuiltin = computed(() => builtin.value.filter((s) => matches(s, term.value)))
const filteredOthers = computed(() => rows.value.filter((s) => matches(s, term.value)))

/** Same origin wording as the global skills page (shared directory = generic). */
function sourceLabel(s: AgentSkillRow): string {
  if (s.shared) return t('settings.items.skillsSourceShared')
  switch (s.source_kind) {
    case 'own':
      return t('settings.items.skillsSourceOwn')
    case 'user':
      return t('settings.items.skillsSourceUser')
    case 'project':
      return t('settings.items.skillsSourceProject')
    case 'git':
      return t('settings.items.skillsSourceGit', { name: s.source_label })
    case 'market':
      return t('settings.items.skillsSourceMarket')
    case 'app':
      return t('settings.items.skillsSourceApp', { name: s.source_label })
    case 'other':
      return t('settings.items.skillsSourceOther', { agent: s.source_label })
    default:
      return s.source_label
  }
}

async function load(): Promise<void> {
  const id = props.agent?.id
  if (!id) return
  loading.value = true
  error.value = ''
  try {
    const res = await fetch(`/api/agents/${encodeURIComponent(id)}/skills`)
    // Switching agents while the request is in flight: the old response must
    // not paint the new agent's card.
    if (props.agent?.id !== id) return
    if (!res.ok) {
      error.value = `HTTP ${res.status}`
      return
    }
    const data = await res.json()
    if (props.agent?.id !== id) return
    builtin.value = Array.isArray(data?.builtin) ? data.builtin : []
    others.value = Array.isArray(data?.others) ? data.others : []
    projectPath.value = typeof data?.project_path === 'string' ? data.project_path : ''
    loaded.value = true
  } catch (err) {
    if (props.agent?.id !== id) return
    error.value = err instanceof Error ? err.message : String(err)
    appLog.w('AgentSkillsSection', 'load failed', error.value)
  } finally {
    // A newer load owns the flag now; it will clear it when it finishes.
    if (props.agent?.id === id) loading.value = false
  }
}

async function toggle(name: string, checked: boolean): Promise<void> {
  const id = props.agent?.id
  if (!id || saving.value) return
  const key = canonicalSkillName(name)
  const next = (props.agent?.skillAllow ?? []).map(canonicalSkillName)
  const updated = checked ? [...new Set([...next, key])] : next.filter((n) => n !== key)
  saving.value = true
  error.value = ''
  try {
    await patchAgentField(id, 'skill_allow', updated)
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err)
    appLog.w('AgentSkillsSection', 'save failed', error.value)
  } finally {
    saving.value = false
  }
}

// Reload on agent switch; an in-flight result for a previous agent must not
// paint this one, so the id is captured before the await inside load().
watch(
  () => props.agent?.id,
  () => {
    error.value = ''
    query.value = ''
    builtin.value = []
    others.value = []
    projectPath.value = ''
    loaded.value = false
    void load()
  },
  { immediate: true },
)
</script>

<style scoped>
.agent-skills {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-6) var(--space-7);
}
.agent-skills__hint {
  color: var(--text-muted);
  font-size: var(--font-size-md);
  line-height: var(--line-height-normal);
}
.agent-skills__toolbar {
  display: flex;
  align-items: center;
  gap: var(--space-4);
}
.agent-skills__count {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary);
  white-space: nowrap;
}
.agent-skills__search {
  flex: 1;
  min-width: 0;
}
/* The rows live in one scroll container (see .settings-scroll-list in
   components.css); this only supplies their stacking/spacing. The hint, count
   and search above stay outside it, so they remain visible while scrolling. */
.agent-skills__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  min-height: 0;
}
.agent-skills__error {
  color: var(--color-red);
  font-size: var(--font-size-sm);
}
.agent-skills__group {
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
  padding-top: var(--space-2);
}
.agent-skills__group-title {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary);
}
.agent-skills__group-hint {
  font-size: var(--font-size-xs);
  color: var(--text-hint);
}
.agent-skills__row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-4);
  padding: var(--space-3) 0;
  cursor: pointer;
}
/* Built-in rows are not a control; the shared "off" tone marks the difference. */
.agent-skills__row--off {
  cursor: default;
}
.agent-skills__mark {
  display: flex;
  justify-content: center;
  width: calc(18 * var(--dp));
  flex: none;
  color: var(--text-muted);
  padding-top: calc(1 * var(--dp));
}
.agent-skills__body {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}
.agent-skills__name-line {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}
.agent-skills__name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
.agent-skills__chip {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  padding: 0 var(--space-3);
  border-radius: var(--radius-full);
  background: var(--bg-tertiary);
}
.agent-skills__badge {
  display: inline-flex;
  align-items: center;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  padding: 0 var(--space-3);
  border-radius: var(--radius-full);
  border: 1px solid var(--border-color);
}
.agent-skills__desc {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  line-height: var(--line-height-normal);
}
.agent-skills__path {
  align-self: flex-start;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  padding: 1px var(--space-3);
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--text-muted) 8%, transparent);
}
.agent-skills__empty {
  padding: var(--space-5) 0;
  color: var(--text-muted);
  font-size: var(--font-size-md);
}
</style>
