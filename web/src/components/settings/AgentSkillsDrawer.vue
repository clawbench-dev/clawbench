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
  <AgentCapabilityDrawer
    :open="open"
    :icon="Sparkles"
    :title="t('settings.items.skillsAgentSection')"
    :subtitle="t('settings.items.skillsAgentDrawerDesc')"
    :count-text="countText"
    @close="emit('close')"
  >
    <template #toolbar>
      <div class="seg" role="group" :aria-label="t('settings.items.skillsAgentSection')">
        <button
          v-for="opt in filterOptions"
          :key="opt.value"
          type="button"
          class="seg-btn"
          :class="{ active: filter === opt.value }"
          :aria-pressed="filter === opt.value"
          :data-filter="opt.value"
          @click="filter = opt.value"
        >{{ opt.label }}</button>
      </div>
      <div class="cap-drawer__search">
        <SearchInput v-model="query" :placeholder="t('settings.items.skillsAgentSearchPlaceholder')" />
      </div>
    </template>

    <template #banner>
      <p class="skills-drawer__hint">{{ t('settings.items.skillsAgentGlobalOffDesc') }}</p>
      <p v-if="loaded && !projectPath" class="skills-drawer__hint">
        {{ t('settings.items.skillsAgentNoProjectHint') }}
      </p>
      <div v-if="error" class="skills-drawer__error">
        {{ t('settings.items.skillsAgentError', { message: error }) }}
      </div>
    </template>

    <div v-if="loading" class="skills-drawer__empty">
      <LoadingIndicator size="sm" inline />
    </div>

    <template v-else>
      <template v-if="visibleBuiltin.length">
        <div class="skills-drawer__group">
          <span class="skills-drawer__group-title">
            {{ t('settings.items.skillsAgentBuiltin', { count: visibleBuiltin.length }) }}
          </span>
          <span class="skills-drawer__group-hint">{{ t('settings.items.skillsAgentBuiltinHint') }}</span>
        </div>
        <div
          v-for="s in visibleBuiltin"
          :key="s.path"
          class="skills-drawer__row skills-drawer__row--static"
        >
          <span class="skills-drawer__mark">
            <Lock :size="13" />
          </span>
          <div class="skills-drawer__body">
            <div class="skills-drawer__name-line">
              <span class="skills-drawer__name">{{ s.name }}</span>
              <span class="skills-drawer__chip">{{ sourceLabel(s) }}</span>
              <span class="skills-drawer__badge">{{ t('settings.items.skillsAgentLocked') }}</span>
            </div>
            <div class="skills-drawer__desc">{{ s.description }}</div>
            <div class="skills-drawer__path">{{ s.path }}</div>
          </div>
        </div>
      </template>

      <template v-if="visibleOthers.length">
        <div class="skills-drawer__group">
          <span class="skills-drawer__group-title">
            {{ t('settings.items.skillsAgentOthers', { count: visibleOthers.length }) }}
          </span>
          <span class="skills-drawer__group-hint">{{ t('settings.items.skillsAgentOthersHint') }}</span>
        </div>
        <label
          v-for="s in visibleOthers"
          :key="s.path"
          class="skills-drawer__row"
          :class="{ 'skills-drawer__row--off': !s.selected && s.locked }"
          :title="s.locked ? t('settings.items.skillsAgentLockedDesc') : undefined"
        >
          <span class="skills-drawer__mark">
            <input
              type="checkbox"
              class="settings-item__choice"
              :checked="s.selected"
              :disabled="s.locked || saving"
              @change="emit('toggle', s.name, ($event.target as HTMLInputElement).checked)"
            />
          </span>
          <div class="skills-drawer__body">
            <div class="skills-drawer__name-line">
              <span class="skills-drawer__name">{{ s.name }}</span>
              <span class="skills-drawer__chip">{{ sourceLabel(s) }}</span>
              <span v-if="s.locked" class="skills-drawer__badge">{{ t('settings.items.skillsAgentLocked') }}</span>
            </div>
            <div class="skills-drawer__desc">{{ s.description }}</div>
            <div class="skills-drawer__path">{{ s.path }}</div>
          </div>
        </label>
      </template>

      <div v-if="!builtin.length && !others.length" class="skills-drawer__empty">
        {{ t('settings.items.skillsAgentEmpty') }}
      </div>
      <div v-else-if="!visibleBuiltin.length && !visibleOthers.length" class="skills-drawer__empty">
        <template v-if="query.trim()">
          {{ t('settings.items.skillsAgentNoneMatch', { query }) }}
        </template>
        <template v-else>
          {{ t('settings.items.skillsAgentFilterEmpty') }}
        </template>
      </div>
    </template>
  </AgentCapabilityDrawer>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Lock, Sparkles } from 'lucide-vue-next'
