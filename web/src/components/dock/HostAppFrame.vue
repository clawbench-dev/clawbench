<template>
  <div
    class="host-app-frame"
    @dragover="onDragOver"
    @drop="onDrop"
  >
    <!-- 清单读不起来：说清坏在哪，而不是给一张 404 页面。 -->
    <div v-if="app.broken" class="host-app-notice">
      <p class="host-app-notice-title">{{ t('hostApps.broken') }}</p>
      <p class="host-app-notice-detail">{{ app.broken }}</p>
    </div>

    <!-- 带后台但没启动：先给一个按钮，而不是让用户撞上转发层的 409。 -->
    <div v-else-if="needsStart" class="host-app-notice">
      <p class="host-app-notice-title">{{ t('hostApps.notRunning') }}</p>
      <p v-if="app.runtime.lastError" class="host-app-notice-detail">{{ app.runtime.lastError }}</p>
      <button class="host-app-btn" :disabled="busy" @click="onStart">
        {{ busy ? t('hostApps.starting') : t('hostApps.start') }}
      </button>
    </div>

    <!--
      应用页面。

      沙箱刻意**没有** allow-same-origin：有它，页面就和主站同源，能读登录态、
      能发任意请求。不给它，页面就是一个真正的外来者——它拿不到 cookie，
      所有能力必须走 /invoke 由平台代发。这条是这个功能的安全底线，任何
      "让它好用一点"的改动都不能把它加回来。

      allow-forms 是给应用里自己的表单用的（登录别人的服务不算：那个需要联网，
      而这里没有 allow-same-origin，跨站请求会被 CORS 挡下）。
    -->
    <iframe
      v-else
      :key="reloadKey"
      ref="frameRef"
      class="host-app-iframe"
      :src="src"
      sandbox="allow-scripts allow-forms allow-popups"
      :title="app.name"
      @load="onFrameLoad"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { HostApp } from '@/composables/useHostApps'
import { hostAppURL, isHostAppOpenable, startHostApp } from '@/composables/useHostApps'
import { attachVoiceBridge } from '@/utils/voiceBridge'
import { ATTACH_DRAG_MIME, readAttachDragData } from '@/utils/attachDrag'
import { QUOTE_DRAG_MIME, readQuoteDragData } from '@/utils/quoteDrag'

/**
 * 把一个托管应用渲染进左栏面板。
 *
 * 它只管"把页面显示出来"和"带后台的应用还没启动时先启动"，不关心应用里
 * 是什么。这是刻意的：应用是数据，容器不该认识任何一个具体应用。
 *
 * # 平台给应用的三样"接入"
 *
 * 除了页面本身，这里还负责另外三件事——它们都必须在**父文档**这一侧做，
 * 因为应用没有同源权限，做不到也看不见：
 *
 *   - **语音输入**：给 iframe 挂一条桥（`voiceBridge.ts`），否则语音永远进不了
 *     它内部的输入框（父文档只看到"那个 iframe 有焦点"）。
 *   - **拖拽**：站在 iframe 外面接住拖动，把路径/引用转成聊天区认的格式。
 *     应用内部可以有拖拽，但跨出 iframe 边界必须有外面帮忙。
 *   - **往聊天区塞文字**：由容器转交给 App.vue。
 */
const props = defineProps<{
  app: HostApp
  active: boolean
}>()

const emit = defineEmits<{
  (e: 'loaded'): void
  (e: 'runtime-changed'): void
  /** 应用请求把一段文字放进聊天输入框（不发送）。 */
  (e: 'inject-chat', text: string): void
}>()

const { t } = useI18n()

const busy = ref(false)
/** 起停后换 key 强制重建 iframe，否则页面还停在启动前的失败态。 */
const reloadKey = ref(0)
const frameRef = ref<HTMLIFrameElement | null>(null)
let detachBridge: (() => void) | null = null

const src = computed(() => hostAppURL(props.app.id))
const needsStart = computed(() => props.app.kind === 'hosted' && !isHostAppOpenable(props.app))

async function onStart(): Promise<void> {
  if (busy.value) return
  busy.value = true
  try {
    const runtime = await startHostApp(props.app.id)
    if (runtime?.state === 'running') {
      reloadKey.value++
      emit('runtime-changed')
    }
  } finally {
    busy.value = false
  }
}

/**
 * 应用请求"把这段文字放进聊天输入框"。
 *
 * 应用在沙箱里，父文档只看到"那个 iframe 有焦点"，它自己没法把文字送到聊天区。
 * 所以走 postMessage：应用调完 `/invoke` 的 `chat.inject` 后，把返回的文字原样
 * 推过来，这里转交给 App.vue。
 *
 * 和语音桥一样按**来源窗口 identity** 认人（沙箱 iframe 的 origin 是 "null"，
 * 不能当判据）：只有正盯着的那一个 iframe 能触发。
 */
