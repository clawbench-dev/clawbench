<template>
  <!-- Text-encoding picker, shared by the quick-preview tool row and the
       full-screen file header. Same face in both places: a type icon, the
       charset label, and a caret. On "auto" the label shows the charset the
       server actually detected, so the user can see what is on screen. -->
  <span class="file-encoding-select" :class="{ 'is-compact': compact }">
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
          <Type :size="compact ? 12 : 14" />
          <span class="file-encoding-label">{{ label }}</span>
          <ChevronDown :size="compact ? 10 : 12" :class="{ 'is-open': open }" />
        </span>
      </template>
    </MenuSelect>
  </span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, Type } from 'lucide-vue-next'
import MenuSelect from '@/components/common/MenuSelect.vue'
import { ENCODING_AUTO, ENCODING_OPTIONS } from '@/utils/fileEncoding'

const props = withDefaults(defineProps<{
  /** What is being requested: "auto" or a canonical encoding label. */
  encoding?: string
  /** Charset the server actually used ("" when unknown / binary). */
  detectedEncoding?: string
  /** Smaller trigger for the 22px preview tool row. */
  compact?: boolean
  /** Disabled with an explanatory tooltip (e.g. while the file is being
   *  edited: switching encoding re-reads the file and would drop the edits). */
  disabled?: boolean
  disabledReason?: string
}>(), {
  encoding: ENCODING_AUTO,
  detectedEncoding: '',
  compact: false,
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

.file-encoding-select :deep(.menu-select) {
  /* Borderless trigger that reads as a text control, not a form field: the
     shared MenuSelect face is a bordered box sized for forms. */
  height: calc(24 * var(--dp));
  padding: 0 calc(6 * var(--dp));
  gap: calc(4 * var(--dp));
  border-color: transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
}

.file-encoding-select.is-compact :deep(.menu-select) {
  height: var(--toolbar-btn-size);
}

@media (hover: hover) {
  .file-encoding-select :deep(.menu-select:hover) {
    border-color: transparent;
    background: var(--bg-hover);
    color: var(--text-primary);
  }
}

.file-encoding-select :deep(.menu-select:focus-visible) {
  box-shadow: 0 0 0 calc(2 * var(--dp)) var(--focus-ring);
}

.file-encoding-face {
  display: inline-flex;
  align-items: center;
  gap: calc(4 * var(--dp));
  white-space: nowrap;
}

.file-encoding-label {
  max-width: calc(84 * var(--dp));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.file-encoding-face .is-open {
  transform: rotate(180deg);
}
</style>
