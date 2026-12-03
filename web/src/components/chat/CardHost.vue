<template>
  <div ref="hostRef">
    <!-- No installed app declares this tag: show the text stored with the block.
         This is the "app deleted / never installed" path. -->
    <div v-if="specsReady && !spec" class="card-host-plain">{{ fallbackText }}</div>

    <div v-else class="tool-detail chat-inline-card card-host" data-category="card">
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
      <ChevronUp v-if="open" :size="12" class="card-host-chevron" />
      <ChevronDown v-else :size="12" class="card-host-chevron" />
    </div>

    <div v-if="open" class="chat-card-body card-host-body">
      <div v-if="failed" class="card-host-state">{{ fallbackText }}</div>
      <div v-else-if="!mounted" class="card-host-state">{{ t('chat.cards.loading') }}</div>
      <div ref="containerRef" class="card-host-mount"></div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * Renders a `card` block by loading the module that declared its tag.
 *
 * The module runs in this page (no iframe): it inherits the theme, font size
 * and locale, its text can be searched and copied, and actions call the host
 * directly. The trade-off is that a broken module can affect the page, so
 * every call into it is wrapped and a failure degrades to the stored text.
 *
 * The card is COLLAPSED by default: a long history creates no module until the
 * reader opens one.
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Box, ChevronDown, ChevronUp } from 'lucide-vue-next'
import { useUiScale } from '@/composables/useUiScale'
import { isDarkTheme } from '@/utils/themeMeta'
import { cardSpecsLoaded, getCardSpec, loadCardSpecs } from '@/utils/cardSpecs'
import { loadCardModule, type CardContext, type CardModule } from '@/utils/cardModule'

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
const failed = ref(false)
const mounted = ref(false)
const hostRef = ref<HTMLElement | null>(null)
const containerRef = ref<HTMLElement | null>(null)

let cleanup: (() => void) | void
let observer: IntersectionObserver | null = null
let visible = true
let visibleListeners: Array<(v: boolean) => void> = []
let mountToken = 0

const action = computed(() => String(props.block.name || ''))
const spec = computed(() => {
  void specsVersion.value
  return getCardSpec(action.value)
})
const title = computed(() => spec.value?.title || action.value)
const fallbackText = computed(() => String(props.block.text || action.value))
const summary = computed(() => (open.value ? '' : fallbackText.value))

const themeId = ref<string>(
  typeof document === 'undefined' ? 'light' : document.documentElement.dataset.theme || 'light',
)
const themeBase = computed(() => (isDarkTheme(themeId.value) ? 'dark' : 'light'))

function buildContext(): CardContext {
  const details = (props.block.input || {}) as Record<string, unknown>
  return {
    data: details,
    card: {
      action: action.value,
      title: title.value,
      brief: fallbackText.value,
      details,
    },
    theme: themeBase.value,
    locale: locale.value,
    uiScale: uiScale.value,
    host: {
      readCard: readCard,
      open: (target) => {
        if (target.tab === 'tasks' && target.id != null) {
          emit('task-card-click', String(target.id))
        }
      },
      isVisible: () => visible,
      onVisible: (fn) => {
        visibleListeners.push(fn)
        return () => {
          visibleListeners = visibleListeners.filter((x) => x !== fn)
        }
      },
    },
  }
}

async function readCard(): Promise<unknown> {
  const s = spec.value
  if (!s) throw new Error('card app is not installed')
  const id = (props.block.input || {}).id
  const resp = await fetch(`/api/apps/${encodeURIComponent(s.app)}/invoke`, {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', 'X-Locale': locale.value },
    body: JSON.stringify({
      capability: 'card.read',
      payload: { card: action.value, id: String(id) },
    }),
  })
  const text = await resp.text()
  let body: unknown = text
  try {
    body = JSON.parse(text)
  } catch {
    // Non-JSON error bodies are reported as-is.
  }
  if (!resp.ok) {
    const err = new Error(`HTTP ${resp.status}`) as Error & { status?: number; body?: unknown }
    err.status = resp.status
    err.body = body
    throw err
  }
  return body
}

async function mountModule(): Promise<void> {
  const s = spec.value
  const el = containerRef.value
  if (!s || !el) return
  const token = ++mountToken
  failed.value = false
  mounted.value = false
  el.textContent = ''
  try {
    const mod: CardModule = await loadCardModule(
      `/api/apps/${encodeURIComponent(s.app)}/ui/${s.entry || 'card.js'}`,
    )
    if (token !== mountToken || !open.value) return
    if (typeof mod.mount !== 'function') throw new Error('card module has no mount()')
    cleanup = mod.mount(el, buildContext())
    mounted.value = true
  } catch {
    if (token !== mountToken) return
    // A module that threw halfway may have left nodes behind.
    el.textContent = ''
    failed.value = true
    mounted.value = false
  }
}

function unmountModule(): void {
  mountToken++
  if (typeof cleanup === 'function') {
    try {
      cleanup()
    } catch {
      // A failing cleanup must not break the chat.
    }
  }
  cleanup = undefined
  mounted.value = false
  failed.value = false
  visibleListeners = []
  if (containerRef.value) containerRef.value.textContent = ''
}

function toggle(): void {
  open.value = !open.value
  if (!open.value) {
    unmountModule()
    return
  }
  void nextTick(() => {
    if (spec.value) void mountModule()
  })
}

function onThemeChange(ev: Event): void {
  const detail = (ev as CustomEvent<string>).detail
  themeId.value = typeof detail === 'string' && detail
    ? detail
    : document.documentElement.dataset.theme || 'light'
}

// The spec list is fetched asynchronously. A card opened before it arrives
// must mount once the declaration shows up, or it would sit on "loading"
// forever.
watch(spec, (s) => {
  if (s && open.value && !mounted.value && !failed.value) {
    void nextTick(() => void mountModule())
  }
})

// Locale changes alter the module's copy; re-mounting is cheap and keeps the
// module contract free of a translator.
watch(locale, () => {
  if (open.value && spec.value) {
    unmountModule()
    void nextTick(() => void mountModule())
  }
})

onMounted(() => {
  window.addEventListener('clawbench-theme-change', onThemeChange)
  if (!specsReady.value) {
    void loadCardSpecs().then(() => {
      specsReady.value = true
      specsVersion.value++
    })
  }
  if (typeof IntersectionObserver !== 'undefined') {
    observer = new IntersectionObserver((entries) => {
      const next = !!entries[0]?.isIntersecting
      if (next === visible) return
      visible = next
      for (const fn of visibleListeners) fn(visible)
    })
    if (hostRef.value) observer.observe(hostRef.value)
  }
})

onBeforeUnmount(() => {
  window.removeEventListener('clawbench-theme-change', onThemeChange)
  observer?.disconnect()
  observer = null
  unmountModule()
})
</script>

<style scoped>
.card-host {
  overflow: hidden;
}

.card-host-chevron {
  flex: none;
  opacity: 0.6;
}

.card-host-body {
  min-height: 40px;
}

.card-host-state {
  padding: var(--space-3, 6px) 0;
  font-size: var(--font-size-sm, 0.875rem);
  color: var(--text-secondary, inherit);
  white-space: pre-wrap;
}

.card-host-plain {
  white-space: pre-wrap;
  font-size: var(--font-size-sm, 0.875rem);
  color: var(--text-secondary, inherit);
  padding: 0.35rem 0;
}
</style>
