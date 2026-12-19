<template>
  <div ref="hostRef">
    <!-- A read-only host (share page) has no session to record actions
         against and no authenticated endpoint to read data from: show the
         stored text instead of a card that cannot work. -->
    <div v-if="readOnly" class="card-host-plain">{{ fallbackText }}</div>
    <div v-else-if="specsReady && !spec" class="card-host-plain">{{ fallbackText }}</div>

    <!-- Body only: the detail drawer's body. The shell that would surround the
         body — icon, name, summary, status, duration — is the drawer's header,
         drawn by the platform, so this host draws nothing but the module's own
         content here. -->
    <div v-else-if="bodyOnly" class="card-host-body card-host-body-only">
      <div v-if="failed" class="card-host-state">{{ fallbackText }}</div>
      <div v-else-if="!mounted" class="card-host-state">{{ t('chat.cards.loading') }}</div>
      <div ref="containerRef" class="card-host-mount"></div>
    </div>

    <!-- A card is always expanded: there is no fold control and no collapsed
         state. Clicking the strip does nothing (it is a title bar, not a
         button). -->
    <div v-else class="tool-detail chat-inline-card card-host" data-category="card">
    <div class="chat-card-strip">
      <component :is="cardIcon" :size="12" class="tool-icon" />
      <span class="tool-name">{{ title }}</span>
    </div>

    <div class="chat-card-body card-host-body">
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
 * Cards are ALWAYS expanded: the content is the point, and a collapsed row
 * reads like a tool call. There is no fold control — the body is mounted as
 * soon as the declaration (and, for a built-in card, its data) is available.
 */
import { computed, getCurrentInstance, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useUiScale } from '@/composables/useUiScale'
import { isDarkTheme } from '@/utils/themeMeta'
import { renderersEpoch, renderersLoaded, getCardSpec, loadRenderers } from '@/utils/renderers'
import { invalidateCardDecisions } from '@/utils/cardDecisions'
import { appDataScope, bumpDataRevision, useDataRefresh } from '@/composables/useDataRevision'
import { cardIconFor } from '@/utils/icons'
import { cardHasCapability, createCardCapabilities } from '@/utils/cardCapabilities'
import { loadCardModule, type CardContext, type CardModule } from '@/utils/cardModule'
import { createAppTransport } from '@/utils/appTransport'
import { builtinCardFor, type BuiltinCardContext, type BuiltinTaskEntry } from '@/utils/builtinCards'

interface CardBlock {
  id?: string
  name?: string
  input?: Record<string, unknown>
  text?: string
  summary?: string
  [key: string]: unknown
}

const props = defineProps<{
  block: CardBlock
  sessionId?: string
  readOnly?: boolean
  /**
   * This card's task data (one `blockTasks` entry), for the built-in task
   * card. The platform fetches it in batch after the turn settles, so it
   * arrives after the block does — hence the prop plus the watcher below.
   */
  taskEntry?: BuiltinTaskEntry | null
  getAgentBackend?: (agentId: string) => string
  getAgentName?: (agentId: string) => string
  getAgentAvatar?: (agentId: string) => string
  /**
   * Draw the body alone, with no title bar and no fold control: the host is
   * then the body of the detail drawer, whose own header already carries the
   * shell (icon, name, summary, status, duration).
   */
  bodyOnly?: boolean
}>()

const emit = defineEmits<{
  (e: 'task-card-click', id: number): void
  (e: 'open-app', appId: string): void
}>()

const { t, locale } = useI18n()
const uiScale = useUiScale()
/** Captured during setup: `getCurrentInstance()` is empty in later callbacks. */
const hostInstance = getCurrentInstance()

const specsReady = ref(renderersLoaded())
const specsVersion = ref(0)
const failed = ref(false)
const mounted = ref(false)
const hostRef = ref<HTMLElement | null>(null)
const containerRef = ref<HTMLElement | null>(null)

let cleanup: (() => void) | void
let observer: IntersectionObserver | null = null
let visible = true
let visibleListeners: Array<(v: boolean) => void> = []
let themeListeners: Array<(theme: 'dark' | 'light') => void> = []
let mountToken = 0

