<template>
  <BottomSheet
    :open="open"
    :title="t('settings.sttEnhanceTitle')"
    auto
    @close="emit('close')"
  >
    <div class="stt-enh" :class="{ 'stt-enh--loading': loading }">
      <!-- Loading / error share the same skeleton slot so the dialog does not
           collapse to a 3-line card while the model is thinking. -->
      <div v-if="loading" class="stt-enh__state">
        <Loader2 :size="16" class="stt-enh__spin" />
        <span>{{ t('settings.sttEnhanceLoading') }}</span>
      </div>
      <div v-else-if="error" class="stt-enh__state stt-enh__state--error">
        <AlertCircle :size="16" />
        <span>{{ error }}</span>
      </div>

      <template v-else-if="view">
        <!-- Status line: where this came from, and which file it came from. -->
        <div class="stt-enh__status">
          <span class="stt-enh__badge" :class="`stt-enh__badge--${badgeTone}`">{{ sourceText }}</span>
          <span v-if="view.document" class="stt-enh__doc">
            <FileText :size="12" />
            {{ view.document }}
          </span>
        </div>

        <p v-if="view.source !== 'off' && !view.model_ready" class="stt-enh__note">
          {{ t('settings.sttEnhanceNoModel') }}
        </p>

        <section v-if="view.hotwords.length" class="stt-enh__section">
          <h4 class="stt-enh__label">
            {{ t('settings.sttEnhanceHotwords') }}
            <span class="stt-enh__count">{{ view.hotwords.length }}</span>
          </h4>
          <div class="stt-enh__chips stt-enh__chips--scroll">
            <span v-for="(word, i) in view.hotwords" :key="`${word}-${i}`" class="stt-enh__chip">{{ word }}</span>
          </div>
        </section>

        <section v-if="view.context" class="stt-enh__section">
          <h4 class="stt-enh__label">{{ t('settings.sttEnhanceContext') }}</h4>
          <p class="stt-enh__context">{{ view.context }}</p>
        </section>

        <div v-if="!view.hotwords.length && !view.context" class="stt-enh__state">
          <Info :size="16" />
          <span>{{ t('settings.sttEnhanceEmpty') }}</span>
        </div>
      </template>
    </div>

    <template #footer>
      <button class="fbtn fbtn--lg" type="button" :disabled="loading" @click="load(true)">
        <RefreshCw :size="14" :class="{ 'stt-enh__spin': loading }" />
        {{ t('settings.sttEnhanceRefresh') }}
      </button>
      <button class="fbtn fbtn--lg fbtn-primary" type="button" @click="emit('close')">
        {{ t('common.close') }}
      </button>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertCircle, FileText, Info, Loader2, RefreshCw } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import { apiGet, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import type { STTEnhancementView } from '@/utils/sttEnhancement'
import '@/assets/modal-footer-btn.css'

const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{ (e: 'close'): void }>()

const { t } = useI18n()
const view = ref<STTEnhancementView | null>(null)
const loading = ref(false)
const error = ref('')

// Title-case the source for the i18n key: extract -> Extract.
const sourceKey = computed(() =>
  view.value ? view.value.source.charAt(0).toUpperCase() + view.value.source.slice(1) : 'Off',
)

const autoOn = computed(() =>
  !!view.value && (view.value.hotword_mode === 'auto' || view.value.context_mode === 'auto'),
)

/**
 * "Off" from an engine that takes no list/context at all (Alibaba / Tencent only
 * read a console vocabulary) is not the same thing as the mode being off — say
 * which one it is.
 */
const sourceText = computed(() => {
  if (!view.value) return ''
  if (view.value.source === 'off' && autoOn.value) {
    return t('settings.sttEnhanceSourceUnsupported')
  }
  return t(`settings.sttEnhanceSource${sourceKey.value}`)
})

// Tone of the source badge: the model answer is the good state, the document
// extract is a degraded one, off/unsupported is neutral.
const badgeTone = computed(() => {
  if (!view.value) return 'muted'
  if (view.value.source === 'off' && autoOn.value) return 'warn'
  switch (view.value.source) {
    case 'model':
    case 'manual':
      return 'ok'
    case 'extract':
      return 'warn'
    default:
      return 'muted'
  }
})

async function load(refresh: boolean) {
  if (loading.value) return
  loading.value = true
  error.value = ''
  try {
    view.value = refresh
      ? await apiPost<STTEnhancementView>('/api/stt/enhancement/refresh', {})
      : await apiGet<STTEnhancementView>('/api/stt/enhancement')
  } catch (err) {
    appLog.w('STTEnhancement', 'preview failed', err)
    error.value = t('settings.sttEnhanceFailed')
  } finally {
    loading.value = false
  }
}

watch(
  () => props.open,
  (open) => {
    if (open) void load(false)
  },
  { immediate: true },
)
</script>

<style scoped>
/* .bs-body has no padding of its own (see BottomSheet) — this is it. */
.stt-enh {
  padding: var(--space-6, 12px) var(--space-8, 20px) var(--space-8, 20px);
  display: flex;
  flex-direction: column;
  gap: var(--space-7, 16px);
}

.stt-enh__status {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-4, 8px);
}

