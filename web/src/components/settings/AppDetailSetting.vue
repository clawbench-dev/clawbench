<template>
  <!-- 应用已经没了（删掉、或者目录被手动移走）。和专家详情页同一条规矩：
       深层链接和导航栈里可能残留一个已不存在的 id，不能渲染成一张空白页。 -->
  <div v-if="missing" class="acd acd--missing">
    <Boxes :size="32" class="acd__missing-icon" />
    <span class="acd__missing-title">{{ t('appCenter.detail.notFound') }}</span>
    <span class="acd__missing-hint">{{ t('appCenter.detail.notFoundHint') }}</span>
    <button class="fbtn fbtn-primary" @click="emit('back')">
      <ArrowLeft :size="14" />
      <span>{{ t('appCenter.detail.back') }}</span>
    </button>
  </div>

  <div v-else class="acd">
    <!-- ── 概览 ── -->
    <SettingsCard :title="t('appCenter.detail.overviewTitle')">
      <template #actions>
        <RefreshButton
          class="refresh-btn"
          :loading="loading"
          :disabled="loading"
          :title="t('hostApps.refresh')"
          @click="refreshAll"
        />
      </template>

      <div class="acd-head">
        <img v-if="detail?.icon" class="acd-head__icon" :src="detail.icon" alt="" aria-hidden="true" />
        <Boxes v-else class="acd-head__icon acd-head__icon--default" :size="36" />
        <div class="acd-head__text">
          <div class="acd-head__name">
            {{ detail?.name || appId }}
            <!-- 版本紧跟名字：问「我装的是哪一版」时第一眼就要看到。 -->
            <span v-if="detail?.version" class="acd-version">v{{ detail.version }}</span>
          </div>
          <p v-if="detail?.description" class="acd-head__desc">{{ detail.description }}</p>
          <p v-if="detail?.author" class="acd-head__author">{{ t('appCenter.detail.author', { author: detail.author }) }}</p>
          <div class="acd-head__tags">
            <span class="acd-tag">{{ kindLabel }}</span>
            <span v-if="detail?.kind === 'hosted'" class="acd-tag">{{ stateLabel }}</span>
            <span v-if="detail?.hidden" class="acd-tag">{{ t('appCenter.hiddenTag') }}</span>
          </div>
        </div>
      </div>

      <!-- 坏在哪：原样显示，和列表页同一条规矩——用户不需要自己去翻日志。 -->
      <p v-if="detail?.broken" class="acd-reason">{{ detail.broken }}</p>

      <div class="acd-actions">
        <button
          v-if="detail?.kind === 'hosted' && detail.runtime.state !== 'running'"
          class="fbtn"
          :disabled="busy"
          @click="onStart"
        >{{ t('hostApps.start') }}</button>
        <button
          v-if="detail?.kind === 'hosted' && detail.runtime.state === 'running'"
          class="fbtn"
          :disabled="busy"
          @click="onStop"
        >{{ t('hostApps.stop') }}</button>
        <button class="fbtn fbtn-danger" :disabled="busy" @click="onDelete">
          {{ t('hostApps.remove') }}
        </button>
      </div>
    </SettingsCard>

    <!-- ── 运行状态（只有带后台的应用有） ── -->
    <SettingsCard v-if="detail?.kind === 'hosted'" :title="t('appCenter.detail.runtimeTitle')">
      <dl class="acd-kv">
        <dt>{{ t('appCenter.detail.port') }}</dt>
        <dd>{{ detail.runtime.port || '—' }}</dd>

        <dt>{{ t('appCenter.detail.pid') }}</dt>
        <dd>{{ detail.runtime.pid || '—' }}</dd>

        <dt>{{ t('appCenter.detail.uptime') }}</dt>
        <dd>{{ uptimeText }}</dd>

        <dt>{{ t('appCenter.detail.healthCheck') }}</dt>
        <dd>
          <template v-if="detail.healthPath">{{ detail.healthPath }}</template>
          <span v-else class="acd-dim">{{ t('appCenter.detail.healthCheckNone') }}</span>
        </dd>

        <!-- 进程守护：这一行直接回答"它挂了会不会自己起来"。 -->
        <dt>{{ t('appCenter.detail.restartOnFailure') }}</dt>
        <dd class="acd-switch-cell">
          <label class="settings-item__switch">
            <input
              type="checkbox"
              class="settings-item__switch-input"
              :checked="detail.restartOnFailure"
              :disabled="busy"
              @change="toggleRestart(($event.target as HTMLInputElement).checked)"
            />
            <span class="settings-item__switch-track"></span>
          </label>
          <span class="acd-dim">{{ detail.restartOnFailure ? t('appCenter.detail.on') : t('appCenter.detail.off') }}</span>
        </dd>
      </dl>

      <p v-if="detail.runtime.lastError" class="acd-reason">{{ detail.runtime.lastError }}</p>
    </SettingsCard>

    <!-- ── 自带的专家 ── -->
    <SettingsCard v-if="detail?.agents?.length" :title="t('appCenter.detail.agents')">
      <template #actions>
        <span class="acd-count">{{ detail.agents.length }}</span>
      </template>
      <div class="acd-block acd-block--plain">
        <p class="acd-note">{{ t('appCenter.detail.agentsHint') }}</p>
        <button
          v-for="a in detail.agents"
          :key="a.id"
          type="button"
          class="acd-agent acd-agent--link"
          :title="t('appCenter.detail.openAgent')"
          @click="emit('openAgent', a.agentId)"
        >
          <img v-if="a.avatar" class="acd-agent__avatar" :src="a.avatar" alt="" />
          <Boxes v-else class="acd-agent__avatar acd-agent__avatar--default" :size="20" />
          <div class="acd-agent__body">
            <div class="acd-agent__name">{{ a.name }}</div>
            <p v-if="a.description" class="acd-agent__desc">{{ a.description }}</p>
          </div>
          <ChevronRight :size="14" class="acd-agent__chevron" />
        </button>
        <div v-if="detail.agentTools?.length" class="acd-agent__tools">
          <span class="acd-note">{{ t('appCenter.detail.agentTools') }}</span>
          <span v-for="tool in detail.agentTools" :key="tool" class="acd-chip">{{ tool }}</span>
        </div>
      </div>
    </SettingsCard>

    <!-- ── 自带的工作流 ── -->
    <SettingsCard v-if="detail?.workflows?.length" :title="t('appCenter.detail.workflows')">
      <template #actions>
        <span class="acd-count">{{ detail.workflows.length }}</span>
      </template>
      <div class="acd-block acd-block--plain">
        <p class="acd-note">{{ t('appCenter.detail.workflowsHint') }}</p>
        <button
          v-for="w in detail.workflows"
          :key="w.id"
          type="button"
          class="acd-agent acd-agent--link"
          :title="t('appCenter.detail.openWorkflow')"
          @click="openWorkflow(w.workflowId)"
        >
          <Network :size="20" class="acd-agent__avatar acd-agent__avatar--default" />
          <div class="acd-agent__body">
            <div class="acd-agent__name">{{ w.name }}</div>
            <p v-if="w.description" class="acd-agent__desc">{{ w.description }}</p>
          </div>
          <ChevronRight :size="14" class="acd-agent__chevron" />
        </button>
      </div>
    </SettingsCard>

    <!-- ── 自带的 MCP 服务 ── -->
    <SettingsCard v-if="detail?.mcp?.length" :title="t('appCenter.detail.mcp')">
      <div class="acd-block acd-block--plain">
        <p class="acd-note">{{ t('appCenter.detail.mcpHint') }}</p>
        <dl class="acd-kv">
          <template v-for="s in detail.mcp" :key="s.name">
            <dt><code>{{ s.name }}</code></dt>
            <dd>{{ s.transport }}</dd>
          </template>
        </dl>
      </div>
    </SettingsCard>

    <!-- ── 自带的技能 ── -->
    <SettingsCard v-if="detail?.skills?.length" :title="t('appCenter.detail.skills')">
      <template #actions>
        <span class="acd-count">{{ detail.skills.length }}</span>
      </template>
      <div class="acd-block acd-block--plain">
        <p class="acd-note">{{ t('appCenter.detail.skillsHint') }}</p>
        <div v-for="sk in detail.skills" :key="sk.name" class="acd-skill">
          <div class="acd-skill__head">
            <code class="acd-skill__name">{{ sk.name }}</code>
            <!-- 名字和目录名不一致：平台仍会注入，但不能当斜杠命令用。 -->
            <span v-if="sk.nameMismatch" class="acd-skill__warn">{{ t('appCenter.detail.skillNameMismatch') }}</span>
          </div>
          <p v-if="sk.description" class="acd-skill__desc">{{ sk.description }}</p>
        </div>
      </div>
    </SettingsCard>

    <!-- ── 聊天卡片 ── -->
    <SettingsCard v-if="detail?.cards?.length" :title="t('appCenter.detail.cards')">
      <template #actions>
        <span class="acd-count">{{ detail.cards.length }}</span>
      </template>
      <div class="acd-block acd-block--plain">
        <p class="acd-note">{{ t('appCenter.detail.cardsHint') }}</p>
        <div v-for="c in detail.cards" :key="c.tag" class="acd-carditem">
          <div class="acd-carditem__head">
            <code class="acd-carditem__tag">{{ c.tag }}</code>
            <span v-if="c.title" class="acd-carditem__title">{{ c.title }}</span>
            <span class="acd-carditem__presentation">{{ presentationLabel(c.presentation) }}</span>
            <span v-if="c.entry" class="acd-carditem__entry">{{ c.entry }}</span>
            <span class="acd-carditem__demo">{{ t('appCenter.detail.cardDemoBadge') }}</span>
          </div>
          <!-- 模型要写的那个卡片块。示例由服务端 cardkit 生成（清单里没有这个
               字段），照抄它就不会写出无效格式——这里手工写一份必然会漂。 -->
          <pre v-if="c.example" class="acd-carditem__example">{{ c.example }}</pre>
          <CardDemoPreview
            :app="detail.id"
            :card="c"
            :kind="detail.kind"
            :capabilities="detail.capabilities"
          />
        </div>
      </div>
    </SettingsCard>

    <!-- ── 工具渲染 ──
         这些是应用给自己 MCP 工具声明的正文渲染（清单 toolRenderers[]）。
         每条一个开关：关掉 = 聊天里那条工具退回平台默认渲染。开关是这台设备
         上的界面偏好（localConfig.disabledRenderers），不写回清单也不写进
         config.yaml——所以卸载应用后这些行自然消失，关掉的那条仍在列表里
         （能再打开）。 -->
    <SettingsCard v-if="detail?.toolRenderers?.length" :title="t('appCenter.detail.toolRenderers')">
      <template #actions>
        <span class="acd-count">{{ detail.toolRenderers.length }}</span>
      </template>
      <div class="acd-block acd-block--plain">
        <p class="acd-note">{{ t('appCenter.detail.toolRenderersHint') }}</p>
        <div v-for="tr in detail.toolRenderers" :key="rendererRowKey(tr)" class="acd-carditem">
          <div class="acd-carditem__head">
            <code class="acd-carditem__tag">{{ tr.server }} / {{ rendererToolsLabel(tr) }}</code>
            <span class="acd-carditem__presentation">{{ presentationLabel(tr.presentation) }}</span>
            <span v-if="tr.entry" class="acd-carditem__entry">{{ tr.entry }}</span>
            <label class="settings-item__switch acd-switch-cell acd-renderer__switch">
              <input
                type="checkbox"
                class="settings-item__switch-input"
                :checked="rendererEnabled(tr)"
                :title="t('appCenter.detail.rendererSwitch')"
                :aria-label="t('appCenter.detail.rendererSwitch')"
                :data-renderer-switch="rendererRowKey(tr)"
                @change="toggleRenderer(tr, ($event.target as HTMLInputElement).checked)"
              />
              <span class="settings-item__switch-track"></span>
            </label>
          </div>
        </div>
      </div>
    </SettingsCard>

    <!-- ── 配置：清单原文 ── -->
    <SettingsCard :title="t('appCenter.detail.configTitle')">
      <div class="acd-block">
        <div class="acd-block__label">{{ t('appCenter.detail.dir') }}</div>
        <div class="acd-pathrow">
          <code class="acd-code">{{ detail?.dir || '—' }}</code>
          <button type="button" class="fbtn" @click="copy(detail?.dir, 'dir')">
            {{ copied === 'dir' ? t('appCenter.install.copied') : t('appCenter.install.copy') }}
          </button>
        </div>
      </div>

      <div v-if="detail?.kind === 'hosted'" class="acd-block">
        <div class="acd-block__label">{{ t('appCenter.detail.command') }}</div>
        <code class="acd-code">{{ commandText }}</code>
      </div>

      <div v-if="detail?.workingDir" class="acd-block">
        <div class="acd-block__label">{{ t('appCenter.detail.workingDir') }}</div>
        <code class="acd-code">{{ detail.workingDir }}</code>
      </div>

      <div v-if="envRows.length" class="acd-block">
        <div class="acd-block__label">{{ t('appCenter.detail.env') }}</div>
        <dl class="acd-kv">
          <template v-for="row in envRows" :key="row.key">
            <dt><code>{{ row.key }}</code></dt>
            <dd><code>{{ row.value }}</code></dd>
          </template>
        </dl>
      </div>

      <div v-if="detail?.capabilities?.length" class="acd-block">
        <div class="acd-block__label">{{ t('appCenter.detail.capabilities') }}</div>
        <p class="acd-note">{{ t('appCenter.detail.capabilitiesHint') }}</p>
        <div class="acd-chips">
          <span v-for="cap in detail.capabilities" :key="cap" class="acd-chip">{{ cap }}</span>
        </div>
      </div>

    </SettingsCard>

    <!-- ── 日志 ── -->
    <SettingsCard v-if="detail?.kind === 'hosted'" :title="t('appCenter.detail.logTitle')">
      <template #actions>
        <RefreshButton
          class="refresh-btn"
          :loading="logLoading"
          :disabled="logLoading"
          :title="t('hostApps.refresh')"
          @click="reloadLog"
        />
      </template>

      <div class="acd-block">
        <div class="acd-pathrow">
          <code class="acd-code">{{ detail.logPath || '—' }}</code>
          <button type="button" class="fbtn" @click="copy(detail.logPath, 'log')">
            {{ copied === 'log' ? t('appCenter.install.copied') : t('appCenter.install.copy') }}
          </button>
        </div>
      </div>

      <div class="acd-block">
        <pre v-if="logLines.length" class="acd-log" data-app-log>{{ logText }}</pre>
        <p v-else class="acd-note">
          {{ logError || t('appCenter.detail.logEmpty') }}
        </p>
        <p v-if="logLines.length" class="acd-hint">{{ t('appCenter.detail.logTailHint', { n: logLines.length }) }}</p>
      </div>
    </SettingsCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowLeft, Boxes, ChevronRight, Network } from 'lucide-vue-next'
