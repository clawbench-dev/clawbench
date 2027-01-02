<template>
  <!-- Global MCP server list. One definition shared by every ACP agent; which
       agents may use it is a per-agent policy, configured on the agent page. -->
  <div class="mcp-setting">
    <!-- Which markets are connected, and the door into them. The manual form
         below stays: the market only fills the same fields for you. -->
    <MarketSection
      ref="market"
      kind="mcp"
      :installed-names="installedNames"
      @installed="onMarketInstalled"
    />

    <div class="mcp-toolbar">
      <SearchInput v-model="query" :placeholder="t('settings.items.mcpSearchPlaceholder')" />
    </div>

    <div class="mcp-list settings-scroll-list">
      <div v-if="servers.length === 0 && !builtinReady && appServers.length === 0" class="mcp-empty">
        {{ t('settings.items.mcpEmpty') }}
      </div>
      <div v-else-if="!hasAnyMatch" class="mcp-empty">
        {{ t('settings.items.mcpNoneMatch', { query }) }}
      </div>

      <!-- ClawBench 内置的 MCP 服务：进程内实现，不能删除也不能测试，
           只能挑选哪些工具对模型可见。 -->
      <div v-if="builtinReady && builtinMatches" class="mcp-row mcp-row--builtin">
        <div class="mcp-row-head">
          <span class="mcp-name">ClawBench</span>
          <span class="mcp-badge">{{ t('settings.items.mcpBuiltIn') }}</span>
          <span class="mcp-transport">stdio</span>
          <button
            class="icon-btn"
            :title="t('settings.items.mcpToolsConfigure')"
            :aria-label="t('settings.items.mcpToolsConfigure')"
            data-mcp-tools-configure
            @click="toolsDrawer.open()"
          >
            <ListChecks :size="14" />
          </button>
        </div>
        <div class="mcp-summary">
          {{ t('settings.items.mcpBuiltInSummary', { enabled: enabledCount, total: totalCount }) }}
        </div>
        <div class="mcp-progress" :title="`${enabledCount}/${totalCount}`">
          <div class="mcp-progress-bar" :style="{ width: builtinRatio }" />
        </div>
      </div>

      <!-- 应用自带的 MCP：定义不在 config.yaml 里，改不了也删不掉，
           只能展示"来自哪个应用"。卸载应用后这一行自然消失。 -->
      <div v-for="srv in filteredAppServers" :key="srv.appId + '/' + srv.name" class="mcp-row mcp-row--app">
        <div class="mcp-row-head">
          <span class="mcp-name">{{ srv.name }}</span>
          <span class="mcp-badge">{{ t('settings.items.mcpFromAppBadge') }}</span>
          <!-- 只读徽标：这个服务的工具已有应用提供的聊天渲染。
               渲染属于应用，不在这—页改（开关在应用详情页）。 -->
          <span
            v-if="hasAppRenderer(srv.name)"
            class="mcp-badge mcp-badge--render"
            data-mcp-renderer-badge
            :title="t('settings.items.mcpAppRendererHint')"
          >{{ t('settings.items.mcpAppRendererBadge') }}</span>
          <span class="mcp-transport">{{ srv.transport }}</span>
        </div>
        <div class="mcp-summary">
          {{ t('settings.items.mcpFromAppSummary', { app: srv.appName }) }}
        </div>
      </div>

      <div v-for="srv in filteredServers" :key="srv.name" class="mcp-row">
        <div class="mcp-row-head">
          <span class="mcp-name">{{ srv.name }}</span>
          <span class="mcp-transport">{{ srv.transport }}</span>
          <span v-if="updateOf(srv.name)" class="mcp-update-badge" data-mcp-update>
            <CircleArrowUp :size="12" />
            {{ updateOf(srv.name)
              ? t('settings.items.marketUpdateAvailable', { version: updateOf(srv.name) })
              : t('settings.items.marketUpdateAvailableNoVersion') }}
          </span>
          <!-- 行里的动作按钮一律纯图标（.icon-btn）：名称、传输方式、版本徽章
               已经把这一行说满了，再挂几个带字的按钮在窄屏上必然溢出。含义由
               title / aria-label 承载。整组放进 .mcp-row-actions：挤不下时整组
               一起折到下一行，而不是拆散成一排散按钮。 -->
          <div class="mcp-row-actions">
            <!-- Only the server that a market source installed can be updated;
                 the ledger is what knows where it came from. -->
            <button
              v-if="updateOf(srv.name)"
              class="icon-btn mcp-update-btn"
              :disabled="updatingName !== null"
              :title="updatingName === srv.name ? t('settings.items.marketUpdating') : t('settings.items.marketUpdate')"
              :aria-label="updatingName === srv.name ? t('settings.items.marketUpdating') : t('settings.items.marketUpdate')"
              data-mcp-update-action
              @click="updateServer(srv)"
            >
              <component :is="updatingName === srv.name ? LoaderCircle : CircleArrowUp" :size="14" :class="{ 'mcp-spin': updatingName === srv.name }" />
            </button>
            <button
              class="icon-btn"
              :title="t('settings.items.mcpEdit')"
              :aria-label="t('settings.items.mcpEdit')"
              data-mcp-edit
              @click="openEdit(srv)"
            >
              <Pencil :size="14" />
            </button>
            <!-- Test runs the real MCP handshake (initialize + tools/list), which
                 is the only check that distinguishes a working server from one
                 that merely starts. Saving a definition does not prove it works. -->
            <button
              class="icon-btn mcp-test-btn"
              :disabled="testingName !== null"
              :title="testingName === srv.name ? t('settings.items.mcpTesting') : t('settings.items.mcpTestHint')"
              :aria-label="testingName === srv.name ? t('settings.items.mcpTesting') : t('settings.items.mcpTest')"
              data-mcp-test
              @click="testServer(srv)"
            >
              <component :is="testingName === srv.name ? LoaderCircle : PlugZap" :size="14" :class="{ 'mcp-spin': testingName === srv.name }" />
            </button>
            <button
              class="icon-btn icon-btn--danger"
              :title="t('settings.items.mcpRemove')"
              :aria-label="t('settings.items.mcpRemove')"
              data-mcp-remove
              @click="removeServer(srv)"
            >
              <Trash2 :size="14" />
            </button>
          </div>
        </div>
        <div class="mcp-summary">{{ describe(srv) }}</div>
        <div
          v-if="testResults[srv.name]"
          class="mcp-test-result"
          :class="testResults[srv.name].success ? 'mcp-test-result--ok' : 'mcp-test-result--fail'"
        >
          <component :is="testResults[srv.name].success ? CircleCheck : CircleAlert" :size="13" />
          <span>{{ testResults[srv.name].message }}</span>
        </div>
      </div>
    </div>

    <div v-if="error" class="form-error mcp-error">
      <CircleAlert :size="13" />
      <span>{{ error }}</span>
    </div>

    <!-- 本页自己的两个入口落在设置页的常驻底栏（Teleport）：从 JSON 导入 ·
         手动添加；「从市场添加」与「检查更新」由 MarketSection 放进同一条栏。
         抽屉/单测里没有页脚槽，就地渲染。 -->
    <Teleport :to="panelFooterTarget || 'body'" :disabled="!panelFooterTarget">
      <div class="mcp-footer-actions">
        <button
          type="button"
          class="fbtn fbtn--lg mcp-footer-btn"
          :disabled="saving"
          data-mcp-import
          @click="openImport"
        >
          <FileJson :size="14" />
          {{ t('settings.items.mcpImport') }}
        </button>
        <button
          type="button"
          class="fbtn fbtn--lg fbtn-primary mcp-footer-btn"
          :disabled="saving"
          data-mcp-add
          @click="openAdd"
        >
          <Plus :size="14" />
          {{ t('settings.items.mcpAddManual') }}
        </button>
      </div>
    </Teleport>

    <!-- 添加表单收进抽屉：原先整块表单常驻页面底部，占掉小半屏，而这一页的
         主要用途是看已经配好的服务。抽屉跟设置页签绑定，切走即关。 -->
    <BottomSheet
      :open="addDrawer.effectiveOpen.value"
      auto
      @close="addDrawer.close()"
    >
      <template #header>
        <component :is="editingName ? Pencil : Plus" :size="16" class="bs-header-icon" />
        <span class="bs-header-title">{{ editingName ? t('settings.items.mcpEdit') : t('settings.items.mcpAdd') }}</span>
      </template>

      <div class="mcp-add">
        <div class="mcp-add-grid">
          <input v-model="draft.name" class="form-input form-input--compact mcp-input" :placeholder="t('settings.items.mcpName')" />
          <select v-model="draft.transport" class="form-select form-select--compact mcp-select">
            <option value="stdio">stdio</option>
            <option value="http">http</option>
            <option value="sse">sse</option>
          </select>
        </div>

        <template v-if="draft.transport === 'stdio'">
          <input v-model="draft.command" class="form-input form-input--compact mcp-input" :placeholder="t('settings.items.mcpCommand')" />
          <input v-model="draft.args" class="form-input form-input--compact mcp-input" :placeholder="t('settings.items.mcpArgs')" />
          <textarea
            v-model="draft.env"
            class="form-input form-input--compact form-textarea form-input--mono mcp-textarea"
            rows="2"
            :placeholder="t('settings.items.mcpEnv')"
          />
        </template>
        <template v-else>
          <input v-model="draft.url" class="form-input form-input--compact mcp-input" :placeholder="t('settings.items.mcpUrl')" />
          <textarea
            v-model="draft.headers"
            class="form-input form-input--compact form-textarea form-input--mono mcp-textarea"
            rows="2"
            :placeholder="t('settings.items.mcpHeaders')"
          />
        </template>

        <div v-if="error" class="form-error mcp-error">
          <CircleAlert :size="13" />
          <span>{{ error }}</span>
        </div>
      </div>

      <template #footer>
        <button class="fbtn fbtn--lg" @click="addDrawer.close()">{{ t('common.cancel') }}</button>
        <button class="fbtn fbtn--lg fbtn-primary" :disabled="!canAdd || saving" @click="addServer">
          {{ editingName ? t('settings.items.mcpSave') : t('settings.items.mcpAdd') }}
        </button>
      </template>
    </BottomSheet>

    <McpImportDialog
      :open="importOpen"
      :existing-names="servers.map((s) => s.name)"
      :error-message="importError"
      :busy="saving"
      @close="importOpen = false"
      @import="applyImport"
    />

    <McpToolsDialog
      :open="toolsDrawer.effectiveOpen.value"
      @close="toolsDrawer.close()"
      @saved="onToolsSaved"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { CircleAlert, CircleArrowUp, CircleCheck, FileJson, ListChecks, LoaderCircle, Pencil, Plus, PlugZap, Trash2 } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import '@/assets/form-controls.css'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useSettingsPanelFooter } from '@/composables/useSettingsPanelFooter'
