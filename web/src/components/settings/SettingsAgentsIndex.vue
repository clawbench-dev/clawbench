<template>
  <div class="settings-agents-index">
    <SettingsSearchFilter v-if="searchActive" :query="searchQuery!" @clear="$emit('clearSearch')" />

    <div class="settings-agents-index__search">
      <SearchInput v-model="query" :placeholder="t('settings.items.agentSearchPlaceholder')" />
    </div>

    <SettingsCard :title="installedTitle">
      <VueDraggable
        v-if="visibleAgents.length > 0"
        v-model="localAgents"
        handle=".settings-agents-index__drag-handle"
        :disabled="searching"
        @end="onDragEnd"
      >
        <div
          v-for="agent in visibleAgents"
          :key="agent.id"
          class="settings-agents-index__row"
          :class="{ 'settings-agents-index__row--disabled': agent.disabled }"
          @click="$emit('navigate', `agents:${agent.id}`)"
        >
          <span class="settings-agents-index__drag-handle" :title="t('settings.items.agentDragHandle')" @click.stop><GripVertical :size="16" /></span>
          <div class="settings-agents-index__left">
            <span class="settings-agents-index__icon"><AgentIcon :backend="agent.backend" :name="agent.name" :avatar="agent.avatar" size="md" /></span>
            <div class="settings-agents-index__text">
              <div class="settings-agents-index__name-row">
                <span class="settings-agents-index__name">{{ agent.name }}</span>
                <span v-if="agent.sourceApp" class="settings-agents-index__app-badge">
                  {{ t('settings.items.agentFromApp', { app: sourceAppName(agent.sourceApp) }) }}
                </span>
                <span v-if="agent.id === defaultAgentId" class="settings-agents-index__default-badge">{{ t('chat.sessionSetting.defaultBadge') }}</span>
                <span v-if="agent.disabled" class="settings-agents-index__disabled-badge">{{ t('settings.items.agentDisabledBadge') }}</span>
              </div>
              <span v-if="agent.specialty" class="settings-agents-index__specialty">{{ agent.specialty }}</span>
            </div>
          </div>
        </div>
      </VueDraggable>
      <div v-else-if="agents.length > 0" class="settings-agents-index__empty">
        {{ t('settings.items.agentSearchNoMatch', { query: query.trim() }) }}
      </div>
      <div v-else class="settings-agents-index__empty">
        {{ t('settings.items.agentNoAgents') }}
      </div>
    </SettingsCard>

    <!-- Page actions: one pill. Creating an agent is a WIZARD now (pick a
         Harness → name it → advanced), and scanning moved to the Harness page
         because a scan records what AI is on this machine, not which agents
         exist. Teleported into the settings page's persistent footer; in a
         drawer / unit test (no footer) it stays inline. -->
    <Teleport :to="panelFooterTarget || 'body'" :disabled="!panelFooterTarget">
      <div class="settings-agents-index__actions">
        <button
          class="fbtn fbtn--lg settings-agents-index__action-btn"
          type="button"
          data-action="agent-create"
          @click="$emit('navigate', 'agents:create')"
        >
          <Plus :size="14" class="settings-agents-index__action-icon" />
          <span>{{ t('settings.items.agentCreateAcp') }}</span>
        </button>
      </div>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { GripVertical, Plus } from 'lucide-vue-next'
import { VueDraggable } from 'vue-draggable-plus'
import { useI18n } from 'vue-i18n'
import { useAgents } from '@/composables/useAgents'
import { useHostApps } from '@/composables/useHostApps'
import AgentIcon from '@/components/common/AgentIcon.vue'
import { useToast } from '@/composables/useToast'
import SettingsCard from './SettingsCard.vue'
import { useSettingsPanelFooter } from '@/composables/useSettingsPanelFooter'
import SettingsSearchFilter from './SettingsSearchFilter.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import '@/assets/modal-footer-btn.css'

const props = defineProps<{
  /**
   * Search filter from the settings search (issue #691). This page is a
   * dedicated component, so whether it has anything to show cannot be derived
   * from `categoryItems`; it reports "nothing here" through the emit below.
   */
  searchKeys?: string[]
  searchQuery?: string
}>()

const emit = defineEmits<{
  navigate: [categoryId: string]
  clearSearch: []
  /** A search landed on this page but none of its rows match. */
  searchEmpty: []
}>()
const searchActive = computed(() => props.searchKeys !== undefined)

// A search that reached 专家 only matched the page's name (the agent list is
// not part of the settings-row index), so there is no row to land on: report it
// and let the page show its empty state instead of the whole list.
watch(() => props.searchKeys, (keys) => {
  if (keys !== undefined) emit('searchEmpty')
}, { immediate: true })

const { t } = useI18n()
const { target: panelFooterTarget } = useSettingsPanelFooter()
const toast = useToast()
const { agents, defaultAgentId, loadAgents, reorderAgents } = useAgents()
const hostApps = useHostApps()

/** Search box: name, specialty and the backend label — the fields a row shows. */
const query = ref('')
const searching = computed(() => query.value.trim().length > 0)

/** Display name of the app that provides an agent; falls back to the id when
 *  the app list has not loaded yet (or the app was removed). */
function sourceAppName(id: string): string {
  return hostApps.apps.value.find(a => a.id === id)?.name || id
}

const agentList = computed(() =>
  [...agents.value].sort((a, b) => (a.sortOrder ?? 0) - (b.sortOrder ?? 0))
)

const installedTitle = computed(() =>
  `${t('settings.items.agentInstalled')} · ${visibleAgents.value.length}`,
)