import SettingsCard from './SettingsCard.vue'
import CardDemoPreview from './CardDemoPreview.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast'
import { showDockTab } from '@/composables/useWideScreenLayout'
import { requestOpenWorkflow } from '@/components/workflow/newRequest'
import {
  deleteHostApp,
  loadHostAppDetail,
  setHostAppRestartOnFailure,
  loadHostAppLog,
  startHostApp,
  stopHostApp,
  useHostApps,
  type HostAppDetail,
  type HostAppToolRenderer,
} from '@/composables/useHostApps'
import { isRendererDisabled, setRendererDisabled, toolBinding } from '@/utils/renderers'
import '@/assets/modal-footer-btn.css'

/**
 * 应用详情页——应用中心里点一行进来的那一页。
 *
 * 为什么值得单独一页：列表每行只能回答"叫什么、带不带后台、在不在跑"。而用户
 * 真需要应用中心的时候，问的是另外几个问题——「它为什么起不来」「它到底能调
 * 平台哪些能力」「端口是几号、我要不要自己去 curl 一下」「崩了会不会自己起来」。
 * 这些答案一半在清单里、一半在运行态里，只有摊开成一页才看得清。
 *
 * 除了「崩溃自动重启」这个开关（写回 manifest.json，清单仍是唯一来源），其余**只读**：
 * 改配置仍然要改 manifest.json（见 apphost 包注释）。在界面上改清单等于让目录和
 * 数据库两份真相打架，所以只把这一项运行期最常用的开关放出来。
 */