import { useTabDrawer } from '@/composables/useTabDrawer'
import { useConnectivityTest } from '@/composables/useConnectivityTest'
import { useMcpTools } from '@/composables/useMcpTools'
import { useHostApps } from '@/composables/useHostApps'
import { loadRenderers, renderersEpoch, renderersLoaded, serverHasAppRenderer } from '@/utils/renderers'
import BottomSheet from '@/components/common/BottomSheet.vue'
import McpImportDialog from '@/components/settings/McpImportDialog.vue'
import McpToolsDialog from '@/components/settings/McpToolsDialog.vue'
import MarketSection from '@/components/settings/MarketSection.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import { updateMarketItem } from '@/composables/useMarkets'
import { useToast } from '@/composables/useToast'
import type { McpImportServer } from '@/utils/mcpImport'
import { appLog } from '@/utils/appLog'

interface McpServer {
  name: string
  transport: string
  command?: string
  args?: string[]
  env?: Record<string, string>
  url?: string
  headers?: Record<string, string>
}

const { t } = useI18n()
const { getServerValue, setServerValue, loadConfig } = useSettingsConfig()
const { testResults: testResultsList, runTests } = useConnectivityTest()
const { target: panelFooterTarget } = useSettingsPanelFooter()

const saving = ref(false)
const error = ref('')
/** Name of the server currently being probed, or null. */
const testingName = ref<string | null>(null)

