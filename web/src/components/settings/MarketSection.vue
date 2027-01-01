<template>
  <!-- The market strip a settings page wears above its own list: which sources
       are connected, the "从市场添加" door, and the sheet they both open.

       Three pages used to copy this block verbatim (MCP, skills, apps) and each
       kept its own copy of the open/source/updates state. What differs between
       them is only how a row acts on an available update (toast vs. inline
       error, confirm dialog or not), so that stays with the page: it asks this
       component for the flagged entry and tells it when one is resolved. -->
  <div class="market-section">
    <MarketSourceBar
      ref="bar"
      :kind="kind"
      @open="openMarket"
      @manage="openSources"
      @updates="updates = $event"
    />
    <!-- The market door sits in the settings page's persistent footer (the
         pages that own other footer actions — MCP — render their own row and
         turn this one off). Outside the settings page there is no footer slot
         and the row stays inline, exactly as before. -->
    <Teleport v-if="footerButton" :to="panelFooterTarget || 'body'" :disabled="!panelFooterTarget">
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
      </div>
    </Teleport>
    <MarketSheet
      :open="sheetOpen"
      :initial-source="initialSource"
      :start-view="startView"
      :kind="kind"
      :installed-names="installedNames"
      :updates="updates"
      @close="sheetOpen = false"
      @installed="emit('installed')"
      @sources-changed="bar?.reload()"
    />
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Store } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import MarketSourceBar from '@/components/market/MarketSourceBar.vue'
import MarketSheet from '@/components/market/MarketSheet.vue'
import { useSettingsPanelFooter } from '@/composables/useSettingsPanelFooter'
import type { MarketKind, MarketUpdate } from '@/composables/useMarkets'

const props = withDefaults(defineProps<{
  kind: MarketKind
  /** Names the sheet compares against, so an installed item shows as such. */
  installedNames: string[]
  /**
   * Whether this component renders the "从市场添加" button itself. Off for a
   * page that draws its own footer row and includes the door there (MCP),
   * so the row's button order is decided in one place.
   */
  footerButton?: boolean
}>(), { footerButton: true })

const emit = defineEmits<{
  /** After a successful install; the page reloads its own list. */
  installed: []
}>()

const { t } = useI18n()
const { target: panelFooterTarget } = useSettingsPanelFooter(!props.footerButton)
const bar = ref<InstanceType<typeof MarketSourceBar> | null>(null)
const sheetOpen = ref(false)
const initialSource = ref<string>()
const startView = ref<'browse' | 'sources'>('browse')
/** Entries the last 检查更新 flagged, for THIS kind only. */
const updates = ref<MarketUpdate[]>([])

function openMarket(sourceId?: string) {
  initialSource.value = sourceId
  startView.value = 'browse'
  sheetOpen.value = true
}

function openSources() {
  initialSource.value = undefined
  startView.value = 'sources'
  sheetOpen.value = true
}

/** The flagged update for one row (case-insensitive key match), if any. */
function findUpdate(localKey: string): MarketUpdate | undefined {
  const key = localKey.toLowerCase()
  return updates.value.find(
    (u) => u.kind === props.kind && u.local_key.toLowerCase() === key,
  )
}

/** The page resolved one entry: drop the badge and the bar's counter for it. */
function markUpdated(localKey: string) {
  const key = localKey.toLowerCase()
  updates.value = updates.value.filter((u) => u.local_key.toLowerCase() !== key)
  bar.value?.markUpdated(localKey)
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
</style>