const props = defineProps<{ appId: string }>()
const emit = defineEmits<{
  (e: 'back'): void
  (e: 'deleted'): void
  (e: 'openAgent', agentId: string): void
}>()

const { t } = useI18n()
const dialog = useDialog()
const toast = useToast()
const { reload: reloadList, apps, broken, loaded } = useHostApps()

const detail = ref<HostAppDetail | null>(null)
const loading = ref(false)
const busy = ref(false)
/** 详情确实查不到（404）。和"请求失败"分开：前者该显示"没了"，后者该重试。 */
const missing = ref(false)
const logLines = ref<string[]>([])
const logLoading = ref(false)
const logError = ref<string | null>(null)
const copied = ref('')

/** 列表已经拉过、而这个 id 在好坏两边都不在——说明它真的没了。 */
const missingFromList = computed(() => {
  if (!loaded.value) return false
  return !apps.value.some(a => a.id === props.appId) && !broken.value.some(b => b.id === props.appId)
})

async function loadDetail(): Promise<void> {
  loading.value = true
  try {
    detail.value = await loadHostAppDetail(props.appId)
    missing.value = false
  } catch {
    // 404 和网络错误的区别只在"还值不值得重试"，对用户来说都是"打不开"。
    // 用列表的结论做判据：列表里也没有它 → 已删除；列表里有它 → 请求失败。
    detail.value = null
    missing.value = missingFromList.value
  } finally {
    loading.value = false
  }
}

