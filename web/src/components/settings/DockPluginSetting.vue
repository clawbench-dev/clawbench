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

    <SettingsCard :title="t('settings.dockPlugins.listTitle')">
      <div v-if="!searchActive" class="plugin-intro">{{ t('settings.dockPlugins.description') }}</div>
      <!-- EVERY TAB row carries a drag handle, permanent tabs included: order is
           independent of whether an entry can be hidden. A backend-only row
           gets none: it has no tab and no slot in `order`, so a grip there
           would only snap back after the drop. -->
      <VueDraggable
        v-model="localPlugins"
        handle=".plugin-drag-handle"
        class="plugin-list"
        @end="onDragEnd"
      >
        <div
          v-for="(plugin, index) in localPlugins"
          :key="plugin.id"
          class="plugin-row"
          :class="{ 'is-hidden': !isEnabled(plugin), 'is-first': index === 0, 'is-busy': isSaving(plugin.id) }"
          :data-dock-plugin="plugin.id"
          :data-settings-key="plugin.id"
        >
          <span
            v-if="!searchActive && plugin.dockTab !== false"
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
                <component :is="iconFor(plugin.id)" :size="16" class="plugin-row__icon" />
                <span class="plugin-row__name">{{ t(dockTabTitleKey(plugin.id) ?? plugin.titleKey) }}</span>
                <span class="plugin-chip">{{ t(`settings.dockPlugins.groups.${plugin.group}`) }}</span>
                <!-- Only features without a left-column tab are labelled. A tab
                     has its own visible entry in the left column, so marking it
                     "has a tab" would repeat what the user already sees; what
                     needs saying is the row that has a switch here but NO tab.

                     Two different labels, because the rows differ: WebDAV is
                     background-only with a master switch; the app center has no
                     tab AND no switch (there is nothing to turn off), so its row
                     is only a way in to its settings page. -->
                <span
                  v-if="plugin.dockTab === false"
                  class="plugin-chip plugin-chip--backend-chip"
                  data-dock-surface="backend"
                >{{ t(hasSwitch(plugin) ? 'settings.dockPlugins.surfaceBackend' : 'settings.dockPlugins.surfaceSettingsOnly') }}</span>
              </div>
              <div class="plugin-row__desc">{{ t(plugin.descriptionKey) }}</div>
              <div v-if="blockedReason(plugin)" class="plugin-row__reason">
                {{ blockedReason(plugin) }}
              </div>
            </div>
          </div>

          <div class="plugin-row__actions">
            <button
              v-if="plugin.settingsCategory && isEnabled(plugin)"
              type="button"
              class="plugin-gear"
              :title="t('settings.dockPlugins.openSettings')"
              :aria-label="t('settings.dockPlugins.openSettings')"
              @click="openSettings(plugin.settingsCategory)"
            >
              <SettingsIcon :size="16" />
            </button>
            <label
              v-if="hasSwitch(plugin)"
              class="settings-item__switch plugin-switch"
              :class="{ 'plugin-switch--locked': !plugin.closable || !!blockedReason(plugin) }"
              :title="switchLabel(plugin)"
            >
              <input
                type="checkbox"
                class="settings-item__switch-input"
                :checked="isEnabled(plugin)"
                :disabled="!plugin.closable || !!blockedReason(plugin) || isSaving(plugin.id) || presetBusy"
                @change="togglePlugin(plugin)"
              />
              <span class="settings-item__switch-track"></span>
            </label>
          </div>
        </div>
      </VueDraggable>

      <!-- Installed apps: ROWS APPENDED AT RUNTIME, not part of the plugin
           registry. They belong on this page because "should it show in the
           left column" is the same question the switches above answer, and one
           switch per entry must have one home. They get a spacer instead of a
           drag handle: `order` is the left column's vocabulary of tabs and an
           app has no slot in it.

           Hidden while a settings search narrows the page: the search index is
           built from the compile-time registry, so an app row has no hit that
           could select it. -->
      <div v-if="!searchActive && appRows.length" class="plugin-apps" data-plugin-apps>
        <div
          v-for="app in appRows"
          :key="app.id"
          class="plugin-row"
          :class="{ 'is-hidden': isAppHidden(app.id) }"
          :data-dock-plugin="`app:${app.id}`"
          :data-settings-key="`app:${app.id}`"
        >
          <span class="plugin-drag-handle plugin-drag-handle--placeholder" aria-hidden="true"></span>

          <div class="plugin-row__main">
            <div class="plugin-row__text">
              <div class="plugin-row__title-line">
                <img
                  v-if="app.icon"
                  class="plugin-row__app-icon"
                  :src="app.icon"
                  alt=""
                  aria-hidden="true"
                />
                <Boxes v-else :size="16" class="plugin-row__icon" />
                <span class="plugin-row__name">{{ app.name }}</span>
                <span class="plugin-chip plugin-chip--app-chip" data-dock-surface="app">
                  {{ t('settings.dockPlugins.surfaceApp') }}
                </span>
              </div>
              <div class="plugin-row__desc">{{ appDesc(app) }}</div>
            </div>
          </div>

          <div class="plugin-row__actions">
            <button
              type="button"
              class="plugin-gear"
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
                :checked="!isAppHidden(app.id)"
                @change="toggleApp(app.id)"
              />
              <span class="settings-item__switch-track"></span>
            </label>
          </div>
        </div>
      </div>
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
  FolderOpen,
  GripVertical,
  Settings as SettingsIcon,
} from 'lucide-vue-next'
import { VueDraggable } from 'vue-draggable-plus'
import SettingsCard from './SettingsCard.vue'
import { DOCK_BACKEND_ONLY_TABS, DOCK_TAB_BY_ID, dockTabTitleKey, dockTabWithIcon, dockUnavailableReasonKey, isDockPluginAvailable } from '@/composables/dockPluginRuntime'
import type { DockTabDescriptor, DockTabId, DockFeature } from '@/composables/dockTabs'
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
import { loadHostApps, useHostApps, type HostApp } from '@/composables/useHostApps'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast'
import { appLog } from '@/utils/appLog'
import '@/assets/modal-footer-btn.css'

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
 * Runtime data, deliberately kept OUT of `orderedPlugins`: that list speaks the
 * compile-time registry's vocabulary (`order`, drag, presets) and an app has no
 * slot in any of it.
 */
