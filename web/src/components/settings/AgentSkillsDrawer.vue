<template>
  <!-- Per-agent skill checklist.

       Two groups, deliberately shaped differently:
         - Native: the agent's OWN skills (its dot-directory). Shown read-only,
           with a lock, and never injected — the agent already has them.
         - Others: every other source. Ticked = injected into this agent's
           system prompt. ClawBench's own skills (self-improve managed, shipped),
           app skills and the ones you added yourself are ticked by default;
           scanned ones (another agent's directory, the project working tree)
           are not.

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
      <CapabilityFilterBar
        v-model="filter"
        :chips="chips"
        :visible-count="selectableOthers.length"
        :saving="saving"
        @select="setVisible"
      >
        <template #search>
          <SearchInput v-model="query" :placeholder="t('settings.items.skillsAgentSearchPlaceholder')" />
        </template>
      </CapabilityFilterBar>
    </template>

    <template #banner>
      <div v-if="isAppAgent" class="skills-drawer__hint">
        {{ t('settings.items.skillsAgentAppOverwriteHint') }}
      </div>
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
            {{ t('settings.items.skillsAgentNative', { count: visibleBuiltin.length }) }}
          </span>
          <span class="skills-drawer__group-hint">{{ t('settings.items.skillsAgentNativeHint') }}</span>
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
import CapabilityFilterBar, { type CapFilterChip } from './CapabilityFilterBar.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import type { AgentSkillRow } from '@/composables/useAgentSkills'

const props = defineProps<{
  open: boolean
  /** The agent's own skills (its native directory): read-only. */
  builtin: AgentSkillRow[]
  /** "Other" skills, already merged with the agent's tick state. */
  others: AgentSkillRow[]
  projectPath: string
  loaded: boolean
  loading: boolean
  saving: boolean
  error: string
  selectedCount: number
  /** True when this agent is provided by an installed app (shows the overwrite hint). */
  appAgent?: boolean
}>()

const emit = defineEmits<{
  close: []
  toggle: [name: string, checked: boolean]
  /** Bulk tick / untick of a set of names (the currently filtered rows). */
  bulk: [names: string[], checked: boolean]
}>()

const { t } = useI18n()

const query = ref('')
/** Filter chip id; 'all' or one of the source kinds. */
const filter = ref('all')

const isAppAgent = computed(() => props.appAgent === true)

/** 技能来源分组（过滤用）：ClawBench 自带 / 应用自带 / 我的目录 / Git / 市场 / 项目 / 其他智能体。 */
function kindOf(s: AgentSkillRow): string {
  if (s.source_kind === 'user' && s.source_label === 'self-improve') return 'builtin'
  if (s.source_kind === 'shipped') return 'builtin'
  if (s.source_kind === 'app') return 'app'
  if (s.source_kind === 'user') return 'dir'
  if (s.source_kind === 'git') return 'git'
  if (s.source_kind === 'market') return 'market'
  if (s.source_kind === 'project') return 'project'
  if (s.source_kind === 'other') return 'other'
  return 'other'
}

const chips = computed<CapFilterChip[]>(() => {
  const list = props.others
  const count = (id: string) => (id === 'all' ? list.length : list.filter((s) => kindOf(s) === id).length)
  return [
    { id: 'all', label: t('settings.items.capFilterAll'), count: count('all') },
    { id: 'builtin', label: t('settings.items.capFilterBuiltin'), count: count('builtin') },
    { id: 'app', label: t('settings.items.capFilterApp'), count: count('app') },
    { id: 'dir', label: t('settings.items.capFilterMyDir'), count: count('dir') },
    { id: 'git', label: t('settings.items.capFilterGit'), count: count('git') },
    { id: 'market', label: t('settings.items.capFilterMarket'), count: count('market') },
    { id: 'project', label: t('settings.items.capFilterProject'), count: count('project') },
    { id: 'other', label: t('settings.items.capFilterOtherAgent'), count: count('other') },
  ]
})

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

/** Native skills are shown only under the "all" filter and only when the query matches. */
const visibleBuiltin = computed(() =>
  filter.value === 'all' ? props.builtin.filter((s) => matches(s, searchNeedle.value)) : [],
)

const visibleOthers = computed(() =>
  props.others
    .filter((s) => filter.value === 'all' || kindOf(s) === filter.value)
    .filter((s) => matches(s, searchNeedle.value)),
)

/** 全选按钮实际能动的行：锁定的行勾不动，不算进「N 项」。 */
const selectableOthers = computed(() => visibleOthers.value.filter((s) => !s.locked))

/** 全选 / 取消全选：只对当前过滤出来的那批生效（锁定的行跳过）。 */
function setVisible(on: boolean) {
  const names = selectableOthers.value.map((s) => s.name)
  if (names.length === 0) return
  emit('bulk', names, on)
}

/** Same origin wording as the global skills page (shared directory = generic). */
function sourceLabel(s: AgentSkillRow): string {
  if (s.shared) return t('settings.items.skillsSourceShared')
  switch (s.source_kind) {
    case 'own':
      return t('settings.items.skillsSourceOwn')
    case 'user':
      return s.source_label === 'self-improve'
        ? t('settings.items.skillsSourceBuiltin')
        : t('settings.items.skillsSourceUser')
    case 'project':
      return t('settings.items.skillsSourceProject')
    case 'git':
      return t('settings.items.skillsSourceGit', { name: s.source_label })
    case 'market':
      return t('settings.items.skillsSourceMarket')
    case 'app':
      return t('settings.items.skillsSourceApp', { name: s.source_label })
    case 'shipped':
      return t('settings.items.skillsSourceShipped')
    case 'other':
      return t('settings.items.skillsSourceOther', { agent: s.source_label })
    default:
      return s.source_label
  }
}
</script>

<style scoped>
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
.skills-drawer__row--static {
  cursor: default;
}
.skills-drawer__row--off {
  opacity: 0.55;
  cursor: not-allowed;
}
.skills-drawer__mark {
  display: flex;
  justify-content: center;
  width: calc(18 * var(--dp));
  flex: none;
  padding-top: calc(1 * var(--dp));
  color: var(--text-muted);
}
.skills-drawer__body {
  flex: 1;
  min-width: 0;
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
  border: 1px solid var(--border-color);
  border-radius: var(--radius-xs);
  padding: 0 var(--space-2);
}
.skills-drawer__badge {
  font-size: var(--font-size-xs);
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  border-radius: var(--radius-full);
  padding: 0 var(--space-3);
}
.skills-drawer__desc {
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  margin-top: calc(1 * var(--dp));
}
.skills-drawer__path {
  color: var(--text-hint);
  font-size: var(--font-size-xs);
  margin-top: calc(1 * var(--dp));
  word-break: break-all;
}
.skills-drawer__empty {
  padding: var(--space-8) var(--space-7);
  text-align: center;
  font-size: var(--font-size-md);
  color: var(--text-muted);
}
</style>
