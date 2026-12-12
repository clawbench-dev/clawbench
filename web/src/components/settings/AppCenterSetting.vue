<template>
  <div class="appcenter-setting">
    <SettingsCard :title="t('appCenter.installedTitle')">
      <template #actions>
        <!-- .refresh-btn is the shared 24dp header icon button (same chrome as
             the agent settings card); without it this renders as the browser's
             default grey button inside the card header. -->
        <RefreshButton
          class="refresh-btn"
          :loading="loading"
          :disabled="loading"
          :title="t('hostApps.refresh')"
          @click="reload"
        />
      </template>

      <!-- The app market: source bar + entry. Apps have no official market, so
           "no sources" is the normal first state and the bar says how to add one. -->
      <div class="ac-market">
        <MarketSourceBar
          ref="marketBar"
          kind="apps"
          @open="openMarket"
          @manage="openMarketSources"
          @updates="marketUpdates = $event"
        />
        <div class="ac-market__actions">
          <button type="button" class="fbtn fbtn-primary" data-market-open @click="openMarket()">
            <Store :size="14" />
            {{ t('settings.items.marketOpen') }}
          </button>
        </div>
      </div>

      <div v-if="items.length" class="ac-list">
        <div
          v-for="item in items"
          :key="item.id"
          class="ac-row"
          :class="{ 'is-broken': !!item.broken }"
          :data-app-id="item.id"
        >
          <img v-if="item.icon" class="ac-icon" :src="item.icon" alt="" aria-hidden="true" />
          <Boxes v-else class="ac-icon ac-icon--default" :size="24" />

          <div class="ac-main">
            <!-- 名字是一颗按钮：点它进详情页。整行不做点击区——行内还有起停和
                 删除按钮，整行可点会让"点空白处"和"点删除"只差几个像素。 -->
            <div class="ac-line">
              <button
                class="ac-name ac-name--link"
                :data-app-open="item.id"
                @click="emit('open', item.id)"
              >{{ item.name }}</button>
              <span class="ac-meta">{{ metaFor(item) }}</span>
              <span v-if="rowUpdate(item.id)" class="ac-update" data-app-update>
                <CircleArrowUp :size="12" />
                {{ rowUpdate(item.id)
                  ? t('settings.items.marketUpdateAvailable', { version: rowUpdate(item.id) })
                  : t('settings.items.marketUpdateAvailableNoVersion') }}
              </span>
              <span v-if="item.broken" class="ac-bad">{{ t('hostApps.broken') }}</span>
              <span v-else-if="isHidden(item.id)" class="ac-chip">{{ t('appCenter.hiddenTag') }}</span>
            </div>

            <!-- 简介：列表里也该能看出来"这个应用是干什么的"，而不是让人
                 点进去才知道。没有简介的（多数脚手架应用）不显示空行。 -->
            <p v-if="!item.broken && item.description" class="ac-desc">{{ item.description }}</p>

            <!-- 这个应用带的智能体：装之前就能看到会多出哪些专家，以及它们
                 请求了什么工具权限。 -->
            <div v-if="!item.broken && item.agents?.length" class="ac-agents">
              <span class="ac-agents__label">{{ t('settings.items.appAgentsCount', { count: item.agents.length }) }}</span>
              <span v-for="a in item.agents" :key="a.id" class="ac-agents__chip">{{ a.name }}</span>
            </div>
            <p v-if="!item.broken && item.agentTools?.length" class="ac-note">
              {{ t('settings.items.appAgentToolsSection') }}: {{ toolLabels(item.agentTools) }}
            </p>

            <!-- 坏在哪：原样显示，用户不需要自己去翻日志。 -->
            <p v-if="item.broken" class="ac-reason">{{ item.broken }}</p>
            <p v-else-if="isHidden(item.id)" class="ac-note">{{ t('appCenter.install.hiddenNote') }}</p>

            <div class="ac-actions">
              <button
                class="fbtn"
                :data-app-detail="item.id"
                @click="emit('open', item.id)"
              >{{ t('appCenter.detail.open') }}</button>
              <button
                v-if="item.kind === 'hosted' && item.runtime.state !== 'running'"
                class="fbtn"
                :disabled="busy === item.id"
                @click="onStart(item.id)"
              >{{ t('hostApps.start') }}</button>
              <button
                v-if="item.kind === 'hosted' && item.runtime.state === 'running'"
                class="fbtn"
                :disabled="busy === item.id"
                @click="onStop(item.id)"
              >{{ t('hostApps.stop') }}</button>
              <!-- Same-app-id reinstall is how an app upgrades; the confirm
                   shows the same capability list the market would. -->
              <button
                v-if="rowUpdate(item.id)"
                class="fbtn ac-update-btn"
                :disabled="busy === item.id"
                data-app-update-action
                @click="onUpdate(item)"
              >{{ busy === item.id ? t('settings.items.marketUpdating') : t('settings.items.marketUpdate') }}</button>
              <button
                class="fbtn fbtn-danger"
                :disabled="busy === item.id"
                @click="onDelete(item.id, item.name, item.agents?.length ?? 0)"
              >{{ t('hostApps.remove') }}</button>
            </div>
          </div>
        </div>
      </div>

      <EmptyState
        v-else
        :icon="Boxes"
        :title="t('hostApps.manageEmpty')"
        :desc="t('hostApps.manageEmptyHint')"
      />
    </SettingsCard>

    <SettingsCard :title="t('appCenter.install.title')">
      <!-- 上传压缩包：最通用的一条，手机浏览器也能用。 -->
      <div class="ac-block">
        <div class="ac-block__title">{{ t('appCenter.install.uploadTitle') }}</div>
        <p class="ac-note">{{ t('appCenter.install.uploadHint') }}</p>
        <div class="ac-upload">
          <input
            ref="fileInput"
            type="file"
            accept=".zip,application/zip"
            class="ac-file-input"
            data-install-file
            @change="onPickFile"
          />
          <button
            type="button"
            class="fbtn fbtn-primary"
            :disabled="installing"
            data-install-choose
            @click="fileInput?.click()"
          >{{ installing ? t('appCenter.install.uploading') : t('appCenter.install.chooseFile') }}</button>
          <span class="ac-hint">{{ t('appCenter.install.uploadLimit') }}</span>
        </div>
      </div>

      <!-- 手动放目录：最后一条路，不依赖任何上传逻辑。路径必须显示出来——
           只说"放进 apps 文件夹"等于让用户自己去找数据目录在哪。 -->
      <div class="ac-block">
        <div class="ac-block__title">{{ t('appCenter.install.manualTitle') }}</div>
        <p class="ac-note">{{ t('appCenter.install.manualHint') }}</p>
        <div class="ac-pathrow">
          <code class="ac-code" data-apps-dir>{{ appsDir || t('appCenter.install.manualUnknown') }}</code>
          <button
            type="button"
            class="fbtn"
            :disabled="!appsDir"
            data-install-copy
            @click="copyAppsDir"
          >{{ copied ? t('appCenter.install.copied') : t('appCenter.install.copy') }}</button>
        </div>
      </div>
    </SettingsCard>

    <MarketSheet
      :open="marketOpen"
      :initial-source="marketInitialSource"
      :start-view="marketStartView"
      kind="apps"
      :installed-names="installedNames"
      :updates="marketUpdates"
      @close="marketOpen = false"
      @installed="onMarketInstalled"
      @sources-changed="marketBar?.reload()"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { CircleArrowUp, Boxes, Store } from 'lucide-vue-next'
