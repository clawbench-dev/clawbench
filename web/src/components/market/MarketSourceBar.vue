<template>
  <!-- Which market sources are connected to this page, and how many items each
       advertises. Clicking a chip opens the sheet on that source. Adding,
       editing and enabling sources lives inside the sheet's source manager
       (reached from "从市场添加"), so this strip carries no manage button. -->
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
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Store } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import { useMarkets, type MarketKind } from '@/composables/useMarkets'

const props = defineProps<{ kind: MarketKind }>()

const emit = defineEmits<{
  (e: 'open', sourceId: string): void
}>()

const { t } = useI18n()
const { sources, load, loaded } = useMarkets(props.kind)

const busy = ref(!loaded.value)

async function refresh() {
  busy.value = !loaded.value
  try {
    await load()
  } finally {
    busy.value = false
  }
}

onMounted(() => {
  void refresh()
})

/** Called by the page after the sheet changed a source list. */
defineExpose({ reload: refresh })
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
@media (max-width: 640px) {
  /* On a phone the chips wrap instead of scrolling sideways, so none is cut
     off to the right. */
  .market-source-bar {
    flex-wrap: wrap;
    overflow-x: visible;
  }
}
</style>
