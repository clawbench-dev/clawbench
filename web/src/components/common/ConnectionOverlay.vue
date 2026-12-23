<template>
  <Teleport to="body">
    <Transition name="overlay-fade">
      <!-- Hidden while the switch-server dialog is open: ModalDialog teleports
           to <body> and paints below this mask (--z-popover), so the mask is
           dismissed instead of trying to out-stack it. -->
      <div v-if="mode && !switchOpen" class="connection-overlay">
        <!-- Desktop frameless shell only: the mask covers the header, whose
             right edge carries the window controls, so without this the client
             cannot be minimized, maximized or closed while a reconnect is in
             flight. Same corner, same cluster and same hover as the header's
             own controls — it reads as those buttons, still reachable, not as
             a second UI. macOS keeps its traffic lights outside the masked
             area and shows nothing. -->
        <div v-if="hasCustomControls" class="connection-overlay__controls">
          <button
            type="button"
            class="connection-overlay__control"
            :title="t('appHeader.windowMinimize')"
            :aria-label="t('appHeader.windowMinimize')"
            @click="minimizeWindow"
          >
            <Minus :size="14" />
          </button>
          <button
            type="button"
            class="connection-overlay__control"
            :title="isMaximized ? t('appHeader.windowRestore') : t('appHeader.windowMaximize')"
            :aria-label="isMaximized ? t('appHeader.windowRestore') : t('appHeader.windowMaximize')"
            @click="toggleMaximizeWindow"
          >
            <!-- Hand-drawn to match AppHeader's cluster (lucide's Square sits
                 on a rounder, smaller box than the OS glyphs). -->
            <svg v-if="isMaximized" class="connection-overlay__glyph" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
              <rect x="8" y="8" width="14" height="14" rx="1.5" />
              <path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2" />
            </svg>
            <svg v-else class="connection-overlay__glyph" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
              <rect x="4" y="4" width="16" height="16" rx="1.5" />
            </svg>
          </button>
          <button
            type="button"
            class="connection-overlay__control connection-overlay__control--close"
            :title="t('appHeader.windowClose')"
            :aria-label="t('appHeader.windowClose')"
            @click="closeWindow"
          >
            <X :size="14" />
          </button>
        </div>
        <div class="connection-overlay__content">
          <Server :size="40" class="connection-overlay__icon" />
          <LoadingIndicator class="connection-overlay__spinner" size="lg" inline />
          <div class="connection-overlay__text">{{ overlayText }}</div>
          <!-- The mask covers the header's server button, so a reconnect that
               never succeeds would leave the user with no way to reach another
               server. This is the escape hatch. -->
          <button
            v-if="mode === 'reconnect'"
            type="button"
            class="connection-overlay__switch"
            @click="switchOpen = true"
          >
            <ArrowLeftRight :size="14" />
            <span>{{ t('login.switchServer') }}</span>
          </button>
        </div>
      </div>
    </Transition>

    <ServerSwitchDialog
      :open="switchOpen"
      @close="switchOpen = false"
      @logout="handleLogout"
    />
  </Teleport>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { ArrowLeftRight, Minus, Server, X } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { useConnectionOverlay } from '@/composables/useConnectionOverlay'
import { useWindowControls } from '@/composables/useWindowControls'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import ServerSwitchDialog from '@/components/common/ServerSwitchDialog.vue'
import { getNative } from '@/utils/clawbenchNative'

const { t } = useI18n()
const { mode } = useConnectionOverlay()
// Same host-gated answer the header uses, so the cluster can never appear over
// a window that still has a native title bar (macOS, web, Android).
const {
  hasCustomControls,
  isMaximized,
  minimize: minimizeWindow,
  toggleMaximize: toggleMaximizeWindow,
  close: closeWindow,
} = useWindowControls()

const switchOpen = ref(false)

const overlayText = computed(() =>
  mode.value === 'restart'
    ? t('settings.restartingPleaseWait')
    : t('systemResources.overlayReconnecting'),
)

function handleLogout() {
  switchOpen.value = false
  const native = getNative()
  if (native?.showServerDialog) {
    native.showServerDialog()
  } else {
    window.location.href = '/login'
  }
}
</script>

<style scoped>
.connection-overlay {
  position: fixed;
  inset: 0;
  z-index: var(--z-popover);
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(0, 0, 0, 0.45);
  backdrop-filter: blur(calc(4 * var(--dp)));
  -webkit-backdrop-filter: blur(calc(4 * var(--dp)));
}

.connection-overlay__content {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-8);
  padding: calc(40 * var(--dp)) calc(48 * var(--dp));
  border-radius: var(--radius-lg);
  background: var(--bg-primary);
  box-shadow: var(--shadow-md);
}

/* Same geometry and hover as the header's window-control cluster (34×32dp
   cells, red hover on close only), so the muscle memory carries over to the
   buttons that replace it. */
.connection-overlay__controls {
  position: absolute;
  top: 0;
  right: 0;
  display: flex;
  background: color-mix(in srgb, var(--text-primary) 10%, var(--bg-secondary));
  border-radius: 0 0 0 var(--radius-sm);
  overflow: hidden;
}

.connection-overlay__control {
  width: calc(34 * var(--dp));
  height: calc(32 * var(--dp));
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 0;
  border: none;
  background: transparent;
  color: var(--text-secondary);
  cursor: default;
  transition: background var(--duration-fast) ease, color var(--duration-fast) ease;
}

.connection-overlay__glyph {
  flex: 0 0 auto;
}

@media (hover: hover) {
  .connection-overlay__control:hover {
    background: var(--bg-secondary);
    color: var(--text-primary);
  }
  .connection-overlay__control--close:hover {
    background: var(--color-red, #ef4444);
    color: #fff;
  }
}

.connection-overlay__control:active {
  background: color-mix(in srgb, var(--text-primary) 22%, var(--bg-secondary));
}

.connection-overlay__control--close:active {
  background: var(--color-red, #ef4444);
  color: #fff;
}

.connection-overlay__icon {
  color: var(--accent-color);
}

.connection-overlay__text {
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
  white-space: nowrap;
}

.connection-overlay__switch {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-3);
  height: calc(34 * var(--dp));
  padding: 0 var(--space-7);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
  background: var(--bg-tertiary);
  color: var(--text-primary);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  cursor: pointer;
  transition:
    background var(--duration-base) ease,
    border-color var(--duration-base) ease;
}

.connection-overlay__switch:hover {
  background: var(--bg-elevated);
  border-color: var(--accent-color);
}

.connection-overlay__switch:active {
  transform: scale(0.96);
}

/* Fade transition (teleported to body) */
.overlay-fade-enter-active,
.overlay-fade-leave-active {
  transition: opacity var(--duration-slow) ease;
}
.overlay-fade-enter-from,
.overlay-fade-leave-to {
  opacity: 0;
}
</style>