const action = computed(() => String(props.block.name || ''))
const appSpec = computed(() => {
  void specsVersion.value
  void renderersEpoch.value
  return getCardSpec(action.value)
})
/** The platform's own declaration for this tag, if it has one. */
const builtinSpec = computed(() => builtinCardFor(action.value))
/**
 * Built-in cards are drawn by the platform: no app directory, no module file,
 * nothing to fetch. An app that declares the same tag still wins (the plan's
 * 「解析与优先级」), so this only takes over when the tag belongs to no app.
 */
const isBuiltin = computed(() => !!builtinSpec.value && (!appSpec.value || appSpec.value.app === 'builtin'))
/** The declaration in force, whichever side it came from. */
const spec = computed(() => (isBuiltin.value ? builtinSpec.value : appSpec.value))
const title = computed(() => String(props.block.summary || '') || spec.value?.title || action.value)
const cardIcon = computed(() => cardIconFor(spec.value?.icon))
const cardId = computed(() => String(props.block.id || ''))
const fallbackText = computed(() => String(props.block.text || action.value))

const themeId = ref<string>(
  typeof document === 'undefined' ? 'light' : document.documentElement.dataset.theme || 'light',
)
const themeBase = computed(() => (isDarkTheme(themeId.value) ? 'dark' : 'light'))

const transport = createAppTransport({
  appId: () => spec.value?.app || '',
  kind: () => spec.value?.kind || '',
  locale: () => locale.value,
})

/**
 * What a built-in card's `mount` gets. Separate from `CardContext` on purpose:
 * a built-in card has no app, no capabilities and no backend bridge — it is a
 * platform component, so it only gets its own data plus the chat helpers it
 * needs (agent lookup and the jump action).
 */
function buildBuiltinContext(): BuiltinCardContext {
  return {
    data: (props.block.input || {}) as Record<string, unknown>,
    taskEntry: props.taskEntry || {},
    getAgentBackend: props.getAgentBackend || (() => ''),
    getAgentName: props.getAgentName || (() => ''),
    getAgentAvatar: props.getAgentAvatar || (() => ''),
    select: (taskId: number) => {
      if (Number.isFinite(taskId)) emit('task-card-click', taskId)
    },
    // Lend our app context: a component tree mounted with `render()` gets an
    // empty one, so `useI18n()` inside the card would throw.
    appContext: hostInstance?.appContext,
  }
}