/** Per-server result, keyed by name so it survives a re-render of the row. */
const testResults = ref<Record<string, { success: boolean; message: string }>>({})

/** 内置服务名：有单独的「内置」行展示，不应再出现在用户可编辑的服务列表里。 */
const BUILTIN_MCP_NAME = 'clawbench'

const servers = computed<McpServer[]>(() => {
  const raw = getServerValue('mcp.servers')
  const list = Array.isArray(raw) ? (raw as McpServer[]) : []
  // 内置服务有自己的一行（.mcp-row--builtin），同名条目若混进用户列表就过滤掉，
  // 免得同一个服务出现两遍。
  return list.filter((s) => s.name !== BUILTIN_MCP_NAME)
})

const { apps, reload: reloadApps } = useHostApps()

/**
 * 应用带来的 MCP 服务。
 *
 * 它们的定义在应用清单里，不写进 config.yaml——设置页只能从应用列表拿到
 * "有哪些、来自哪个应用"。只读：没有删除/测试按钮，卸载应用就一起消失。
 */
const appServers = computed(() =>
  apps.value.flatMap((a) =>
    (a.mcp ?? []).map((m) => ({ ...m, appId: a.id, appName: a.name })),
  ),
)

/**
 * 搜索框：只按名字过滤，和专家抽屉里的搜索一致。
 *
 * 全局页原先没有搜索，一百来个服务只能靠眼睛找；现在三处列表用同一套
 * "输入即缩小范围"的行为（见 useCapabilityFilter 的同名约定）。
 */