import AgentCapabilityDrawer from './AgentCapabilityDrawer.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import type { AgentSkillRow } from '@/composables/useAgentSkills'

const props = defineProps<{
  open: boolean
  builtin: AgentSkillRow[]
  /** "Other" skills, already merged with the agent's tick state. */
  others: AgentSkillRow[]
  projectPath: string
  loaded: boolean
  loading: boolean
  saving: boolean
  error: string
  selectedCount: number
}>()

const emit = defineEmits<{
  close: []
  toggle: [name: string, checked: boolean]
}>()

const { t } = useI18n()

type SkillFilter = 'all' | 'on' | 'off'
const filter = ref<SkillFilter>('all')
const query = ref('')

const filterOptions = computed<{ value: SkillFilter; label: string }[]>(() => [
  { value: 'all', label: t('settings.items.skillsAgentFilterAll') },
  { value: 'on', label: t('settings.items.skillsAgentFilterOn') },
  { value: 'off', label: t('settings.items.skillsAgentFilterOff') },
])

const countText = computed(() =>
  props.loading
    ? ''
    : t('settings.items.skillsAgentCountDrawer', {
        selected: props.selectedCount,
        total: props.others.length,
      }),
)

// The ref is named `searchNeedle` rather than `needle`: the bare-ref guard
// (noBareRefOperand) scans by identifier, so a ref sharing its name with the
// string parameter below reads as "`needle` tested for truthiness without
// .value" and fails the guard. Naming them apart keeps the guard armed.
function matches(s: AgentSkillRow, needle: string): boolean {
  if (!needle) return true
  return s.name.toLowerCase().includes(needle) || (s.description ?? '').toLowerCase().includes(needle)
}

const searchNeedle = computed(() => query.value.trim().toLowerCase())

const visibleBuiltin = computed(() =>
  filter.value === 'all' ? props.builtin.filter((s) => matches(s, searchNeedle.value)) : [],
)

const visibleOthers = computed(() =>
  props.others
    .filter((s) => matches(s, searchNeedle.value))
    .filter((s) => filter.value !== 'on' || s.selected)
    .filter((s) => filter.value !== 'off' || !s.selected),
)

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
</script>

<style scoped>
/* Takes the remaining width next to the filter control. Declared here, not in
   the shell: the wrapper is this component's own element. */
.cap-drawer__search {
  flex: 1;
  min-width: calc(140 * var(--dp));
}
.skills-drawer__hint {
  margin: 0 0 var(--space-2);
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.skills-drawer__error {
  margin-top: var(--space-3);
  color: var(--color-red);
  font-size: var(--font-size-sm);
}
.skills-drawer__group {
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
  flex-wrap: wrap;
  padding: var(--space-4) var(--space-7) var(--space-2);
}
.skills-drawer__group-title {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary);
}
.skills-drawer__group-hint {
  font-size: var(--font-size-xs);
  color: var(--text-hint);
}
.skills-drawer__row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-7);
  cursor: pointer;
  position: relative;
}
.skills-drawer__row + .skills-drawer__row::before {
  content: '';
  position: absolute;
  top: 0;
  left: calc(42 * var(--dp));
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}
/* Built-in rows are not a control; the shared "off" tone marks the difference. */
.skills-drawer__row--static {
  cursor: default;
}
.skills-drawer__row--off {
  cursor: default;
}
.skills-drawer__mark {
  display: flex;
  justify-content: center;
  width: calc(18 * var(--dp));
  flex: none;
  color: var(--text-muted);
  padding-top: calc(1 * var(--dp));
}
.skills-drawer__body {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}
.skills-drawer__name-line {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}
.skills-drawer__name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
.skills-drawer__chip {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  padding: 0 var(--space-3);
  border-radius: var(--radius-full);
  background: var(--bg-tertiary);
}
.skills-drawer__badge {
  display: inline-flex;
  align-items: center;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  padding: 0 var(--space-3);
  border-radius: var(--radius-full);
  border: 1px solid var(--border-color);
}
.skills-drawer__desc {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  line-height: var(--line-height-normal);
}
.skills-drawer__path {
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
.skills-drawer__empty {
  padding: var(--space-8) var(--space-7);
  text-align: center;
  color: var(--text-muted);
  font-size: var(--font-size-md);
}
</style>
