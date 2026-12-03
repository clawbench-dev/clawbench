<template>
  <!-- No installed app declares this tag: show the text we stored with the
       block. This is the "app deleted / never installed" path, and it must
       stay readable rather than showing raw markup. -->
  <div v-if="specsReady && !spec" class="card-frame-plain">{{ fallbackText }}</div>

  <div v-else class="tool-detail chat-inline-card card-frame" data-category="card">
    <div
      class="chat-card-strip"
      role="button"
      tabindex="0"
      :aria-expanded="open"
      @click="toggle"
      @keydown.enter.prevent="toggle"
      @keydown.space.prevent="toggle"
    >
      <Box :size="12" class="tool-icon" />
      <span class="tool-name">{{ title }}</span>
      <span v-if="summary" class="tool-summary">{{ summary }}</span>
      <ChevronUp v-if="open" :size="12" class="card-frame-chevron" />
      <ChevronDown v-else :size="12" class="card-frame-chevron" />
    </div>

    <div v-if="open" class="chat-card-body card-frame-body">
      <div v-if="!spec" class="card-frame-loading">{{ t('chat.cards.loading') }}</div>
      <iframe
        v-else
        ref="frameRef"
        class="card-frame-iframe"
        :style="{ height: height + 'px' }"
        :src="src"
        sandbox="allow-scripts allow-forms"
        :title="title"
        @load="onFrameLoad"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * Renders a `card` block by loading the app that declared its tag.
 *
 * The block only carries "which card, what data". Everything visual lives in
 * the app's page, which runs in a sandboxed iframe: it has no same-origin
 * access, so it cannot read the chat or the login state. It talks to the host
 * through the same SDK the hosted apps use (`/clawbench-app-client.js`).
 *
 * The card is COLLAPSED by default. That is the whole performance story: a
 * history full of cards creates zero iframes until the reader opens one.
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Box, ChevronDown, ChevronUp } from 'lucide-vue-next'
import { localConfig } from '@/composables/useSettingsConfig'
import { useUiScale } from '@/composables/useUiScale'
import { isDarkTheme } from '@/utils/themeMeta'
import { cardSpecsLoaded, getCardSpec, loadCardSpecs } from '@/utils/cardSpecs'

const HOST_APP_MESSAGE_KEY = '__clawbenchHostApp'

interface CardBlock {
  name?: string
  input?: Record<string, unknown>
  text?: string
  [key: string]: unknown
}

const props = defineProps<{
  block: CardBlock
}>()

const emit = defineEmits<{
  (e: 'task-card-click', id: string): void
}>()

const { t, locale } = useI18n()
const uiScale = useUiScale()

const open = ref(false)
const specsReady = ref(cardSpecsLoaded())
const specsVersion = ref(0)
const height = ref(140)
const frameRef = ref<HTMLIFrameElement | null>(null)

const tag = computed(() => String(props.block.name || ''))
const spec = computed(() => {
  void specsVersion.value
  return getCardSpec(tag.value)
})
const title = computed(() => spec.value?.title || tag.value)
const fallbackText = computed(() => String(props.block.text || tag.value))
const summary = computed(() => (open.value ? '' : fallbackText.value))
const src = computed(() => (spec.value ? `/api/apps/${encodeURIComponent(spec.value.app)}/ui/` : ''))

const themeId = ref<string>(
  typeof document === 'undefined' ? 'light' : document.documentElement.dataset.theme || 'light',
)
const themeValue = computed(() => String(localConfig.theme ?? 'auto'))
const themeBase = computed(() => (isDarkTheme(themeId.value) ? 'dark' : 'light'))

const context = computed(() => ({
  theme: themeId.value,
  themeBase: themeBase.value,
  themeValue: themeValue.value,
  locale: locale.value,
  uiScale: uiScale.value,
  card: {
    name: tag.value,
    payload: props.block.input || {},
    fallback: fallbackText.value,
  },
}))

function toggle(): void {
  open.value = !open.value
  if (open.value && spec.value && height.value < 40) {
    height.value = spec.value.defaultHeight || 140
  }
}

function postContext(): void {
  const win = frameRef.value?.contentWindow
  if (!win) return
  // The payload contains Vue reactive proxies; structured clone rejects them.
  // A JSON round-trip hands the frame a plain object.
  const payload = JSON.parse(JSON.stringify(context.value))
  win.postMessage({ [HOST_APP_MESSAGE_KEY]: 'context', context: payload }, '*')
}

