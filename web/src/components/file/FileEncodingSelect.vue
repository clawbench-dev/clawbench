<template>
  <!-- Text-encoding picker for the file details drawer (a low-frequency
       setting, so it lives there rather than in the preview toolbars). Plain
       text like the other detail values, plus a small caret. On "auto" the
       label shows the charset the server actually detected. -->
  <span class="file-encoding-select">
    <MenuSelect
      :model-value="encoding"
      :options="options"
      :trigger-title="disabled ? (disabledReason || triggerTitle) : triggerTitle"
      :menu-width="180"
      :max-height="300"
      :disabled="disabled"
      @update:model-value="onChange"
    >
      <template #trigger="{ open }">
        <span class="file-encoding-face">
          <span class="file-encoding-label">{{ label }}</span>
          <ChevronDown :size="12" :class="{ 'is-open': open }" />
        </span>
      </template>
    </MenuSelect>
  </span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown } from 'lucide-vue-next'
import MenuSelect from '@/components/common/MenuSelect.vue'
import { ENCODING_AUTO, ENCODING_OPTIONS } from '@/utils/fileEncoding'

const props = withDefaults(defineProps<{
  /** What is being requested: "auto" or a canonical encoding label. */
  encoding?: string
  /** Charset the server actually used ("" when unknown / binary). */
  detectedEncoding?: string
  /** Disabled with an explanatory tooltip (e.g. while the file is being
   *  edited: switching encoding re-reads the file and would drop the edits). */
  disabled?: boolean
  disabledReason?: string
}>(), {
  encoding: ENCODING_AUTO,
  detectedEncoding: '',
  disabled: false,
  disabledReason: '',
})

const emit = defineEmits<{
  (e: 'change', encoding: string): void
}>()

const { t } = useI18n()

const options = computed(() => {
  const detected = props.detectedEncoding
  return ENCODING_OPTIONS.map(opt => {
    if (opt.value !== ENCODING_AUTO) return { value: opt.value, label: opt.label }
    return {
      value: opt.value,
      label: detected
        ? t('file.codePreview.encodingAutoWith', { encoding: detected })
        : t('file.codePreview.encodingAuto'),
    }
  })
})

const label = computed(() => {
  if (props.encoding && props.encoding !== ENCODING_AUTO) return props.encoding
  return props.detectedEncoding || t('file.codePreview.encodingAuto')
})

const triggerTitle = computed(() => {
  const used = props.detectedEncoding
  if (props.encoding && props.encoding !== ENCODING_AUTO) {
    return t('file.codePreview.encodingPicked', { encoding: props.encoding })
  }
  return used
    ? t('file.codePreview.encodingDetected', { encoding: used })
    : t('file.codePreview.encodingAuto')
})

function onChange(value: string | number | (string | number)[]): void {
  emit('change', String(Array.isArray(value) ? value[0] : value))
}
</script>

<style scoped>
.file-encoding-select {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
}

/* Plain text trigger: same font/size/colour as `.details-value` so the row
   reads like the other detail values, with only a caret hinting it opens. */
.file-encoding-select :deep(.menu-select) {
  height: auto;
  padding: 0;
  gap: calc(6 * var(--dp));
  border-color: transparent;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-primary);
  font-size: var(--font-size-md);
  font-family: inherit;
  line-height: inherit;
}

@media (hover: hover) {
  .file-encoding-select :deep(.menu-select:hover) {
    border-color: transparent;
    background: transparent;
    color: var(--accent-color);
  }
}

.file-encoding-select :deep(.menu-select:focus-visible) {
  outline: 2px solid var(--accent-color);
  outline-offset: 2px;
  box-shadow: none;
}

.file-encoding-select :deep(.menu-select-caret) {
  color: var(--text-muted, #999);
}

.file-encoding-face {
  display: inline-flex;
  align-items: center;
  gap: calc(4 * var(--dp));
  white-space: nowrap;
}

.file-encoding-label {
  max-width: calc(140 * var(--dp));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.file-encoding-face .is-open {
  transform: rotate(180deg);
}
</style>