import SettingsCard from './SettingsCard.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import MarketSourceBar from '@/components/market/MarketSourceBar.vue'
import MarketSheet from '@/components/market/MarketSheet.vue'
import { updateMarketItem, type MarketUpdate } from '@/composables/useMarkets'
import '@/assets/modal-footer-btn.css'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast'
import {
  deleteHostApp,
  installHostAppFromArchive,
  loadHostApps,
  startHostApp,
  stopHostApp,
  useHostApps,
  type HostApp,
  type HostAppOpResult,
} from '@/composables/useHostApps'

/**
 * 应用中心的配置页——应用的一切都在这一页。
 *
 * 它管两件事：**装了什么、怎么管**（启动、停止、卸载、坏在哪），和**怎么装**
 * （上传压缩包、手动放目录）。左栏没有应用中心的页签了，所以"装了什么"这类
 * 只看不改的信息也归这儿。
 *
 * 唯一不在这里的是"在不在左栏显示"：那是功能编排里每一行的开关，装进来的应用
 * 在那一页是运行期追加的行，默认开着。两处各给一个开关只会有两个真相。
 *
 * 应用清单本身仍然只在数据目录里——这一页只是它的界面，不是第二个来源。
 */
const { t } = useI18n()
const dialog = useDialog()
const toast = useToast()
const { apps, broken, loading, appsDir, isHidden, reload } = useHostApps()