/**
 * The card bridge is deliberately narrower than the hosted-app bridge: a card
 * may only call `invoke`. No uploads, no streams, no arbitrary paths — the
 * server still checks the capability against the manifest.
 */
async function handleRequest(target: Window, data: Record<string, unknown>): Promise<void> {
  const id = typeof data.id === 'string' ? data.id : ''
  if (!id) return
  const fail = (status: number, error: string): void => {
    target.postMessage({ [HOST_APP_MESSAGE_KEY]: 'response', id, ok: false, status, error }, '*')
  }
  if (data.path !== 'invoke' || String(data.method || '').toUpperCase() !== 'POST') {
    fail(0, 'cards may only call invoke')
    return
  }
  const appId = spec.value?.app
  if (!appId) {
    fail(0, 'card app is not installed')
    return
  }
  let body: string
  try {
    body = JSON.stringify(data.body ?? {})
  } catch {
    fail(0, 'request body is not serializable')
    return
  }
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), 60_000)
  try {
    const resp = await fetch(`/api/apps/${encodeURIComponent(appId)}/invoke`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'X-Locale': locale.value },
      body,
      signal: controller.signal,
    })
    const text = await resp.text()
    let parsed: unknown = text
    try {
      parsed = JSON.parse(text)
    } catch {
      // 非 JSON 响应原样交给应用。
    }
    target.postMessage(
      { [HOST_APP_MESSAGE_KEY]: 'response', id, ok: resp.ok, status: resp.status, body: parsed },
      '*',
    )
  } catch (err) {
    fail(0, err instanceof Error ? err.message : String(err))
  } finally {
    clearTimeout(timer)
  }
}

function onFrameLoad(): void {
  postContext()
}

function onWindowMessage(ev: MessageEvent): void {
  if (!frameRef.value || ev.source !== frameRef.value.contentWindow) return
  const data = ev.data as Record<string, unknown> | null
  if (!data) return
  const kind = data[HOST_APP_MESSAGE_KEY]
  if (kind === 'contextRequest') {
    postContext()
    return
  }
  if (kind === 'cardHeight') {
    const h = Number(data.height)
    if (Number.isFinite(h) && h >= 0) height.value = Math.min(Math.round(h), 2000)
    return
  }
  if (kind === 'request') {
    void handleRequest(ev.source as Window, data)
    return
  }
  if (kind === 'cardAction' && data.action === 'open') {
    const target = data.target as { tab?: string; id?: unknown } | null
    if (target?.tab === 'tasks' && target.id != null) {
      emit('task-card-click', String(target.id))
    }
  }
}

function onThemeChange(ev: Event): void {
  const detail = (ev as CustomEvent<string>).detail
  themeId.value = typeof detail === 'string' && detail
    ? detail
    : document.documentElement.dataset.theme || 'light'
}

watch(context, postContext)

onMounted(() => {
  window.addEventListener('message', onWindowMessage)
  window.addEventListener('clawbench-theme-change', onThemeChange)
  if (!specsReady.value) {
    void loadCardSpecs().then(() => {
      specsReady.value = true
      specsVersion.value++
      if (spec.value) height.value = spec.value.defaultHeight || height.value
    })
  } else if (spec.value) {
    height.value = spec.value.defaultHeight || height.value
  }
})

onBeforeUnmount(() => {
  window.removeEventListener('message', onWindowMessage)
  window.removeEventListener('clawbench-theme-change', onThemeChange)
})
</script>

<style scoped>
.card-frame {
  overflow: hidden;
}

.card-frame-chevron {
  flex: none;
  opacity: 0.6;
}

/* The shared .chat-card-body has padding and a 500dp scroll cap, which is right
   for a text card and wrong for an iframe that reports its own height. This
   selector matches its specificity and wins. */
.content-blocks .tool-detail.chat-inline-card .card-frame-body {
  padding: 0;
  max-height: none;
  overflow: visible;
}

.card-frame-iframe {
  display: block;
  width: 100%;
  border: 0;
  background: transparent;
}

.card-frame-plain {
  white-space: pre-wrap;
  font-size: var(--font-size-sm, 0.875rem);
  color: var(--text-secondary, inherit);
  padding: 0.35rem 0;
}

.card-frame-loading {
  padding: 0.75rem;
  font-size: var(--font-size-sm, 0.875rem);
  color: var(--text-secondary, inherit);
}
</style>
