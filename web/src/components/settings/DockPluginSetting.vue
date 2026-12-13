<template>
  <div class="dock-plugins">
    <!-- Presets first: they are the one-step choice; the list below is the
         fine-grained override. A preset sets visibility, ORDER and the server
         switches together, in one request. Hidden while a settings-search hit
         narrows the page to one row: the banner already says "只显示匹配项",
         and the preset cards are not rows. -->
    <SettingsCard v-if="!searchActive" :title="t('settings.dockPlugins.presetTitle')">
      <div class="preset-grid">
        <button
          v-for="p in APPLICABLE_DOCK_PRESETS"
          :key="p"
          type="button"
          class="preset-card"
          :class="{ 'is-active': preset === p }"
          :disabled="presetBusy"
          @click="onPreset(p)"
        >
          <span class="preset-card__head">
            <component :is="PRESET_ICONS[p]" :size="16" class="preset-card__icon" />
            <span class="preset-card__name">{{ t(`settings.dockPlugins.presets.${p}.name`) }}</span>
          </span>
          <span class="preset-card__desc">{{ t(`settings.dockPlugins.presets.${p}.desc`) }}</span>
        </button>
      </div>
      <div class="preset-footer">
        <span class="preset-current">{{ presetStatusText }}</span>
        <button class="fbtn" type="button" :disabled="presetBusy" @click="onPreset('developer')">
          {{ t('settings.dockPlugins.reset') }}
        </button>
      </div>
    </SettingsCard>

    <!-- Group 1: everything that owns a left-column tab. Tabs and runtime
         apps share ONE order, so they share one draggable list. -->
    <SettingsCard v-if="orderedRows.length" :title="t('settings.dockPlugins.tabsGroupTitle')">
      <div v-if="!searchActive" class="plugin-intro">{{ t('settings.dockPlugins.tabsGroupDesc') }}</div>
      <VueDraggable
        v-model="localRows"
        handle=".plugin-drag-handle"
        class="plugin-list"
        @end="onDragEnd"
      >
        <template v-for="row in localRows" :key="row.id">
          <DockFeatureRow
            v-if="row.kind === 'tab'"
            :plugin="row.plugin"
            :draggable="!searchActive"
            :busy="isSaving(row.id)"
            :enabled="isEnabled(row.plugin)"
            :has-switch="hasSwitch(row.plugin)"
            :switch-title="switchLabel(row.plugin)"
            :reason="blockedReason(row.plugin)"
            :show-gear="!!row.plugin.settingsCategory && isEnabled(row.plugin)"
            @toggle="togglePlugin(row.plugin)"
            @open-settings="openSettings"
          />
          <!-- Installed apps are runtime rows, not part of the plugin registry.
               They are orderable now, so they sit inside the draggable list
               with a real grip; `order` stores them as `app:<id>`. -->
          <div
            v-else
            class="plugin-row"
            :class="{ 'is-hidden': isAppHidden(row.app.id) }"
            :data-dock-plugin="row.id"
            :data-settings-key="row.id"
          >
            <span
              v-if="!searchActive"
              class="plugin-drag-handle"
              :title="t('settings.dockPlugins.dragHandle')"
              aria-hidden="true"
            ><GripVertical :size="16" /></span>
            <span v-else class="plugin-drag-handle plugin-drag-handle--placeholder" aria-hidden="true"></span>

            <div class="plugin-row__main">
              <div class="plugin-row__text">
                <div class="plugin-row__title-line">
                  <img
                    v-if="row.app.icon"
                    class="plugin-row__app-icon"
                    :src="row.app.icon"
                    alt=""
                    aria-hidden="true"
                  />
                  <Boxes v-else :size="16" class="plugin-row__icon" />
                  <span class="plugin-row__name">{{ row.app.name }}</span>
                  <span class="plugin-chip plugin-chip--app-chip" data-dock-surface="app">
                    {{ t('settings.dockPlugins.surfaceApp') }}
                  </span>
                </div>
                <div class="plugin-row__desc">{{ appDesc(row.app) }}</div>
              </div>
            </div>

            <div class="plugin-row__actions">
              <button
                type="button"
                class="icon-btn"
                :title="t('settings.dockPlugins.openAppCenter')"
                :aria-label="t('settings.dockPlugins.openAppCenter')"
                @click="openSettings('appcenter')"
              >
                <SettingsIcon :size="16" />
              </button>
              <label
                class="settings-item__switch plugin-switch"
                :title="t('settings.dockPlugins.switchVisible')"
              >
                <input
                  type="checkbox"
                  class="settings-item__switch-input"
                  :checked="!isAppHidden(row.app.id)"
                  @change="toggleApp(row.app.id)"
                />
                <span class="settings-item__switch-track"></span>
              </label>
            </div>
          </div>
        </template>
      </VueDraggable>

      <!-- Orphan ids: still in the stored order (`order`), but this build has no
           plugin definition for them (a removed/renamed plugin, or a hand-edited
           value). They render no row in the list above, so without this block
           the left column would show a tab whose switch can never be reached —
           the only fix used to be clearing localStorage. Shown as a plain,
           non-draggable notice with the one action that removes them. -->
      <div v-if="!searchActive && unknownTabIds.length > 0" class="plugin-orphans" data-plugin-orphans>
        <p class="plugin-orphans__hint">{{ t('settings.dockPlugins.unknownTabHint') }}</p>
        <ul class="plugin-orphans__list">
          <li v-for="id in unknownTabIds" :key="id" class="plugin-orphans__item" :data-unknown-tab="id">
            {{ t('settings.dockPlugins.unknownTab', { id }) }}
          </li>
        </ul>
        <button type="button" class="fbtn" data-plugin-orphans-reset :disabled="presetBusy" @click="onResetOrder">
          {{ t('settings.dockPlugins.unknownTabReset') }}
        </button>
      </div>
    </SettingsCard>

    <!-- Group 2: features with no left-column tab. They have no slot in the
         order, so they get no grip and live in their own card — mixing them
         into the draggable list made "why can't this one move?" the question. -->
    <SettingsCard v-if="backendRows.length" :title="t('settings.dockPlugins.noTabGroupTitle')">
      <div v-if="!searchActive" class="plugin-intro">{{ t('settings.dockPlugins.noTabGroupDesc') }}</div>
      <div class="plugin-list">
        <DockFeatureRow
          v-for="plugin in backendRows"
          :key="plugin.id"
          :plugin="plugin"
          :draggable="false"
          :busy="isSaving(plugin.id)"
          :enabled="isEnabled(plugin)"
          :has-switch="hasSwitch(plugin)"
          :switch-title="switchLabel(plugin)"
          :reason="blockedReason(plugin)"
          :show-gear="!!plugin.settingsCategory && isEnabled(plugin)"
          @toggle="togglePlugin(plugin)"
          @open-settings="openSettings"
        />
      </div>
    </SettingsCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Boxes,
  Briefcase,
  CodeXml,
  Feather,
  GripVertical,
  Settings as SettingsIcon,
} from 'lucide-vue-next'
import { VueDraggable } from 'vue-draggable-plus'
import SettingsCard from './SettingsCard.vue'
import DockFeatureRow from './DockFeatureRow.vue'
import { DOCK_BACKEND_ONLY_TABS, DOCK_TAB_BY_ID, dockUnavailableReasonKey, isDockPluginAvailable } from '@/composables/dockPluginRuntime'
import { mergeDockOrder, type DockTabDescriptor, type DockTabId, type DockFeature } from '@/composables/dockTabs'
import {
  APPLICABLE_DOCK_PRESETS,
  PRESETS_NEEDING_CONFIRM,
  dockFeatureChangesToConfig,
  dockPresetPlan,
  useDockPlugins,
  type DockPreset,
} from '@/composables/useDockPlugins'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { isFeatureEnabled } from '@/composables/useFeatureFlags'
import { useTerminalStatus } from '@/composables/useTerminalStatus'
import { hostAppIdFromTabId, hostAppTabId, loadHostApps, useHostApps, type HostApp } from '@/composables/useHostApps'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast'
import { appLog } from '@/utils/appLog'
import '@/assets/modal-footer-btn.css'
import '@/assets/dock-plugin-rows.css'