async function reloadLog(): Promise<void> {
  // 不看 detail 是否已经就位：refreshAll 是并发拉详情和日志的，先等详情会让
  // 日志白白晚一轮；而"这个应用到底有没有日志"由服务端说了算（纯前端应用
  // 返回空数组），前端多拉一次不会有副作用。
  logLoading.value = true
  try {
    const res = await loadHostAppLog(props.appId)
    logLines.value = res.lines
    logError.value = res.error
  } finally {
    logLoading.value = false
  }
}

async function refreshAll(): Promise<void> {
  await Promise.all([loadDetail(), reloadLog(), reloadList()])
}

const kindLabel = computed(() => {
  const k = detail.value?.kind
  if (k === 'hosted') return t('hostApps.kindHosted')
  if (k === 'frontend') return t('hostApps.kindFrontend')
  return ''
})

const stateLabel = computed(() => {
  switch (detail.value?.runtime.state) {
    case 'running': return t('hostApps.stateRunning')
    case 'starting': return t('hostApps.stateStarting')
    case 'failed': return t('hostApps.stateFailed')
    default: return t('hostApps.stateStopped')
  }
})

/** 启动命令拼成一行：用户要核对的就是"我写的那行对不对"。 */
const commandText = computed(() => {
  const cmd = detail.value?.command
  return cmd?.length ? cmd.join(' ') : '—'
})

