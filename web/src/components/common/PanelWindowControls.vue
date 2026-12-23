<template>
  <!--
    Window controls for the left column: minimize (hide the panel) and
    maximize/restore (give the panel the whole width). They live in the panel's
    own title bar (PanelTitleBar) — a row of its own above the panel header, so
    a drill-down page that replaces the header cannot cover them and no header
    has to reserve a corner for them. There is deliberately no close button:
    closing the panel is what minimize does.

    Wide screens only: on a single-column layout there is no second pane to
    hide or maximize.
  -->
  <div v-if="isWideScreen" class="panel-window-controls">
    <button
      class="panel-control"
      type="button"
      :title="t('nav.minimizePanel')"
      :aria-label="t('nav.minimizePanel')"
      @click.stop="minimizeLeftPanel"
    >
      <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round"><path d="M5 12h14" /></svg>
    </button>
    <button
      class="panel-control"
      type="button"
      :title="chatCollapsed ? t('nav.restorePanel') : t('nav.maximizePanel')"
      :aria-label="chatCollapsed ? t('nav.restorePanel') : t('nav.maximizePanel')"
      @click.stop="toggleChatPane"
    >
      <!-- Hand-drawn to match the desktop shell's window cluster (AppHeader):
           lucide's Square sits on a rounder, smaller box than the OS glyphs. -->
      <svg v-if="chatCollapsed" width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">
        <rect x="8" y="8" width="14" height="14" rx="1.5" />
        <path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2" />
      </svg>
      <svg v-else width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">
        <rect x="4" y="4" width="16" height="16" rx="1.5" />
      </svg>
    </button>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import {
  getWideScreenState,
  minimizeLeftPanel,
  toggleChatPane,
} from '@/composables/useWideScreenLayout'

const { t } = useI18n()
const { isWideScreen, chatCollapsed } = getWideScreenState()
</script>

<style scoped>
/* In flow at the right end of the title bar's grid — no absolute positioning,
   so nothing can be drawn over or under it. */
.panel-window-controls {
  justify-self: end;
  display: flex;
  flex: none;
  user-select: none;
}

/* Small by design: the bar is only 26dp tall and holds two glyphs, so the hit
   box is a 20dp cell with a hair of air around the bar's edges. */
.panel-control {
  width: calc(20 * var(--dp));
  height: calc(var(--panel-title-bar-height) - calc(6 * var(--dp)));
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 0;
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
  transition: background var(--duration-fast), color var(--duration-fast);
}

.panel-control svg {
  flex: 0 0 auto;
}

@media (hover: hover) {
  .panel-control:hover {
    background: color-mix(in srgb, var(--text-primary) 10%, transparent);
    color: var(--text-primary);
  }
}

.panel-control:active {
  background: color-mix(in srgb, var(--text-primary) 18%, transparent);
}
</style>