const TAG = 'DockPluginSetting'

/**
 * Switches that stop server-side work, so turning them off needs a
 * confirmation. Mail / knowledge base are deliberately absent: off stops
 * background work but deletes nothing, so the switch is trivially reversible.
 */
const DESTRUCTIVE_FEATURES: readonly DockFeature[] = [
  'forge.enabled',
  'terminal.enabled',
  'tasks.enabled',
  'share.enabled',
]

/**
 * One icon per preset card. Kept next to the manager rather than in
 * `useDockPlugins` so the composable stays free of lucide imports: presets are
 * data there, presentation here.
 */
const PRESET_ICONS: Record<Exclude<DockPreset, 'custom'>, Component> = {
  developer: CodeXml,
  standard: Briefcase,
  minimal: Feather,
}

const emit = defineEmits<{ navigate: [categoryId: string] }>()

/**
 * Settings-search filter (issue #691): the plugin ids a hit pointed at.
 *
 * Undefined means "no filter". The manager's rows are generated from the
 * plugin registry, so the settings index cannot narrow them the way it narrows
 * `categoryItems` rows — it hands the ids over and this page applies them.
 */
const props = defineProps<{ searchKeys?: string[] }>()

const { t } = useI18n()
const { confirm } = useDialog()
const toast = useToast()
const { setServerValue, patchConfig } = useSettingsConfig()
// The PTY platform flag is separate from the terminal's runtime availability:
// on an unsupported OS the server can still report the feature as enabled, and
// the dock deliberately keeps the tab so its panel can explain why. The switch
// must not claim the feature works there, though.
const { platformSupported } = useTerminalStatus()
const { apps: hostApps, isHidden: isAppHidden, setHidden: setAppHidden } = useHostApps()