// ── 工具渲染：呈现方式与开关 ──

/** 呈现方式的说法：卡片缺省 inline，工具缺省 expand（设计「呈现方式」）。 */
function presentationLabel(value?: string): string {
  return value === 'expand'
    ? t('appCenter.detail.presentationExpand')
    : t('appCenter.detail.presentationInline')
}

/** 一条声明覆盖的工具：留空或 `["*"]` 就是该服务下所有工具。 */
function rendererToolsLabel(tr: HostAppToolRenderer): string {
  const tools = (tr.tools || []).filter((x) => x && x.trim())
  if (tools.length === 0 || tools.includes('*')) return '*'
  return tools.join(', ')
}

/** 这一行在界面与解析侧共用的 key（也用作绑定的来源）。 */
function rendererRowKey(tr: HostAppToolRenderer): string {
  return `${tr.server}/${rendererToolsLabel(tr)}`
}

/**
 * 这一条声明对应的绑定。
 *
 * 解析侧按 `tool:<server>/<tool>` 与 `tool:<server>/*` 索引，所以一条声明的
 * 开关要落到它覆盖的每一个绑定上——通配声明就是 `tool:<server>/*` 一个，
 * 点名两条就是那两个。
 */
function rendererBindings(tr: HostAppToolRenderer): string[] {
  const tools = (tr.tools || []).filter((x) => x && x.trim())
  const list = tools.length === 0 ? ['*'] : tools
  return list.map((tool) => toolBinding(tr.server, tool))
}

