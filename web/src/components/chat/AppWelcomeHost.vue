<template>
  <!-- The default card stays visible until the module is ready, so the first
       screen is never blank while the file loads. A failed load simply leaves
       it in place. -->
  <div class="app-welcome" :class="{ 'is-fallback': !ready }">
    <div v-if="!ready" class="app-welcome-fallback"><slot /></div>
    <div v-show="ready" ref="mountEl" class="app-welcome-body"></div>
  </div>
</template>

<script setup lang="ts">
/**
 * Hosts the welcome page an app declared for one of its agents.
 *
 * It is the empty-state sibling of `CardHost`: same module contract, same
 * transport, same trust model. The differences are the context (an agent
 * instead of a card record) and the fallback (the platform's default welcome
 * card, passed in as the default slot).
 *
 * Layout: the outer box owns the scroll and the width cap; the module only
 * fills the inner box. That keeps a page from resizing the chat panel, while
 * still letting it be taller than the viewport.
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useUiScale } from '@/composables/useUiScale'
import { isDarkTheme } from '@/utils/themeMeta'
import { loadAppModule, type WelcomeContext } from '@/utils/cardModule'
import { createAppTransport } from '@/utils/appTransport'
import { createCardCapabilities, cardHasCapability } from '@/utils/cardCapabilities'
import { appDataScope, bumpDataRevision, useDataRefresh } from '@/composables/useDataRevision'
import { injectChatInput } from '@/utils/chatInputInjection'
import type { AgentWelcomeRef } from '@/utils/appWelcome'

const props = defineProps<{
  welcome: AgentWelcomeRef
  agent: { id: string; name: string; description: string }
}>()

const emit = defineEmits<{
  (e: 'open-app', appId: string): void
}>()

const { locale } = useI18n()
const uiScale = useUiScale()

const ready = ref(false)
const mountEl = ref<HTMLElement | null>(null)

const themeId = ref<string>(
  typeof document === 'undefined' ? 'light' : document.documentElement.dataset.theme || 'light',
)
const themeBase = computed(() => (isDarkTheme(themeId.value) ? 'dark' : 'light'))

let cleanup: (() => void) | void
let token = 0
let themeListeners: Array<(theme: 'dark' | 'light') => void> = []

const moduleUrl = computed(() => {
  const version = props.welcome.version ? `?v=${encodeURIComponent(props.welcome.version)}` : ''
  // Encode per segment: the manifest guarantees the path stays inside the app
  // but not that a segment has no "#", "?" or space, which would otherwise
  // truncate or reshape the URL.
  const entry = props.welcome.entry.split('/').map(encodeURIComponent).join('/')
  return `/api/apps/${encodeURIComponent(props.welcome.appId)}/ui/${entry}${version}`
})

const transport = createAppTransport({
  appId: () => props.welcome.appId,
  kind: () => props.welcome.kind,
  locale: () => locale.value,
})

function buildContext(): WelcomeContext {
  return {
    app: props.welcome.appId,
    kind: props.welcome.kind,
    agent: {
      id: props.agent.id,
      key: props.welcome.agentKey,
      name: props.agent.name,
      description: props.agent.description,
    },
    theme: themeBase.value,
    locale: locale.value,
    uiScale: uiScale.value,
    capabilities: createCardCapabilities(
      {
        // A welcome page has no card record behind it. Reading one is a module
        // bug, and saying so is better than returning a fake empty record.
        readCard: () => Promise.reject(new Error('a welcome page has no card record')),
        request: transport.request,
        invoke: transport.invoke,
      },
      (name) => cardHasCapability(props.welcome.capabilities, name),
    ),
    host: {
      request: transport.request,
      invoke: transport.invoke,
      open: (target) => {
        if (target.app) emit('open-app', String(target.app))
      },
      isVisible: () => true,
      onVisible: (fn) => {
        // The host only mounts while the empty state is on screen, so it is
        // always visible here. Calling back immediately matches CardHost.
        fn(true)
        return () => {}
      },
      dataChanged: () => bumpDataRevision(appDataScope(props.welcome.appId)),
      onDataChange: (fn) => {
        if (typeof fn !== 'function') return () => {}
        return useDataRefresh([appDataScope(props.welcome.appId), 'project'], fn)
      },
      onTheme: (fn) => {
        themeListeners.push(fn)
        fn(themeBase.value)
        return () => {
          themeListeners = themeListeners.filter((x) => x !== fn)
        }
      },
      injectChat: (text, files) => injectChatInput(text, files),
    },
  }
}

function clearModule(): void {
  if (typeof cleanup === 'function') {
    try {
      cleanup()
    } catch {
      // A failing cleanup must not break the chat.
    }
  }
  cleanup = undefined
  if (mountEl.value) mountEl.value.textContent = ''
}

/** A slow network must not leave the empty state blank forever. */
function withTimeout<T>(p: Promise<T>, ms: number): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('welcome module timed out')), ms)
    p.then(
      (v) => {
        clearTimeout(timer)
        resolve(v)
      },
      (e) => {
        clearTimeout(timer)
        reject(e)
      },
    )
  })
}

async function mountModule(): Promise<void> {
  const mine = ++token
  try {
    const mod = await withTimeout(loadAppModule<WelcomeContext>(moduleUrl.value), 8000)
    if (mine !== token) return
    if (!mod || typeof mod.mount !== 'function') throw new Error('welcome module has no mount()')
    // Only the FIRST mount starts from the default card. A re-mount (theme,
    // locale, scale, app upgrade) keeps the current page on screen until the
    // new module is ready, so the fallback never flashes on every change.
    if (!ready.value) {
      ready.value = true
      await nextTick()
    }
    if (mine !== token) return
    const el = mountEl.value
    if (!el) throw new Error('welcome container is missing')
    clearModule()
    el.textContent = ''
    cleanup = mod.mount(el, buildContext())
  } catch {
    if (mine !== token) return
    // First load failed: show the default card. A re-mount that failed after a
    // successful mount also falls back — an empty box would be worse.
    clearModule()
    ready.value = false
  }
}

function onThemeChange(ev: Event): void {
  const detail = (ev as CustomEvent<string>).detail
  themeId.value = typeof detail === 'string' && detail
    ? detail
    : document.documentElement.dataset.theme || 'light'
  for (const fn of themeListeners) fn(themeBase.value)
}

// A different agent (or a reinstalled app with a new entry) is a different
// page: tear the old one down instead of showing agent A's content under
// agent B's name.
watch(
  () => `${props.welcome.appId}|${props.welcome.entry}|${props.welcome.version}|${props.welcome.agentKey}|${props.agent.id}`,
  () => void mountModule(),
)

// Theme, locale and scale change the copy and the geometry. Re-mounting is
// cheap and keeps the module contract free of translators.
watch([themeBase, locale, uiScale], () => void mountModule())

onMounted(() => {
  window.addEventListener('clawbench-theme-change', onThemeChange)
  void mountModule()
})

onBeforeUnmount(() => {
  token++
  window.removeEventListener('clawbench-theme-change', onThemeChange)
  themeListeners = []
  clearModule()
})
</script>

<style scoped>
/* The scroll lives here, not in the module: a page taller than the pane must
   stay reachable, and a page that fits must sit in the middle. `margin: auto`
   on the inner box does both — it centres while there is room and collapses
   to 0 when there is not. `justify-content: center` would clip the top. */
.app-welcome {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow-y: auto;
  padding: var(--space-4);
}

.app-welcome-fallback {
  flex: 1;
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.app-welcome-body {
  margin: auto;
  width: min(100%, calc(560 * var(--dp)));
}
</style>