/**
 * Installed apps, in the list order the server gave (broken ones excluded: a
 * broken app has nothing to show in the left column anyway).
 *
 * Runtime data, but orderable: their `app:<id>` entries share the stored order
 * with the plugin tabs, so the draggable list and `mergeDockOrder` treat both
 * alike. `appIds` is what the merge needs to give them slots.
 */
const appRows = computed<HostApp[]>(() => hostApps.value)
const appIds = computed(() => appRows.value.map((app) => hostAppTabId(app.id)))

function appDesc(app: HostApp): string {
  const kind = app.kind === 'hosted' ? t('hostApps.kindHosted') : t('hostApps.kindFrontend')
  return `${kind} · ${t('settings.dockPlugins.appDesc')}`
}

/** 一个应用的显示开关：只改这台设备上的左栏可见性，不卸载、不删文件。 */
function toggleApp(id: string): void {
  setAppHidden(id, !isAppHidden(id))
}

onMounted(() => {
  // 应用清单是运行期数据；打开这一页时先拉一次，否则从没进过应用中心的人
  // 在这里看不到任何装进来的应用。
  void loadHostApps()
})
const {
  preset,
  storedOrder,
  applyPreset,
  setVisible,
  isHidden,
  setOrder,
  writeOrder,
  markCustom,
} = useDockPlugins()

/** One row in the orderable group: a plugin tab or a runtime app. */
type ManagerRow =
  | { kind: 'tab'; id: string; plugin: DockTabDescriptor }
  | { kind: 'app'; id: string; app: HostApp }

const searchActive = computed(() => props.searchKeys !== undefined)
const searchKeySet = computed<ReadonlySet<string> | null>(() =>
  props.searchKeys ? new Set(props.searchKeys) : null,
)

/**
 * The orderable group: every left-column entry, in the user's order.
 *
 * Tabs and runtime apps share ONE list because they share one order. Backend-
 * only features are NOT here: they have no slot in `order`, so feeding one in
 * would persist it as a tab id, show up as an orphan, and make the reset
 * action lie about what it cleaned up. They render in their own card below.
 *
 * While a settings search is narrowing the page, only the hit rows survive —
 * and apps never do, because the search index is built from the compile-time
 * registry and an app row has no hit that could select it.
 */
const orderedRows = computed<ManagerRow[]>(() => {
  const apps = new Map(appRows.value.map((app) => [hostAppTabId(app.id), app]))
  const rows: ManagerRow[] = []
  for (const id of mergeDockOrder(storedOrder.value, [...apps.keys()])) {
    const app = apps.get(id)
    if (app) {
      rows.push({ kind: 'app', id, app })
      continue
    }
    const tab = DOCK_TAB_BY_ID.get(id)
    if (tab) rows.push({ kind: 'tab', id, plugin: tab })
  }
  const wanted = searchKeySet.value
  if (!wanted) return rows
  return rows.filter((row) => row.kind === 'tab' && wanted.has(row.id))
})

/** The non-orderable group: features without a left-column tab. */
const backendRows = computed<DockTabDescriptor[]>(() => {
  const wanted = searchKeySet.value
  return wanted ? DOCK_BACKEND_ONLY_TABS.filter((tab) => wanted.has(tab.id)) : [...DOCK_BACKEND_ONLY_TABS]
})