/** 开关读的是本地偏好：关掉的那条在列表里仍在，只是不参与解析。 */
function rendererEnabled(tr: HostAppToolRenderer): boolean {
  return rendererBindings(tr).every((b) => !isRendererDisabled(b))
}

function toggleRenderer(tr: HostAppToolRenderer, on: boolean): void {
  // 一关一开都落实到本地配置（localStorage），同时推进 renderersEpoch，
  // 聊天那边不用刷新页面就重新判定。
  for (const binding of rendererBindings(tr)) setRendererDisabled(binding, !on)
}

const envRows = computed(() => {
  const env = detail.value?.env
  if (!env) return []
  return Object.keys(env).sort().map(key => ({ key, value: env[key] }))
})

const logText = computed(() => logLines.value.join('\n'))

/**
 * 已经跑了多久。
 *
 * 只在 running 且有 startedAt 时算：一个停了的应用显示"已运行 3 小时"是撒谎。
 * 用 detail 里的 startedAt 而不是本地计时器——进程重启后本地那份就错了。
 */
const uptimeText = computed(() => {
  const d = detail.value
  if (!d || d.runtime.state !== 'running' || !d.runtime.startedAt) return '—'
  const secs = Math.max(0, Math.floor(Date.now() / 1000 - d.runtime.startedAt))
  if (secs < 60) return t('appCenter.detail.uptimeSeconds', { n: secs })
  if (secs < 3600) return t('appCenter.detail.uptimeMinutes', { n: Math.floor(secs / 60) })
  if (secs < 86400) return t('appCenter.detail.uptimeHours', { n: Math.floor(secs / 3600) })
  return t('appCenter.detail.uptimeDays', { n: Math.floor(secs / 86400) })
})

async function copy(text: string | undefined, which: string): Promise<void> {
  if (!text) return
  try {
    await navigator.clipboard.writeText(text)
    copied.value = which
    setTimeout(() => { if (copied.value === which) copied.value = '' }, 1500)
  } catch {
    copied.value = ''
  }
}

async function toggleRestart(on: boolean): Promise<void> {
  if (!detail.value || busy.value) return
  busy.value = true
  try {
    await setHostAppRestartOnFailure(detail.value.id, on)
    detail.value.restartOnFailure = on
  } catch (err) {
    const message = err instanceof Error ? err.message : String(err)
    toast.show(t('hostApps.opFailed', { error: message }), { type: 'error', duration: 4000 })
    await loadDetail()
  } finally {
    busy.value = false
  }
}

async function onStart(): Promise<void> {
  busy.value = true
  try {
    const res = await startHostApp(props.appId)
    if (!res.runtime) {
      toast.show(t('hostApps.opFailed', { error: res.error || t('hostApps.opFailedGeneric') }), {
        type: 'error', duration: 4000,
      })
      return
    }
    await loadDetail()
    await reloadLog()
  } finally {
    busy.value = false
  }
}

async function onStop(): Promise<void> {
  busy.value = true
  try {
    const res = await stopHostApp(props.appId)
    if (!res.runtime) {
      toast.show(t('hostApps.opFailed', { error: res.error || t('hostApps.opFailedGeneric') }), {
        type: 'error', duration: 4000,
      })
      return
    }
    await loadDetail()
  } finally {
    busy.value = false
  }
}

async function onDelete(): Promise<void> {
  const name = detail.value?.name || props.appId
  const ok = await dialog.confirm(t('hostApps.removeConfirm', { name }), {
    title: t('hostApps.remove'),
    confirmText: t('hostApps.remove'),
    dangerous: true,
  })
  if (!ok) return
  busy.value = true
  try {
    const removed = await deleteHostApp(props.appId)
    if (!removed.ok) {
      toast.show(t('hostApps.removeFailed', { error: removed.error || t('hostApps.opFailedGeneric') }), {
        type: 'error', duration: 4000,
      })
      return
    }
    await reloadList()
    emit('deleted')
  } finally {
    busy.value = false
  }
}

