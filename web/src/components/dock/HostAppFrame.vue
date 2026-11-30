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

      没有 allow-popups：应用不需要开新窗口，而一旦能开，它就能把 `opener` 交给
      一个外站页面；那个页面发回来的 postMessage，其 `source` 同样是这个 iframe
      的窗口，父侧按窗口身份认人的校验便形同虚设。要开窗先改这条。
    -->
    <iframe
      v-else
      :key="reloadKey"
      ref="frameRef"
      class="host-app-iframe"
      :src="src"
      sandbox="allow-scripts allow-forms"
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
import { ATTACH_DRAG_MIME, attachDragTargets, readAttachDragData } from '@/utils/attachDrag'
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
  /** 起停成功：外层据此重拉清单（App.vue 会把新 props 传回来重建本组件）。 */
  (e: 'runtime-changed'): void
  /** 应用请求把文字/图片放进聊天输入框（不发送）。 */
  (e: 'inject-chat', payload: { text: string; files: string[] }): void
}>()

const { t, locale } = useI18n()

const busy = ref(false)
/** 起停后换 key 强制重建 iframe，否则页面还停在启动前的失败态。 */
const reloadKey = ref(0)
const frameRef = ref<HTMLIFrameElement | null>(null)
let detachBridge: (() => void) | null = null

const src = computed(() => hostAppURL(props.app))
const needsStart = computed(() => props.app.kind === 'hosted' && !isHostAppOpenable(props.app))