const appRows = computed<HostApp[]>(() => hostApps.value)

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
  order,
  storedOrder,
  applyPreset,
  setVisible,
  isHidden,
  setOrder,
  writeOrder,
  markCustom,
} = useDockPlugins()

/**
 * Every tab, in the user's order, and then the backend-only features.
 *
 * Hidden and switched-off rows stay listed. Backend-only features have a switch
 * here but no tab, so they are not part of `order` (that list is the left
 * column's vocabulary). They are appended in default order after the tabs and
 * get a spacer instead of a drag handle (see the template) — a row with no slot
 * in `order` would be dropped on the floor by the merge and snap back after the
 * drop, which is a promise the product cannot keep.
 */
const tabRows = computed<DockTabDescriptor[]>(() =>
  order.value
    .map((id) => DOCK_TAB_BY_ID.get(id))
    .filter((tab): tab is DockTabDescriptor => !!tab),
)

/**
 * Everything the manager renders: the tabs in the user's order, then the
 * backend-only features.
 *
 * Kept as a SEPARATE value from `tabRows` because `order` / `setOrder` /
 * `writeOrder` speak the left column's vocabulary. Feeding a backend-only id
 * into them would persist it as a tab id — it would then be merged as unknown,
 * show up as an orphan, and (worst case) the reset action would silently drop
 * nothing while claiming success.
 *
 * While a settings search is narrowing the page, only the hit rows survive.
 */