const query = ref('')
const needle = computed(() => query.value.trim().toLowerCase())
const matchesName = (name: string) => !needle.value || name.toLowerCase().includes(needle.value)

const filteredServers = computed(() => servers.value.filter((s) => matchesName(s.name)))
const filteredAppServers = computed(() => appServers.value.filter((s) => matchesName(s.name)))

/**
 * 哪些服务的工具已经有应用提供的渲染（只读徽标）。
 *
 * 渲染清单（`/api/apps/_renderers`）随装/卸应用变化，是运行时数据，所以这里
 * 也需要一个 tick 让读缓存的判断变成可追踪的。只读：渲染属于应用，开关在
 * 应用详情页。
 */
const renderersTick = ref(0)
function refreshRenderers(): void {
  void loadRenderers().then(() => {
    renderersTick.value++
  })
}
onMounted(() => {
  if (!renderersLoaded()) refreshRenderers()
})
watch(renderersEpoch, refreshRenderers)
function hasAppRenderer(server: string): boolean {
  void renderersTick.value
  return serverHasAppRenderer(server)
}

const draft = reactive({
  name: '',
  transport: 'stdio',
  command: '',
  args: '',
  url: '',
  env: '',
  headers: '',
})

/**
 * 添加表单的抽屉。跟设置页签绑定（useTabDrawer），切到别的页签就关掉——
 * 否则抽屉是 teleport 到 body 的，会浮在聊天页上。autoRestore: false 与设置
 * 页里其它抽屉一致：切回来不自动弹。
 */
const addDrawer = useTabDrawer('settings', { autoRestore: false })

/**
 * 正在改的服务名；null 表示抽屉是「添加」表单。
 *
 * 编辑和新增共用同一个抽屉/表单：字段完全一样，差别只是打开时先填上原值、
 * 保存时把原条目就地替换掉。
 */
const editingName = ref<string | null>(null)

/** 抽屉关掉后回到「添加」状态，下次点添加不会带着上次编辑的名字。 */
function resetDraft() {
  editingName.value = null
  draft.name = ''
  draft.transport = 'stdio'
  draft.command = ''
  draft.args = ''
  draft.url = ''
  draft.env = ''
  draft.headers = ''
}

function openAdd() {
  error.value = ''
  resetDraft()
  addDrawer.open()
}

function openEdit(srv: McpServer) {
  error.value = ''
  resetDraft()
  editingName.value = srv.name
  draft.name = srv.name
  draft.transport = srv.transport
  draft.command = srv.command ?? ''
  draft.args = (srv.args ?? []).join(' ')
  draft.url = srv.url ?? ''
  draft.env = kvLines(srv.env)
  draft.headers = kvLines(srv.headers)
  addDrawer.open()
}