async function onStart(): Promise<void> {
  if (busy.value) return
  busy.value = true
  try {
    const { runtime } = await startHostApp(props.app.id)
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
 * 和语音桥一样按**来源窗口 identity** 认人。为什么不能用 `event.origin`：iframe 是
 * 不带 `allow-same-origin` 的沙箱，它文档的 origin 是 **opaque**（序列化成字符串
 * "null"），每个沙箱 iframe 都是 "null"，既区分不了窗口也校验不了任何东西。
 * `event.source === frame.contentWindow` 是唯一可靠的身份判据——它由浏览器在投递
 * 时填好，页面无法伪造。**这类校验成立的前提正是没有 allow-same-origin**：加了它，
 * 页面就与主站同源，能读登录态、能发任意请求，这个功能的安全底线也就没了。
 */
const HOST_APP_MESSAGE_KEY = '__clawbenchHostApp'

function onWindowMessage(ev: MessageEvent): void {
  if (!frameRef.value || ev.source !== frameRef.value.contentWindow) return
  const data = ev.data as Record<string, unknown> | null
  if (!data) return
  const kind = data[HOST_APP_MESSAGE_KEY]
  if (kind === 'request') {
    void handleAppRequest(ev.source as Window, data)
    return
  }
  if (kind !== 'injectChat') return
  const text = typeof data.text === 'string' ? data.text : ''
  const files = normalizeInjectFiles(data.files)
  if (text || files.length > 0) emit('inject-chat', { text, files })
}

/**
 * 应用带上来的附件路径。接受 `'a/b.png'` 或 `{ path: 'a/b.png' }` 两种形态，
 * 与 SDK 的 `injectChat(text, files)` 保持一致。
 *
 * **必须在这里再挡一次**：纯前端应用的注入是页面直接 postMessage 过来的，不经过
 * 服务端的 `chat.inject` 校验。应用是外来代码，不能让它把项目里的任意文件
 * （私钥、配置）塞进待发送区——用户只看到"应用要发消息"，看不到夹带了什么。
 * 只放行平台上传接口分配的那种路径：`.clawbench/uploads/<64 位内容哈希>.<图片扩展名>`。
 * 不能放宽成"uploads 目录下的任意文件名"：那里还有用户自己粘贴上传的文件。
 */
const INJECT_FILE_RE = /^\.clawbench\/uploads\/[0-9a-f]{64}\.(?:png|jpe?g|gif|webp)$/
const INJECT_MAX_FILES = 4

function normalizeInjectFiles(raw: unknown): string[] {
  if (!Array.isArray(raw)) return []
  const out: string[] = []
  for (const item of raw) {
    const path = typeof item === 'string'
      ? item
      : item && typeof item === 'object' && typeof (item as { path?: unknown }).path === 'string'
        ? (item as { path: string }).path
        : ''
    if (!path || !INJECT_FILE_RE.test(path)) continue
    if (out.includes(path)) continue
    out.push(path)
    if (out.length >= INJECT_MAX_FILES) break
  }
  return out
}

/** 应用请求的默认上限：60 秒，够一次 AI 问答，又不会永远挂着。 */
const APP_REQUEST_TIMEOUT_MS = 60_000
/** 请求体上限，防止应用把主页面内存撑爆。 */
const APP_REQUEST_MAX_BODY = 1 << 20
/**
 * 图片上传的上限。与服务端单张 2MB 对齐，多出来的余量留给 multipart 头部。
 * 上传走 FormData 而不是 JSON，所以不受 APP_REQUEST_MAX_BODY 约束。
 */
const APP_UPLOAD_MAX_BYTES = 2 << 20
const APP_REQUEST_METHODS = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE']

/**
 * 校验应用要访问的路径。
 *
 * 返回 null 表示拒绝。规则：
 *   - 只能是相对路径（不能以 `/` 开头、不能有 `..`、不能有 `//`），否则可以
 *     拼出 `/api/apps/别的应用/...` 甚至平台其它接口；
 *   - **纯前端应用只允许 `invoke`**。它是平台代发的唯一入口，能力白名单在那
 *     里校验；放开别的路径等于让页面绕过清单直接打 `_share`/`_script`。
 *     带后台的应用可以访问自己前缀下的任意路径（平台接口仍会校验能力）。
 */
function normalizeAppRequestPath(raw: unknown, kind: HostApp['kind']): string | null {
  if (typeof raw !== 'string') return null
  const path = raw.trim()
  if (!path || path.length > 2048) return null
  if (path.startsWith('/') || path.includes('\\') || path.includes('..') || path.includes('//')) return null
  // 百分号编码的 `.` / `/` / `\` 会被 URL 解析器还原成点段（`%2e%2e` → `..`），
  // 上面那几项字面检查就形同虚设：`%2e%2e/_script` 会被拼成 `/api/apps/_script`，
  // 直接打到平台能力接口。只看路径部分（查询串里的编码是应用自己的事），
  // 相对路径不需要编码这些字符，一律拒绝。
  const pathname = path.split(/[?#]/, 1)[0]
  if (/%2e|%2f|%5c/i.test(pathname)) return null
  // 纯前端应用只放开两个平台代发入口：`invoke`（能力调用）和 `_upload`
  // （图片上传，能力白名单在服务端校验）。其余路径仍然一律拒绝。
  if (kind === 'frontend') return path === 'invoke' || path === '_upload' ? path : null
  return path
}

/**
 * 替应用页面发一次请求。
 *
 * 应用页面在沙箱里是 opaque origin，自己 fetch 一定是跨站、一定被拦（表现为
 * "Failed to fetch"）。这里用平台自己的同源身份发出去，再把结果原样送回。
 * 应用看不到 cookie，也拿不到登录态，只能拿到这一次请求的响应。
 */
async function handleAppRequest(target: Window, data: Record<string, unknown>): Promise<void> {
  const id = typeof data.id === 'string' ? data.id : ''
  if (!id) return
  const reply = (payload: Record<string, unknown>): void => {
    target.postMessage({ [HOST_APP_MESSAGE_KEY]: 'response', id, ...payload }, '*')
  }

  const path = normalizeAppRequestPath(data.path, props.app.kind)
  if (!path) {
    reply({ ok: false, status: 0, error: 'invalid request path' })
    return
  }
  const method = typeof data.method === 'string' ? data.method.toUpperCase() : 'GET'
  if (!APP_REQUEST_METHODS.includes(method)) {
    reply({ ok: false, status: 0, error: 'invalid request method' })
    return
  }

  // 上传走 multipart：应用把 File/Blob 放进 `file`，父页面负责拼表单。
  // 不把图片转成 base64 塞 JSON——那会膨胀三分之一，还会被 1MB 的桥上限挡住。
  let body: string | FormData | undefined
  let contentType: string | undefined
  if (data.file instanceof Blob) {
    if (path !== '_upload' || method !== 'POST') {
      reply({ ok: false, status: 0, error: 'file payloads are only accepted on POST _upload' })
      return
    }
    if (data.file.size > APP_UPLOAD_MAX_BYTES) {
      reply({ ok: false, status: 0, error: 'file is too large' })
      return
    }
    const form = new FormData()
    const filename = typeof data.filename === 'string' && data.filename ? data.filename : 'image'
    form.append('file', data.file, filename)
    body = form
  } else if (data.body !== undefined && data.body !== null) {
    let json: string
    try {
      json = JSON.stringify(data.body)
    } catch {
      reply({ ok: false, status: 0, error: 'request body is not serializable' })
      return
    }
    if (json.length > APP_REQUEST_MAX_BODY) {
      reply({ ok: false, status: 0, error: 'request body is too large' })
      return
    }
    body = json
    contentType = 'application/json'
  }

  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), APP_REQUEST_TIMEOUT_MS)
  try {
    const resp = await fetch(`/api/apps/${encodeURIComponent(props.app.id)}/${path}`, {
      method,
      credentials: 'same-origin',
      headers: {
        ...(contentType ? { 'Content-Type': contentType } : {}),
        'X-Locale': locale.value,
      },
      body,
      signal: controller.signal,
    })
    const text = await resp.text()
    let parsed: unknown = text
    try {
      parsed = JSON.parse(text)
    } catch {
      // 不是 JSON 就原样给回文本（应用自己的后端可能就返回纯文本）。
    }
    reply({ ok: resp.ok, status: resp.status, body: parsed })
  } catch (err) {
    reply({ ok: false, status: 0, error: err instanceof Error ? err.message : String(err) })
  } finally {
    clearTimeout(timer)
  }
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

  // 两种格式**互斥解析**：先试引用，只有它为空才试附件。
  //
  // 同时读两份是错的：引用载荷的 `filePath` 是**标签**（"a1b2c3d 修了导出"），
  // 不是路径。若一次拖拽同时带两种 MIME，两边都解析成功就会把那个标签当路径去
  // 附件，发送时整个请求 404。引用优先，因为它是更具体的那一种。
  //
  // 解析一律走现成的读取函数，不在这里自己 JSON.parse：什么样算合法的附件／引用
  // 已经写在 attachDrag / quoteDrag 里，抄一份就多一处会和它们不一致的规则。
  const quote = readQuoteDragData(dt)
  const attach = quote ? null : readAttachDragData(dt)
  ev.preventDefault()
  ev.stopPropagation()
  if (!quote && !attach) return
  window.dispatchEvent(new CustomEvent('clawbench-host-app-drop', {
    detail: {
      appId: props.app.id,
      // 展开成聊天区认的目标列表：多选逐项附上，带行范围的保留范围（与
      // `onChatColDrop` 的 `attachDragTargets` 同一套判定）。
      attach: attach ? attachDragTargets(attach) : null,
      quote,
    },
  }))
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
  /** 供 App.vue 转交"应用要求把文字/图片放进聊天框"。 */
  injectChat: (text: string, files: string[] = []) =>
    emit('inject-chat', { text, files: normalizeInjectFiles(files) }),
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
  background: var(--bg-primary, #fff);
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
  color: var(--text-secondary, #666);
}

.host-app-notice-detail {
  margin: 0;
  color: var(--color-red, #c0392b);
  word-break: break-all;
}

.host-app-btn {
  padding: 6px 14px;
  border: 1px solid var(--border-color, #ddd);
  border-radius: 6px;
  background: var(--bg-secondary, #f5f5f5);
  cursor: pointer;
}

.host-app-btn:disabled {
  cursor: default;
  opacity: 0.6;
}
</style>
