<template>
  <!-- The page's main door into the market: which sources are connected, how
       many items each advertises, and the add entry. The sheet's source manager
       is the second door — both end in the same list. -->
  <div class="market-source-bar" :class="{ 'is-loading': busy }">
    <span class="market-source-bar__label">{{ t('settings.items.marketSourceLabel') }}</span>

    <template v-if="!sources.length">
      <span class="market-source-bar__empty">{{ t('settings.items.marketSourceNone') }}</span>
    </template>
    <template v-else>
      <button
        v-for="s in sources"
        :key="s.id"
        type="button"
        class="market-src-chip"
        :class="{ 'is-off': !s.enabled }"
        :title="s.url"
        :disabled="!s.enabled"
        :data-source-id="s.id"
        @click="emit('open', s.id)"
      >
        <Store :size="11" />
        <span class="market-src-chip__name">{{ s.name }}</span>
        <span v-if="!s.enabled" class="market-src-chip__state">{{ t('settings.items.marketSourceOff') }}</span>
      </button>
    </template>

    <button type="button" class="market-src-chip market-src-chip--add" data-market-add @click="emit('manage')">
      <Plus :size="11" />
      {{ addLabel }}
    </button>

    <span class="market-source-bar__spacer" />

    <button
      type="button"
      class="fbtn market-source-bar__check"
      :disabled="checking"
      :title="t('settings.items.marketCheckUpdatesHint')"
      data-market-check-updates
      @click="onCheckUpdates"
    >
      <component :is="checking ? LoaderCircle : RefreshCw" :size="13" :class="{ 'market-spin': checking }" />
      {{ checking ? t('settings.items.marketChecking') : t('settings.items.marketCheckUpdates') }}
    </button>
    <span v-if="updateCount > 0" class="market-source-bar__updates" data-market-update-count>
      {{ t('settings.items.marketUpdatesAvailable', { count: updateCount }) }}
    </span>
    <span v-else-if="checked && !checkError" class="market-source-bar__ok" data-market-up-to-date>
      {{ t('settings.items.marketUpToDate') }}
    </span>
    <span v-if="checkError" class="market-source-bar__error" :title="checkError">{{ t('settings.items.marketCheckFailed') }}</span>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { LoaderCircle, Plus, RefreshCw, Store } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import { checkMarketUpdates, useMarkets, type MarketKind, type MarketUpdate } from '@/composables/useMarkets'
import { appLog } from '@/utils/appLog'

const props = defineProps<{ kind: MarketKind }>()

const emit = defineEmits<{
  (e: 'open', sourceId: string): void
  (e: 'manage'): void
  (e: 'updates', updates: MarketUpdate[]): void
}>()

const { t } = useI18n()
const { sources, load, loaded } = useMarkets(props.kind)

const busy = ref(!loaded.value)
const checking = ref(false)
const checked = ref(false)
const checkError = ref('')
const updates = ref<MarketUpdate[]>([])

const updateCount = computed(() => updates.value.filter((u) => u.kind === props.kind).length)

const addLabel = computed(() =>
  props.kind === 'apps' ? t('settings.items.marketAddAppSource') : t('settings.items.marketAddSource'),
)

async function refresh() {
  busy.value = !loaded.value
  try {
    await load()
  } finally {
    busy.value = false
  }
}

async function onCheckUpdates() {
  if (checking.value) return
  checking.value = true
  checkError.value = ''
  try {
    updates.value = await checkMarketUpdates()
    checked.value = true
    emit('updates', updates.value)
  } catch (err) {
    checkError.value = err instanceof Error ? err.message : String(err)
    appLog.w('MarketSourceBar', 'update check failed', err)
  } finally {
    checking.value = false
  }
}

onMounted(() => {
  void refresh()
})

/** Drop one resolved entry after the page updated it, so the "N 个可更新"
 *  counter matches the rows that still show a badge. */
function markUpdated(localKey: string) {
  const key = localKey.toLowerCase()
  const next = updates.value.filter((u) => u.local_key.toLowerCase() !== key)
  if (next.length === updates.value.length) return
  updates.value = next
  emit('updates', next)
}

/** Called by the page after the sheet changed a source list. */
defineExpose({
  reload: refresh,
  markUpdated,
})
</script>

<style scoped>
.market-source-bar {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  overflow-x: auto;
  scrollbar-width: none;
  padding: 0 0 var(--space-3);
}
.market-source-bar::-webkit-scrollbar {
  display: none;
}
.market-source-bar__label {
  flex: none;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
.market-source-bar__empty {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
.market-source-bar__spacer {
  flex: 1 1 auto;
  min-width: var(--space-3);
}
.market-src-chip {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: calc(4 * var(--dp));
  height: calc(24 * var(--dp));
  padding: 0 calc(9 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  white-space: nowrap;
  cursor: pointer;
}
.market-src-chip:hover:not(:disabled) {
  border-color: var(--accent-color);
  color: var(--accent-color);
}
.market-src-chip.is-off {
  opacity: 0.6;
  cursor: default;
}
.market-src-chip__name {
  max-width: calc(160 * var(--dp));
  overflow: hidden;
  text-overflow: ellipsis;
}
.market-src-chip__state {
  color: var(--text-muted);
}
.market-src-chip--add {
  border-style: dashed;
  color: var(--text-muted);
}
.market-src-chip--add:hover {
  color: var(--accent-color);
}
.market-source-bar__check,
.market-source-bar__updates,
.market-source-bar__ok,
.market-source-bar__error {
  flex: none;
  white-space: nowrap;
}
.market-source-bar__check {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
}
.market-source-bar__updates {
  font-size: var(--font-size-xs);
  color: var(--accent-color);
}
.market-source-bar__ok {
  font-size: var(--font-size-xs);
  color: var(--color-green);
}
.market-source-bar__error {
  font-size: var(--font-size-xs);
  color: var(--color-red);
}
.market-spin {
  animation: market-spin 1s linear infinite;
}
@keyframes market-spin {
  to {
    transform: rotate(360deg);
  }
}
@media (prefers-reduced-motion: reduce) {
  .market-spin {
    animation-duration: 3s;
  }
}
@media (max-width: 640px) {
  /* On a phone the bar wraps: chips on the first line, the update check on
     its own line so neither gets horizontally cut off. */
  .market-source-bar {
    flex-wrap: wrap;
    overflow-x: visible;
  }
  .market-source-bar__spacer {
    display: none;
  }
}
</style>