/** kvLines 把环境变量 / 请求头还原成表单里的「每行一个 K=V」。 */
function kvLines(map: Record<string, string> | undefined): string {
  if (!map) return ''
  return Object.entries(map).map(([k, v]) => `${k}=${v}`).join('\n')
}

/** parseKV reads "K=V" lines into a map. Blank lines and lines without "=" are
 *  dropped rather than rejected: pasting a multi-line env block often carries a
 *  trailing blank line. */
function parseKV(text: string): Record<string, string> | undefined {
  const out: Record<string, string> = {}
  for (const line of text.split('\n')) {
    const trimmed = line.trim()
    if (!trimmed) continue
    const eq = trimmed.indexOf('=')
    if (eq <= 0) continue
    out[trimmed.slice(0, eq).trim()] = trimmed.slice(eq + 1).trim()
  }
  return Object.keys(out).length > 0 ? out : undefined
}

const canAdd = computed(() => draft.name.trim() !== '')

function describe(srv: McpServer): string {
  if (srv.transport === 'stdio') {
    const args = srv.args?.length ? ' ' + srv.args.join(' ') : ''
    return `${srv.command ?? ''}${args}`
  }
  return srv.url ?? ''
}

async function save(next: McpServer[]) {
  saving.value = true
  error.value = ''
  try {
    // The endpoint replaces the whole array, so every mutation sends all of it.
    await setServerValue('mcp.servers', next)
  } catch (err) {
    // The server validates hard (unknown transport, missing command, a command
    // that is not on PATH, a non-http URL) and returns a specific message. Show
    // it verbatim: it names the offending entry.
    error.value = err instanceof Error ? err.message : String(err)
    appLog.w('MCPSetting', 'save failed', error.value)
  } finally {
    saving.value = false
  }
}

async function addServer() {
  if (!canAdd.value) return
  const srv: McpServer = {
    name: draft.name.trim(),
    transport: draft.transport,
  }
  if (draft.transport === 'stdio') {
    srv.command = draft.command.trim()
    const args = draft.args.trim()
    if (args) srv.args = args.split(/\s+/)
    const env = parseKV(draft.env)
    if (env) srv.env = env
  } else {
    srv.url = draft.url.trim()
    const headers = parseKV(draft.headers)
    if (headers) srv.headers = headers
  }

  // 改名时按打开抽屉时记下的那个名字定位：列表里换掉原条目、位置不动。
  const next = editingName.value === null
    ? [...servers.value, srv]
    : servers.value.map((s) => (s.name === editingName.value ? srv : s))
  await save(next)
  if (!error.value) {
    // 成功了就收起来：用户回到列表，看见新加/改好的那一行。失败则留在抽屉里，
    // 错误就显示在表单下方（服务端会点名是哪一个字段）。
    resetDraft()
    addDrawer.close()
  }
}

async function removeServer(srv: McpServer) {
  await save(servers.value.filter((s) => s.name !== srv.name))
  delete testResults.value[srv.name]
}

// ── Market ──
//
// The market only fills in a definition; what it writes is the same
// mcp.servers list this page edits, which is why a successful install reloads
// the config instead of appending locally (the server resolved name clashes).
// The bar / sheet / update bookkeeping lives in MarketSection; what stays here
// is how a row acts on an available update (toast + inline error).
const market = ref<InstanceType<typeof MarketSection> | null>(null)
const updatingName = ref<string | null>(null)
const toast = useToast()

/** Names the sheet compares against, so an installed server shows as such. */
const installedNames = computed(() => servers.value.map((s) => s.name))

async function onMarketInstalled() {
  await loadConfig()
}

/** The update row for a server name, from the last 检查更新. */
function updateOf(name: string): string {
  return market.value?.findUpdate(name)?.latest_version ?? ''
}

