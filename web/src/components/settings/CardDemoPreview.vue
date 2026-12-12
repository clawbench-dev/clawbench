<template>
  <div class="card-demo" :data-card-demo="card.tag">
    <p v-if="!hasDemo" class="card-demo__note">{{ t('appCenter.detail.cardDemoMissing') }}</p>
    <div v-if="failed" class="card-demo__state">{{ fallbackText }}</div>
    <div v-else-if="!mounted" class="card-demo__state">{{ t('appCenter.detail.cardDemoLoading') }}</div>
    <!-- 样例只用来"看"，不让里面的按钮真的去改数据：inert 会挡掉点击和焦点，
         模块仍然能正常渲染、能滚动，读起来和聊天里的卡片一样。 -->
    <div ref="rootRef" class="card-demo__mount" inert></div>
  </div>
</template>

<script setup lang="ts">
/**
 * Renders one card module with sample data on the app detail page.
 *
 * The point is "show me what this card looks like" without starting a chat and
 * without touching the app's real data. The module is the same one the chat
 * loads; the only difference is the host bridge: readCard() returns the demo
 * payload, and request()/invoke() reject instead of hitting a backend.
 *
 * A preview is deliberately non-interactive (the mount node is inert). A card
 * action like "complete this todo" must never fire from a settings page.
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useUiScale } from '@/composables/useUiScale'
import { isDarkTheme } from '@/utils/themeMeta'
import { cardHasCapability, createCardCapabilities } from '@/utils/cardCapabilities'
import { loadCardModule, type CardContext, type CardModule } from '@/utils/cardModule'
import type { HostAppCard } from '@/composables/useHostApps'

const props = defineProps<{
  app: string
  card: HostAppCard
  kind?: string
  capabilities?: string[]
}>()

const { t, locale } = useI18n()
const uiScale = useUiScale()

const rootRef = ref<HTMLElement | null>(null)
const mounted = ref(false)
const failed = ref(false)

let cleanup: (() => void) | void
let mountToken = 0
let themeListeners: Array<(theme: 'dark' | 'light') => void> = []

const hasDemo = computed(() => !!props.card.demo)
const fallbackText = computed(() => props.card.fallback || props.card.title || props.card.tag)

const themeId = ref<string>(
  typeof document === 'undefined' ? 'light' : document.documentElement.dataset.theme || 'light',
)
const themeBase = computed<'dark' | 'light'>(() => (isDarkTheme(themeId.value) ? 'dark' : 'light'))

/**
 * Sample tag attributes. An explicit demo wins; without one we still try to
 * make a plausible payload from the declared attribute names/types, so simple
 * cards (title/count/date) preview even when the author didn't write a demo.
 */
function demoAttributes(): Record<string, unknown> {
  const declared = new Map((props.card.attributes || []).map((a) => [a.name, a]))
  const raw: Record<string, string> = {}
  if (props.card.demo?.attributes) {
    Object.assign(raw, props.card.demo.attributes)
  } else {
    for (const attr of props.card.attributes || []) {
      const name = attr.name.toLowerCase()
      if (attr.type === 'number' || name === 'id' || name.endsWith('id')) raw[attr.name] = '1'
      else if (name.includes('total') || name.includes('count')) raw[attr.name] = '8'
      else if (name.includes('done') || name.includes('finish')) raw[attr.name] = '5'
      else if (name.includes('date') || name.includes('time')) raw[attr.name] = '2026-01-01'
      else if (name.includes('url') || name.includes('link')) raw[attr.name] = 'https://example.com'
      else raw[attr.name] = t('appCenter.detail.cardDemoSampleValue')
    }
  }
  // 和聊天里一致：number 类型的属性在 ctx.data 里是数字，不是字符串。
  const out: Record<string, unknown> = {}
  for (const [name, value] of Object.entries(raw)) {
    if (declared.get(name)?.type === 'number') {
      const n = Number(value)
      out[name] = Number.isFinite(n) ? n : value
    } else {
      out[name] = value
    }
  }
  return out
}

function demoData(): unknown {
  const demo = props.card.demo
  if (demo && 'data' in demo) return demo.data
  throw new Error('preview has no sample data')
}

function buildContext(): CardContext {
  const details = demoAttributes()
  return {
    app: props.app,
    kind: props.kind || '',
    data: details,
    card: {
      action: props.card.tag,
      title: props.card.title || props.card.tag,
      brief: fallbackText.value,
      details,
    },
    theme: themeBase.value,
    locale: locale.value,
    uiScale: uiScale.value,
    capabilities: createCardCapabilities(
      { readCard, request, invoke },
      (name) => cardHasCapability(props.capabilities, name),
    ),
    host: {
      readCard,
      request,
      invoke,
      open: () => {},
      isVisible: () => true,
      onVisible: () => () => {},
      act: async () => {},
      dataChanged: () => {},
      onDataChange: () => () => {},
      onTheme: (fn) => {
        themeListeners.push(fn)
        fn(themeBase.value)
        return () => {
          themeListeners = themeListeners.filter((x) => x !== fn)
        }
      },
    },
  }
}

async function readCard(): Promise<unknown> {
  return demoData()
}

async function request(): Promise<never> {
  throw new Error('preview does not call the app backend')
}

async function invoke(): Promise<never> {
  throw new Error('preview does not call the app backend')
}

async function mountModule(): Promise<void> {
  const el = rootRef.value
  if (!el) return
  const token = ++mountToken
  failed.value = false
  mounted.value = false
  el.textContent = ''
  const entry = props.card.entry || 'card.js'
  const version = props.card.version ? `?v=${encodeURIComponent(props.card.version)}` : ''
  try {
    const mod: CardModule = await loadCardModule(
      `/api/apps/${encodeURIComponent(props.app)}/ui/${entry}${version}`,
    )
    if (token !== mountToken) return
    if (typeof mod.mount !== 'function') throw new Error('card module has no mount()')
    cleanup = mod.mount(el, buildContext())
    mounted.value = true
  } catch {
    if (token !== mountToken) return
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
      // A failing cleanup must not break the settings page.
    }
  }
  cleanup = undefined
  mounted.value = false
  failed.value = false
  themeListeners = []
  if (rootRef.value) rootRef.value.textContent = ''
}

function remount(): void {
  unmountModule()
  void mountModule()
}

function onThemeChange(ev: Event): void {
  const detail = (ev as CustomEvent<string>).detail
  themeId.value = typeof detail === 'string' && detail
    ? detail
    : document.documentElement.dataset.theme || 'light'
  for (const fn of themeListeners) fn(themeBase.value)
}

watch(locale, remount)
watch(() => props.card.version, remount)

onMounted(() => {
  window.addEventListener('clawbench-theme-change', onThemeChange)
  void mountModule()
})

onBeforeUnmount(() => {
  window.removeEventListener('clawbench-theme-change', onThemeChange)
  unmountModule()
})
</script>

<style scoped>
.card-demo {
  margin-top: var(--space-2);
}

.card-demo__note {
  margin: 0 0 var(--space-2);
  font-size: var(--font-size-2xs, 11px);
  color: var(--text-muted);
}

.card-demo__state {
  padding: var(--space-3) var(--space-4);
  border: 0.5px solid var(--border-color);
  border-radius: var(--radius-md, 8px);
  background: var(--bg-secondary);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  white-space: pre-wrap;
}

.card-demo__mount {
  border: 0.5px solid var(--border-color);
  border-radius: var(--radius-md, 8px);
  background: var(--bg-primary);
  overflow: hidden;
}
</style>
