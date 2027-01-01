<template>
  <!-- The market actions a settings page puts in its footer: the "从市场添加"
       door and the update check (its result is shown as a toast). Source management lives inside the
       sheet (reached from 从市场添加), so the page itself carries no source
       strip above the list.

       Three pages share this block (MCP, skills, apps); what differs between
       them is only how a row acts on an available update (toast vs. inline
       error, confirm dialog or not), so that stays with the page: it asks this
       component for the flagged entry and tells it when one is resolved. -->
  <div class="market-section">
    <!-- The market actions sit in the settings page's persistent footer.
         Outside the settings page there is no footer slot and the row stays
         inline, exactly as before. -->
    <Teleport :to="panelFooterTarget || 'body'" :disabled="!panelFooterTarget">
      <div class="market-section__actions">
        <button
          type="button"
          class="fbtn fbtn--lg fbtn-primary"
          data-market-open
          @click="openMarket()"
        >
          <Store :size="14" />
          {{ t('settings.items.marketOpen') }}
        </button>
        <button
          type="button"
          class="fbtn fbtn--lg"
          :disabled="checking"
          :title="t('settings.items.marketCheckUpdatesHint')"
          data-market-check-updates
          @click="onCheckUpdates"
        >
          <component :is="checking ? LoaderCircle : RefreshCw" :size="14" :class="{ 'market-spin': checking }" />
          {{ checking ? t('settings.items.marketChecking') : t('settings.items.marketCheckUpdates') }}
        </button>
      </div>
    </Teleport>
    <MarketSheet
      :open="sheetOpen"
      :initial-source="initialSource"
      :kind="kind"
      :installed-names="installedNames"
      :updates="updates"
      @close="sheetOpen = false"
      @installed="emit('installed')"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { LoaderCircle, RefreshCw, Store } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import MarketSheet from '@/components/market/MarketSheet.vue'
import { useSettingsPanelFooter } from '@/composables/useSettingsPanelFooter'
import { checkMarketUpdates, type MarketKind, type MarketUpdate } from '@/composables/useMarkets'
import { useToast } from '@/composables/useToast'
import { appLog } from '@/utils/appLog'

const props = defineProps<{
  kind: MarketKind
  /** Names the sheet compares against, so an installed item shows as such. */
  installedNames: string[]
}>()

const emit = defineEmits<{
  /** After a successful install; the page reloads its own list. */
  installed: []
}>()

const { t } = useI18n()
const { target: panelFooterTarget } = useSettingsPanelFooter()
const toast = useToast()
const sheetOpen = ref(false)
const initialSource = ref<string>()
/** Entries the last 检查更新 flagged, for THIS kind only. */
const updates = ref<MarketUpdate[]>([])
const checking = ref(false)

/** How many entries of THIS kind the last check flagged. */
const updateCount = computed(() => updates.value.filter((u) => u.kind === props.kind).length)

function openMarket(sourceId?: string) {
  initialSource.value = sourceId
  sheetOpen.value = true
}

async function onCheckUpdates() {
  if (checking.value) return
  checking.value = true
  try {
    updates.value = await checkMarketUpdates()
    const count = updateCount.value
    if (count > 0) {
      toast.show(t('settings.items.marketUpdatesAvailable', { count }), { icon: 'info', type: 'info' })
    } else {
      toast.show(t('settings.items.marketUpToDate'), { icon: 'success', type: 'success' })
    }
  } catch (err) {
    appLog.w('MarketSection', 'update check failed', err)
    toast.show(t('settings.items.marketCheckFailed'), { icon: 'warning', type: 'error' })
  } finally {
    checking.value = false
  }
}

/** The flagged update for one row (case-insensitive key match), if any. */
function findUpdate(localKey: string): MarketUpdate | undefined {
  const key = localKey.toLowerCase()
  return updates.value.find(
    (u) => u.kind === props.kind && u.local_key.toLowerCase() === key,
  )
}

/** The page resolved one entry: drop the badge and the footer counter for it. */
function markUpdated(localKey: string) {
  const key = localKey.toLowerCase()
  updates.value = updates.value.filter((u) => u.local_key.toLowerCase() !== key)
}

defineExpose({ findUpdate, markUpdated, openMarket })
</script>

<style scoped>
.market-section {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.market-section__actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-4);
}
.market-section__actions .fbtn {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
}
.market-section__actions .fbtn--lg {
  flex: 0 0 auto;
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
</style>