/**
 * Ids that are in the stored order but have no plugin definition in this build.
 *
 * `orderedPlugins` drops them silently (there is no descriptor to render a row
 * from) and the merged `order` has already lost any id that is not a known dock
 * id at all — so the check has to read the STORED order. Without an entry here
 * the row simply vanishes from the manager while the dashboard still draws the
 * tab, and its switch cannot be reached.
 */
const unknownTabIds = computed<string[]>(() =>
  [
    ...new Set(
      storedOrder.value.filter(
        (id) => !DOCK_TAB_BY_ID.has(id as DockTabId) && hostAppIdFromTabId(id) === null,
      ),
    ),
  ],
)

// Local mirror the draggable mutates in place. Synced from the store order so
// a preset (or any other writer) lands here too.
const localRows = ref<ManagerRow[]>([...orderedRows.value])
watch(
  orderedRows,
  (val) => {
    localRows.value = [...val]
  },
  { deep: true },
)

/** Rows with a write in flight. Keyed by tab id so one save cannot block another. */
const saving = ref<Set<DockTabId>>(new Set())
/** Presets write several keys in one request; the whole list waits. */
const presetBusy = ref(false)

function isSaving(id: DockTabId): boolean {
  return saving.value.has(id)
}

function featureKey(plugin: DockTabDescriptor): DockFeature | undefined {
  return plugin.feature
}

/** Server master switch state. Unset = on (mirrors the server default). */
function featureOn(plugin: DockTabDescriptor): boolean {
  const key = featureKey(plugin)
  return key ? isFeatureEnabled(key) : true
}

/** The one switch per row: the server feature AND the local visibility. */
function isEnabled(plugin: DockTabDescriptor): boolean {
  return featureOn(plugin) && !isHidden(plugin.id)
}

/**
 * The host cannot run this feature right now, independently of its server
 * switch. Turning it on would not make it work, so this is what decides both
 * "no switch" and "say why".
 *
 * Terminal has two independent ways to be unusable here: the runtime may be
 * down (`isDockPluginAvailable`) or the OS may not support a PTY at all while
 * the server still reports the feature as enabled.
 */
function unsupportedHere(plugin: DockTabDescriptor): boolean {
  if (!plugin.capability) return false
  if (plugin.capability === 'terminal' && platformSupported.value === false) return true
  return !isDockPluginAvailable(plugin.id)
}

/**
 * Whether this row gets a switch at all.
 *
 * A control that cannot do anything is not drawn. Permanent tabs can never be
 * hidden; a host that cannot run the feature has nothing to enable; the app
 * center has neither a tab nor a master switch. The reason (when there is one)
 * is still printed under the description, so the row is not silently inert.
 */
function hasSwitch(plugin: DockTabDescriptor): boolean {
  if (!plugin.closable) return false
  if (unsupportedHere(plugin)) return false
  return !(plugin.dockTab === false && !plugin.feature)
}

/**
 * Tooltip for the switch. The row shows no visible switch label — "启用" /
 * "在 Dock 中显示" next to every row was noise.
 */
function switchLabel(plugin: DockTabDescriptor): string {
  // 仅后台功能没有页签，「在 Dock 中显示 / 隐藏」无从谈起：这个开关就是它的
  // 总开关。写「显示」会误导——`setDockTabVisible` 对非页签 id 直接返回，
  // 隐藏那一半永远写不进去。
  if (plugin.dockTab === false) return t('settings.dockPlugins.switchEnable')
  if (plugin.feature) return t('settings.dockPlugins.switchEnable')
  return t('settings.dockPlugins.switchVisible')
}

/**
 * Why the row cannot be used here. Printed under the description for every
 * unsupported feature — including one whose switch is OFF, because there is no
 * switch left to turn it back on with.
 */
function blockedReason(plugin: DockTabDescriptor): string {
  if (!unsupportedHere(plugin)) return ''
  const key = dockUnavailableReasonKey(plugin.id)
  return key ? t(key) : t('settings.dockPlugins.unavailable.generic')
}

function openSettings(category: string | undefined): void {
  if (category) emit('navigate', category)
}