async function updateServer(srv: McpServer) {
  if (updatingName.value !== null) return
  updatingName.value = srv.name
  error.value = ''
  try {
    const result = await updateMarketItem('mcp', srv.name)
    toast.show(t('settings.items.marketUpdatedToast', { name: result.name, version: result.version }), {
      icon: 'success',
      type: 'success',
    })
    // Drop the resolved badge (and the bar's counter): the ledger now holds
    // the new version.
    market.value?.markUpdated(srv.name)
    await loadConfig()
  } catch (err) {
    // Verbatim: "item disappeared from the source" (404) is a different fix
    // from a network failure, and the server's text says which.
    error.value = err instanceof Error ? err.message : String(err)
    appLog.w('MCPSetting', 'market update failed', err)
  } finally {
    updatingName.value = null
  }
}

const importOpen = ref(false)
/** Rejection text from the last import attempt; shown inside the dialog. */
const importError = ref('')

/*
 * ClawBench 内置 MCP 服务：一行是否展示取决于后端是否就绪。拉失败（接口还没上）
 * 时整行不出现，也不打扰用户——这是内置能力，不是用户配置错误。
 *
 * 工具抽屉跟设置页签绑定（useTabDrawer）：BottomSheet 是 teleport 到 body 的，
 * 不绑的话切到聊天页签它还浮在上面。autoRestore: false —— 切走就关掉，切回来
 * 不自动弹出来，与设置页里其它选择器抽屉一致。
 */
const toolsDrawer = useTabDrawer('settings', { autoRestore: false })
const { enabledCount, totalCount, load: loadTools } = useMcpTools()
const builtinReady = ref(false)
const builtinRatio = computed(() => {
  if (totalCount.value <= 0) return '0%'
  return `${Math.round((enabledCount.value / totalCount.value) * 100)}%`
})

/** 内置行也走搜索框：搜「claw」时它留下，搜别的就一起藏起来。 */
const builtinMatches = computed(() => matchesName('ClawBench'))
/** 搜完一个都没剩时给一句「没有匹配」而不是一片空白。 */
const hasAnyMatch = computed(
  () =>
    filteredServers.value.length > 0 ||
    filteredAppServers.value.length > 0 ||
    (builtinReady.value && builtinMatches.value),
)

async function refreshTools() {
  await loadTools()
  builtinReady.value = totalCount.value > 0
}

/** 弹窗保存成功后，内置行重新取一次统计（后端返回的已是最新）。 */
function onToolsSaved() {
  builtinReady.value = true
}

function openImport() {
  importError.value = ''
  importOpen.value = true
}

/**
 * Merges imported servers into the list and saves it in one request.
 *
 * Same-name entries replace the stored definition in place (the dialog only
 * preselects names that do not exist, so this only happens when the user
 * deliberately ticks one). On failure the dialog stays open with the server's
 * message: the most common import failure is a command that is not installed
 * on this machine, and the user needs to see which entry the server named
 * while still holding the pasted text.
 */
async function applyImport(imported: McpImportServer[]) {
  importError.value = ''
  const next = servers.value.slice()
  for (const srv of imported) {
    // Compare trimmed: imported names already are, but a hand-edited
    // config.yaml may carry a padded one, and a duplicate the server then
    // rejects points at an entry the user never touched.
    const idx = next.findIndex((existing) => existing.name.trim() === srv.name)
    if (idx >= 0) next[idx] = srv
    else next.push(srv)
  }
  await save(next)
  if (error.value) {
    importError.value = error.value
    return
  }
  importOpen.value = false
}

/**
 * Probe one server by performing the real MCP handshake.
 *
 * The whole current list is sent (not just the target) because the backend
 * resolves the definition from it — that is what makes "test an unsaved edit"
 * work: the user is deciding whether to save, so the saved definition is the
 * wrong thing to check.
 *
 * A longer timeout than the other categories: a stdio server may need to start
 * a runtime (node/python) before it answers, and a launcher like `npx -y` or
 * `uvx` may download the package on the first run — a cold start on a loaded
 * machine easily exceeds the default 15s. It must stay above the server's own
 * MCP probe budget (45s) so the server's specific error message wins the race
 * instead of a generic client-side timeout.
 */
