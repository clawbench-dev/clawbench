<template>
  <div class="tool-render-host" :data-tool-render-binding="render.binding" :data-tool-render-part="part || 'input'">
    <!-- The module could not be loaded or threw: the body falls back to what
         the platform would have drawn anyway (the JSON fallback HTML the host
         passed in), never to an empty box. The shell around the body — and the
         source line — stays the platform's. -->
    <div v-if="failed" class="tool-render-fallback" data-tool-render-fallback v-html="fallbackHtml"></div>
    <div ref="mountRef" class="tool-render-mount"></div>
  </div>
</template>

<script setup lang="ts">
/**
 * The body of a tool call — the ONE mount path for built-in declarations and
 * app-declared modules alike.
 *
 * Two places mount this: the message stream (an `inline` card's body) and the
 * detail drawer (an `expand` call's input and output bodies). What it draws is
 * the module's own content — the shell (icon, name, summary, status, duration,
 * the source badge) is the platform's, drawn by the caller, and the module is
 * never asked to draw a checkmark.
 *
 * Built-in declarations mount synchronously through their HTML string adapter;
 * app modules load asynchronously through the shared loader. A module failing
 * is not a silent event: the mount point is emptied, the fallback shows, and
 * one `appLog.w` line names the binding and the error. The module cache in
 * `cardModule.ts` drops failed loads, so a fixed module works on the next
 * render without a page reload.
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useUiScale } from '@/composables/useUiScale'
import { isDarkTheme } from '@/utils/themeMeta'
import { cardHasCapability, createCardCapabilities } from '@/utils/cardCapabilities'
import { createAppTransport } from '@/utils/appTransport'
import { appLog } from '@/utils/appLog'
import { appDataScope, bumpDataRevision, useDataRefresh } from '@/composables/useDataRevision'
import { verifyToolOutputAnnotations } from '@/utils/toolRenderKit.ts'
import { useHostApps } from '@/composables/useHostApps'
import type { ResolvedToolRenderer } from '@/utils/renderers'
import type { ToolRenderCtx, ToolRenderItem } from '@/utils/renderModuleTypes'

const TAG = 'ToolRenderHost'

const props = defineProps<{
  /** The app declaration in force, straight from `resolveToolRender`. */
  render: ResolvedToolRenderer
  /** The tool call, as the module sees it (`ctx.item`). */
  item: ToolRenderItem
  /** What to show when the module cannot draw: the tool's fallback HTML. */
  fallbackHtml?: string
  /** Which half of a built-in tool's body this host mounts (design: output). */
  part?: 'input' | 'output'
}>()

const emit = defineEmits<{ (e: 'open-app', appId: string): void }>()

const { locale } = useI18n()
const uiScale = useUiScale()
const { apps } = useHostApps()

/**
 * The declaring app's manifest entry.
 *
 * `_renderers` carries what the chat needs to *find* a renderer (binding, app,
 * presentation, entry) but not the app's kind or declared capabilities, so both
 * come from the installed-app list — the same declaration the card host checks.
 * Before /api/apps has answered this is null: the capability bridge then allows
 * nothing (fail closed), and the watcher below remounts the module the moment
 * the answer lands, so a module that asked too early is not left broken.
 */
const declaringApp = computed(() => apps.value.find((a) => a.id === props.render.app) || null)

const failed = ref(false)
const mountRef = ref<HTMLElement | null>(null)

const themeId = ref<string>(
  typeof document === 'undefined' ? 'light' : document.documentElement.dataset.theme || 'light',
)
const themeBase = computed<'dark' | 'light'>(() => (isDarkTheme(themeId.value) ? 'dark' : 'light'))

let cleanup: (() => void) | void
let mountToken = 0
let visible = true
let visibleListeners: Array<(v: boolean) => void> = []
let themeListeners: Array<(theme: 'dark' | 'light') => void> = []

const transport = createAppTransport({
  appId: () => props.render.app,
  kind: () => declaringApp.value?.kind || '',
  locale: () => locale.value,
})

/**
 * A tool call has no card record behind its id, so the card-only verbs throw
 * with a clear message rather than pretending to work: `readCard` (→
 * `capabilities.readRecord()`) and `act` (a card action is recorded against a
 * card block's id, which a tool block does not have).
 */
function readCard(): Promise<unknown> {
  return Promise.reject(new Error('readCard is not available to a tool renderer'))
}

function act(): Promise<void> {
  return Promise.reject(new Error('act is not available to a tool renderer'))
}