function onDragEnd(): void {
  // A filtered page is not an order: `localRows` holds a subset, so writing
  // it back would collapse every other entry into its default slot.
  if (searchActive.value) return
  // App ids must be handed in: they are not plugins, so without them the merge
  // drops them and every app snaps back to the end after the drop.
  setOrder(localRows.value.map((row) => row.id), appIds.value)
  // Re-sync from the store so the rendered order is the merged one (the
  // draggable's local array is authoritative only for this gesture).
  localRows.value = [...orderedRows.value]
}

/** One consequence line per destructive feature, or '' when it is harmless. */
function consequence(plugin: DockTabDescriptor): string {
  const key = featureKey(plugin)
  if (!key) return ''
  const id = key.split('.')[0]
  return t(`settings.dockPlugins.consequences.${id}`)
}

/**
 * Toggle one row.
 *
 * Feature rows write the server switch (one PATCH); display-only rows just hide
 * locally. A destructive feature asks first — the consequences are identical
 * whether they come from a preset or from this single switch, so the
 * confirmation cannot live only on the preset path.
 */
async function togglePlugin(plugin: DockTabDescriptor): Promise<void> {
  if (!plugin.closable || blockedReason(plugin) || isSaving(plugin.id) || presetBusy.value) return
  const turnOn = !isEnabled(plugin)

  if (!plugin.feature) {
    setVisible(plugin.id, turnOn)
    return
  }

  if (turnOn) {
    if (!featureOn(plugin)) await writeFeature(plugin, true)
    if (isHidden(plugin.id)) setVisible(plugin.id, true)
    return
  }

  if (DESTRUCTIVE_FEATURES.includes(plugin.feature)) {
    const ok = await confirm(consequence(plugin), {
      title: t('settings.dockPlugins.switchConfirmTitle'),
      confirmText: t('settings.dockPlugins.switchConfirmOk'),
      dangerous: true,
    })
    if (!ok) return
  }
  await writeFeature(plugin, false)
}

/**
 * Write one server switch. `setServerValue` optimistically updates the cached
 * config and restores it when the PATCH fails, so the switch snaps back on its
 * own; the toast is what tells the user why.
 */
async function writeFeature(plugin: DockTabDescriptor, value: boolean): Promise<void> {
  const key = featureKey(plugin)
  if (!key) return
  saving.value = new Set([...saving.value, plugin.id])
  try {
    await setServerValue(key, value)
    markCustom()
  } catch (err) {
    appLog.e(TAG, `failed to write ${key}`, err)
    toast.show(t('settings.dockPlugins.saveFailed'), { icon: 'warning', type: 'error' })
  } finally {
    const next = new Set(saving.value)
    next.delete(plugin.id)
    saving.value = next
  }
}

/**
 * Drop the orphan ids from the stored order.
 *
 * The full "restore default" preset would also rewrite visibility and the
 * server switches — far more than the user asked for when the only problem is
 * a stale id. This writes JUST the order.
 */
function onResetOrder(): void {
  if (presetBusy.value) return
  const ids = localRows.value.map((row) => row.id)
  // Everything the manager can see, in the order it shows. `setOrder` merges
  // against the registry, which is what reinserts a tab the local array never
  // held — and what decides the saved value.
  setOrder(ids, appIds.value)
  // …but that merge compares against the VISIBLE order and short-circuits when
  // they are equal, while the stored value still carries the orphan. Write the
  // visible order itself so the stale id is really gone.
  if (storedOrder.value.length !== ids.length) {
    writeOrder(ids)
  }
  localRows.value = [...orderedRows.value]
}

/** Which preset is in force — or that a preset write is still in flight. */
const presetStatusText = computed(() => {
  if (presetBusy.value) return t('settings.dockPlugins.saving')
  return preset.value === 'custom'
    ? `${t('settings.dockPlugins.presetCustom')} · ${t('settings.dockPlugins.presetCustomDesc')}`
    : t(`settings.dockPlugins.presets.${preset.value}.name`)
})

/**
 * Apply a preset.
 *
 * Standard / minimal stop server work, so they ask first (with the exact list of
 * what will be stopped); cancelling applies nothing at all. The server write is
 * ONE request and runs before the local visibility/order change, so a failure
 * leaves the dock exactly as it was — no half-applied preset.
 */