// 换一个应用（导航栈里点了另一行）要重新拉，而不是复用上一条。
watch(() => props.appId, () => { void refreshAll() }, { immediate: true })

onMounted(() => { void refreshAll() })

/** 打开应用自带的工作流：切到流程页签并直接进它的画布（只读，可运行）。 */
function openWorkflow(workflowId: string) {
  if (!workflowId) return
  showDockTab('workflow')
  requestOpenWorkflow(workflowId)
}
</script>

<style scoped>
.acd {
  display: flex;
  flex-direction: column;
  padding: var(--space-4);
  background: var(--panel-page-bg);
  min-height: 100%;
}

.acd > :deep(.settings-card:last-child) {
  margin-bottom: 0;
}

/* ── 找不到 ── */

.acd--missing {
  align-items: center;
  justify-content: center;
  gap: var(--space-3);
  text-align: center;
}

.acd__missing-icon {
  color: var(--text-muted);
}

.acd__missing-title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.acd__missing-hint {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

/* ── 概览 ── */

.acd-head {
  display: flex;
  gap: var(--space-4);
  align-items: flex-start;
  padding: var(--space-4) var(--space-7);
}

.acd-head__icon {
  flex: none;
  width: calc(40 * var(--dp));
  height: calc(40 * var(--dp));
  object-fit: contain;
  border-radius: var(--radius-sm);
}

.acd-head__icon--default {
  color: var(--text-muted);
}

.acd-head__text {
  flex: 1;
  min-width: 0;
}

.acd-head__name {
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.acd-head__desc {
  margin: var(--space-2) 0 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  line-height: 1.6;
}

.acd-head__tags {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin-top: var(--space-3);
}

.acd-tag {
  padding: 0 var(--space-3);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
  font-size: var(--font-size-2xs, 11px);
  color: var(--text-muted);
}

.acd-reason {
  margin: 0;
  padding: 0 var(--space-7) var(--space-3);
  font-size: var(--font-size-sm);
  color: #ef4444;
  word-break: break-all;
}

.acd-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-4);
  padding: 0 var(--space-7) var(--space-4);
}

/* ── 分段与键值 ── */

.acd-block {
  padding: var(--space-4) var(--space-7);
  border-top: 0.5px solid var(--border-color);
}

.acd-block:first-child {
  border-top: 0;
}

.acd-block--plain {
  border-top: 0;
}

.acd-block__label {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  margin-bottom: var(--space-2);
}

.acd-kv {
  display: grid;
  grid-template-columns: minmax(calc(90 * var(--dp)), auto) 1fr;
  gap: var(--space-2) var(--space-4);
  margin: 0;
  padding: var(--space-4) var(--space-7);
}

.acd-block .acd-kv {
  padding: 0;
}

