<template>
  <!-- The dock manager (功能编排). It is a custom page, but a settings-search
       hit can point INSIDE it: its rows are generated from the plugin registry
       rather than `categoryItems`, so the generic field filter cannot see them.
       The filter therefore travels into the page itself, and the banner is
       rendered here so it sits above it like on every other page. -->
  <div v-if="categoryId === 'dockPlugins'" class="settings-category">
    <SettingsSearchFilter v-if="searchActive" :query="searchQuery!" @clear="$emit('clearSearch')" />
    <DockPluginSetting
      :search-keys="searchKeys"
      @navigate="(cid: string) => $emit('navigate', cid)"
    />
  </div>
  <!-- Detail routes keep the list page underneath and open the detail in a
       drawer, so every list → detail interaction in Settings has the same
       shape and closing the drawer returns to the list at the same spot. -->
  <template v-else-if="detailOverlay">
    <div v-if="detailOverlay.listInCard" class="settings-category">
      <SettingsCard :title="t('settings.items.allProjectsSection')">
        <component
          :is="detailOverlay.listComponent"
          v-bind="detailOverlay.listProps"
          v-on="detailOverlay.listOn"
        />
      </SettingsCard>
    </div>
    <component
      :is="detailOverlay.listComponent"
      v-else
      v-bind="detailOverlay.listProps"
      v-on="detailOverlay.listOn"
    />
    <BottomSheet
      :open="panelActive"
      :title="detailOverlay.title"
      :size="detailOverlay.size"
      :auto="detailOverlay.auto"
      :maximized="detailOverlay.maximized"
      :back-event="detailOverlay.backEvent"
      @close="$emit('dismiss')"
      @back="onDetailBack"
    >
      <component
        :is="detailOverlay.detailComponent"
        :key="categoryId"
        ref="detailComponentRef"
        v-bind="detailOverlay.detailProps"
        v-on="detailOverlay.detailOn"
      />
    </BottomSheet>
  </template>
  <!-- Category-specific pages (a plugin's own custom settings page, etc.) are
       looked up in a table in the script below instead of a hand-written
       if-chain: a plugin contributes its page through `settingsPage` in
       `plugin.ts`. -->
  <component
    :is="specialPage.component"
    v-else-if="specialPage"
    :key="categoryId"
    v-bind="specialPage.props"
    v-on="specialPage.on"
  />
  <!-- Sub-page routes (data-driven: any colon-separated ID except agents) -->
  <div v-else-if="subPagePanel" class="settings-category">
    <SettingsSearchFilter v-if="searchActive" :query="searchQuery!" @clear="$emit('clearSearch')" />
    <SettingsGroupPanel
      :config="subPagePanel"
      :show-title="false"
      :search-keys="panelSearchKeysFor(subPagePanel.panelId)"
      @restart-needed="(fields) => $emit('restartNeeded', fields)"
    />
  </div>
  <!-- Standard settings category with mixed items + panels -->
  <div v-else class="settings-category" :class="{ 'settings-category--fill': fillsHeight }">
    <!-- Opened from a settings search: say which rows are left and how to get
         the whole page back. -->
    <SettingsSearchFilter v-if="searchActive" :query="searchQuery!" @clear="$emit('clearSearch')" />
    <div v-if="searchEmpty" class="settings-category__search-empty">
      {{ t('settings.search.noResults', { query: searchQuery ?? '' }) }}
    </div>
    <template v-if="!searchEmpty">
    <!-- Brand header for the About page: logo + name + slogan, above the
         version/actions cards. -->
    <SettingsAboutBrand v-if="categoryId === 'about'" />
    <template v-for="card in cards" :key="card.type === 'group' ? 'group-' + (card.title || 'basic') : card.config.panelId">
      <!-- Flat items grouped into a card -->
      <SettingsCard
        v-if="card.type === 'group'"
        :title="card.title"
        :class="{ 'settings-card--fill': fillsHeight }"
      >
        <!-- A card whose body is not a list of rows (token table, account
             list, status card…) declares it on the item that opens the card.
             The settings module does not know which component belongs to which
             plugin: the declaration lives with the fields. -->
        <component
          :is="card.body.component"
          v-if="card.body"
          :description="card.body.description"
          v-on="card.body.on ?? {}"
        />
        <!-- Feature master switches live in the Dock feature manager. These
             rows report the state and link there; the row itself carries no
             control (see FeatureStatusRow). -->
        <template
          v-for="item in card.items"
          :key="item.key"
        >
          <FeatureStatusRow
            v-if="item.statusFeature"
            :enable-key="item.statusFeature"
            :label="getItemLabel(item)"
            :description="item.descriptionKey ? t(item.descriptionKey) : ''"
            @navigate="$emit('navigate', 'dockPlugins')"
          />
          <!-- 场景自己的模型：这一行点开选择器，改的是 helper_model.tasks.<id>。
               配了就用它自己的，没配跟随通用辅助模型。 -->
          <SettingsItem
            v-else-if="item.type === 'helperTask'"
            :setting-key="item.key"
            :label="getItemLabel(item)"
            :description="item.descriptionKey ? t(item.descriptionKey) : ''"
            type="action"
            :model-value="sceneModelLabel(item.key)"
            :disabled="getItemDisabled(item)"
            :summary-model-status="resolveSummaryModelStatus(item)"
            @click="openSceneModelPicker(item.key)"
          />
          <SettingsItem
            v-else
            :setting-key="item.key"
            :label="getItemLabel(item)"
            :description="projectLinkUrl(item.key) || (item.descriptionKey ? t(item.descriptionKey) : '')"
            :copy-value="projectLinkUrl(item.key)"
            :type="plainFieldType(item)"
            :model-value="getItemValue(item)"
            :disabled="getItemDisabled(item)"
            :options="resolveItemOptions(item)"
            :options-filter="resolveOptionsFilter(item)"
            :option-previews="item.key === 'theme' ? themePreviews : undefined"
            :reveal-on-select="item.key === 'theme'"
            :min="item.min"
            :max="getItemMax(item)"
            :max-length="item.maxLength"
            :step="item.step"
            :slider-stops="item.sliderStops"
            :needs-restart="item.needsRestart"
            :summary-model-status="resolveSummaryModelStatus(item)"
            :force-close="activeKey !== null && activeKey !== item.key"
            :no-divider="false"
            :default-value="item.defaultValue"
            :display-format="item.displayFormat"
            :display-transform="item.displayTransform"
            @update:model-value="(v: unknown) => handleUpdate(item, v)"
            @click="handleClick(item)"
            @edit-toggle="(open: boolean) => handleEditToggle(item.key, open)"
            @discard="handleDiscard"
          />
        </template>
      </SettingsCard>
      <!-- Group panel — C2 fix: arrow closure passes panelId -->
      <SettingsGroupPanel
        v-else
        :config="card.config"
        :show-title="shouldShowPanelTitle(card.config)"
        :search-keys="panelSearchKeysFor(card.config.panelId)"
        @restart-needed="(fields) => $emit('restartNeeded', fields)"
      />
    </template>
    <!-- 场景模型选择器（provider → model） -->
    <SummaryModelPicker
      :open="summaryPickerOpen"
      :scene="scenePickerTarget"
      :scene-label="scenePickerLabel"
      @update:open="summaryPickerOpen = $event"
      @picked="onSceneModelPicked"
    />

    <!-- iOS install instructions sheet -->
    <IosInstallDrawer :open="showIosSheet" @close="showIosSheet = false" />
    <!-- Upgrade dialog -->
    <UpgradeDialog ref="upgradeDialogRef" />
    <!-- 服务器配置：应用内的服务器弹窗（改名 / 改地址 / 改密码 / 添加 / 删除），
         不再跳原生登录页。 -->
    <ServerSwitchDialog
      :open="serverConfigOpen"
      @close="serverConfigOpen = false"
      @logout="handleServerLogout"
    />
    </template>

    <!-- TTS engine settings: a drill-down drawer from the TTS row instead of a
         third-level page. Its panel config stays data-driven in settingsFieldMap. -->
    <BottomSheet
      v-if="ttsEnginePanel"
      :open="ttsEngineOpen"
      :title="t('settings.items.ttsEngine')"
      auto
      @close="ttsEngineOpen = false"
    >
      <div v-if="ttsEngineOpen" class="settings-drawer-panel">
        <SettingsGroupPanel
          :config="ttsEnginePanel"
          :show-title="false"
          inline-footer
          @restart-needed="(fields) => $emit('restartNeeded', fields)"
        />
      </div>
    </BottomSheet>
  </div>
</template>

<script setup lang="ts">
import { computed, defineAsyncComponent, ref, watch, onMounted, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import SettingsItem from './SettingsItem.vue'
import SettingsGroupPanel from './SettingsGroupPanel.vue'
import FeatureStatusRow from './FeatureStatusRow.vue'
import SettingsCard from './SettingsCard.vue'
import SettingsAboutBrand from './SettingsAboutBrand.vue'
import BottomSheet from '@/components/common/BottomSheet.vue'
import SummaryModelPicker from './HelperModelPicker.vue'
import ProjectDetailSetting from './ProjectDetailSetting.vue'
import ProjectsSetting from './ProjectsSetting.vue'
import UpgradeDialog from './UpgradeDialog.vue'
import SettingsAgentsIndex from './SettingsAgentsIndex.vue'
import SettingsHarnessesIndex from './SettingsHarnessesIndex.vue'
import CreateAgentWizard from './CreateAgentWizard.vue'
import HarnessDetailPage from './HarnessDetailPage.vue'
import SettingsAgentDetail from './SettingsAgentDetail.vue'
import VoiceprintSetting from './VoiceprintSetting.vue'
import SecuritySetting from './SecuritySetting.vue'
import SettingsAgentSessions from './SettingsAgentSessions.vue'
import DockPluginSetting from './DockPluginSetting.vue'
import AppDetailSetting from './AppDetailSetting.vue'
import AppCenterSetting from './AppCenterSetting.vue'
import IosInstallDrawer from '@/components/common/IosInstallDrawer.vue'
import ServerSwitchDialog from '@/components/common/ServerSwitchDialog.vue'
import SettingsSearchFilter from './SettingsSearchFilter.vue'
import { useSettingsConfig, getEffectiveUIScale, autoFitUIScale } from '@/composables/useSettingsConfig'
import { apiPatch } from '@/utils/api'
import { HELPER_MODEL_SCENES } from '@/utils/helperModelScenes'
import { useAgents } from '@/composables/useAgents'
import { useHostApps } from '@/composables/useHostApps'
import { useTabPanelScope } from '@/composables/tabPanelScope'
import { useToast } from '@/composables/useToast'
import { useDialog } from '@/composables/useDialog'
import { store } from '@/stores/app.ts'
import { appLog, setLogCaptureEnabled } from '@/utils/appLog'
import { getNative } from '@/utils/clawbenchNative'
import { usePwaInstall } from '@/composables/usePwaInstall'
import { usePlatformDetect } from '@/composables/usePlatformDetect'
import { useDesktopDownload } from '@/composables/useDesktopDownload'
import { managedByEmbedder as upgradeManagedByEmbedder } from '@/composables/useUpgrade'
import { downloadByUrl } from '@/utils/download'
import { openExternalUrl } from '@/utils/externalLink'
import { copyText } from '@/utils/clipboard'
import { PROJECT_FEEDBACK_URL, PROJECT_GITHUB_URL, PROJECT_HOMEPAGE_URL } from '@/utils/projectLinks'
import { categoryItems, isPanelOnlyCategory, getCategoryPanels, isDependsOnMet, isSubPageRoute, getSubPagePanel, type ItemSpec, type CategoryEntry, type GroupPanelConfig, type CardBody, type CardBodyEmit } from './settingsFieldMap'
import { isSummaryModelConfigured } from '@/utils/aiSummaryModel'
import { buildAsyncComponentOptions } from '@/composables/useAsyncComponent'
import { DOCK_SETTINGS_PAGES } from '@/composables/dockPluginRuntime'
import { providerNameOf } from '@/utils/providerNames'
import { THEMES } from '@/utils/themeMeta'
import type { OptionPreview, SelectOption } from './SettingsItem.vue'
import { filterAvailableFonts, MONO_FONT_CHOICES, UI_FONT_CHOICES, MONO_FALLBACK_CHOICES, DEFAULT_MONO_STACK, DEFAULT_UI_STACK, buildFontStack, getCustomFontChoices, type FontChoice } from '@/utils/fontConfig'
import { loadCustomFonts } from '@/utils/customFonts'

const props = defineProps<{
  categoryId: string
  /**
   * Search filter (issue #691): the keys of the rows a settings-search hit
   * points at. Undefined renders the whole page; an array narrows it to those
   * rows (group panels render only the matching fields, see SettingsGroupPanel).
   */
  searchKeys?: string[]
  /** The query behind `searchKeys`, shown in the filter banner. */
  searchQuery?: string
  /** The filtered page has no matching row (a live-list page such as 专家). */
  searchEmpty?: boolean
}>()

const emit = defineEmits<{
  navigate: [categoryId: string]
  // Close a detail drawer: pop the current level in SettingsPage.
  dismiss: []
  // Return from a detail page (project:<id> / agents:<id>) to its list. Kept
  // separate from `navigate` because it is a stack POP, not a push.
  back: [categoryId: string]
  // The entity was DELETED: the detail page no longer exists, so return to the
  // list without the unsaved-changes guard (there is nothing to keep editing).
  deleted: [categoryId: string]
  // Swap the current detail entry for a sibling detail of the same kind (agent
  // copy → the new agent). A replace, not a push, so the breadcrumb does not
  // grow (设置 › 源专家 › 副本).
  navigateReplace: [categoryId: string]
  restartNeeded: [changedFields: string[]]
  restartRequested: []
  /** Drop the search filter: the page shows everything again. */
  clearSearch: []
  /**
   * A search landed on this page but no row of it matches (the agent list and
   * the project list are live data, not settings rows). Only pages whose rows
   * live in `categoryItems` can report a real match.
   */
  searchEmpty: []
}>()

/**
 * Custom settings pages a plugin contributes, wrapped once at module load.
 *
 * `defineAsyncComponent` must not run inside the resolver below: it returns a
 * NEW component identity on every call, which remounts the page on every render.
 */
const PLUGIN_PAGES = new Map<string, Component>()
for (const page of DOCK_SETTINGS_PAGES) {
  if (page.kind === 'custom' && page.component) {
    PLUGIN_PAGES.set(
      page.categoryId,
      defineAsyncComponent(buildAsyncComponentOptions({ loader: page.component })),
    )
  }
}

/** One resolved page for the current category, or null for the normal layout. */
interface SpecialSettingsPage {
  component: Component
  props?: Record<string, unknown>
  on?: Record<string, (...args: never[]) => void>
}

const { t } = useI18n()
const toast = useToast()
const dialog = useDialog()
const { localConfig, serverConfig, loadConfig, setLocalConfig, getServerValueWithDefault, setServerValue } = useSettingsConfig()
const { loadAgents } = useAgents()
const { apps: hostApps, broken: brokenHostApps } = useHostApps()
const { active: panelActive } = useTabPanelScope()
const pwaInstall = usePwaInstall()
// Host axis: which shell is running (see usePlatformDetect).
const { isNativeApp, isAndroidApp } = usePlatformDetect()
const desktopDownload = useDesktopDownload()
const activeKey = ref<string | null>(null)
const summaryPickerOpen = ref(false)
const ttsEngineOpen = ref(false)
const ttsEnginePanel = getSubPagePanel('tts:tts_engine') ?? null

/** SettingsItem 认识的行类型。helperTask 行由上面的分支单独渲染，不走这个组件
 *  —— 类型上得把它窄化掉，否则 run-time 右侧会对不上。*/
function plainFieldType(item: ItemSpec): Exclude<ItemSpec['type'], 'helperTask'> {
  return item.type as Exclude<ItemSpec['type'], 'helperTask'>
}

/** 这一行对应的场景 id（item.key 形如 helperTask:<scene>）。*/
function sceneIdOf(key: string): string {
  return key.startsWith('helperTask:') ? key.slice('helperTask:'.length) : ''
}

/** 场景这一行的显示：自己配了显示"提供商 · 模型"，没配显示"跟随通用辅助模型"。*/
function sceneModelLabel(key: string): string {
  const id = sceneIdOf(key)
  const cfg = serverConfig.value.helper_model as
    | { model?: string; provider_id?: number; tasks?: Record<string, { provider_id?: number; model?: string }> }
    | undefined
  const own = id ? cfg?.tasks?.[id] : undefined
  if (!own?.provider_id) return t('settings.items.helperModelFollowGeneral')
  const model = own.model ?? ''
  const provider = providerNameOf(own.provider_id)
  if (!model) return provider ?? ''
  return provider ? `${provider} · ${model}` : model
}

const scenePickerTarget = ref<string | null>(null)

const scenePickerLabel = computed(() => {
  const id = scenePickerTarget.value
  if (!id) return ''
  const meta = HELPER_MODEL_SCENES.find((s) => s.id === id)
  return meta ? t(meta.labelKey) : ''
})

function openSceneModelPicker(key: string) {
  scenePickerTarget.value = sceneIdOf(key)
  summaryPickerOpen.value = true
}

async function onSceneModelPicked(payload: { providerId: number | null; model: string }) {
  const scene = scenePickerTarget.value
  if (!scene) return
  try {
    // providerId 为 null = 清掉这个场景自己的配置，回到跟随通用辅助模型。
    await apiPatch('/api/config', {
      helper_model: {
        tasks: payload.providerId === null
          ? { [scene]: null }
          : { [scene]: { provider_id: payload.providerId, model: payload.model } },
      },
    })
    await loadConfig()
  } catch (err) {
    appLog.w('SettingsCategory', 'save scene model failed', err)
    toast.show(err instanceof Error ? err.message : String(err), { type: 'error', icon: 'error' })
  }
}
const showIosSheet = ref(false)
const serverConfigOpen = ref(false)
const upgradeDialogRef = ref<InstanceType<typeof UpgradeDialog> | null>(null)
const nativeAppVersion = ref('')

onMounted(() => {
  void (async () => {
    try {
      const native = getNative()
      if (native?.getAppVersion) nativeAppVersion.value = (await native.getAppVersion()) ?? '-'
    } catch { /* not in app mode */ }
  })()
  // Resolve the desktop download URL so the "download desktop app" row knows
  // whether it has anything to offer on this platform.
  void desktopDownload.loadLatest()
})

// Load agents when chat, agents or harnesses is shown.
//
// The harness pages need the roster too: the detail drawer lists the agents
// running on a harness and disables Delete while any exist. That list comes
// from the shared agents store, which nothing else on those pages loads.
watch(() => props.categoryId, (id) => {
  if (id === 'chat' || id === 'agents' || id.startsWith('agents:') || id.startsWith('agentSessions:')
    || id === 'harnesses' || id.startsWith('harnesses:')) loadAgents(true)
}, { immediate: true })

// Re-scan the custom font directory every time the Appearance category opens
// (and whenever its configured directory changes), so newly-dropped font files
// become selectable without reloading the page. customFontTick bumps after each
// fresh successful scan to re-render the font option lists (the registry itself
// is not reactive). Failures surface a toast instead of failing silently; stale
// responses (a newer scan won the race) bump nothing.
const customFontTick = ref(0)
async function refreshCustomFonts() {
  const result = await loadCustomFonts()
  if (result.stale) return
  if (result.ok) {
    customFontTick.value++
  } else {
    toast.show(t('settings.items.fontDirScanError'), { type: 'warning', duration: 4000 })
  }
}
watch(() => props.categoryId, (id) => {
  if (id === 'appearance') void refreshCustomFonts()
}, { immediate: true })
// fonts.dir is served nested under config response "fonts"; use a reactive
// deep read so a changed directory triggers a rescan.
watch(() => (serverConfig.value?.fonts as Record<string, unknown> | undefined)?.dir, () => {
  if (props.categoryId === 'appearance') void refreshCustomFonts()
})

function resolveConfigValue(key: string): unknown {
  if (key in localConfig) return localConfig[key]
  return getServerValueWithDefault(key)
}

// ── Shared AI-summary-model status ──

/**
 * Whether the shared AI summary model is configured, read from the live server
 * config so the row's status pill updates as soon as the base URL is saved
 * (patchConfig reloads the config, which flows back through this ref).
 */
const summaryModelConfigured = computed(() => isSummaryModelConfigured(serverConfig.value))

/**
 * Status pill for a row, or undefined when the row does not opt in.
 *
 * A scene row (helperTask:<id>) 算已配置的条件多一条：这个场景自己配了模型。
 * 只看通用辅助模型会让「场景单独配好了、通用那个没配」的行显示"未配置"——
 * 明明能用，却告诉用户没配。 */
function resolveSummaryModelStatus(item: ItemSpec): 'configured' | 'unconfigured' | undefined {
  if (!item.showSummaryModelStatus) return undefined
  if (summaryModelConfigured.value) return 'configured'
  const scene = item.key.startsWith('helperTask:') ? item.key.slice('helperTask:'.length) : ''
  if (scene) {
    const tasks = (serverConfig.value.helper_model as { tasks?: Record<string, { provider_id?: number }> } | undefined)?.tasks
    if ((tasks?.[scene]?.provider_id ?? 0) > 0) return 'configured'
  }
  return 'unconfigured'
}

// ── Sub-page panel (data-driven) ──

interface DetailOverlay {
  listComponent: Component
  listProps?: Record<string, unknown>
  listOn?: Record<string, (...args: never[]) => void>
  /** The list lives inside a SettingsCard on its own category page. */
  listInCard?: boolean
  detailComponent: Component
  detailProps?: Record<string, unknown>
  detailOn?: Record<string, (...args: never[]) => void>
  title: string
  size: 'narrow' | 'wide'
  auto: boolean
  maximized: boolean
  /**
   * Set when the detail component has levels of its own: a back press is
   * handed to it as this event instead of closing the drawer. Only the entries
   * that really have levels may set it — the shell is shared with the project
   * and app detail panes, which have none.
   */
  backEvent?: string
}

/**
 * Detail routes that still open as a drawer above their list page (project:<id>,
 * appcenter:<id>). Agent / Harness detail pages are ordinary drill-down pages
 * (breadcrumb back), so they live in `specialPage` below instead.
 */
const detailComponentRef = ref<{ backStep?: () => Promise<void>; currentStep?: () => number } | null>(null)

/**
 * Back inside a detail drawer. The wizard steps back while it has a step to
 * step back to; at its first step (or for any other detail pane) the press
 * closes the drawer, exactly like the X button.
 */
function onDetailBack() {
  const wizard = detailComponentRef.value
  if (wizard?.currentStep && wizard.currentStep() > 0) {
    void wizard.backStep?.()
    return
  }
  emit('dismiss')
}

const detailOverlay = computed<DetailOverlay | null>((): DetailOverlay | null => {
  const id = props.categoryId
  const navigate = (cid: string) => emit('navigate', cid)
  const listOn = {
    navigate,
    clearSearch: () => emit('clearSearch'),
    searchEmpty: () => emit('searchEmpty'),
  }

  // 创建专家向导（3 步）：从智能体运行框架页的「创建专家」进来，带着选中的
  // 智能体运行框架；也支持从专家页进来（先选智能体运行框架）。
  if (id.startsWith('agents:create')) {
    const preselected = id.startsWith('agents:create:') ? id.slice('agents:create:'.length) : ''
    return {
      listComponent: SettingsAgentsIndex,
      listOn,
      detailComponent: CreateAgentWizard,
      detailProps: { harnessId: preselected },
      detailOn: {
        // 建好了：换成新专家的详情页（replace 而不是 push，面包屑不长一截）。
        created: (aid: string) => emit('navigateReplace', `agents:${aid}`),
        cancel: () => emit('dismiss'),
      },
      title: t('settings.items.createAgentTitle'),
      size: 'narrow',
      auto: true,
      maximized: false,
      backEvent: 'back',
    }
  }

  // 专家 / 智能体运行框架的详情是下钻页（面包屑返回），不再做成抽屉；这里
  // 只剩创建向导和项目 / 应用详情还在抽屉里。
  if (id.startsWith('project:')) {
    return {
      listComponent: ProjectsSetting,
      listOn,
      listInCard: true,
      detailComponent: ProjectDetailSetting,
      detailProps: { projectId: Number(id.slice('project:'.length)) },
      detailOn: { deleted: () => emit('deleted', 'project') },
      title: t('settings.items.projectDetailTitle'),
      size: 'narrow',
      auto: true,
      maximized: false,
    }
  }

  if (id.startsWith('appcenter:')) {
    const appId = id.slice('appcenter:'.length)
    const app = hostApps.value.find(a => a.id === appId) ?? brokenHostApps.value.find(b => b.id === appId)
    return {
      listComponent: AppCenterSetting,
      listOn: { open: (id: string) => emit('navigate', `appcenter:${id}`) },
      detailComponent: AppDetailSetting,
      detailProps: { appId },
      detailOn: {
        deleted: () => emit('deleted', 'appcenter'),
        back: () => emit('dismiss'),
        openAgent: (agentId: string) => emit('navigate', `agents:${agentId}`),
      },
      title: app?.name || t('settings.items.appDetailTitle'),
      size: 'wide',
      auto: true,
      maximized: true,
    }
  }

  return null
})

/**
 * Category-specific pages, resolved from the id.
 *
 * A table (not a template if-chain): adding a page means adding one entry here
 * or — for a plugin — declaring `settingsPage` in its `plugin.ts`.
 */
const specialPage = computed<SpecialSettingsPage | null>(() => {
  const id = props.categoryId
  if (id === 'voiceprint') {
    return { component: VoiceprintSetting } as SpecialSettingsPage
  }
  // 安全（security）：一页下钻行，抽屉里才是原来的面板（证书 / 企业登录 /
  // 凭证 / 修改密码）。它的行由组件渲染而不是通用渲染器，所以搜索过滤与重启
  // 事件要在这里转给页面。
  if (id === 'security') {
    return {
      component: SecuritySetting,
      props: { searchKeys: props.searchKeys, searchQuery: props.searchQuery },
      on: {
        clearSearch: (() => emit('clearSearch')),
        restartNeeded: ((fields: string[]) => emit('restartNeeded', fields)),
      },
    } as SpecialSettingsPage
  }
  if (id === 'harnesses') {
    return {
      component: SettingsHarnessesIndex,
      props: { searchKeys: props.searchKeys, searchQuery: props.searchQuery },
      on: {
        open: ((harnessId: string) => emit('navigate', `harnesses:${harnessId}`)),
        createAgent: ((harnessId: string) => emit('navigate', `agents:create:${harnessId}`)),
        clearSearch: (() => emit('clearSearch')),
        searchEmpty: (() => emit('searchEmpty')),
      },
    } as SpecialSettingsPage
  }
  // 智能体运行框架实例详情（harnesses:<id>）：下钻页，面包屑返回列表。
  if (id.startsWith('harnesses:')) {
    return {
      component: HarnessDetailPage,
      props: { harnessId: id.slice('harnesses:'.length) },
      on: {
        deleted: (() => emit('deleted', 'harnesses')),
        openAgent: ((aid: string) => emit('navigate', `agents:${aid}`)),
      },
    } as SpecialSettingsPage
  }
  if (id === 'agents') {
    return {
      component: SettingsAgentsIndex,
      on: {
        navigate: ((cid: string) => emit('navigate', cid)),
        clearSearch: (() => emit('clearSearch')),
        searchEmpty: (() => emit('searchEmpty')),
      },
    } as SpecialSettingsPage
  }
  // 专家 / 智能体运行框架的详情是下钻页（面包屑返回），不再是抽屉。
  if (id.startsWith('agents:')) {
    return {
      component: SettingsAgentDetail,
      props: { agentId: id.slice('agents:'.length) },
      on: {
        deleted: (() => emit('deleted', 'agents')),
        back: (() => emit('back', 'agents')),
        // v-on object keys are RUNTIME strings (no compiler normalization like
        // @navigate-replace), so they must match the child's declared emit names.
        navigateReplace: ((cid: string) => emit('navigateReplace', cid)),
        openSessions: ((aid: string) => emit('navigate', `agentSessions:${aid}`)),
        navigate: ((cid: string) => emit('navigate', cid)),
      },
    } as SpecialSettingsPage
  }
  // 「使用该专家的会话」（agentSessions:<id>）：专家详情的下一级下钻页。
  if (id.startsWith('agentSessions:')) {
    return {
      component: SettingsAgentSessions,
      props: { agentId: id.slice('agentSessions:'.length) },
    } as SpecialSettingsPage
  }
  // 应用中心（appcenter）。它虽然是插件贡献的页面，但**必须在这里显式列出来**：
  // PLUGIN_PAGES 那条路只能挂组件、挂不了监听器，而列表页要把"点开哪个应用"
  // 这个事件交回给本组件去压导航栈。走插件那条路的结果是点名字毫无反应。
  if (id === 'appcenter') {
    return {
      component: AppCenterSetting,
      on: { open: ((appId: string) => emit('navigate', `appcenter:${appId}`)) },
    } as SpecialSettingsPage
  }
  const custom = PLUGIN_PAGES.get(id)
  return custom ? { component: custom } : null
})

const subPagePanel = computed((): GroupPanelConfig | undefined => {
  if (isSubPageRoute(props.categoryId)) {
    return getSubPagePanel(props.categoryId)
  }
  return undefined
})

// ── Search filter (issue #691) ──

const searchActive = computed(() => props.searchKeys !== undefined)
/** The own keys of the rows on this page: flat items, panel fields, enable switches. */
const ownKeys = computed(() => {
  const keys = new Set<string>()
  for (const entry of categoryItems[props.categoryId] ?? []) {
    if (entry.type === 'item') keys.add(entry.spec.key)
    else for (const k of panelFieldKeys(entry.config)) keys.add(k)
  }
  if (subPagePanel.value) for (const k of panelFieldKeys(subPagePanel.value)) keys.add(k)
  return keys
})

/** Keys of the matching rows that belong to a panel, or undefined when the
 *  page is not filtered. Panels with no match are dropped by `cards`. */
function panelSearchKeysFor(panelId: string): string[] | undefined {
  if (!props.searchKeys) return undefined
  const keys = new Set(props.searchKeys)
  return getCategoryPanels(props.categoryId)
    .concat(subPagePanel.value ? [subPagePanel.value] : [])
    .filter(p => p.panelId === panelId)
    .flatMap(p => panelFieldKeys(p).filter(k => keys.has(k)))
}

/** Every field key a panel can render, regardless of its live conditions. */
function panelFieldKeys(cfg: GroupPanelConfig): string[] {
  const keys: string[] = []
  if (cfg.enableKey) keys.push(cfg.enableKey)
  if (cfg.entrySelector) keys.push(cfg.entrySelector.key)
  for (const f of cfg.commonFields) keys.push(f.key)
  for (const sub of cfg.optionSubFields ?? []) for (const f of sub.fields) keys.push(f.key)
  return keys
}

// ── Render list: mixed items + panels with dependsOn filtering ──

/**
 * True only in the Android WebView shell. Both native hosts report
 * isAppMode() === true, so the desktop shell must be excluded explicitly —
 * `hideInAndroidApp` rows (e.g. auto UI scale) still apply on desktop.
 */

const renderList = computed(() => {
  const raw = categoryItems[props.categoryId] ?? []
  const result: CategoryEntry[] = []

  for (const entry of raw) {
    if (entry.type === 'item') {
      if (getNative()?.getHostPlatform?.() === 'harmonyos') {
        const capabilities = getNative()?.getCapabilities?.()
        if (entry.spec.key === 'floatingStatusWindow' && !capabilities?.floatingStatus) continue
        if (entry.spec.key === 'liveUpdate' && !capabilities?.liveUpdate) continue
        if (entry.spec.key === 'downloadAndroidApp' || entry.spec.key === 'downloadDesktopApp') continue
      }
      // The close-behaviour row describes the frameless shell's own close
      // button. Only the Electron host on Windows/Linux has one — macOS keeps a
      // native frame and its red button already closes the window without
      // quitting — so the capability is what decides, not a platform flag. This
      // also keeps the row off Android, Harmony and the plain browser, where the
      // dialog can never appear.
      if (entry.spec.key === 'closeAction' && getNative()?.hasCustomWindowControls?.() !== true) continue
      // 截图那两行已经搬到「工具」页（ToolsScreenshotSetting.vue），壳能力检查也跟着
      // 一起过去了 —— 留在「客户端」里的这些过滤是给其它行的。
      // The desktop app owns the server it ships, so it refuses to restart it:
      // the row would only ever fail. See useUpgrade's managedByEmbedder.
      // "Check for updates" stays — an integrated install upgrades as a whole package
      // (the desktop shell downloads and installs it).
      if (entry.spec.key === 'restartServer' && upgradeManagedByEmbedder.value) continue
      if (!isDependsOnMet(entry.spec.dependsOn, resolveConfigValue)) continue
      if (entry.spec.appOnly && !isNativeApp.value) continue
      if (entry.spec.androidOnly && !isAndroidApp.value) continue
      if (entry.spec.hideInAndroidApp && isAndroidApp.value) continue
      if (entry.spec.key === 'appVersion' && !isNativeApp.value) continue
      if (entry.spec.key === 'addToHomeScreen' && !pwaInstall.showPwaInstall.value) continue
      if (entry.spec.key === 'downloadAndroidApp' && !pwaInstall.showApkDownload.value) continue
      // Hide when this platform has no published desktop build (or the registry
      // query failed) — otherwise the row is a dead end that downloads nothing.
      if (entry.spec.key === 'downloadDesktopApp' && !(desktopDownload.isDesktop && !!desktopDownload.currentDownloadUrl())) continue
      result.push(entry)
    } else {
      // Panel entries always render
      result.push(entry)
    }
  }

  return result
})

// ── Group flat items into cards by section header ──

const basicGroupTitle = computed(() => t('settings.categories.basic'))

/* 技能 / MCP 两页只有一张卡片，卡片里的列表要吃掉整屏剩下的高度：
   根节点变成撑满高度的弹性列，卡片和卡片体一路 flex 下去，列表自己滚动
   （max-height 在各自组件里放开）。其它分类保持原来的整页滚动。 */
const fillsHeight = computed(() =>
  props.categoryId === 'skills' || props.categoryId === 'mcp',
)

// ── Card bodies (declared by the field tables) ──

/** A resolved `cardBody`: stable component identity plus translated props. */
interface ResolvedCardBody {
  component: Component
  description?: string
  on?: Record<string, (payload: unknown) => void>
}

/**
 * Loader → async component, wrapped once per declaration.
 *
 * `defineAsyncComponent` must not run during render: it would return a new
 * component identity on every pass and remount the card body each time.
 */
const CARD_BODY_COMPONENTS = new WeakMap<CardBody, Component>()

/** Events a card body may emit, forwarded to the settings page. */
const CARD_BODY_HANDLERS: Record<CardBodyEmit, (payload: unknown) => void> = {
  navigate: (payload) => emit('navigate', payload as string),
}

function resolveCardBody(body: CardBody): ResolvedCardBody {
  const cached = CARD_BODY_COMPONENTS.get(body)
  const component = cached ?? defineAsyncComponent(buildAsyncComponentOptions({ loader: body.load }))
  if (!cached) CARD_BODY_COMPONENTS.set(body, component)
  const on: Record<string, (payload: unknown) => void> = {}
  for (const name of body.emits ?? []) on[name] = CARD_BODY_HANDLERS[name]
  return {
    component,
    description: body.descriptionKey ? t(body.descriptionKey) : undefined,
    on: body.emits?.length ? on : undefined,
  }
}

interface CardGroup { type: 'group'; title: string; items: ItemSpec[]; body?: ResolvedCardBody }
interface CardPanel { type: 'panel'; config: GroupPanelConfig }
type RenderCard = CardGroup | CardPanel

const cards = computed<RenderCard[]>(() => {
  const out: RenderCard[] = []
  const otherItems: ItemSpec[] = []
  let cur: CardGroup | null = null
  const flush = () => { if (cur) { out.push(cur); cur = null } }
  // Custom-font scan count — read so a completed scan re-renders the font
  // option lists (the custom registry itself is not reactive).
  void customFontTick.value
  for (const entry of renderList.value) {
    if (entry.type === 'item') {
      // A filtered page keeps only the rows the search hit named. The cards
      // that hold them are created by their section header, so an unmatched
      // row's card disappears with it.
      if (searchActive.value && !props.searchKeys!.includes(entry.spec.key)) continue
      if (entry.spec.sectionHeader) {
        const header = t(entry.spec.sectionHeader)
        if (!cur || cur.title !== header) {
          flush()
          cur = { type: 'group', title: header, items: [] }
        }
        // An item with a `cardBody` is a placeholder: it opens the card and
        // names it, but renders no row — the body component owns that content.
        if (entry.spec.cardBody) cur.body = resolveCardBody(entry.spec.cardBody)
        else cur.items.push(entry.spec)
      } else {
        // Header-less items all merge into a single "其他" group (at the end),
        // so a page can never have more than one "其他" card.
        flush()
        otherItems.push(entry.spec)
      }
    } else {
      flush()
      // A filtered page keeps only the panels that hold a matching row.
      if (searchActive.value && !ownKeys.value.has(entry.config.panelId) && panelSearchKeysFor(entry.config.panelId)!.length === 0) continue
      out.push({ type: 'panel', config: entry.config })
    }
  }
  flush()
  if (otherItems.length > 0) {
    out.push({ type: 'group', title: basicGroupTitle.value, items: otherItems })
  }
  // While filtering, a card with no rows left is dropped: either its rows were
  // all filtered out, or its body is a dedicated component (mail accounts, MCP
  // servers, the TLS panel…) that a search hit cannot point at. Those
  // components stay reachable by opening the page normally.
  if (searchActive.value) return out.filter(card => card.type !== 'group' || card.items.length > 0)
  return out
})

// ── Panel title visibility ──

function shouldShowPanelTitle(_config: GroupPanelConfig): boolean {
  // Single-panel-only category: panel title = category title, no redundant header
  if (isPanelOnlyCategory(props.categoryId)) {
    const panels = getCategoryPanels(props.categoryId)
    return panels.length > 1
  }
  // Mixed category: always show panel title to distinguish from flat items
  return true
}

// ── Flat item helpers ──

function getItemLabel(entry: ItemSpec): string {
  const extended = entry as ItemSpec & { label?: string }
  return extended.label || t(entry.labelKey)
}

function resolveItemOptions(item: ItemSpec): SelectOption[] | undefined {
  const resolvedOptions = item.options
  if (!resolvedOptions) return undefined
  const mapped: SelectOption[] = resolvedOptions.map((opt) => ({
    ...opt,
    label: (opt as { label?: string }).label || resolveOptionLabel(item.key, opt),
  }))
  // Append the runtime-scanned custom fonts (family = display label, no i18n key).
  const custom = customFontOptions(item.key)
  if (custom.length > 0) mapped.push(...custom)
  return mapped
}

/** Keys of the four font-select items that accept custom fonts. */
const FONT_SELECT_KEYS = ['fontMono', 'fontMonoFallback', 'fontUi', 'fontUiFallback'] as const

function isFontSelectKey(key: string): key is (typeof FONT_SELECT_KEYS)[number] {
  return (FONT_SELECT_KEYS as readonly string[]).includes(key)
}

/** Resolved SelectOption[] for the custom-font group, empty when none scanned. */
function customFontOptions(key: string): SelectOption[] {
  if (!isFontSelectKey(key)) return []
  const stack = key === 'fontUi' || key === 'fontUiFallback' ? DEFAULT_UI_STACK : DEFAULT_MONO_STACK
  return getCustomFontChoices().map(c => ({
    label: c.id,
    value: c.id,
    groupKey: 'settings.items.fontsGroup.custom',
    previewFont: buildFontStack(c.id, stack),
  }))
}

/**
 * Options availability filter for font select rows: drop system candidates the
 * current device does not have, so the picker only shows fonts that would
 * actually render (bundled + custom always shown). Applies to the four font
 * keys — primary + fallback for both mono and ui.
 */
function resolveOptionsFilter(item: ItemSpec): ((opts: SelectOption[]) => Promise<SelectOption[]>) | undefined {
  if (item.key === 'fontMono') return (opts) => filterFontOptions(opts, [...MONO_FONT_CHOICES, ...getCustomFontChoices()], String(localConfig.fontMono ?? 'default'))
  if (item.key === 'fontUi') return (opts) => filterFontOptions(opts, [...UI_FONT_CHOICES, ...getCustomFontChoices()], String(localConfig.fontUi ?? 'default'))
  if (item.key === 'fontMonoFallback') return (opts) => filterFontOptions(opts, [...MONO_FALLBACK_CHOICES, ...getCustomFontChoices()], String(localConfig.fontMonoFallback ?? 'default'))
  if (item.key === 'fontUiFallback') return (opts) => filterFontOptions(opts, [...UI_FONT_CHOICES, ...getCustomFontChoices()], String(localConfig.fontUiFallback ?? 'default'))
  return undefined
}

async function filterFontOptions(opts: SelectOption[], candidates: FontChoice[], selectedId: string): Promise<SelectOption[]> {
  const available = await filterAvailableFonts(candidates, selectedId)
  const availableIds = new Set(available.map(c => c.id))
  // Always keep the currently-selected option even if undetectable, so the
  // picker never renders an empty selection.
  return opts.filter(o => o.value === 'default' || o.value === selectedId || availableIds.has(String(o.value)))
}

function resolveOptionLabel(_itemKey: string, opt: { labelKey: string; value: unknown }): string {
  if (opt.labelKey) return t(opt.labelKey)
  return String(opt.value)
}

/** Color previews for the theme picker grid (includes a special 'auto' entry). */
const themePreviews = computed<Record<string, OptionPreview>>(() => {
  const map: Record<string, OptionPreview> = {}
  for (const t of THEMES) {
    map[t.id] = { type: 'color', bg: t.preview.bg, text: t.preview.text, accent: t.preview.accent, themeId: t.id }
  }
  // Auto option: neutral light/dark split handled by CSS, no real colors needed
  map.auto = { type: 'color', bg: '#ffffff', text: '#1a1a2e', accent: '#888888', themeId: 'auto' }
  return map
})

function getItemValue(item: ItemSpec): unknown {
  if (item.type === 'header') return undefined
  if ((item as ItemSpec & { modelValue?: unknown }).modelValue !== undefined && item.source === 'local' && item.type === 'info') {
    return (item as ItemSpec & { modelValue?: unknown }).modelValue
  }
  // Route the slider through the resolver rather than the raw stored value, so
  // an off-grid or out-of-range legacy value (e.g. 0.82) displays the same
  // number the applier uses and the thumb lands on the matching step.
  if (item.key === 'uiScale') return getEffectiveUIScale()
  if (item.key === 'serverVersion') {
    return serverConfig.value?.version ?? '-'
  }
  if (item.key === 'appVersion') {
    return nativeAppVersion.value || '-'
  }
  if (item.source === 'local') {
    return localConfig[item.key]
  }
  return getServerValueWithDefault(item.key)
}

/**
 * Widen the scale slider's track when the stored factor exceeds the slider's
 * own ceiling (auto fit caps at 200%, the slider at 150%). Without this the
 * thumb would pin to the right edge while the label read "200%", showing a
 * position that does not match the value.
 */
function getItemMax(item: ItemSpec): number | undefined {
  if (item.key === 'uiScale' && item.max !== undefined) {
    return Math.max(item.max, getEffectiveUIScale())
  }
  return item.max
}

/**
 * Gray out a flat item when its `disableUnless` condition is unmet.
 *
 * Mirrors SettingsGroupPanel's isFieldDisabled. The value resolver is the same
 * one used for visibility, so a condition on a local key reads the live config
 * rather than the server snapshot.
 */
function getItemDisabled(item: ItemSpec): boolean {
  if (!item.disableUnless) return false
  return !isDependsOnMet(item.disableUnless, resolveConfigValue)
}

async function handleUpdate(item: ItemSpec, value: unknown) {
  if (item.type === 'password') {
    if (!value) return
  }

  if (item.source === 'local') {
    setLocalConfig(item.key, value as string | number | boolean)
    if (item.key === 'logCapture') {
      // setLogCaptureEnabled arms/stands down the HTTP log relay AND starts/
      // stops the periodic flush timer accordingly.
      setLogCaptureEnabled(!!value)
      if (value) {
        try {
          getNative()?.startLogCapture?.()?.catch(() => {})
        } catch { /* not in app mode */ }
      } else {
        try {
          getNative()?.stopLogCapture?.()?.catch(() => {})
        } catch { /* not in app mode */ }
      }
    }
    return
  }
  try {
    const result = await setServerValue(item.key, value as string | number | boolean)
    // The session list is ordered server-side, so a saved order preference has
    // to be re-fetched: nothing else bumps this counter while the settings
    // overlay is open, and the list behind it would keep the old order until
    // the next project switch or WS event.
    if (item.key === 'chat.session_sort_recent') {
      store.state.sessionListVersion++
    }
    if (result.needsRestart && result.changedColdFields.length > 0) {
      emit('restartNeeded', result.changedColdFields)
    }
    // Server-side warnings are the ONLY channel for "the setting was saved but a
    // follow-up step failed". Ignoring them made one case invisible: disabling
    // the forge integration persists the switch and then clears the bindings; if
    // the clear fails the user is told nothing, sees the switch off, and later
    // re-enables it to find their bindings still there — the opposite of what
    // the dialog promised. Surfaced as an error toast because the user does have
    // to act (retry the disable, or unbind manually).
    for (const w of result.warnings ?? []) {
      appLog.w('SettingsCategory', `${item.key} saved with warning: ${w}`)
      toast.show(w, { type: 'warning', duration: 8000 })
    }
  } catch {
    toast.show(t('settings.saveFailed'), { type: 'warning', duration: 3000 })
  }
}

/**
 * Project identity links render their full address as the row's description
 * and expose a copy button. The rows still open the URL when clicked; the copy
 * button is what lets users share or clone without opening the browser.
 */
const PROJECT_LINK_URLS: Record<string, string> = {
  openProjectHomepage: PROJECT_HOMEPAGE_URL,
  openProjectGithub: PROJECT_GITHUB_URL,
}
function projectLinkUrl(key: string): string {
  return PROJECT_LINK_URLS[key] ?? ''
}

function handleClick(item: ItemSpec) {
  if (item.key === 'reconfigureServer') {
    // 应用内的服务器弹窗（ServerSwitchDialog），不再回登录页。弹窗只在原生壳
    // 里有原生桥，这一行本身也是 appOnly，浏览器里不会出现。
    serverConfigOpen.value = true
  }
  if (item.key === 'restartServer') {
    handleRestartServer()
  }
  if (item.key === 'addToHomeScreen') {
    handleAddToHomeScreen()
  }
  if (item.key === 'downloadAndroidApp') {
    downloadByUrl('/api/apk', 'clawbench-android.apk', { viaNativeApp: true })
  }
  if (item.key === 'downloadDesktopApp') {
    desktopDownload.downloadDesktop()
  }
  if (item.key === 'openProjectHomepage') {
    openExternalUrl(PROJECT_HOMEPAGE_URL)
  }
  if (item.key === 'openProjectGithub') {
    openExternalUrl(PROJECT_GITHUB_URL)
  }
  if (item.key === 'openProjectFeedback') {
    openExternalUrl(PROJECT_FEEDBACK_URL)
  }
  if (item.navigateTo) {
    emit('navigate', item.navigateTo)
  }
  if (item.key === 'showWelcome') {
    window.dispatchEvent(new CustomEvent('clawbench-show-welcome'))
  }
  if (item.key === 'checkUpgrade') {
    upgradeDialogRef.value?.show()
  }
  if (item.key === 'registerService') {
    // Copy only. Registering the unit needs sudo (system scope) or the user's
    // own systemctl --user (user scope), and this process is neither — driving
    // either from here would mean storing a sudo password or shelling out on
    // the user's behalf. Handing over the command is the honest version.
    copyText(
      'clawbench service install',
      () => toast.show(t('settings.items.registerServiceCopied'), { icon: 'success', type: 'success', duration: 3000 }),
      () => toast.show(t('settings.saveFailed'), { type: 'warning', duration: 3000 }),
    )
  }
  if (item.key === 'uiScaleAutoFit') {
    // Computes the factor once from the current screen and stores it, so the
    // scale becomes a stable value the slider below can then tweak.
    const factor = autoFitUIScale()
    toast.show(t('settings.items.uiScaleAutoFitDone', { pct: Math.round(factor * 100) }), { icon: 'success', type: 'success', duration: 2500 })
  }
  if (item.key === 'navigateTtsEngine') {
    ttsEngineOpen.value = true
  }
}

/** 弹窗里点了「退出登录」：关掉弹窗，再走原生登录页（浏览器里就跳 /login）。 */
function handleServerLogout() {
  serverConfigOpen.value = false
  if (getNative()?.showServerDialog) {
    getNative()?.showServerDialog?.()
  } else {
    window.location.href = '/login'
  }
}

async function handleAddToHomeScreen() {
  if (pwaInstall.canInstallPwa.value) {
    await pwaInstall.installPwa()
  } else if (pwaInstall.isIOS.value) {
    showIosSheet.value = true
  }
}

async function handleRestartServer() {
  const confirmed = await dialog.confirm(
    t('settings.items.restartServerConfirm'),
    { title: t('settings.items.restartServer'), dangerous: true }
  )
  if (confirmed) {
    emit('restartRequested')
  }
}

function handleEditToggle(key: string, open: boolean) {
  if (open) {
    activeKey.value = key
  } else if (activeKey.value === key) {
    activeKey.value = null
  }
}

function handleDiscard() {
  toast.show(t('settings.passwordDiscarded'), { icon: 'info', type: 'info', duration: 3000 })
}
</script>

<style scoped>
.settings-category {
  padding: var(--space-4);
  /* Shared page surface (see --panel-page-bg). */
  background: var(--panel-page-bg);
}

.settings-category--fill {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
.settings-category--fill > :deep(.settings-card--fill) {
  display: flex;
  flex-direction: column;
  flex: 1 1 auto;
  min-height: 0;
  margin-bottom: 0;
}
.settings-category--fill > :deep(.settings-card--fill .settings-card__body) {
  display: flex;
  flex-direction: column;
  flex: 1 1 auto;
  min-height: 0;
}
.settings-category--fill > :deep(.settings-card--fill .settings-card__header) {
  flex-shrink: 0;
}
.settings-category--fill > :deep(.settings-card--fill .settings-card__body > :not(.settings-card__header)) {
  flex: 1 1 auto;
  min-height: 0;
}

.settings-drawer-panel {
  padding: var(--space-4);
}

.settings-drawer-panel :deep(.group-panel__card) {
  margin-bottom: 0;
}

.settings-category__search-empty {
  padding: var(--space-8) var(--space-7);
  text-align: center;
  font-size: var(--font-size-md);
  color: var(--text-muted);
}
</style>