/**
 * 进详情页。由 SettingsCategory 接过去压一层导航栈——应用中心自己不做路由，
 * 它和智能体列表同一个形状：列表页只负责"往外发一个 id"。
 */
const emit = defineEmits<{ (e: 'open', appId: string): void }>()

// ── Market ──
//
// The market's app source is our own index.json, so "installed" compares the
// market item id with the app id the installed list already uses.
const marketOpen = ref(false)
const marketInitialSource = ref<string>()
const marketStartView = ref<'browse' | 'sources'>('browse')
const marketUpdates = ref<MarketUpdate[]>([])
const marketBar = ref<InstanceType<typeof MarketSourceBar> | null>(null)

const installedNames = computed(() => items.value.map((a) => a.id))

function openMarket(sourceId?: string) {
  marketInitialSource.value = sourceId
  marketStartView.value = 'browse'
  marketOpen.value = true
}

function openMarketSources() {
  marketInitialSource.value = undefined
  marketStartView.value = 'sources'
  marketOpen.value = true
}

async function onMarketInstalled(): Promise<void> {
  // The market install goes through the same stage/commit path as an upload;
  // reloading is what surfaces the new app (or the replaced one) here.
  await reload()
}

function rowUpdate(appId: string): string {
  const u = marketUpdates.value.find((x) => x.kind === 'apps' && x.local_key.toLowerCase() === appId.toLowerCase())
  return u?.latest_version ?? ''
}

async function onUpdate(item: HostApp): Promise<void> {
  const ok = await dialog.confirm(
    t('settings.items.marketAppUpdateConfirm', { name: item.name, version: rowUpdate(item.id) }),
    { title: t('settings.items.marketUpdate'), confirmText: t('settings.items.marketUpdate') },
  )
  if (!ok) return
  busy.value = item.id
  try {
    const result = await updateMarketItem('apps', item.id)
    announceInstall(result.name, true)
    marketUpdates.value = marketUpdates.value.filter((u) => u.local_key.toLowerCase() !== item.id.toLowerCase())
    marketBar.value?.markUpdated(item.id)
    await reload()
  } catch (err) {
    toast.show(t('appCenter.install.failed', { error: err instanceof Error ? err.message : String(err) }), {
      type: 'error',
      duration: 6000,
    })
  } finally {
    busy.value = ''
  }
}

const fileInput = ref<HTMLInputElement | null>(null)
/** 安装进行中：上传和解压都要等一会儿，按钮不能重复点。 */
const installing = ref(false)
const copied = ref(false)

/** 好的在前、坏的在后：正在用的东西排在前面。 */
const items = computed<HostApp[]>(() => [...apps.value, ...broken.value])

/** 正在跑一次起停/卸载的应用 id。 */
const busy = ref('')

function metaFor(app: HostApp): string {
  if (app.broken) return app.id
  const base = app.kind === 'hosted' ? t('hostApps.kindHosted') : t('hostApps.kindFrontend')
  return app.kind === 'frontend' ? base : `${base} · ${stateLabel(app)}`
}

function stateLabel(app: HostApp): string {
  switch (app.runtime.state) {
    case 'running': return t('hostApps.stateRunning')
    case 'starting': return t('hostApps.stateStarting')
    case 'failed': return t('hostApps.stateFailed')
    default: return t('hostApps.stateStopped')
  }
}