const searchActive = computed(() => props.searchKeys !== undefined)
const searchKeySet = computed<ReadonlySet<string> | null>(() =>
  props.searchKeys ? new Set(props.searchKeys) : null,
)
const orderedPlugins = computed<DockTabDescriptor[]>(() => {
  const all = [...tabRows.value, ...DOCK_BACKEND_ONLY_TABS]
  const wanted = searchKeySet.value
  return wanted ? all.filter((plugin) => wanted.has(plugin.id)) : all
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
  [...new Set(storedOrder.value.filter((id) => !DOCK_TAB_BY_ID.has(id as DockTabId)))],
)

// Local mirror the draggable mutates in place. Synced from the store order so
// a preset (or any other writer) lands here too.
const localPlugins = ref<DockTabDescriptor[]>([...orderedPlugins.value])
watch(
  orderedPlugins,
  (val) => {
    localPlugins.value = [...val]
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
 * Whether this row gets a switch at all.
 *
 * A backend-only feature with NO server switch (app center) has nothing for a
 * switch to write: `setDockTabVisible` refuses ids that are not tabs and there is
 * no feature key, so the switch would be a control that does nothing when
 * clicked. Not drawing it says the same thing honestly.
 *
 * Permanent tabs keep their inert, greyed switch on purpose — the row shape stays
 * uniform and the tooltip explains why it cannot be turned off.
 */
function hasSwitch(plugin: DockTabDescriptor): boolean {
  return !(plugin.dockTab === false && !plugin.feature)
}

/**
 * Tooltip for the switch. The row shows no visible switch label any more —
 * "启用" / "在 Dock 中显示" next to every row was noise, and a permanent row's
 * inert switch still needs its reason on hover.
 */
function switchLabel(plugin: DockTabDescriptor): string {
  // 仅后台功能没有页签，「在 Dock 中显示 / 隐藏」无从谈起：这个开关就是它的
  // 总开关。写「显示」会误导——`setDockTabVisible` 对非页签 id 直接返回，
  // 隐藏那一半永远写不进去。
  if (plugin.dockTab === false) return t('settings.dockPlugins.switchEnable')
  if (!plugin.closable) return t('settings.dockPlugins.switchPermanent')
  if (plugin.feature) return t('settings.dockPlugins.switchEnable')
  return t('settings.dockPlugins.switchVisible')
}

/**
 * Why the row cannot be toggled right now.
 *
 * A feature that is switched OFF is not "blocked" — the switch is exactly how
 * the user turns it back on. Only an environmental failure greys the switch
 * out, and then the reason is spelled out under the description.
 *
 * Terminal has two independent ways to be unusable here: the runtime may be
 * down (`isDockPluginAvailable`) or the OS may not support a PTY at all while
 * the server still reports the feature as enabled. Both grey the switch; the
 * dock's own visibility gate is deliberately narrower (it keeps the tab on an
 * unsupported OS so the panel can show its empty state).
 */
function blockedReason(plugin: DockTabDescriptor): string {
  if (!plugin.capability) return ''
  if (plugin.feature && !featureOn(plugin)) return ''
  const unsupportedPlatform =
    plugin.capability === 'terminal' && platformSupported.value === false
  if (!unsupportedPlatform && isDockPluginAvailable(plugin.id)) return ''
  const key = dockUnavailableReasonKey(plugin.id)
  return key ? t(key) : t('settings.dockPlugins.unavailable.generic')
}

function iconFor(id: DockTabId) {
  return dockTabWithIcon(id)?.icon ?? FolderOpen
}

function openSettings(category: string | undefined): void {
  if (category) emit('navigate', category)
}

function onDragEnd(): void {
  // A filtered page is not an order: `localPlugins` holds a subset, so writing
  // it back would collapse every other tab into its default slot.
  if (searchActive.value) return
  // Only the TAB rows are an order (`tabRows`, not `localPlugins`): the
  // backend-only rows that `localPlugins` also holds have no tab and no slot.
  setOrder(tabRows.value.map((p) => p.id))
  // Re-sync from the store so the rendered order is the merged one (the
  // draggable's local array is authoritative only for this gesture).
  localPlugins.value = [...orderedPlugins.value]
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
  // Everything the manager can see, in the order it shows. `setOrder` merges
  // against the registry, which is what reinserts a tab the local array never
  // held — and what decides the saved value.
  setOrder(tabRows.value.map((p) => p.id))
  // …but that merge compares against the VISIBLE order and short-circuits when
  // they are equal, while the stored value still carries the orphan. Write the
  // visible order itself so the stale id is really gone.
  if (storedOrder.value.length !== tabRows.value.length) {
    writeOrder(tabRows.value.map((p) => p.id))
  }
  localPlugins.value = [...orderedPlugins.value]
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

.plugin-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-7);
  position: relative;
}

.plugin-row.is-busy {
  opacity: var(--opacity-muted);
}

.plugin-row:not(.is-first) {
  border-top: 0.5px solid var(--border-color);
}

.plugin-drag-handle {
  flex-shrink: 0;
  /* Fixed width (the icon's own size) so every row's icon stays aligned. */
  width: var(--icon-size-md);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: grab;
  color: var(--text-muted);
  user-select: none;
}

.plugin-drag-handle:active {
  cursor: grabbing;
}

/* 仅后台行没有页签、没有槽位，拖它只会被弹回，所以占位而不是手柄：宽度照旧，
   否则同一列里图标会错位。 */
.plugin-drag-handle--placeholder,
.plugin-drag-handle--placeholder:active {
  cursor: default;
}

.plugin-row__main {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex: 1 1 auto;
  min-width: 0;
}

.plugin-row__icon {
  flex-shrink: 0;
  color: var(--text-secondary);
}

.plugin-row.is-hidden .plugin-row__icon,
.plugin-row.is-hidden .plugin-row__name {
  opacity: var(--opacity-muted);
}

.plugin-row__text {
  min-width: 0;
}

.plugin-row__title-line {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-wrap: wrap;
}

.plugin-row__name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.plugin-row__desc {
  margin-top: calc(1 * var(--dp));
  font-size: var(--font-size-sm);
  line-height: 1.35;
  color: var(--text-muted);
}

/* Why this row's switch is inert. Same muted tone as the description: it is
   an explanation, not an error. */
.plugin-row__reason {
  margin-top: calc(2 * var(--dp));
  font-size: var(--font-size-sm);
  line-height: 1.35;
  color: var(--text-secondary);
}

.plugin-chip {
  flex-shrink: 0;
  padding: 0 var(--space-1);
  border-radius: var(--radius-full);
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  line-height: 1.5;
}

/* 仅后台标记。不是警告，只是说明"开关在这儿、左栏没有它"，所以用描边而不是
   第二种底色，抢眼会被读成一个问题。 */
.plugin-chip--backend-chip {
  border: 1px dashed var(--border-color);
  background: transparent;
}

.plugin-row__actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
  margin-left: auto;
}

.plugin-gear {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
}

@media (hover: hover) {
  .plugin-gear:hover {
    background: var(--bg-tertiary);
    color: var(--text-primary);
  }
}

.plugin-gear:focus-visible {
  outline: 2px solid var(--accent-color);
  outline-offset: 1px;
}

.plugin-switch {
  flex-shrink: 0;
}

/* Permanent tabs keep the switch for a uniform row shape, but it is inert and
   greyed out: there is no way to hide them. Same for a row whose capability is
   missing on this host. */
.plugin-switch--locked {
  cursor: default;
  opacity: var(--opacity-muted);
}

.plugin-switch--locked .settings-item__switch-input:checked + .settings-item__switch-track {
  background: var(--bg-tertiary);
}

/* 应用行：运行期追加，不是插件清单的一部分，所以单独一层容器——它们不进
   VueDraggable（`order` 里没有它们的槽位）。 */
.plugin-apps {
  display: flex;
  flex-direction: column;
}

/* 应用自带图标（data URL），尺寸与其它行的 lucide 图标对齐。 */
.plugin-row__app-icon {
  flex-shrink: 0;
  width: var(--icon-size-md);
  height: var(--icon-size-md);
  object-fit: contain;
  border-radius: var(--radius-xs);
}

/* 应用标记。与"仅后台"同一套描边样式（都是说明，不是问题），但用强调色区分：
   这一行的来源是数据，不是编译进去的功能。 */
.plugin-chip--app-chip {
  border: 1px solid color-mix(in srgb, var(--accent-color) 35%, transparent);
  color: var(--accent-color);
  background: transparent;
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
