<template>
  <div
    class="plugin-row"
    :class="{ 'is-hidden': !enabled, 'is-busy': busy }"
    :data-dock-plugin="id"
    :data-settings-key="id"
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
          <img
            v-if="image"
            class="plugin-row__app-icon"
            :src="image"
            alt=""
            aria-hidden="true"
          />
          <component :is="icon" v-else :size="16" class="plugin-row__icon" />
          <span class="plugin-row__name">{{ name }}</span>
          <span v-if="groupLabel" class="plugin-chip">{{ groupLabel }}</span>
          <!-- Only features without a left-column tab are labelled. A tab has
               its own visible entry in the left column, so marking it "has a
               tab" would repeat what the user already sees. Two labels, because
               the rows differ: WebDAV is background-only with a master switch;
               the app center has no tab AND no switch, so its row is only a way
               in to its settings page. -->
          <span
            v-if="surface === 'backend'"
            class="plugin-chip plugin-chip--backend-chip"
            data-dock-surface="backend"
          >{{ surfaceLabel }}</span>
          <!-- 装进来的应用（运行期数据）在这一页也有一行。标的不是"没有页签"，而是
               「这不是编译进去的功能」——用户需要一眼分清哪些是程序自带的、哪些是
               自己装的。 -->
          <span
            v-if="surface === 'app'"
            class="plugin-chip plugin-chip--app-chip"
            data-dock-surface="app"
          >{{ surfaceLabel }}</span>
        </div>
        <div class="plugin-row__desc">{{ description }}</div>
        <div v-if="reason" class="plugin-row__reason">{{ reason }}</div>
      </div>
    </div>

    <div class="plugin-row__actions">
      <button
        v-if="showGear"
        type="button"
        class="icon-btn"
        :title="gearTitle ?? t('settings.dockPlugins.openSettings')"
        :aria-label="gearTitle ?? t('settings.dockPlugins.openSettings')"
        @click="$emit('open-settings', settingsTarget)"
      >
        <SettingsIcon :size="16" />
      </button>
      <SwitchControl
        v-if="hasSwitch"
        class="plugin-switch"
        :class="{ 'plugin-switch--locked': busy }"
        :title="switchTitle"
        :model-value="enabled"
        :disabled="busy"
        @update:model-value="$emit('toggle')"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import type { Component } from 'vue'
import { useI18n } from 'vue-i18n'
import { GripVertical, Settings as SettingsIcon } from 'lucide-vue-next'
import '@/assets/dock-plugin-rows.css'
import SwitchControl from '@/components/common/SwitchControl.vue'

/**
 * One entry row in 功能编排.
 *
 * It draws BOTH sources of left-column entries — compile-time plugins and
 * runtime-installed apps — from already-resolved text and icon, so the two
 * look identical: same grip, same icon/name/description lines, same reason
 * line, same gear (its own settings page for a plugin, its own detail page for
 * an app) and the same single switch.
 *
 * Dumb on purpose: every decision (is it enabled, does it get a switch, why is
 * it unavailable) belongs to the page, which owns the server switches and the
 * confirmations. This component only draws the row and reports the two
 * gestures — so the same markup serves the orderable tab list and the
 * non-orderable group underneath.
 */
defineProps<{
  /** 左栏条目 id（插件 id 或 `app:<id>`）。也是 data-settings-key。 */
  id: string
  name: string
  description: string
  /** lucide 图标（没配图片图标时用）。 */
  icon?: Component
  /** 图片图标（应用自己的图标，data URL）。 */
  image?: string
  /** 分组小标签（插件的 group 名）；应用行为空。 */
  groupLabel?: string
  /** 额外的小标签：没有页签的插件（「仅后台」/「仅设置页」）或应用（「应用」）。 */
  surface?: 'backend' | 'app'
  surfaceLabel?: string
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
  /** 齿轮跳去的设置分类（插件的 settingsCategory，或 `appcenter:<id>`）。 */
  settingsTarget?: string
  /** 齿轮的悬停说明；应用行是「应用详情」，插件行缺省「功能设置」。 */
  gearTitle?: string
}>()

defineEmits<{
  toggle: []
  'open-settings': [category: string | undefined]
}>()

const { t } = useI18n()
</script>
