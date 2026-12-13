<template>
  <div
    class="plugin-row"
    :class="{ 'is-hidden': !enabled, 'is-busy': busy }"
    :data-dock-plugin="plugin.id"
    :data-settings-key="plugin.id"
  >
    <!-- A grip only where the row really has a slot in the order. A feature
         without a left-column tab has none, so it gets the same-width spacer:
         a handle there would snap back after the drop. -->
    <span
      v-if="draggable"
      class="plugin-drag-handle"
      :title="t('settings.dockPlugins.dragHandle')"
      aria-hidden="true"
    ><GripVertical :size="16" /></span>
    <span v-else class="plugin-drag-handle plugin-drag-handle--placeholder" aria-hidden="true"></span>

    <div class="plugin-row__main">
      <div class="plugin-row__text">
        <!-- Icon and title share the first line; the description is a
             separate line underneath, so the two never interleave. -->
        <div class="plugin-row__title-line">
          <component :is="icon" :size="16" class="plugin-row__icon" />
          <span class="plugin-row__name">{{ t(titleKey) }}</span>
          <span class="plugin-chip">{{ t(`settings.dockPlugins.groups.${plugin.group}`) }}</span>
          <!-- Only features without a left-column tab are labelled. A tab has
               its own visible entry in the left column, so marking it "has a
               tab" would repeat what the user already sees. Two labels, because
               the rows differ: WebDAV is background-only with a master switch;
               the app center has no tab AND no switch, so its row is only a way
               in to its settings page. -->
          <span
            v-if="plugin.dockTab === false"
            class="plugin-chip plugin-chip--backend-chip"
            data-dock-surface="backend"
          >{{ t(plugin.feature ? 'settings.dockPlugins.surfaceBackend' : 'settings.dockPlugins.surfaceSettingsOnly') }}</span>
        </div>
        <div class="plugin-row__desc">{{ t(plugin.descriptionKey) }}</div>
        <div v-if="reason" class="plugin-row__reason">{{ reason }}</div>
      </div>
    </div>

    <div class="plugin-row__actions">
      <button
        v-if="showGear"
        type="button"
        class="icon-btn"
        :title="t('settings.dockPlugins.openSettings')"
        :aria-label="t('settings.dockPlugins.openSettings')"
        @click="$emit('open-settings', plugin.settingsCategory)"
      >
        <SettingsIcon :size="16" />
      </button>
      <label
        v-if="hasSwitch"
        class="settings-item__switch plugin-switch"
        :class="{ 'plugin-switch--locked': busy }"
        :title="switchTitle"
      >
        <input
          type="checkbox"
          class="settings-item__switch-input"
          :checked="enabled"
          :disabled="busy"
          @change="$emit('toggle')"
        />
        <span class="settings-item__switch-track"></span>
      </label>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { FolderOpen, GripVertical, Settings as SettingsIcon } from 'lucide-vue-next'
import type { DockTabDescriptor } from '@/composables/dockTabs'
import { dockTabTitleKey, dockTabWithIcon } from '@/composables/dockPluginRuntime'
import '@/assets/dock-plugin-rows.css'

/**
 * One feature row in 功能编排.
 *
 * Dumb on purpose: every decision (is it enabled, does it get a switch, why is
 * it unavailable) belongs to the page, which owns the server switches and the
 * confirmations. This component only draws the row and reports the two
 * gestures — so the same markup serves the orderable tab list and the
 * non-orderable group underneath.
 */
const props = defineProps<{
  plugin: DockTabDescriptor
  /** Whether this row has a slot in the order (a left-column tab). */
  draggable: boolean
  /** A write is in flight for this row. */
  busy: boolean
  /** Feature switch AND local visibility, resolved by the page. */
  enabled: boolean
  /** False for permanent tabs and hosts that cannot run the feature. */
  hasSwitch: boolean
  switchTitle: string
  /** Why the row cannot be used here; empty when it can. */
  reason: string
  showGear: boolean
}>()

defineEmits<{
  toggle: []
  'open-settings': [category: string | undefined]
}>()

const { t } = useI18n()

const titleKey = computed(() => dockTabTitleKey(props.plugin.id) ?? props.plugin.titleKey)
const icon = computed(() => dockTabWithIcon(props.plugin.id)?.icon ?? FolderOpen)
</script>
