<template>
  <!-- Per-agent knowledge-base checklist.
       形状与 MCP / 技能两个抽屉完全一样（同一套外壳、过滤栏、行组件），
       区别只在条目是知识库：一个库算不算勾上由服务端算（selected），这里
       只负责显示与提交。 -->
  <AgentCapabilityDrawer
    :open="open"
    :icon="BookOpen"
    :title="t('settings.items.kbAgentSection')"
    :subtitle="t('settings.items.kbAgentDrawerDesc')"
    :count-text="countText"
    :readonly="readonly"
    @close="emit('close')"
  >
    <template #toolbar>
      <CapabilityFilterBar
        v-model="filter"
        :chips="chips"
        :visible-count="selectableCollections.length"
        :saving="saving"
        :readonly="readonly"
        @select="setVisible"
      >
        <template #search>
          <SearchInput v-model="query" :placeholder="t('settings.items.kbAgentSearchPlaceholder')" />
        </template>
      </CapabilityFilterBar>
    </template>

    <template #banner>
      <p v-if="readonly" class="kb-drawer__hint">{{ t('settings.items.capabilityReadonlyHint') }}</p>
      <p class="kb-drawer__hint">{{ t('settings.items.kbAgentNewAutoHint') }}</p>
      <p v-if="loaded && !projectPath" class="kb-drawer__hint">
        {{ t('settings.items.kbAgentNoProjectHint') }}
      </p>
      <div v-if="error" class="kb-drawer__error">
        {{ t('settings.items.kbAgentError', { message: error }) }}
      </div>
    </template>

    <div v-if="loading" class="kb-drawer__empty">
      <LoadingIndicator size="sm" inline />
    </div>

    <template v-else>
      <CapabilityRow
        v-for="col in filteredCollections"
        :key="col.id"
        :name="col.name"
        :description="col.description"
        :checked="col.selected === true"
        :disabled="readonly || saving"
        :badge="badgeOf(col)"
        :badge-tone="col.scope === 'global' ? 'accent' : 'app'"
        :trailing="t('settings.items.kbAgentDocCount', { count: col.doc_count })"
        @toggle="emit('toggle', col.id, $event)"
      />

      <div v-if="filteredCollections.length === 0" class="kb-drawer__empty">
        {{ t('settings.items.kbAgentNoneMatch', { query }) }}
      </div>
    </template>
  </AgentCapabilityDrawer>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { BookOpen } from 'lucide-vue-next'
import AgentCapabilityDrawer from './AgentCapabilityDrawer.vue'
import CapabilityFilterBar from './CapabilityFilterBar.vue'
import CapabilityRow from './CapabilityRow.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import { useCapabilityFilter, type CapabilityKind } from '@/composables/useCapabilityFilter'
import type { AgentKBRow } from '@/composables/useAgentKb'

const props = defineProps<{
  open: boolean
  rows: AgentKBRow[]
  projectPath: string
  loaded: boolean
  loading: boolean
  saving: boolean
  error: string
  selectedCount: number
  /** View-only (workflow snapshot): show the checklist, never write. */
  readonly?: boolean
}>()

const emit = defineEmits<{
  close: []
  toggle: [id: number, checked: boolean]
  bulk: [ids: number[], checked: boolean]
}>()

const { t } = useI18n()

function kindOf(col: AgentKBRow): string {
  return col.scope === 'global' ? 'global' : 'project'
}

const kinds = computed<CapabilityKind[]>(() => [
  { id: 'global', label: t('settings.items.kbAgentScopeGlobal') },
  { id: 'project', label: t('settings.items.kbAgentScopeProject') },
])

const {
  query,
  filter,
  chips,
  filtered: filteredCollections,
  selectable: selectableCollections,
} = useCapabilityFilter<AgentKBRow>({
  rows: () => props.rows,
  kindOf,
  kinds: () => kinds.value,
  allLabel: () => t('settings.items.capFilterAll'),
  searchText: (c) => `${c.name} ${c.description ?? ''}`,
})

const countText = computed(() =>
  props.loading
    ? ''
    : t('settings.items.kbAgentCount', {
        selected: props.selectedCount,
        total: props.rows.length,
      }),
)

function badgeOf(col: AgentKBRow): string {
  return col.scope === 'global'
    ? t('settings.items.kbAgentScopeGlobal')
    : t('settings.items.kbAgentScopeProject')
}

/** 全选 / 取消全选：只对当前过滤出来的那批生效。 */
function setVisible(on: boolean) {
  if (props.readonly) return
  const ids = selectableCollections.value.map((c) => c.id)
  if (ids.length === 0) return
  emit('bulk', ids, on)
}
</script>

<style scoped>
.kb-drawer__hint {
  margin: 0 0 var(--space-2);
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.kb-drawer__error {
  margin-top: var(--space-3);
  color: var(--color-red);
  font-size: var(--font-size-sm);
}
.kb-drawer__empty {
  padding: var(--space-8) var(--space-7);
  text-align: center;
  font-size: var(--font-size-md);
  color: var(--text-muted);
}
</style>