function answer(): Promise<void> {
  return Promise.reject(new Error('answer is not available to a tool renderer'))
}

function buildContext(): ToolRenderCtx {
  return {
    source: props.render.source,
    app: props.render.app,
    appKind: (declaringApp.value?.kind || '') as ToolRenderCtx['appKind'],
    binding: props.render.binding,
    item: { ...props.item, kind: 'tool' },
    theme: themeBase.value,
    locale: locale.value,
    uiScale: uiScale.value,
    capabilities: createCardCapabilities(
      { readCard, request: transport.request, invoke: transport.invoke },
      (name) => cardHasCapability(declaringApp.value?.capabilities, name),
    ),
    host: {
      readCard,
      request: transport.request,
      invoke: transport.invoke,
      open: (target) => {
        if (target?.app) emit('open-app', String(target.app))
      },
      isVisible: () => visible,
      onVisible: (fn) => {
        visibleListeners.push(fn)
        return () => {
          visibleListeners = visibleListeners.filter((x) => x !== fn)
        }
      },
      act,
      answer,
      // Same relay the card host uses: the app's other views refetch when this
      // module changed its data, and this module refetches when they did.
      dataChanged: () => {
        const id = props.render.app
        if (id) bumpDataRevision(appDataScope(id))
      },
      onDataChange: (fn) => {
        const id = props.render.app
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

async function mountModule(): Promise<void> {
  const el = mountRef.value
  const mount = props.part === 'output' ? props.render.mountOutput : props.render.mount
  if (!el || typeof mount !== 'function') return
  const token = ++mountToken
  failed.value = false
  el.textContent = ''
  try {
    const result = mount(el, buildContext())
    if (result && typeof (result as Promise<unknown>).then === 'function') {
      const resolved = await (result as Promise<void | (() => void)>)
      if (token !== mountToken) {
        // Unmounted (or remounted) while the module was still loading: run the
        // cleanup the module just handed back instead of leaking it.
        if (typeof resolved === 'function') {
          try { resolved() } catch { /* a failing cleanup must not break the chat */ }
        }
        return
      }
      cleanup = resolved
    } else {
      cleanup = result as void | (() => void)
      if (token !== mountToken) return
    }
    // The adapter has already collected what it annotated; verification runs
    // once the nodes are actually in the DOM (same contract as the string path).
    verifyToolOutputAnnotations(props.part === 'output' ? 'output' : 'input', el)
  } catch (err) {
    if (token !== mountToken) return
    // A module that threw halfway may have left nodes behind.
    el.textContent = ''
    failed.value = true
    // Silent failure is not allowed: name the declaration that broke.
    appLog.w(TAG, `tool renderer failed: binding=${props.render.binding} app=${props.render.app}`, err)
    // The fallback HTML may carry annotations collected by the caller's
    // formatToolInput / formatToolOutput call; verify once it is in the DOM.
    void nextTick(() => {
      const container = (el.closest('.tool-render-host') as HTMLElement | null) || el
      verifyToolOutputAnnotations(props.part === 'output' ? 'output' : 'input', container)
    })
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
  failed.value = false
  visibleListeners = []
  if (mountRef.value) mountRef.value.textContent = ''
}

function remount(): void {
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

// The tool call's own data moving (a streamed output line, the lazy detail
// fetch landing) is what the module draws: remount so it redraws with the new
// value, the same way a card remounts when its data changes.
watch(() => props.item, remount, { deep: true })
// Locale / scale / theme change the module's copy and geometry.
watch(locale, remount)
watch(uiScale, remount)
// The declaring app's declaration (kind, capabilities) arriving or changing.
watch(() => declaringApp.value?.kind, remount)
watch(() => declaringApp.value?.capabilities, remount, { deep: true })
// A different declaration taking over (another app installed, or this one
// switched off) means a different module: remount from scratch.
watch(() => props.render.binding, remount)
// The same resolved entry can switch from input body to result body.
watch(() => props.part, remount)

onMounted(() => {
  window.addEventListener('clawbench-theme-change', onThemeChange)
  // Mount in the same lifecycle tick: built-in adapters are synchronous, so
  // their body is already present for the first render's nextTick observers
  // (ask-state restore, annotation verification).
  void mountModule()
})

onBeforeUnmount(() => {
  window.removeEventListener('clawbench-theme-change', onThemeChange)
  unmountModule()
})
</script>

<style scoped>
.tool-render-host {
  min-width: 0;
}

.tool-render-mount {
  min-width: 0;
}

.tool-render-fallback {
  min-width: 0;
}
</style>