async function onPreset(next: Exclude<DockPreset, 'custom'>): Promise<void> {
  if (presetBusy.value) return
  const plan = dockPresetPlan(next)

  if (PRESETS_NEEDING_CONFIRM.includes(next)) {
    const lines = plan.features
      .filter((f) => !f.value && DESTRUCTIVE_FEATURES.includes(f.key))
      .map((f) => t(`settings.dockPlugins.consequences.${f.key.split('.')[0]}`))
    const ok = await confirm(
      [t('settings.dockPlugins.presetConfirmIntro'), ...lines].join('\n'),
      {
        title: t('settings.dockPlugins.presetConfirmTitle', {
          name: t(`settings.dockPlugins.presets.${next}.name`),
        }),
        confirmText: t('settings.dockPlugins.presetConfirmOk'),
        dangerous: true,
      },
    )
    if (!ok) return
  }

  presetBusy.value = true
  try {
    await applyPreset(next, async (changes) => {
      await patchConfig(dockFeatureChangesToConfig(changes))
    })
    toast.show(t('settings.dockPlugins.presetApplied', {
      name: t(`settings.dockPlugins.presets.${next}.name`),
    }), { icon: 'success', type: 'success' })
  } catch (err) {
    appLog.e(TAG, `failed to apply preset ${next}`, err)
    toast.show(t('settings.dockPlugins.saveFailed'), { icon: 'warning', type: 'error' })
  } finally {
    presetBusy.value = false
  }
}
</script>

<style scoped>
/* The page surface and inset are the `.settings-category` wrapper's job (this
   page is nested inside it), plus `SettingsCard` supplies the cards. The old
   rule repeated the page padding here, which stacked two insets and pushed
   every card 8px further in than on any other settings page (measured: cards
   at x=64 while the standard pages sit at x=56). */
.dock-plugins {
  background: transparent;
  min-height: 100%;
}

.dock-plugins > :deep(.settings-card:last-child) {
  margin-bottom: 0;
}

/* ── Presets ── */

.preset-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(calc(140 * var(--dp)), 1fr));
  gap: var(--space-3);
  padding: var(--space-4) var(--space-7) var(--space-3);
}

.preset-card {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: calc(2 * var(--dp));
  min-height: calc(58 * var(--dp));
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  /* Card step above the page surface (see --panel-page-bg), like every other
     card in the app. */
  background: var(--bg-secondary);
  color: var(--text-primary);
  text-align: left;
  font-family: inherit;
  cursor: pointer;
  transition: border-color var(--duration-base), background var(--duration-base);
}

.preset-card.is-active {
  border-color: var(--accent-color);
  background: var(--bg-tertiary);
}

.preset-card:disabled {
  cursor: default;
  opacity: var(--opacity-muted);
}

@media (hover: hover) {
  .preset-card:hover {
    border-color: var(--text-muted);
  }
}

.preset-card:focus-visible {
  outline: 2px solid var(--accent-color);
  outline-offset: 1px;
}

.preset-card__head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.preset-card__icon {
  flex-shrink: 0;
  color: var(--text-secondary);
}

.preset-card.is-active .preset-card__icon {
  color: var(--accent-color);
}

.preset-card__name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
}

.preset-card__desc {
  font-size: var(--font-size-sm);
  line-height: 1.35;
  color: var(--text-muted);
}

.preset-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
  padding: var(--space-2) var(--space-7) var(--space-4);
  border-top: 1px solid var(--border-color);
}

.preset-current {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  min-width: 0;
}

/* ── Plugin list ── */
/* Row primitives live in `assets/dock-plugin-rows.css`: the rows are rendered
   by DockFeatureRow.vue as well, and scoped styles cannot cross that boundary.
   Only the list container and the intro stay here. */

.plugin-list {
  display: flex;
  flex-direction: column;
}

.plugin-intro {
  padding: var(--space-2) var(--space-7);
  font-size: var(--font-size-sm);
  line-height: 1.45;
  color: var(--text-muted);
}

/* Orphan ids (in the stored order, no plugin in this build). Deliberately NOT
   a row: there is no plugin behind it to toggle, drag or open settings for —
   only the notice and the one action that clears it. */
.plugin-orphans {
  display: flex;
  flex-direction: column;
  gap: calc(8 * var(--dp));
  margin-top: var(--space-3);
  padding: var(--space-3);
  border: 1px dashed var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
}

.plugin-orphans__hint {
  margin: 0;
  font-size: var(--font-size-xs);
  line-height: 1.5;
  color: var(--text-muted);
}

.plugin-orphans__list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: calc(4 * var(--dp));
}

.plugin-orphans__item {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  word-break: break-all;
}

.plugin-orphans .fbtn {
  align-self: flex-start;
}
</style>