const HOST_APP_MESSAGE_KEY = '__clawbenchHostApp'

function onWindowMessage(ev: MessageEvent): void {
  if (!frameRef.value || ev.source !== frameRef.value.contentWindow) return
  const data = ev.data as Record<string, unknown> | null
  if (!data || data[HOST_APP_MESSAGE_KEY] !== 'injectChat') return
  const text = typeof data.text === 'string' ? data.text : ''
  if (text) emit('inject-chat', text)
}

onMounted(() => window.addEventListener('message', onWindowMessage))

onBeforeUnmount(() => {
  window.removeEventListener('message', onWindowMessage)
})

/**
 * iframe 加载完成后挂上语音桥。
 *
 * 必须在 load 之后：桥要往 `contentWindow` 发消息，加载前那个窗口还不存在。
 * 每次换 key 重建 iframe 都要重挂，所以要先把上一条卸掉。
 */
function onFrameLoad(): void {
  detachBridge?.()
  detachBridge = null
  if (frameRef.value) {
    detachBridge = attachVoiceBridge(frameRef.value)
  }
  emit('loaded')
}

/**
 * 从 iframe 里拖出来的东西，在这里接住。
 *
 * 应用**没法**直接往聊天区拖：它自己那个文档的 drop 事件发生在边界内部，聊天区
 * 收不到。所以应用把要丢的内容写成聊天区认识的格式（见 `attachDrag.ts` /
 * `quoteDrag.ts`），父文档这边接住后再转交。
 *
 * 不拦文件本体（`dataTransfer.files`）：那需要同源才拿得到，而这条路上本来
 * 就传不过来——应用该传的是**路径**。
 */
function onDragOver(ev: DragEvent): void {
  const types = ev.dataTransfer?.types
  if (!types) return
  if (types.includes(ATTACH_DRAG_MIME) || types.includes(QUOTE_DRAG_MIME)) {
    // 只有认得的格式才 preventDefault，否则会让外层的拖拽落点以为这里不接。
    ev.preventDefault()
    if (ev.dataTransfer) ev.dataTransfer.dropEffect = 'copy'
  }
}

function onDrop(ev: DragEvent): void {
  const dt = ev.dataTransfer
  if (!dt) return
  const types = Array.from(dt.types ?? [])
  if (!types.includes(ATTACH_DRAG_MIME) && !types.includes(QUOTE_DRAG_MIME)) return

  // 用现成的读取函数解析，而不是在这里自己 JSON.parse：那两套判定（什么样算
  // 合法的附件、什么样算合法的引用）已经写在 attachDrag / quoteDrag 里，抄一份
  // 就多一处会和它们不一致的规则。
  const attach = readAttachDragData(dt)
  const quote = readQuoteDragData(dt)
  ev.preventDefault()
  ev.stopPropagation()
  if (attach || quote) {
    window.dispatchEvent(new CustomEvent('clawbench-host-app-drop', {
      detail: { appId: props.app.id, attach, quote },
    }))
  }
}

// 切到别处再回来时，状态可能已经在后台变了（被停掉了）。重新打开就重挂一次，
// 免得留下一张写着"未启动"却还在请求旧页面的空壳。
watch(
  () => props.active,
  (nowActive) => {
    if (nowActive && !needsStart.value) reloadKey.value++
  },
)

onBeforeUnmount(() => {
  detachBridge?.()
  detachBridge = null
})

defineExpose({
  reload: () => { reloadKey.value++ },
  /** 供 App.vue 转交"应用要求把这段文字放进聊天框"。 */
  injectChat: (text: string) => emit('inject-chat', text),
})
</script>

<style scoped>
.host-app-frame {
  display: flex;
  flex-direction: column;
  width: 100%;
  height: 100%;
  min-height: 0;
}

.host-app-iframe {
  flex: 1;
  width: 100%;
  min-height: 0;
  border: 0;
  background: var(--color-bg-primary, #fff);
}

.host-app-notice {
  display: flex;
  flex-direction: column;
  gap: 8px;
  align-items: flex-start;
  padding: 16px;
  font-size: 0.875rem;
}

.host-app-notice-title {
  margin: 0;
  color: var(--color-text-secondary, #666);
}

.host-app-notice-detail {
  margin: 0;
  color: var(--color-text-danger, #c0392b);
  word-break: break-all;
}

.host-app-btn {
  padding: 6px 14px;
  border: 1px solid var(--color-border, #ddd);
  border-radius: 6px;
  background: var(--color-bg-secondary, #f5f5f5);
  cursor: pointer;
}

.host-app-btn:disabled {
  cursor: default;
  opacity: 0.6;
}
</style>