async function testServer(srv: McpServer) {
  if (testingName.value !== null) return
  testingName.value = srv.name
  delete testResults.value[srv.name]
  try {
    await runTests([{
      category: 'mcp',
      values: { 'mcp.name': srv.name, 'mcp.servers': servers.value },
      timeoutMs: 60_000,
    }])
    const r = testResultsList.value[0]
    testResults.value = {
      ...testResults.value,
      [srv.name]: r ?? { success: false, message: 'No result returned' },
    }
  } catch (err) {
    testResults.value = {
      ...testResults.value,
      [srv.name]: { success: false, message: err instanceof Error ? err.message : String(err) },
    }
    appLog.w('MCPSetting', 'mcp test failed', err)
  } finally {
    testingName.value = null
  }
}

onMounted(() => {
  // Refetch on every entry into this page.
  //
  // The list is served from the shared serverConfig snapshot, which is loaded
  // once at app startup and on settings-tab activation. Neither fires when the
  // user drills into this category while already inside Settings, so a server
  // added in the meantime (another device, the AI editing config.yaml, a CLI)
  // stayed invisible until a full page reload. This component is remounted each
  // time the category is opened, which is exactly the moment the list must be
  // current.
  void loadConfig()
  void refreshTools()
  // 应用列表也重新取一次：装/卸应用后回到这一页，应用带来的服务必须跟着变。
  void reloadApps()
})
</script>

<style scoped>
.mcp-setting {
  /* Match the 16px inset used by the SettingsItem rows. */
  padding: var(--space-6) var(--space-7);
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  /* 撑满设置页剩下的高度（SettingsCategory 的 --fill 模式把卡片一路 flex 下来）。 */
  flex: 1 1 auto;
  min-height: 0;
}
/* 搜索框独占一行，跟着列表一起上下走（不是固定在卡片顶上）。
   这一行也是正文里的动作行：按设置页统一规则换行、16px 行距（见
   settingsButtonLanguage.css.test.ts 的 ACTION_ROWS）。 */
.mcp-toolbar {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-4);
}
/* 三个入口（从市场添加 · 从 JSON 导入 · 手动添加）落在设置页常驻底栏里，
   一行排开、可换行，与其它设置页的底部动作行同一个间距。 */
.mcp-footer-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-4);
}
.mcp-footer-btn {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
}
.mcp-update-badge {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  font-size: var(--font-size-xs);
  padding: 0 var(--space-3);
  border-radius: var(--radius-full);
  color: var(--color-yellow);
  border: 1px solid color-mix(in srgb, var(--color-yellow) 35%, transparent);
}
/* 平铺列表：一条一条排下来，行与行之间只用一条细分隔线（与技能页
   「已发现的技能」同一形态），不再是一张张带边框的卡片。负边距让行和
   分隔线横贯整个卡片宽度，文字仍对齐到 16px 内边距。 */
.mcp-list {
  display: flex;
  flex-direction: column;
  min-height: 0;
  margin: 0 calc(-1 * var(--space-7));
  /* 列表吃掉页面剩下的高度、自己滚动：屏幕多高就多高，不再写死上限。
     共享类 .settings-scroll-list 的 360dp 上限用 max-height: none 盖掉。
     每条行不压缩（flex-shrink: 0），否则内容一多行会被压扁。 */
  flex: 1 1 auto;
  max-height: none;
}
.mcp-list > * {
  flex-shrink: 0;
}
/* 列表以外的那几块（搜索框、错误行）不许被压缩，只有列表吃剩余高度。 */
.mcp-setting > *:not(.mcp-list) {
  flex-shrink: 0;
}
.mcp-hint,
.mcp-empty {
  color: var(--text-muted);
  font-size: var(--font-size-md);
  line-height: var(--line-height-normal);
}
.mcp-empty {
  padding: 0 var(--space-7);
}
.mcp-row {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-5) var(--space-7);
  position: relative;
}
.mcp-row + .mcp-row::before {
  content: '';
  position: absolute;
  top: 0;
  left: calc(16 * var(--dp));
  right: 0;
  height: 1px;
  background: var(--border-color);
}
.mcp-row-head {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  /* 名字 + 传输方式 + 版本徽章 + 几个动作按钮，窄屏（手机、分屏）挤不下：
     折行而不是把按钮挤出卡片。药丸自带 flex-shrink: 0，所以折行是唯一出路。 */
  flex-wrap: wrap;
}
.mcp-name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  /* A market-installed name can be long and has no break opportunity inside it;
     without this it would push the row wider than the card. */
  min-width: 0;
  overflow-wrap: anywhere;
}
.mcp-transport {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  padding: 0 var(--space-2);
}
.mcp-row-head .fbtn,
.mcp-row-head .icon-btn {
  /* The built-in row has a single action button as a direct child; it takes the
   * slack so the button sits flush right. The user rows put their buttons in
   * .mcp-row-actions, which carries the auto margin itself. */
  margin-left: auto;
}
/* All the row's actions as one unit, flush right, wrapping as a group when the
 * row is too narrow for name + transport + badge + buttons. */
