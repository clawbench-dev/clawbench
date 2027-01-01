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
    :readonly="readonly"
    @close="emit('close')"
  >
    <template #toolbar>
      <CapabilityFilterBar
        v-model="filter"
        :chips="chips"
        :visible-count="selectableOthers.length"
        :saving="saving"
        :readonly="readonly"
        @select="setVisible"
      >
        <template #search>
          <SearchInput v-model="query" :placeholder="t('settings.items.skillsAgentSearchPlaceholder')" />
        </template>
      </CapabilityFilterBar>
    </template>

    <template #banner>
      <p v-if="readonly" class="skills-drawer__hint">
        {{ t('settings.items.capabilityReadonlyHint') }}
      </p>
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
        <CapabilityRow
          v-for="s in visibleBuiltin"
          :key="s.path"
          :name="s.name"
          mark="lock"
          :chip="sourceLabel(s)"
          :badge="t('settings.items.skillsAgentLocked')"
          :description="s.description"
          :path="s.path"
        >
          <template #mark>
            <Lock :size="13" />
          </template>
        </CapabilityRow>
      </template>

      <CapabilityRow
        v-for="s in visibleOthers"
        :key="s.path"
        :name="s.name"
        :checked="s.selected === true"
        :disabled="readonly || s.locked === true || saving"
        :dimmed="s.locked === true && s.selected !== true"
        :chip="sourceLabel(s)"
        :badge="s.locked ? t('settings.items.skillsAgentLocked') : ''"
        :description="s.description"
        :path="s.path"
        :tooltip="s.locked ? t('settings.items.skillsAgentLockedDesc') : undefined"
        @toggle="emit('toggle', s.name, $event)"
      />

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
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Lock, Sparkles } from 'lucide-vue-next'
import AgentCapabilityDrawer from './AgentCapabilityDrawer.vue'
import CapabilityFilterBar from './CapabilityFilterBar.vue'
import CapabilityRow from './CapabilityRow.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import type { AgentSkillRow } from '@/composables/useAgentSkills'
import { useCapabilityFilter, type CapabilityKind } from '@/composables/useCapabilityFilter'
import { skillSourceLabel } from '@/composables/useSkillsState'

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
  /** View-only (workflow snapshot): show the checklist, never write. */
  readonly?: boolean
}>()

const emit = defineEmits<{
  close: []
  toggle: [name: string, checked: boolean]
  /** Bulk tick / untick of a set of names (the currently filtered rows). */
  bulk: [names: string[], checked: boolean]
}>()

const { t } = useI18n()

const isAppAgent = computed(() => props.appAgent === true)

/** 技能来源分组（过滤用）：自我提升 / 系统内置 / 应用自带 / 我的目录 / Git / 市场 / 项目 / 其他专家。 */
function kindOf(s: AgentSkillRow): string {
  if (s.source_kind === 'user' && s.source_label === 'self-improve') return 'selfimprove'
  if (s.source_kind === 'shipped') return 'builtin'
  if (s.source_kind === 'app') return 'app'
  if (s.source_kind === 'user') return 'dir'
  if (s.source_kind === 'git') return 'git'
  if (s.source_kind === 'market') return 'market'
  if (s.source_kind === 'project') return 'project'
  if (s.source_kind === 'other') return 'other'
  return 'other'
}

const kinds = computed<CapabilityKind[]>(() => [
  { id: 'selfimprove', label: t('settings.items.capFilterSelfImprove') },
  { id: 'builtin', label: t('settings.items.capFilterBuiltin') },
  { id: 'app', label: t('settings.items.capFilterApp') },
  { id: 'dir', label: t('settings.items.capFilterMyDir') },
  { id: 'git', label: t('settings.items.capFilterGit') },
  { id: 'market', label: t('settings.items.capFilterMarket') },
  { id: 'project', label: t('settings.items.capFilterProject') },
  { id: 'other', label: t('settings.items.capFilterOtherAgent') },
])

const {
  query,
  filter,
  needle,
  chips,
  filtered: visibleOthers,
  selectable: selectableOthers,
} = useCapabilityFilter<AgentSkillRow>({
  rows: () => props.others,
  kindOf,
  kinds: () => kinds.value,
  allLabel: () => t('settings.items.capFilterAll'),
  searchText: (s) => `${s.name} ${s.description ?? ''}`,
  selectable: (s) => s.locked !== true,
})

const countText = computed(() =>
  props.loading
    ? ''
    : t('settings.items.skillsAgentCountDrawer', {
        selected: props.selectedCount,
        total: props.others.length,
      }),
)

/** Native skills are shown only under the "all" filter and only when the query matches. */
const visibleBuiltin = computed(() => {
  if (filter.value !== 'all') return []
  const q = needle.value
  if (!q) return props.builtin
  return props.builtin.filter(
    (s) => s.name.toLowerCase().includes(q) || (s.description ?? '').toLowerCase().includes(q),
  )
})

/** 全选 / 取消全选：只对当前过滤出来的那批生效（锁定的行跳过）。 */
function setVisible(on: boolean) {
  if (props.readonly) return
  const names = selectableOthers.value.map((s) => s.name)
  if (names.length === 0) return
  emit('bulk', names, on)
}

/** Same origin wording as the global skills page — one function, so the two
 *  cannot disagree about what a source is called. */
function sourceLabel(s: AgentSkillRow): string {
  return skillSourceLabel(s, t)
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
.skills-drawer__empty {
  padding: var(--space-8) var(--space-7);
  text-align: center;
  font-size: var(--font-size-md);
  color: var(--text-muted);
}
</style>