/** Map the server's capability names to the same labels the tool-grant editor
 *  uses, so the app center and the agent page describe the same grant. */
function toolLabels(tools: string[]): string {
  return tools.map((c) => {
    switch (c) {
      case 'fs.read': return t('settings.items.toolPolicyRead')
      case 'fs.write': return t('settings.items.toolPolicyWrite')
      case 'exec': return t('settings.items.toolPolicyExec')
      default: return c
    }
  }).join(t('common.listSeparator'))
}

function opFailedToast(error: string | null): string {
  return t('hostApps.opFailed', { error: error || t('hostApps.opFailedGeneric') })
}

async function runOp(fn: () => Promise<HostAppOpResult>, id: string): Promise<void> {
  busy.value = id
  try {
    const result = await fn()
    if (!result.runtime) {
      toast.show(opFailedToast(result.error), { type: 'error', duration: 4000 })
      return
    }
    await reload()
  } finally {
    busy.value = ''
  }
}

function onStart(id: string): Promise<void> {
  return runOp(() => startHostApp(id), id)
}

function onStop(id: string): Promise<void> {
  return runOp(() => stopHostApp(id), id)
}

async function onDelete(id: string, name: string, agentsCount = 0): Promise<void> {
  const message = agentsCount > 0
    ? t('hostApps.removeConfirmWithAgents', { name, count: agentsCount })
    : t('hostApps.removeConfirm', { name })
  const ok = await dialog.confirm(message, {
    title: t('hostApps.remove'),
    confirmText: t('hostApps.remove'),
    dangerous: true,
  })
  if (!ok) return
  busy.value = id
  try {
    const removed = await deleteHostApp(id)
    if (!removed.ok) {
      toast.show(t('hostApps.removeFailed', { error: removed.error || t('hostApps.opFailedGeneric') }), {
        type: 'error',
        duration: 4000,
      })
      return
    }
    await reload()
  } finally {
    busy.value = ''
  }
}

/** 装完的提示。覆盖（等于升级）和首次安装要说得不一样。 */
function announceInstall(name: string, replaced?: boolean): void {
  toast.show(
    replaced
      ? t('appCenter.install.installedReplaced', { name })
      : t('appCenter.install.installed', { name }),
    { icon: 'success', type: 'success' },
  )
}

async function onPickFile(ev: Event): Promise<void> {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  // 先清空：装完再选同一个文件也必须触发 change，否则用户改完包重新选同一个
  // 文件名时界面毫无反应。
  input.value = ''
  if (!file) return
  installing.value = true
  try {
    const result = await installHostAppFromArchive(file)
    if (!result.ok) {
      toast.show(t('appCenter.install.failed', { error: result.error || t('hostApps.opFailedGeneric') }), {
        type: 'error',
        duration: 6000,
      })
      return
    }
    announceInstall(result.name || file.name, result.replaced)
  } finally {
    installing.value = false
  }
}

async function copyAppsDir(): Promise<void> {
  if (!appsDir.value) return
  try {
    await navigator.clipboard.writeText(appsDir.value)
    copied.value = true
    setTimeout(() => { copied.value = false }, 1500)
  } catch {
    // 剪贴板被拒（非 https、权限被关）不是错误：路径就在眼前，可以手抄。
    copied.value = false
  }
}

onMounted(() => {
  // 直接打开设置页（没先点过任何地方）时也要有列表。
  void loadHostApps()
})
</script>

<style scoped>
/* Page surface + the same inset every other settings page gives its cards
   (SettingsCategory / SettingsAgentsIndex / SettingsAgentDetail /
   NotificationsSetting). Without it the cards ran edge to edge while every
   sibling page kept a gap. */
.appcenter-setting {
  display: flex;
  flex-direction: column;
  padding: var(--space-4);
  background: var(--panel-page-bg);
  min-height: 100%;
}

/* The trailing gap after the last card is redundant page padding (same rule as
   SettingsIndex). */
.appcenter-setting > :deep(.settings-card:last-child) {
  margin-bottom: 0;
}