.mcp-row-actions {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  margin-left: auto;
  flex-wrap: wrap;
}
.mcp-row-actions .fbtn,
.mcp-row-actions .icon-btn {
  /* Inside the group the auto margin is the group's job, not each button's. */
  margin-left: 0;
}
/* 「内置」小徽章：accent 淡底，小字，不抢服务名。 */
.mcp-badge {
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 15%, transparent);
  border-radius: var(--radius-sm);
  padding: 0 var(--space-2);
}
/* 「工具渲染」徽标：同样的调子，但它是只读提示——别让人以为能点。 */
.mcp-badge--render {
  cursor: default;
  font-size: var(--font-size-2xs, 11px);
}
/* 内置服务的工具启用比例条。 */
.mcp-progress {
  height: calc(4 * var(--dp));
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
  overflow: hidden;
}
.mcp-progress-bar {
  height: 100%;
  background: var(--accent-color);
  transition: width var(--duration-base) ease;
}
.mcp-test-result {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  overflow-wrap: break-word;
}
.mcp-test-result--ok {
  color: var(--color-green);
}
.mcp-test-result--fail {
  color: var(--color-red);
}
.mcp-spin {
  animation: mcp-spin 1s linear infinite;
}
@keyframes mcp-spin {
  to {
    transform: rotate(360deg);
  }
}
@media (prefers-reduced-motion: reduce) {
  .mcp-spin {
    animation-duration: 3s;
  }
}
.mcp-summary {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  word-break: break-all;
}
.mcp-add {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  /* BottomSheet 的 body 没有内边距（见 BottomSheet），抽屉里的表单得自己补。 */
  padding: var(--space-5) var(--space-7) var(--space-6);
}
.mcp-add-grid {
  display: flex;
  gap: var(--space-3);
}
/* Input geometry follows the settings-panel convention (30px control height).
 *
 * Sizing must be stated per container, because `flex` means different things on
 * each axis and the add form uses both:
 *
 *   .mcp-add        COLUMN  → `flex: 1` would set flex-basis: 0% on the VERTICAL
 *                             axis and override `height`. Measured in the
 *                             browser before this fix: computed height 30px but
 *                             a rendered box of 17px, so the text fields were
 *                             visibly shorter than the select next to them.
 *   .mcp-add-grid   ROW     → `flex: 1` is exactly what makes the name field
 *                             share the row with the fixed-width select.
 *
 * So: never put a bare `flex` on the shared class; set it on the row's children.
 */
.mcp-input {
  /* 外观全部来自共享的 .form-input / .form-input--compact（24dp、圆角、焦点环）；
     这里只留布局钩子，供下面两条容器规则选子元素。 */
}
/* Row children share the width: the name field grows, the select is fixed. */
.mcp-add-grid > .mcp-input:not(.mcp-select) {
  flex: 1;
  min-width: calc(120 * var(--dp));
}
/* Column children must keep their height and fill the width on the cross axis. */
.mcp-add > .mcp-input {
  align-self: stretch;
  flex: none;
}
.mcp-select {
  flex: 0 0 calc(100 * var(--dp));
}
/* A textarea has no intrinsic control height: `.form-textarea` keeps height:auto
 * so its rows attribute decides, and it must not be stretched on the vertical
 * axis. Layout hook only. */
.mcp-textarea {
  resize: vertical;
}
.mcp-error {
  gap: var(--space-3);
}
</style>
