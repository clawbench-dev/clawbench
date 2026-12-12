<template>
  <!-- One market result. Desktop: icon · name/meta · installs · action. Phone:
       the same three blocks stacked, the action becomes a "⋯" menu so a row
       never carries two buttons side by side. -->
  <div
    class="market-row"
    :class="{ 'is-installed': installed, 'is-updatable': !!update }"
    role="button"
    tabindex="0"
    :data-item-id="item.id"
    @click="open"
    @keydown.enter.prevent="open"
    @keydown.space.prevent="open"
  >
    <div class="market-row__icon" aria-hidden="true">{{ initial }}</div>

    <div class="market-row__main">
      <div class="market-row__line">
        <span class="market-row__name">{{ item.name }}</span>
        <span v-if="item.verified" class="market-badge market-badge--ok" :title="t('settings.items.marketVerified')">
          <ShieldCheck :size="10" />
          <span class="market-badge__text">{{ t('settings.items.marketVerified') }}</span>
        </span>
        <span v-if="installed" class="market-badge" data-installed>{{ t('settings.items.marketInstalled') }}</span>
        <span v-if="update" class="market-badge market-badge--warn" data-updatable>
          <!-- Skills carry a content hash, not a version: an empty latest_version
               is the "content changed" case, not a formatting bug. -->
          {{ update.latest_version
            ? t('settings.items.marketUpdateAvailable', { version: update.latest_version })
            : t('settings.items.marketUpdateAvailableNoVersion') }}
        </span>
        <span v-if="item.publisher" class="market-row__publisher">{{ item.publisher }}</span>
        <span v-if="sourceName" class="market-row__source">· {{ sourceName }}</span>
      </div>
      <div class="market-row__desc">{{ item.description }}</div>
    </div>

    <div class="market-row__side">
      <span v-if="item.installs > 0" class="market-row__installs">{{ installsLabel }}</span>
      <span v-if="item.version" class="market-row__version">v{{ item.version }}</span>
      <div class="market-row__desktop-actions">
        <button type="button" class="fbtn market-row__view" :disabled="installed" @click.stop="open">
          {{ installed ? t('settings.items.marketInstalled') : t('settings.items.marketView') }}
        </button>
      </div>
      <button
        ref="menuBtn"
        type="button"
        class="market-row__menu-btn"
        :title="t('settings.items.marketRowMenu')"
        :aria-label="t('settings.items.marketRowMenu')"
        data-row-menu
        @click.stop="toggleMenu"
      >
        <Ellipsis :size="16" />
      </button>
    </div>

    <PopupMenu :show="menuOpen" :target-element="menuBtn" :max-width="200" @update:show="menuOpen = $event">
      <button type="button" class="market-row__menu-item" data-menu-open @click.stop="open">
        <Info :size="13" />
        {{ t('settings.items.marketView') }}
      </button>
      <button
        type="button"
        class="market-row__menu-item"
        :disabled="installed"
        data-menu-install
        @click.stop="onMenuInstall"
      >
        <Download :size="13" />
        {{ installed ? t('settings.items.marketInstalled') : t('settings.items.marketInstall') }}
      </button>
    </PopupMenu>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Download, Info, Ellipsis, ShieldCheck } from 'lucide-vue-next'
import PopupMenu from '@/components/common/PopupMenu.vue'
import '@/assets/modal-footer-btn.css'
import type { MarketItem, MarketUpdate } from '@/composables/useMarkets'

const props = defineProps<{
  item: MarketItem
  installed: boolean
  sourceName: string
  update: MarketUpdate | null
}>()

const emit = defineEmits<{
  (e: 'open'): void
  (e: 'install'): void
}>()

const { t } = useI18n()

const menuBtn = ref<HTMLElement | null>(null)
const menuOpen = ref(false)

const initial = computed(() => (props.item.icon || props.item.name || '?').slice(0, 1).toUpperCase())

/** Compact download count: 1.2M · 12k · 345. */
const installsLabel = computed(() => {
  const n = props.item.installs
  if (!Number.isFinite(n) || n <= 0) return ''
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1).replace(/\.0$/, '')}M`
  if (n >= 1_000) return `${(n / 1_000).toFixed(1).replace(/\.0$/, '')}k`
  return String(n)
})

function open() {
  menuOpen.value = false
  emit('open')
}

function toggleMenu() {
  menuOpen.value = !menuOpen.value
}

function onMenuInstall() {
  menuOpen.value = false
  if (props.installed) return
  emit('install')
}
</script>

<style scoped>
.market-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-sm);
  cursor: pointer;
  min-width: 0;
}
.market-row:hover {
  background: var(--bg-tertiary);
}
.market-row:focus-visible {
  outline: none;
  box-shadow: 0 0 0 calc(2 * var(--dp)) var(--focus-ring);
}
.market-row__icon {
  flex: none;
  width: calc(34 * var(--dp));
  height: calc(34 * var(--dp));
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
  display: flex;
  align-items: center;
  justify-content: center;
  font-weight: var(--font-weight-semibold);
}
.market-row__main {
  flex: 1;
  min-width: 0;
}
.market-row__line {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
}
.market-row__name {
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}
.market-badge {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  font-size: var(--font-size-2xs);
  padding: 0 var(--space-2);
  border-radius: var(--radius-full);
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  color: var(--text-muted);
  white-space: nowrap;
}
.market-badge--ok {
  color: var(--color-green);
  border-color: color-mix(in srgb, var(--color-green) 35%, transparent);
}
.market-badge--warn {
  color: var(--color-yellow);
  border-color: color-mix(in srgb, var(--color-yellow) 40%, transparent);
}
.market-row__publisher,
.market-row__source {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.market-row__desc {
  margin-top: var(--space-1);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.market-row__side {
  flex: none;
  display: flex;
  align-items: center;
  gap: var(--space-3);
}
.market-row__installs,
.market-row__version {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  white-space: nowrap;
}
.market-row__view {
  white-space: nowrap;
}
/* The "⋯" is the phone affordance; the desktop keeps the explicit "view". */
/* The "⋯" trigger: desktop keeps the explicit "view" button, the phone shows
   only this. It is never display:none — jsdom/v-show interplay aside, a hidden
   element that later appears would need a second layout rule that jsdom cannot
   verify; the media query below hides the desktop-only blocks instead. */
.market-row__menu-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: none;
  border-radius: var(--radius-sm);
  background: none;
  color: var(--text-secondary);
  cursor: pointer;
}
.market-row__menu-btn:hover {
  background: var(--bg-secondary);
}
.market-row__menu-item {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  padding: var(--space-3) var(--space-5);
  border: none;
  background: none;
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  text-align: left;
  cursor: pointer;
}
.market-row__menu-item:hover:not(:disabled) {
  background: var(--bg-tertiary);
}
.market-row__menu-item:disabled {
  color: var(--text-muted);
  cursor: default;
}

@media (max-width: 640px) {
  .market-row {
    align-items: flex-start;
  }
  .market-row__desktop-actions,
  .market-row__installs,
  .market-row__version {
    display: none;
  }
  /* The badge text would crowd the name at 390px; the shield alone says it. */
  .market-badge--ok .market-badge__text {
    display: none;
  }
  .market-row__desc {
    white-space: normal;
    display: -webkit-box;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
  }
}
</style>