.stt-enh__badge {
  display: inline-flex;
  align-items: center;
  padding: var(--space-1, 2px) var(--space-4, 8px);
  border-radius: var(--radius-full, 999px);
  font-size: var(--font-size-xs, 11px);
  line-height: var(--line-height-snug, 1.4);
  border: 1px solid var(--border-color, #e5e5e5);
  background: var(--bg-secondary, #fff);
  color: var(--text-secondary, #6b7280);
}
.stt-enh__badge--ok {
  border-color: color-mix(in srgb, var(--accent-color, #0066cc) 35%, var(--border-color, #e5e5e5));
  background: color-mix(in srgb, var(--accent-color, #0066cc) 10%, transparent);
  color: var(--text-primary, #212529);
}
.stt-enh__badge--warn {
  border-color: color-mix(in srgb, #d97706 40%, var(--border-color, #e5e5e5));
  background: color-mix(in srgb, #d97706 12%, transparent);
  color: var(--text-primary, #212529);
}

.stt-enh__chips--scroll {
  max-height: calc(180 * var(--dp));
  overflow-y: auto;
  padding-right: var(--space-2, 4px);
}

.stt-enh__doc {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1, 2px);
  font-size: var(--font-size-xs, 11px);
  color: var(--text-secondary, #6b7280);
  font-family: var(--font-mono, monospace);
}

.stt-enh__note {
  margin: 0;
  padding: var(--space-4, 8px) var(--space-5, 10px);
  border-radius: var(--radius-sm, 6px);
  background: color-mix(in srgb, #d97706 8%, transparent);
  font-size: var(--font-size-xs, 11px);
  line-height: var(--line-height-normal, 1.5);
  color: var(--text-secondary, #6b7280);
}

.stt-enh__state {
  display: flex;
  align-items: center;
  gap: var(--space-3, 6px);
  font-size: var(--font-size-sm, 12px);
  color: var(--text-secondary, #6b7280);
}
.stt-enh__state--error {
  color: var(--color-red, #e5484d);
}

.stt-enh__section {
  display: flex;
  flex-direction: column;
  gap: var(--space-3, 6px);
}

.stt-enh__label {
  display: flex;
  align-items: baseline;
  gap: var(--space-3, 6px);
  margin: 0;
  font-size: var(--font-size-sm, 12px);
  font-weight: 600;
  color: var(--text-primary, #212529);
}

.stt-enh__count {
  font-size: var(--font-size-xs, 11px);
  font-weight: 400;
  color: var(--text-muted, var(--text-secondary, #6b7280));
}

/* Tags, not a wall of underlined words: each is a boxed pill so 77 of them still
   read as a list. Long identifiers wrap inside the pill. */
.stt-enh__chips {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-3, 6px);
}
.stt-enh__chip {
  max-width: 100%;
  padding: var(--space-1, 2px) var(--space-4, 8px);
  border-radius: var(--radius-sm, 6px);
  background: var(--bg-secondary, #fff);
  border: 1px solid var(--border-color, #e5e5e5);
  font-size: var(--font-size-xs, 11px);
  line-height: var(--line-height-snug, 1.4);
  color: var(--text-primary, #212529);
  font-family: var(--font-mono, monospace);
  overflow-wrap: anywhere;
}

.stt-enh__context {
  margin: 0;
  padding: var(--space-5, 10px) var(--space-6, 12px);
  border-radius: var(--radius-sm, 6px);
  background: var(--bg-secondary, #fff);
  border: 1px solid var(--border-color, #e5e5e5);
  border-left: calc(3 * var(--dp)) solid color-mix(in srgb, var(--accent-color, #0066cc) 55%, transparent);
  font-size: var(--font-size-sm, 12px);
  line-height: var(--line-height-relaxed, 1.6);
  color: var(--text-primary, #212529);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.stt-enh__spin {
  animation: stt-enh-spin 0.9s linear infinite;
}
@keyframes stt-enh-spin {
  to { transform: rotate(360deg); }
}
</style>