.acd-kv dt {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.acd-kv dd {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  word-break: break-all;
}

.acd-dim {
  color: var(--text-muted);
}

.acd-note {
  margin: 0 0 var(--space-3);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  line-height: 1.6;
}

.acd-hint {
  margin: var(--space-2) 0 0;
  font-size: var(--font-size-2xs, 11px);
  color: var(--text-muted);
}

.acd-chips {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}

.acd-chip {
  padding: 2px var(--space-3);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  font-family: var(--font-mono);
  font-size: var(--font-size-2xs, 11px);
  color: var(--text-primary);
}

.acd-pathrow {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}

.acd-code {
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

.acd-version {
  margin-left: var(--space-2);
  font-size: var(--font-size-sm);
  font-weight: normal;
  color: var(--text-muted);
  font-family: var(--font-mono);
}

.acd-head__author {
  margin: var(--space-2) 0 0;
  font-size: var(--font-size-2xs, 11px);
  color: var(--text-muted);
}

/* 卡片 / 技能条目的计数：一屏里一眼看出"它声明了几个"。 */
.acd-count {
  margin-left: var(--space-2);
  padding: 0 var(--space-2);
  border-radius: var(--radius-full);
  background: var(--bg-secondary);
  font-size: var(--font-size-2xs, 11px);
  font-weight: normal;
  color: var(--text-muted);
}

.acd-carditem {
  padding: var(--space-3) 0;
  border-top: 0.5px solid var(--border-color);
}

.acd-carditem:first-of-type {
  border-top: 0;
}

.acd-carditem__head {
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
  flex-wrap: wrap;
}

.acd-carditem__demo {
  margin-left: auto;
  padding: 0 var(--space-2);
  border-radius: var(--radius-full);
  background: var(--bg-secondary);
  font-size: var(--font-size-2xs, 11px);
  color: var(--text-muted);
}

.acd-carditem__tag {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

/* 模型要写的那段卡片块示例。多行、保留空白：反引号围栏挤成一行就没法照抄了。 */
.acd-carditem__example {
  margin: var(--space-2) 0 0;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  font-family: var(--font-mono);
  font-size: var(--font-size-2xs, 11px);
  line-height: 1.5;
  color: var(--text-secondary);
  white-space: pre;
  overflow-x: auto;
}

.acd-carditem__title {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.acd-carditem__entry {
  font-family: var(--font-mono);
  font-size: var(--font-size-2xs, 11px);
  color: var(--text-muted);
}

/* 呈现方式（内联 / 胶囊）：和条目名同一行的一个小标签。 */
.acd-carditem__presentation {
  padding: 0 var(--space-2);
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--accent-color) 15%, transparent);
  color: var(--accent-color);
  font-size: var(--font-size-2xs, 11px);
  line-height: var(--line-height-normal);
  white-space: nowrap;
}

/* 开关贴在条目最右边：这一行左边是「服务 / 工具」，右边就是能不能关。 */
.acd-renderer__switch {
  margin-left: auto;
}

.acd-agent {
  display: flex;
  gap: var(--space-3);
  padding: var(--space-3) 0;
  border-top: 0.5px solid var(--border-color);
}

.acd-agent:first-of-type {
  border-top: 0;
}

.acd-agent__avatar {
  width: 32px;
  height: 32px;
  flex: none;
  border-radius: 8px;
  object-fit: cover;
  background: var(--bg-secondary);
}

.acd-agent__avatar--default {
  padding: 6px;
  color: var(--text-secondary);
}

.acd-agent__body {
  flex: 1;
  min-width: 0;
}

.acd-agent--link {
  width: 100%;
  border: 0;
  border-top: 0.5px solid var(--border-color);
  background: none;
  font: inherit;
  text-align: left;
  color: inherit;
  cursor: pointer;
}

.acd-agent--link:first-of-type {
  border-top: 0;
}

.acd-agent--link:hover .acd-agent__name {
  color: var(--accent-color);
}

.acd-agent__chevron {
  flex: none;
  align-self: center;
  color: var(--text-muted);
}

.acd-switch-cell {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.acd-agent__name {
  font-size: var(--font-size-sm);
  font-weight: 600;
  color: var(--text-primary);
}

.acd-agent__desc {
  margin: 2px 0 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  line-height: 1.6;
}

.acd-agent__tools {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-wrap: wrap;
  margin-top: var(--space-3);
}

.acd-skill {
  padding: var(--space-3) 0;
  border-top: 0.5px solid var(--border-color);
}

.acd-skill:first-of-type {
  border-top: 0;
}

.acd-skill__head {
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
  flex-wrap: wrap;
}

.acd-skill__name {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

.acd-skill__warn {
  font-size: var(--font-size-2xs, 11px);
  color: #d97706;
}

.acd-skill__desc {
  margin: var(--space-2) 0 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  line-height: 1.6;
}

/* 日志区：高度有上限，否则一大段日志会把整页挤成一根长条。
   等宽 + 保留换行是硬要求——日志的缩进和栈对齐本身就是信息。 */
.acd-log {
  margin: 0;
  max-height: calc(320 * var(--dp));
  overflow: auto;
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-family: var(--font-mono);
  font-size: var(--font-size-2xs, 11px);
  line-height: 1.5;
  white-space: pre;
  tab-size: 4;
}
</style>