// Local mirror the draggable mutates in place. Synced from the server order so
// a failed reorder (rolled back) or a background reload lands here too.
const localAgents = ref([...agentList.value])
watch(agentList, (val) => {
  localAgents.value = [...val]
}, { deep: true })

/** The rows the page shows: the search narrows the list, the local mirror
 *  (which the draggable reorders) is only the unfiltered order. */
const visibleAgents = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return localAgents.value
  return localAgents.value.filter(a =>
    (a.name || '').toLowerCase().includes(q)
    || (a.specialty || '').toLowerCase().includes(q)
    || (a.backend || '').toLowerCase().includes(q)
    || (a.sourceApp ? sourceAppName(a.sourceApp).toLowerCase().includes(q) : false),
  )
})

async function onDragEnd() {
  const ids = localAgents.value.map(a => a.id)
  try {
    await reorderAgents(ids)
  } catch {
    toast.show(t('settings.items.agentReorderFailed'), { icon: 'warning', type: 'error', duration: 3000 })
    localAgents.value = [...agentList.value]
  }
}

onMounted(() => {
  loadAgents(true)
  if (!hostApps.loaded.value) void hostApps.reload()
})

</script>

<style scoped>
.settings-agents-index {
  padding: var(--space-4);
  /* Shared page surface (see --panel-page-bg). */
  background: var(--panel-page-bg);
  min-height: 100%;
}

.settings-agents-index__search {
  margin-bottom: var(--space-4);
}

/* Rows are transparent like every other in-card settings row: the card body
   owns the surface, so hover has to mix against --bg-secondary (a
   --bg-secondary hover would vanish into the card). */
.settings-agents-index__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  min-height: calc(38 * var(--dp));
  padding: var(--space-4) var(--space-7);
  cursor: pointer;
  gap: var(--space-6);
  background: transparent;
  position: relative;
}

/* Agent rows start after the drag handle + avatar. */
.settings-agents-index__row:not(:last-child)::after {
  content: '';
  position: absolute;
  bottom: 0;
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}

.settings-agents-index__row:not(:last-child)::after {
  /* Inset to the text start: row padding + drag handle + row gap + icon + gap. */
  left: calc(var(--space-7) + var(--icon-size-md) + var(--space-6) + var(--icon-size-md) + var(--space-6));
}

@media (hover: hover) {
  .settings-agents-index__row:hover {
    background: color-mix(in srgb, var(--text-primary) 5%, var(--bg-secondary));
  }
}

.settings-agents-index__row:active {
  background: color-mix(in srgb, var(--text-primary) 10%, var(--bg-secondary));
}

/* Page action row: content-sized pills, left-aligned, wrapping (design-guide
   §按钮). A phone cannot fit both labels on one line, and `flex: 1` would both
   stretch them and stop the row from wrapping at all. */
.settings-agents-index__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-4);
}

.settings-agents-index__action-btn {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
}

.settings-agents-index__action-icon {
  flex-shrink: 0;
}

.settings-agents-index__drag-handle {
  flex-shrink: 0;
  /* Fixed width (the icon's own size) so the divider inset below stays aligned
     no matter how wide the glyph renders. */
  width: var(--icon-size-md);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: grab;
  color: var(--text-muted);
  user-select: none;
}

.settings-agents-index__drag-handle:active {
  cursor: grabbing;
}

.settings-agents-index__left {
  display: flex;
  align-items: center;
  gap: var(--space-6);
  min-width: 0;
  flex: 1;
}

.settings-agents-index__icon {
  flex-shrink: 0;
  line-height: 1;
}

.settings-agents-index__text {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.settings-agents-index__name-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
}

.settings-agents-index__name {
  font-size: var(--font-size-md);
  color: var(--text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.settings-agents-index__default-badge {
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  line-height: 1;
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  background: var(--accent-color, #0066cc);
  color: #fff;
  white-space: nowrap;
}

.settings-agents-index__app-badge {
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  line-height: 1;
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  background: var(--bg-secondary, rgba(127, 127, 127, 0.12));
  color: var(--text-secondary);
  white-space: nowrap;
}

.settings-agents-index__disabled-badge {
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  line-height: 1;
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  color: var(--color-yellow);
  border: 1px solid color-mix(in srgb, var(--color-yellow) 40%, transparent);
  white-space: nowrap;
}

.settings-agents-index__row--disabled .settings-agents-index__name,
.settings-agents-index__row--disabled .settings-agents-index__specialty {
  color: var(--text-muted);
}

.settings-agents-index__row--disabled .settings-agents-index__icon {
  opacity: var(--opacity-muted, 0.5);
}

.settings-agents-index__specialty {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.settings-agents-index__empty {
  padding: calc(24 * var(--dp)) var(--space-7);
  text-align: center;
  color: var(--text-muted);
  font-size: var(--font-size-lg);
}

/* ── Installable backends ──
   A read-only catalogue row: only the trailing button acts, so the row has no
   hover/press state of its own. The divider starts at the text column, same as
   the installed rows. */
.settings-agents-index__install-hint {
  padding: var(--space-4) var(--space-7) var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: var(--line-height-normal);
}

.settings-agents-index__install-empty {
  padding: var(--space-5) var(--space-7);
  text-align: center;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}

.settings-agents-index__install-row {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--space-6);
  min-height: calc(38 * var(--dp));
  padding: var(--space-4) var(--space-7);
}

.settings-agents-index__install-row .settings-agents-index__text {
  flex: 1;
}

.settings-agents-index__install-row:not(:last-child)::after {
  content: '';
  position: absolute;
  bottom: 0;
  right: 0;
  left: calc(var(--space-7) + var(--icon-size-md) + var(--space-6));
  height: 0.5px;
  background: var(--border-color);
}

.settings-agents-index__install-btn {
  margin-left: auto;
}
</style>
