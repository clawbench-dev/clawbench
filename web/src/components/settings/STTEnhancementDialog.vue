<template>
  <ModalDialog
    :open="open"
    :title="t('settings.sttEnhanceTitle')"
    :z-index="2500"
    @close="emit('close')"
  >
    <div class="stt-enh">
      <p v-if="loading" class="stt-enh__hint">{{ t('settings.sttEnhanceLoading') }}</p>
      <p v-else-if="error" class="stt-enh__hint stt-enh__hint--error">{{ error }}</p>

      <template v-else-if="view">
        <p class="stt-enh__source">{{ sourceText }}</p>

        <div v-if="view.hotwords.length" class="stt-enh__section">
          <div class="stt-enh__label">
            {{ t('settings.sttEnhanceHotwords') }}
            <span class="stt-enh__count">{{ view.hotwords.length }}</span>
          </div>
          <div class="stt-enh__chips">
            <span v-for="word in view.hotwords" :key="word" class="stt-enh__chip">{{ word }}</span>
          </div>
        </div>

        <div v-if="view.context" class="stt-enh__section">
          <div class="stt-enh__label">{{ t('settings.sttEnhanceContext') }}</div>
          <p class="stt-enh__context">{{ view.context }}</p>
        </div>

        <p v-if="!view.hotwords.length && !view.context" class="stt-enh__hint">
          {{ t('settings.sttEnhanceEmpty') }}
        </p>

        <p v-if="view.source !== 'off' && !view.model_ready" class="stt-enh__note">
          {{ t('settings.sttEnhanceNoModel') }}
        </p>
        <p v-if="view.document" class="stt-enh__doc">
          {{ t('settings.sttEnhanceDocument', { file: view.document }) }}
        </p>
      </template>

      <div class="stt-enh__actions">
        <button class="fbtn" type="button" :disabled="loading" @click="load(true)">
          {{ t('settings.sttEnhanceRefresh') }}
        </button>
        <button class="fbtn fbtn-primary" type="button" @click="emit('close')">
          {{ t('common.close') }}
        </button>
      </div>
    </div>
  </ModalDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import ModalDialog from '@/components/common/ModalDialog.vue'
import { apiGet, apiPost } from '@/utils/api'
import { useI18n } from 'vue-i18n'
import { appLog } from '@/utils/appLog'

interface EnhancementView {
  hotwords: string[]
  context: string
  source: 'off' | 'manual' | 'extract' | 'model'
  model_ready: boolean
  document: string
  hotword_mode: string
  context_mode: string
}

const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{ (e: 'close'): void }>()

const { t } = useI18n()
const view = ref<EnhancementView | null>(null)
const loading = ref(false)
const error = ref('')

const sourceText = computed(() => {
  if (!view.value) return ''
  // Auto is configured but nothing was produced: this engine takes no list and
  // no context at all (Alibaba / Tencent only read a console vocabulary), which
  // is not the same thing as the mode being off.
  const autoOn = view.value.hotword_mode === 'auto' || view.value.context_mode === 'auto'
  if (view.value.source === 'off' && autoOn) {
    return t('settings.sttEnhanceSourceUnsupported')
  }
  const key = `settings.sttEnhanceSource${view.value.source.charAt(0).toUpperCase()}${view.value.source.slice(1)}`
  return t(key)
})

async function load(refresh: boolean) {
  if (loading.value) return
  loading.value = true
  error.value = ''
  try {
    view.value = refresh
      ? await apiPost<EnhancementView>('/api/stt/enhancement/refresh', {})
      : await apiGet<EnhancementView>('/api/stt/enhancement')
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
.stt-enh {
  display: flex;
  flex-direction: column;
  gap: calc(var(--dp) * 12);
  padding: calc(var(--dp) * 4) 0;
  max-height: 60vh;
  overflow-y: auto;
}
.stt-enh__source,
.stt-enh__hint,
.stt-enh__note,
.stt-enh__doc {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  line-height: 1.5;
}
.stt-enh__hint--error {
  color: var(--color-danger, #e5484d);
}
.stt-enh__label {
  display: flex;
  align-items: center;
  gap: calc(var(--dp) * 6);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  margin-bottom: calc(var(--dp) * 6);
}
.stt-enh__count {
  font-size: var(--font-size-xs);
  color: var(--text-tertiary, var(--text-secondary));
}
.stt-enh__chips {
  display: flex;
  flex-wrap: wrap;
  gap: calc(var(--dp) * 6);
}
.stt-enh__chip {
  padding: calc(var(--dp) * 3) calc(var(--dp) * 8);
  border-radius: calc(var(--dp) * 6);
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}
.stt-enh__context {
  margin: 0;
  padding: calc(var(--dp) * 8) calc(var(--dp) * 10);
  border-radius: calc(var(--dp) * 8);
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  font-size: var(--font-size-sm);
  line-height: 1.6;
  color: var(--text-primary);
  white-space: pre-wrap;
}
.stt-enh__actions {
  display: flex;
  justify-content: flex-end;
  gap: calc(var(--dp) * 8);
  padding-top: calc(var(--dp) * 4);
}
</style>