function buildContext(): CardContext {
  const details = (props.block.input || {}) as Record<string, unknown>
  return {
    app: spec.value?.app || '',
    kind: spec.value?.kind || '',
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
    capabilities: createCardCapabilities(
      { readCard, request: transport.request, invoke: transport.invoke },
      (name) => cardHasCapability(getCardSpec(action.value)?.capabilities, name),
    ),
    host: {
      readCard: readCard,
      request: transport.request,
      invoke: transport.invoke,
      open: (target) => {
        if (target.app) {
          emit('open-app', String(target.app))
          return
        }
        if (target.tab !== 'tasks' || target.id == null) return
        // The task UI keys its lookup by number; a string id silently misses
        // and the detail page reports "task not found".
        const id = typeof target.id === 'number' ? target.id : Number(target.id)
        if (Number.isFinite(id)) emit('task-card-click', id)
      },
      isVisible: () => visible,
      onVisible: (fn) => {
        visibleListeners.push(fn)
        return () => {
          visibleListeners = visibleListeners.filter((x) => x !== fn)
        }
      },
      act: act,
      // 卡片改了应用的数据（完成一条待办等）：告诉同一个应用的其它视图
      // （左栏页面）重新取数。数据在应用后端，平台只转发"变了"这件事。
      dataChanged: () => {
        const id = spec.value?.app || ''
        if (id) bumpDataRevision(appDataScope(id))
      },
      // 反过来：AI 或左栏页面改了数据，卡片也重取一次（否则卡片上的状态
      // 会一直停在打开那一刻）。
      onDataChange: (fn: () => void) => {
        const id = spec.value?.app || ''
        if (!id || typeof fn !== 'function') return () => {}
        return useDataRefresh([appDataScope(id), 'project'], fn)
      },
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

async function act(verb: string, payload?: Record<string, unknown>): Promise<void> {
  if (props.readOnly || !props.sessionId || !cardId.value) return
  const resp = await fetch('/api/cards/act', {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', 'X-Locale': locale.value },
    body: JSON.stringify({
      sessionId: props.sessionId,
      cardId: cardId.value,
      action: action.value,
      title: title.value,
      verb,
      payload: payload || {},
    }),
  })
  if (!resp.ok) throw new Error(`HTTP ${resp.status}`)
  invalidateCardDecisions(props.sessionId)
}


function cardRecordID(): unknown {
  const s = spec.value
  return (props.block.input || {})[s?.idField || 'id']
}

async function readCard(): Promise<unknown> {
  const s = spec.value
  if (!s) throw new Error('card app is not installed')
  const id = cardRecordID()
  if (s.readPath) {
    return transport.request('GET', s.readPath.replace('{{id}}', encodeURIComponent(String(id))))
  }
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
    if (isBuiltin.value) {
      // The module is already in the bundle: nothing to fetch, mount it now.
      const builtin = builtinSpec.value
      if (!builtin) throw new Error('built-in card has no mount()')
      cleanup = builtin.mount(el, buildBuiltinContext())
    } else {
      const version = s.version ? `?v=${encodeURIComponent(s.version)}` : ''
      const mod: CardModule = await loadCardModule(
        `/api/apps/${encodeURIComponent(s.app)}/ui/${s.entry || 'card.js'}${version}`,
      )
      if (token !== mountToken) return
      if (typeof mod.mount !== 'function') throw new Error('card module has no mount()')
      cleanup = mod.mount(el, buildContext())
    }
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

function onTasksChanged(): void {
  // Only cards fed by the task list depend on it; every other card must not
  // remount on every task-list poll.
  if (spec.value?.dataSource !== 'task') return
  unmountModule()
  void nextTick(() => void mountModule())
}

function onThemeChange(ev: Event): void {
  const detail = (ev as CustomEvent<string>).detail
  themeId.value = typeof detail === 'string' && detail
    ? detail
    : document.documentElement.dataset.theme || 'light'
  for (const fn of themeListeners) fn(themeBase.value)
}

// The spec list is fetched asynchronously. A card rendered before it arrives
// must mount once the declaration shows up, or it would sit on "loading"
// forever.
watch(spec, (s) => {
  if (!s) {
    unmountModule()
    return
  }
  if (!mounted.value && !failed.value) {
    void nextTick(() => void mountModule())
  }
})

// A newly installed or edited card app invalidates the declarations. Reload
// them and re-mount the card with the new module.
watch(renderersEpoch, () => {
  void loadRenderers().then(() => {
    specsReady.value = true
    specsVersion.value++
    if (spec.value) {
      unmountModule()
      void nextTick(() => void mountModule())
    }
  })
})

// Locale changes alter the module's copy; re-mounting is cheap and keeps the
// module contract free of a translator.
watch(locale, () => {
  if (spec.value) {
    unmountModule()
    void nextTick(() => void mountModule())
  }
})

// A built-in card's data is fetched in batch after the turn settles and then
// kept fresh by the task poller: the entry arrives (and changes) after the
// block does, so re-mount or the card stays on "加载中" forever. Only built-in
// cards read this prop — an app module fetches its own data through readCard().
watch(() => props.taskEntry, () => {
  if (!isBuiltin.value) return
  unmountModule()
  void nextTick(() => void mountModule())
}, { deep: true })

onMounted(() => {
  window.addEventListener('clawbench-theme-change', onThemeChange)
  window.addEventListener('clawbench-tasks-changed', onTasksChanged)
  if (spec.value && !props.readOnly) {
    void nextTick(() => void mountModule())
  }
  if (!specsReady.value) {
    void loadRenderers().then(() => {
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
  window.removeEventListener('clawbench-tasks-changed', onTasksChanged)
  observer?.disconnect()
  observer = null
  unmountModule()
})
</script>

<style scoped>
.card-host {
  overflow: hidden;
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