/* ── 已安装的应用 ── */

.ac-list {
  display: flex;
  flex-direction: column;
}

/* 行与任务列表同一个形状：行内分隔线，不是一张张卡片（卡片里再套卡片会把
   层级读成"每个应用都是独立区块"）。 */
.ac-row {
  display: flex;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-7);
  border-top: 0.5px solid var(--border-color);
}

.ac-row:first-child {
  border-top: 0;
}

.ac-row.is-broken {
  background: color-mix(in srgb, #ef4444 4%, transparent);
}

.ac-icon {
  flex: none;
  width: calc(30 * var(--dp));
  height: calc(30 * var(--dp));
  object-fit: contain;
  border-radius: var(--radius-sm);
}

.ac-icon--default {
  color: var(--text-muted);
}

.ac-main {
  flex: 1;
  min-width: 0;
}

.ac-line {
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
  flex-wrap: wrap;
}

.ac-name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

/* 名字当链接用：去掉按钮的默认外观，但保留键盘可达（真按钮，不是 span + click）。
   悬停时下划线是唯一的"这里能点"信号——按设计规范，不给它换颜色，否则一处
   蓝色会和左栏的选中态抢注意力。 */
.ac-name--link {
  padding: 0;
  border: 0;
  background: none;
  font-family: inherit;
  text-align: left;
  cursor: pointer;
}

.ac-name--link:hover {
  text-decoration: underline;
}

.ac-desc {
  margin: var(--space-2) 0 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  line-height: 1.5;
}

.ac-agents {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: calc(5 * var(--dp));
  margin-top: var(--space-2);
}

.ac-agents__label {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.ac-agents__chip {
  font-size: var(--font-size-2xs);
  line-height: 1;
  padding: calc(3 * var(--dp)) calc(6 * var(--dp));
  border-radius: var(--radius-xs);
  background: var(--bg-secondary);
  color: var(--text-secondary);
}

.ac-meta {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.ac-bad {
  font-size: var(--font-size-sm);
  color: #ef4444;
}

.ac-chip {
  padding: 0 var(--space-3);
  border: 1px dashed var(--border-color);
  border-radius: var(--radius-full);
  font-size: var(--font-size-2xs, 11px);
  color: var(--text-muted);
}

.ac-reason {
  margin: var(--space-2) 0 0;
  font-size: var(--font-size-sm);
  color: #ef4444;
  word-break: break-all;
}

.ac-note {
  margin: 0 0 8px;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  line-height: 1.6;
}

.ac-note:last-child {
  margin-bottom: 0;
}

/* 按钮沿用全站 .fbtn（30dp 高、胶囊圆角），不再自己造一套。 */
.ac-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-4);
  margin-top: var(--space-3);
}

/* ── 市场 ── */

.ac-market {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4) var(--space-7);
  border-bottom: 0.5px solid var(--border-color);
}

.ac-market__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-4);
}

.ac-market__actions .fbtn {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
}

.ac-update {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  font-size: var(--font-size-xs);
  padding: 0 var(--space-3);
  border-radius: var(--radius-full);
  color: var(--color-yellow);
  border: 1px solid color-mix(in srgb, var(--color-yellow) 35%, transparent);
}

.ac-update-btn {
  color: var(--color-yellow);
}

/* ── 安装 ── */

.ac-block {
  padding: var(--space-4) var(--space-7);
  border-top: 0.5px solid var(--border-color);
}

.ac-block:first-child {
  border-top: 0;
}

.ac-block__title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  margin-bottom: var(--space-2);
}

.ac-upload,
.ac-pathrow {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
  margin-top: var(--space-2);
}

/* 原生 file 控件在一半的浏览器里长得像下半辈子的按钮，藏起来，由旁边的
   「选择文件」按钮代它出头；change 事件照常。 */
.ac-file-input {
  display: none;
}

.ac-hint {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.ac-code {
  flex: 1 1 auto;
  min-width: 0;
  display: block;
  padding: var(--space-2) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  overflow-x: auto;
  white-space: nowrap;
}
</style>
