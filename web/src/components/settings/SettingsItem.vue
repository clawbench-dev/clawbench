<template>
  <div v-if="type === 'header'" class="settings-item__header">{{ label }}</div>
  <div v-else class="settings-item" :data-settings-key="settingKey" :class="{ 'settings-item--disabled': disabled || searchForced, 'settings-item--no-divider': noDivider, 'settings-item--warn': summaryModelStatus === 'unconfigured', 'settings-item--search-forced': searchForced }" @click="handleClick">
    <div class="settings-item__left">
      <div class="settings-item__text">
        <span class="settings-item__label">{{ label }}</span>
        <span v-if="needsRestart" class="settings-item__badge">{{ t('settings.needsRestart') }}</span>
        <!-- Shared AI-summary-model config status. Only the rows that jump to
             that panel pass this, so the user can see whether the model those
             features call is configured (the backend skips silently if not). -->
        <span
          v-if="summaryModelStatus"
          class="settings-item__status-pill"
          :class="`settings-item__status-pill--${summaryModelStatus}`"
        >
          <Check v-if="summaryModelStatus === 'configured'" :size="12" />
          <AlertTriangle v-else :size="12" />
          {{ t(summaryModelStatus === 'configured' ? 'settings.items.summaryModelConfigured' : 'settings.items.summaryModelNotConfigured') }}
        </span>
      </div>
    </div>
    <div class="settings-item__right" :class="{ 'settings-item__right--scale': previewOnDrag }">
      <template v-if="type === 'switch'">
        <SwitchControl
          :model-value="!!modelValue"
          :disabled="disabled"
          @update:model-value="onSwitchChange"
        />
      </template>
      <template v-else-if="type === 'slider'">
        <!-- The readout doubles as the editor: clicking it turns the number
             into a field, which is the only way to land on an exact value
             (the range input moves in `step` jumps and is fiddly on touch). -->
        <input
          v-if="sliderEditing"
          ref="sliderInputRef"
          class="settings-item__slider-input"
          type="text"
          inputmode="decimal"
          :value="sliderDraft"
          :aria-label="label"
          @input="sliderDraft = ($event.target as HTMLInputElement).value"
          @keydown.enter.prevent="commitSliderInput"
          @keydown.esc.prevent="cancelSliderInput"
          @blur="commitSliderInput"
          @click.stop
        />
        <span
          v-else
          class="settings-item__slider-value"
          :class="{ 'settings-item__slider-value--editable': !disabled, 'settings-item__slider-value--preview': scalePointer !== null }"
          :title="disabled ? '' : t('settings.items.sliderValueHint')"
          @click.stop="startSliderEdit"
        >{{ sliderDisplayValue }}</span>
        <!-- `max` MUST be bound before `value`: Vue patches attributes in
             template order, and a range input clamps an out-of-range value on
             assignment. With the old order (value, then max) a factor above the
             current max was clamped and never restored when max was raised —
             the 4K case showed the label reading 200% while the thumb sat at
             150% (auto toggled off, then on again). -->
        <input
          type="range"
          class="settings-item__slider"
          :min="sliderStops ? 0 : min"
          :max="sliderStops ? sliderStops.length - 1 : max"
          :step="sliderStops ? 1 : step"
          :value="sliderPosition"
          :disabled="disabled"
          :aria-label="label"
          :aria-valuetext="sliderDisplayValue"
          @pointerdown="startScaleDrag"
          @pointerup="endScaleDrag"
          @pointercancel="endScaleDrag"
          @lostpointercapture="endScaleDrag"
          @input="onSliderInput"
          @click.stop
        />
        <!-- Always rendered (when the row has a default) so the control cluster
             keeps a constant width: a button that appeared only once the value
             changed shifted the slider and its value label on every reset.
             At the default it stays visible but inert. -->
        <button
          v-if="defaultValue !== undefined"
          class="settings-item__slider-reset"
          :disabled="disabled || modelValue === defaultValue"
          @click.stop="resetSlider"
          :title="t('settings.resetToDefault')"
        >↺</button>
      </template>
      <template v-else-if="type === 'password'">
        <span class="settings-item__value">{{ displayValue }}</span>
      </template>
      <template v-else-if="type === 'select' || type === 'number' || type === 'text' || type === 'shortcut' || type === 'date' || type === 'datetime'">
        <ProviderIcon v-if="selectedOptionModelName" :model-name="selectedOptionModelName" :size="14" />
        <span class="settings-item__value">{{ displayValue }}</span>
      </template>
      <template v-else-if="type === 'multi-select'">
        <span class="settings-item__value">{{ displayValue }}</span>
      </template>
      <template v-else-if="type === 'textarea'">
        <span class="settings-item__value">{{ displayValue }}</span>
      </template>
      <template v-else-if="type === 'action'">
        <!-- Action rows are usually pure navigation, but a picker-style action
             shows its current value here (e.g. the summary model). -->
        <span v-if="modelValue !== undefined && modelValue !== ''" class="settings-item__value">{{ displayValue }}</span>
        <CopyButton v-if="copyValue" :text="copyValue" class="settings-item__copy-btn" @click.stop />
      </template>
      <template v-else-if="type === 'info'">
        <!-- info value shown in description area below, nothing on the right -->
      </template>
    </div>
    <!-- Inline description (always visible below label row) -->
    <div v-if="description" class="settings-item__desc">{{ description }}</div>
    <!-- Inline note (always visible): a caveat about WHEN an edit takes effect.
         Distinct from `description` (what the field IS) and from `warning`
         (which only shows inside the open editor). Kept in the row so the
         caveat is visible before the user opens the field. -->
    <div v-if="note" class="settings-item__note">
      <Info :size="12" class="settings-item__note-icon" />
      <span>{{ note }}</span>
    </div>
    <!-- Info-type: detail line with action icons (quantity on left, icons on right) -->
    <div v-if="type === 'info' && displayValue" class="settings-item__info-row">
      <span class="settings-item__info-detail">{{ displayValue }}</span>
      <span v-if="refreshable" class="settings-item__refresh refresh-spin" :class="{ 'refresh-spin--active': refreshing }" @click.stop="emit('refresh')">
        <RefreshCw :size="12" />
      </span>
    </div>
    <!-- Progress bar for info-type items (only when data exists) -->
    <div v-if="type === 'info' && progress && progress.max > 0" class="settings-item__progress">
      <div class="settings-item__progress-track">
        <div class="settings-item__progress-bar" :class="{ 'settings-item__progress-bar--active': !disabled && progress.active !== false && progress.value < progress.max }" :style="{ width: Math.min((progress.value / progress.max) * 100, 100) + '%' }" />
      </div>
    </div>
  </div>
  <!-- Inline editor (non-select types) -->
  <div v-if="editing && type !== 'select'" class="settings-item__editor" @click.stop>
    <!-- Number editor -->
    <template v-if="type === 'number'">
      <div class="settings-item__input-row">
        <input
          type="number"
          class="settings-item__number-input"
          :value="String(editValue ?? '')"
          :min="min"
          :max="max"
          :step="step"
          :placeholder="placeholder"
          @input="editValue = ($event.target as HTMLInputElement).value"
          @keydown.enter="confirmEdit"
        />
        <button class="fbtn fbtn-primary settings-item__editor-confirm" @click="confirmEdit">{{ t('common.ok') }}</button>
      </div>
    </template>
    <!-- Keep date-only anchors distinct from the optional time until confirm. -->
    <template v-else-if="type === 'date'">
      <div class="settings-item__input-row">
        <DateTimeField type="date" :label="label" class="settings-item__text-input" :clearable="false"
          :model-value="String(editValue ?? '')" @update:model-value="editValue = $event" />
        <button class="fbtn fbtn-primary settings-item__editor-confirm" @click="confirmEdit">{{ t('common.ok') }}</button>
      </div>
    </template>
    <template v-else-if="type === 'datetime'">
      <div class="settings-item__input-row settings-item__input-row--datetime">
        <DateTimeField v-model="datetimeDraft.date" type="date" :label="t('picker.date')" class="settings-item__text-input" :clearable="false" />
        <DateTimeField v-model="datetimeDraft.time" type="time" :label="t('picker.time')" seconds clearable class="settings-item__text-input" />
        <button class="fbtn fbtn-primary settings-item__editor-confirm" @click="confirmEdit">{{ t('common.ok') }}</button>
      </div>
    </template>
    <!-- Text editor -->
    <template v-else-if="type === 'text'">
      <div class="settings-item__input-row">
        <input
          type="text"
          class="settings-item__text-input"
          :value="(editValue as string | number | readonly string[] | null | undefined)"
          :placeholder="placeholder"
          @input="editValue = ($event.target as HTMLInputElement).value"
          @keydown.enter="confirmEdit"
        />
        <button class="fbtn fbtn-primary settings-item__editor-confirm" @click="confirmEdit">{{ t('common.ok') }}</button>
      </div>
    </template>
    <!-- Shortcut recorder: press the combination, it is saved. Typing the
         text by hand was the old behaviour and the reason nobody could tell
         what syntax the field accepted. The box is readonly and captures keys
         itself, so the browser never sees Ctrl+S / F5 as its own shortcut. -->
    <template v-else-if="type === 'shortcut'">
      <div class="settings-item__input-row">
        <input
          ref="shortcutInputRef"
          type="text"
          readonly
          inputmode="none"
          class="settings-item__text-input settings-item__shortcut-input"
          :value="shortcutPreview || t('settings.items.sttShortcutPress')"
          :aria-label="label"
          @keydown="onShortcutKeydown"
          @blur="cancelShortcutEdit"
          @click.stop
        />
      </div>
    </template>
    <!-- Password editor -->
    <template v-else-if="type === 'password'">
      <div class="settings-item__input-row">
        <input
          :type="showPassword ? 'text' : 'password'"
          class="settings-item__text-input"
          :value="editValue"
          :placeholder="placeholder"
          autocomplete="off"
          @input="editValue = ($event.target as HTMLInputElement).value"
          @keydown.enter="confirmEdit"
        />
        <button class="settings-item__editor-toggle" @click="showPassword = !showPassword">
          <EyeOff v-if="showPassword" :size="16" />
          <Eye v-else :size="16" />
        </button>
        <button class="fbtn fbtn-primary settings-item__editor-confirm" @click="confirmEdit">{{ t('common.ok') }}</button>
      </div>
    </template>
    <!-- Textarea editor -->
    <template v-else-if="type === 'textarea'">
      <div class="settings-item__textarea-row">
        <textarea
          class="settings-item__textarea-input"
          :value="editValue as string | number | readonly string[] | null | undefined"
          :placeholder="placeholder"
          :maxlength="maxLength"
          rows="6"
          @input="editValue = ($event.target as HTMLTextAreaElement).value"
        ></textarea>
        <div class="settings-item__textarea-actions">
          <button class="fbtn fbtn-primary settings-item__editor-confirm" @click="confirmEdit">{{ t('common.ok') }}</button>
        </div>
      </div>
      <div v-if="warning" class="settings-item__textarea-warning">{{ warning }}</div>
    </template>
  </div>
  <!-- Select option picker BottomSheet -->
  <BottomSheet
    v-if="type === 'select' || type === 'multi-select'"
    :open="selectPicker.effectiveOpen.value"
    auto
    @close="closeSelectPicker()"
  >
    <template #header>
      <ChevronsUpDown :size="16" class="bs-header-icon" />
      <span class="bs-header-title">{{ label }}</span>
    </template>
    <!-- Search: model pickers filter by display name and raw id (the same
         fields the chat model drawer matches on); multi-select pickers (the
         usage meter's agent scope) filter by label. Sticky so it stays put
         while the (possibly very long) list scrolls underneath. -->
    <div v-if="showSearch" class="settings-item__search-row">
      <SearchInput
        v-model="searchQuery"
        :placeholder="searchPlaceholder"
      />
    </div>
    <!-- Select-all row. An empty selection is the "all" value for fields like
         the usage meter's agent scope, so "all" needs its own row: unchecking
         every agent one by one is not a discoverable way back. -->
    <div
      v-if="type === 'multi-select' && allOptionLabel"
      class="settings-item__option"
      :class="{ 'settings-item__option--active': selectedValues.length === 0 }"
      @click="selectAllOptions"
    >
      <span class="settings-item__option-labels">
        <span class="settings-item__option-label">{{ allOptionLabel }}</span>
      </span>
      <span v-if="selectedValues.length === 0" class="settings-item__option-check">✓</span>
    </div>
    <!-- One render path for both shapes: a grouped list (groupKey present) and a
         flat one differ only by the optional heading, and duplicating the row
         markup made the grouped variant silently lose the two-line model row
         and the search box. -->
    <template v-for="(group, gi) in renderGroups" :key="group.groupKey ?? gi">
      <div v-if="group.groupKey" class="settings-item__option-group">
        {{ group.label || t(group.groupKey) }}
      </div>
      <div
        v-for="opt in group.options"
        :key="opt.value as PropertyKey"
        class="settings-item__option"
        :class="{ 'settings-item__option--active': isOptionSelected(opt.value) }"
        @click="selectOption(opt.value)"
      >
        <!-- Model options render the shared two-line model row (name over id).
             Other selects (transport, fonts, …) keep the plain label. -->
        <ModelRow
          v-if="opt.modelName"
          :name="opt.label"
          :model-id="opt.modelId"
          :price="opt.modelPrice"
          :credits="opt.modelCredits"
          :active="modelValue === opt.value"
          :icon-size="14"
        >
          <span v-if="isOptionSelected(opt.value)" class="settings-item__option-check">✓</span>
        </ModelRow>
        <template v-else>
          <span class="settings-item__option-labels">
            <span class="settings-item__option-label" :style="opt.previewFont ? { fontFamily: opt.previewFont } : undefined">{{ opt.label }}</span>
            <span v-if="opt.badgeKey" class="settings-item__option-badge">{{ t(opt.badgeKey) }}</span>
          </span>
          <span v-if="isOptionSelected(opt.value)" class="settings-item__option-check">✓</span>
        </template>
      </div>
    </template>
    <div v-if="showSearch && filteredRenderOptions && filteredRenderOptions.length === 0" class="settings-item__option-empty">
      {{ t('chat.sessionSetting.noSearchResults') }}
    </div>
    <!-- Multi-select keeps the sheet open while rows are toggled (ticking three
         agents should not cost three visits), so it needs an explicit way out. -->
    <template v-if="type === 'multi-select'" #footer>
      <button type="button" class="fbtn fbtn--lg settings-item__multi-done" @click="closeMultiPicker">
        {{ t('common.done') }}
      </button>
    </template>
  </BottomSheet>
  <!-- Theme picker BottomSheet with color preview swatches. Wide tier: it is a
       swatch GRID, so extra width turns rows into more columns instead of
       stretching every tile. -->
  <BottomSheet
    v-if="type === 'select' && isThemeSelect"
    :open="themePicker.effectiveOpen.value"
    auto
    size="wide"
    @close="themePicker.close()"
  >
    <template #header>
      <Palette :size="16" class="bs-header-icon" />
      <span class="bs-header-title">{{ label }}</span>
    </template>
    <div class="theme-picker-grid" :class="{ 'theme-picker-grid--wide': isTerminalThemeSelect }">
      <div
        v-if="terminalThemeLoadError"
        class="theme-picker-error"
      >
        <span class="theme-picker-error-text">{{ t('settings.items.terminalThemeLoadFailed') }}</span>
        <button class="fbtn fbtn-primary theme-picker-error-retry" @click.stop="onRetryTerminalThemes?.()">
          {{ t('common.retry') }}
        </button>
      </div>
      <div
        v-for="opt in options"
        :key="opt.value as PropertyKey"
        class="theme-picker-cell"
        :class="{ 'theme-picker-cell--active': modelValue === opt.value }"
        @click="selectOption(opt.value)"
      >
        <div
          v-if="terminalPreviewFor(opt)"
          class="theme-picker-swatch theme-picker-swatch--terminal"
        >
          <TerminalPreviewCard
            :theme="terminalPreviewFor(opt)?.theme"
            :auto="opt.value === 'auto'"
          />
        </div>
        <div
          v-else
          class="theme-picker-swatch"
          :class="{ 'theme-picker-swatch--auto': opt.value === 'auto', 'theme-picker-swatch--label': previewFor(opt)?.type === 'color' }"
          :style="previewStyleFor(opt)"
        >
          <span class="theme-picker-swatch-label">
            <span class="theme-picker-swatch-label-text">{{ opt.label }}</span>
          </span>
          <component
            :is="themeBaseIconFor(opt)"
            :size="12"
            class="theme-picker-swatch-base-icon"
          />
        </div>
        <span v-if="terminalPreviewFor(opt)" class="theme-picker-cell-label">{{ opt.label }}</span>
        <span v-if="modelValue === opt.value" class="theme-picker-cell-check">✓</span>
      </div>
    </div>
  </BottomSheet>
</template>

<script setup lang="ts">
import DateTimeField from '@/components/common/DateTimeField.vue'
import SwitchControl from '@/components/common/SwitchControl.vue'
import CopyButton from '@/components/common/CopyButton.vue'
import { ref, reactive, computed, watch, onUnmounted, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
// Shared pill button language (.fbtn) used by the row's confirm/retry buttons.
import '@/assets/modal-footer-btn.css'
import { Eye, EyeOff, RefreshCw, ChevronsUpDown, Sun, Moon, Palette, Check, AlertTriangle, Info } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import ProviderIcon from '@/components/common/ProviderIcon.vue'
import ModelRow from '@/components/common/ModelRow.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import { useTabDrawer } from '@/composables/useTabDrawer'
import {
  formatVoiceShortcut,
  isShortcutCaptureActive,
  setShortcutCaptureActive,
  shortcutFromEvent,
} from '@/utils/voiceShortcut'
import TerminalPreviewCard from '@/components/common/TerminalPreviewCard.vue'
import { isDarkTheme, resolveThemeId } from '@/utils/themeMeta'
import { applyThemeWithReveal, headerThemeOrigin } from '@/utils/themeReveal'
import type { ModelPrice } from '@/utils/modelPrice'

const { t } = useI18n()

/** App 主题卡片预览（三色色块 + 主题名样例文字）。 */
export interface ColorPreview { type: 'color'; bg: string; text: string; accent: string; themeId: string }
/** 终端主题卡片预览（迷你终端）。theme 懒加载完成前可为 undefined（渲染骨架占位）。 */
export interface TerminalPreview { type: 'terminal'; themeId: string; theme?: import('@xterm/xterm').ITheme }
export type OptionPreview = ColorPreview | TerminalPreview

interface Props {
  label: string
  /**
   * The config key this row edits, mirrored onto the root element as
   * `data-settings-key`.
   *
   * Tests need a stable hook: rows are rendered in declaration order and their
   * classes are shared, so a positional selector breaks the moment a row is
   * added or reordered (and silently selects the wrong one rather than failing).
   */
  settingKey?: string
  description?: string
  /** Caveat about WHEN an edit takes effect (e.g. "may not apply mid-session").
   *  Always visible in the row, unlike `warning` which only shows inside the
   *  open editor. Absent means no note. */
  note?: string
  type: 'switch' | 'select' | 'multi-select' | 'number' | 'text' | 'shortcut' | 'date' | 'datetime' | 'slider' | 'action' | 'info' | 'header' | 'password' | 'textarea'
  modelValue?: unknown
  options?: SelectOption[]
  /** Async filter applied to options each time the select picker opens
   *  (e.g. font availability probing). When absent, options render as-is. */
  optionsFilter?: (options: SelectOption[]) => Promise<SelectOption[]>
  /** Optional per-option previews — when provided, the select renders as a
   *  theme grid picker instead of a plain option list. Two kinds supported:
   *  color (bg/text/accent swatch) and terminal (mini terminal preview). */
  optionPreviews?: Record<string, OptionPreview>
  min?: number
  max?: number
  step?: number
  /** Non-uniform stops. Only the native range uses indices; the model keeps the actual value. */
  sliderStops?: readonly number[]
  /** Hard input limit for text/textarea editors (server-enforced limits are
   *  surfaced here so the user cannot type a value that will be rejected). */
  maxLength?: number
  placeholder?: string
  /** multi-select only: label of the "select all" row. Its presence also tells
   *  the row how to render an empty selection (an empty list means "all"). */
  allOptionLabel?: string
  needsRestart?: boolean
  disabled?: boolean
  forceClose?: boolean
  warning?: string
  noDivider?: boolean
  defaultValue?: unknown
  displayFormat?: 'percent' | 'raw'
  displayTransform?: (value: unknown) => unknown
  /** Progress bar for info-type items: { value, max }. `active: false` renders
   *  the bar without stripes, for backlog that cannot progress right now. */
  progress?: { value: number; max: number; active?: boolean }
  /** Show a refresh icon inside the progress bar area */
  refreshable?: boolean
  /** Refresh animation state */
  refreshing?: boolean
  /** Terminal theme lazy-load failed — show a retry banner in the terminal grid. */
  terminalThemeLoadError?: boolean
  /** Retry handler for a failed terminal theme lazy-load. */
  onRetryTerminalThemes?: () => void
  /**
   * Play the circular theme-reveal when an option is chosen from the theme grid.
   * Set on the app-theme row only; the reveal starts from the same top-right
   * spot as the header's quick picker (see utils/themeReveal). Off for every
   * other select, including the terminal-theme grid.
   */
  revealOnSelect?: boolean
  /**
   * Shared AI-summary-model config status to show as a pill on this row.
   * Absent means "no pill" — only the rows that jump to the AI summary panel
   * set it. The parent resolves the status; this component owns its display.
   */
  summaryModelStatus?: 'configured' | 'unconfigured'
  /**
   * This row is visible only because a settings search reached it, i.e. its
   * own `dependsOn` condition is not met (the DingTalk credentials while the
   * push mode is 飞书). It is shown read-only: editing a value the rest of the
   * panel says does not apply would be a setting with no effect.
   */
  searchForced?: boolean
  /**
   * A value the row shows as copyable (e.g. a repository URL). Renders a copy
   * button on the right; clicking it copies without triggering the row's own
   * click action. Absent means no copy button.
   */
  copyValue?: string
}

const props = withDefaults(defineProps<Props>(), {
  searchForced: false,
  modelValue: undefined,
  options: undefined,
  optionPreviews: undefined,
  min: undefined,
  max: undefined,
  step: undefined,
  placeholder: '',
  description: '',
  note: '',
  needsRestart: false,
  disabled: false,
  forceClose: false,
  warning: '',
  noDivider: false,
  defaultValue: undefined,
  summaryModelStatus: undefined,
  revealOnSelect: false,
  copyValue: '',
})

const emit = defineEmits<{
  'update:modelValue': [value: unknown]
  click: []
  editToggle: [open: boolean]
  discard: []
  refresh: []
}>()

const editing = ref(false)
const editValue = ref<unknown>(null)
const showPassword = ref(false)
// Shortcut recorder. `shortcutPreview` shows the modifiers held so far, so
// Ctrl+M does not look like nothing happened between the two key presses.
const shortcutInputRef = ref<HTMLInputElement | null>(null)
const shortcutPreview = ref('')
/** Keys that only qualify a combination; pressing one alone records nothing. */
const MODIFIER_KEYS = new Set(['Control', 'Shift', 'Alt', 'Meta', 'AltGraph', 'CapsLock'])

watch(editing, (open) => {
  if (props.type !== 'shortcut') return
  setShortcutCaptureActive(open)
  shortcutPreview.value = ''
  if (open) void nextTick(() => shortcutInputRef.value?.focus())
})

onUnmounted(() => {
  // Leaving the page mid-recording must not leave the overlay deaf to keys.
  if (props.type === 'shortcut' && isShortcutCaptureActive()) setShortcutCaptureActive(false)
})

/** Save what was just pressed and close the recorder. */
function onShortcutKeydown(e: KeyboardEvent) {
  // Keep the browser (F5, Ctrl+S, Ctrl+W) out of it. The dictation overlay
  // listens on window in the capture phase and therefore runs first; it stays
  // quiet because `setShortcutCaptureActive(true)` told it to.
  e.preventDefault()
  e.stopImmediatePropagation()
  if (e.key === 'Escape') {
    cancelShortcutEdit()
    return
  }
  if (MODIFIER_KEYS.has(e.key)) {
    // Only qualifiers so far: echo them, and wait for the actual key.
    const mods: string[] = []
    if (e.ctrlKey) mods.push('Ctrl')
    if (e.altKey) mods.push('Alt')
    if (e.shiftKey) mods.push('Shift')
    if (e.metaKey) mods.push('Meta')
    shortcutPreview.value = mods.join('+')
    return
  }
  const value = shortcutFromEvent(e)
  if (!value) return
  emit('update:modelValue', value)
  editing.value = false
  emit('editToggle', false)
}

function cancelShortcutEdit() {
  editing.value = false
  emit('editToggle', false)
}
// Draft for the split date + time editor. Kept apart from `editValue` because
// the two inputs are edited independently: the user may change the time and
// leave the date alone, and the emitted value is only assembled on confirm.
const datetimeDraft = reactive({ date: '', time: '' })
const selectPicker = useTabDrawer('settings', { autoRestore: false })
// Same tab id as selectPicker so effectiveOpen resolves on the settings page.
// Only one of the two drawers is used per select (themed grid vs plain list).
const themePicker = useTabDrawer('settings', { autoRestore: false })

/** Whether this select should render the theme grid picker (has per-option previews). */
const isThemeSelect = computed(() => !!props.optionPreviews)

/** Whether this theme select uses terminal preview cards (any option is terminal-typed). */
const isTerminalThemeSelect = computed(() =>
  !!props.optionPreviews &&
  Object.values(props.optionPreviews).some(p => p.type === 'terminal')
)

export interface SelectOption {
  label: string
  value: unknown
  /** When set, the option renders as a shared ModelRow (provider icon + name
   *  over id) instead of a plain label. Holds the display name for provider
   *  detection. */
  modelName?: string
  /** Raw model id shown as the ModelRow's second line (hidden when it equals
   *  the label). Only meaningful together with `modelName`. */
  modelId?: string
  /** Per-million-token list price; absent when the catalog has no trustworthy
   *  number for this model (the row then shows no tag). */
  modelPrice?: ModelPrice
  /** The agent's own billing multiplier ("x0.06 credits"). Takes precedence
   *  over `modelPrice` in the row's single cost tag. */
  modelCredits?: string
  groupKey?: string
  /** Literal heading for a group that has no i18n key (a provider name).
   *  When set it wins over `t(groupKey)`. */
  groupLabel?: string
  badgeKey?: string
  /** CSS font-family used to render this option's label in its own font. */
  previewFont?: string
}
interface SelectGroup { groupKey?: string; label?: string; options: SelectOption[] }

/** Options actually rendered: props.options, replaced by the async filter
 *  result while the picker is open (null until a filter has produced output). */
const displayOptions = ref<SelectOption[] | null>(null)

/** The options list used for rendering (filtered when a filter produced output). */
const renderOptions = computed<SelectOption[] | undefined>(() => displayOptions.value ?? (props.options as SelectOption[] | undefined))

/**
 * Whether this select is a model picker (its options carry a `modelName`).
 * Drives the search box + two-line model rows, which only make sense for model
 * lists; transport / font / theme selects keep their plain behavior.
 */
const isModelSelect = computed(() => !!renderOptions.value?.some(o => o.modelName))

/**
 * Whether the picker carries a search box: model pickers (long, grouped) and
 * multi-select pickers (the usage meter's agent scope grows with every agent
 * created). Plain single selects are short and keep their uncluttered list.
 */
const showSearch = computed(() => isModelSelect.value || props.type === 'multi-select')

const searchPlaceholder = computed(() =>
  isModelSelect.value
    ? t('chat.sessionSetting.searchPlaceholder')
    : t('search.defaultPlaceholder'),
)

/** Search text for the picker. */
const searchQuery = ref('')

/** Options after applying the search filter (by name, raw id, or the
 *  provider heading the row sits under — the built-in agent lists models from
 *  every provider, so "MiniMax" is the most natural way to narrow it). */
const filteredRenderOptions = computed<SelectOption[] | undefined>(() => {
  const opts = renderOptions.value
  if (!opts) return opts
  const q = searchQuery.value.toLowerCase().trim()
  if (!q) return opts
  return opts.filter(o =>
    o.label.toLowerCase().includes(q) ||
    (o.modelId ?? '').toLowerCase().includes(q) ||
    (o.groupLabel ?? '').toLowerCase().includes(q),
  )
})

/** Reset the filtered snapshot (called whenever the plain select closes). */
function resetDisplayOptions() {
  displayOptions.value = null
}

/** Kick off the async options filter (if any) and store its result. */
function refreshDisplayOptions() {
  resetDisplayOptions()
  const opts = props.options as SelectOption[] | undefined
  if (!props.optionsFilter || !opts) return
  void props.optionsFilter(opts).then((filtered) => {
    displayOptions.value = filtered
  }).catch(() => { /* keep unfiltered list on failure */ })
}

/** Close the plain select picker and clear the filtered snapshot. */
function closeSelectPicker() {
  selectPicker.close()
  resetDisplayOptions()
  searchQuery.value = ''
}

/** Group the visible options by groupKey (when present). Options without a
 *  groupKey render as a single flat list — unchanged legacy behavior.
 *
 *  Grouping is applied to the SEARCH-FILTERED list: grouping the unfiltered one
 *  would keep headings whose options the query just hid. */
const renderGroups = computed<SelectGroup[]>(() => {
  const opts = filteredRenderOptions.value ?? []
  if (!opts.some(o => o.groupKey)) return [{ options: opts }]
  const groups: SelectGroup[] = []
  for (const opt of opts) {
    const last = groups[groups.length - 1]
    if (!last || last.groupKey !== opt.groupKey) groups.push({ groupKey: opt.groupKey, label: opt.groupLabel, options: [opt] })
    else last.options.push(opt)
  }
  return groups
})

/** Look up the preview payload for an option value. */
function previewFor(opt: { label: string; value: unknown }): OptionPreview | undefined {
  return props.optionPreviews?.[String(opt.value)]
}

/** Narrow an option's preview to a terminal preview (undefined for color/absent). */
function terminalPreviewFor(opt: { label: string; value: unknown }): TerminalPreview | undefined {
  const p = previewFor(opt)
  return p?.type === 'terminal' ? p : undefined
}

/** Build the inline style for a color swatch. Auto option gets a light/dark split. */
function previewStyleFor(opt: { label: string; value: unknown }): Record<string, string> {
  if (opt.value === 'auto') {
    return {
      background:
        'linear-gradient(135deg, #ffffff 0%, #ffffff 48%, #1a1a2e 52%, #1a1a2e 100%)',
    }
  }
  const p = props.optionPreviews?.[String(opt.value)]
  if (!p || p.type !== 'color') return {}
  return {
    background: p.bg,
    color: p.text,
    '--swatch-accent': p.accent,
  }
}

/**
 * Light/dark indicator icon for a color swatch (sun for light, moon for dark).
 * Auto follows the resolved system theme, mirroring the AppHeader theme menu.
 */
function themeBaseIconFor(opt: { label: string; value: unknown }) {
  const themeId = opt.value === 'auto' ? resolveThemeId('auto') : String(opt.value)
  return isDarkTheme(themeId) ? Moon : Sun
}

// Other sliders and keyboard changes keep the inactivity debounce.
let sliderDebounceTimer: ReturnType<typeof setTimeout> | null = null
const SLIDER_DEBOUNCE_MS = 300

/**
 * Live value for the readout label, set while dragging.
 *
 * The label must follow the thumb, but `modelValue` only changes after the
 * debounce above, so `sliderDisplayValue` used to sit on the old number until
 * the drag ended — the user could not see what they were about to pick.
 */
const liveSliderValue = ref<number | null>(null)
const previewOnDrag = computed(() => props.settingKey === 'uiScale' || props.settingKey === 'chatFontScale')
const sliderPosition = computed(() => {
  const value = previewOnDrag.value ? (liveSliderValue.value ?? props.modelValue) : props.modelValue
  return props.sliderStops ? props.sliderStops.indexOf(value as number) : value
})

function clearSliderDebounce() {
  if (sliderDebounceTimer) {
    clearTimeout(sliderDebounceTimer)
    sliderDebounceTimer = null
  }
}
onUnmounted(clearSliderDebounce)

// UI scale resizes the track itself. Even a long pause must not move it
// underneath the pointer. Capture also covers release outside the track.
const scalePointer = ref<number | null>(null)

function startScaleDrag(e: PointerEvent) {
  if (!previewOnDrag.value || props.disabled || e.button !== 0 || scalePointer.value !== null) return
  const slider = e.currentTarget as HTMLInputElement
  slider.setPointerCapture?.(e.pointerId)
  clearSliderDebounce()
  scalePointer.value = e.pointerId
}

function endScaleDrag(e: PointerEvent) {
  if (e.pointerId !== scalePointer.value) return
  scalePointer.value = null
  const value = liveSliderValue.value
  if (e.type === 'pointerup' && !props.disabled && value !== null && value !== props.modelValue) {
    emit('update:modelValue', value)
  } else {
    liveSliderValue.value = null
  }
}

// Whatever the parent does with the value — accept it or hand back a different
// one — the preview is over and the label follows the value in effect again.
// This is also what keeps a later external change (auto-fit, another device)
// visible: the echoes of a real parent are often the same number, and a value
// that never changes would otherwise leave a stale preview on screen forever.
watch(() => props.modelValue, () => {
  if (scalePointer.value === null) liveSliderValue.value = null
})

// Close editor when parent forces close (another editor opened)
watch(() => props.forceClose, (val) => {
  if (val && editing.value) {
    // Password editor with modified input: notify parent so it can show feedback
    if (props.type === 'password' && editValue.value !== props.modelValue) {
      emit('discard')
    }
    editing.value = false
    emit('editToggle', false)
  }
  if (val && selectPicker.isOpen.value) {
    closeSelectPicker()
    emit('editToggle', false)
  }
})

const displayValue = computed(() => {
  if (props.type === 'password') {
    if (props.modelValue !== undefined && props.modelValue !== '') {
      return '••••••'
    }
    return props.placeholder
  }
  if (props.type === 'textarea') {
    if (props.modelValue && String(props.modelValue).length > 50) {
      return String(props.modelValue).substring(0, 50) + '…'
    }
    return props.modelValue ? String(props.modelValue) : props.placeholder
  }
  if (props.type === 'select' && props.options?.length) {
    const opt = props.options.find(o => o.value === props.modelValue)
    return opt?.label ?? props.modelValue ?? props.placeholder
  }
  if (props.type === 'multi-select') {
    const values = Array.isArray(props.modelValue) ? (props.modelValue as (string | number)[]) : []
    if (values.length === 0) return props.allOptionLabel ?? props.placeholder
    // Same compact form as MenuSelect: the first label plus a count. The full
    // list is one tap away, and a settings row must not grow with the selection.
    const labels = values.map(v => props.options?.find(o => o.value === v)?.label ?? String(v))
    return labels.length === 1 ? labels[0] : `${labels[0]} +${labels.length - 1}`
  }
  if (props.type === 'shortcut') {
    return props.modelValue ? formatVoiceShortcut(String(props.modelValue)) : props.placeholder
  }
  if (props.modelValue !== undefined && props.modelValue !== '') {
    const v = props.displayTransform ? props.displayTransform(props.modelValue) : props.modelValue
    return String(v)
  }
  return props.placeholder
})

/** modelName of the currently selected option (for ProviderIcon rendering). */
const selectedOptionModelName = computed(() => {
  if (props.type !== 'select' || !props.options?.length) return null
  const opt = props.options.find(o => o.value === props.modelValue)
  return opt?.modelName ?? null
})

function onSwitchChange(checked: boolean) {
  emit('update:modelValue', checked)
}

function onSliderInput(e: Event) {
  const position = Number((e.target as HTMLInputElement).value)
  const value = props.sliderStops?.[position] ?? position
  liveSliderValue.value = value
  if (scalePointer.value !== null) return
  clearSliderDebounce()
  sliderDebounceTimer = setTimeout(() => {
    emit('update:modelValue', value)
    sliderDebounceTimer = null
  }, SLIDER_DEBOUNCE_MS)
}

const sliderDisplayValue = computed(() => {
  // While a drag is pending the label previews it; once the emit went out the
  // label waits for the parent (cleared by the watch above).
  const value = liveSliderValue.value ?? props.modelValue
  if (value == null) return ''
  if (props.displayFormat === 'percent') return `${Math.round((value as number) * 100)}%`
  return String(value)
})

/**
 * Typed-in value support.
 *
 * The range input only moves in `step` jumps, so landing on an exact number is
 * fiddly — especially on touch. Clicking the readout opens a field in the SAME
 * unit the readout shows (`125` for 125%, `13` for a raw 13), which keeps the
 * number the user sees and the number they type identical.
 */
const sliderEditing = ref(false)
const sliderDraft = ref('')
const sliderInputRef = ref<HTMLInputElement | null>(null)

/** Decimals implied by `step`, so 0.01 does not store 1.2500000000000002. */
function stepDecimals(step: number | undefined): number {
  if (!step || !Number.isFinite(step) || step <= 0) return 2
  const s = String(step)
  const dot = s.indexOf('.')
  return dot === -1 ? 0 : Math.min(s.length - dot - 1, 6)
}

function startSliderEdit() {
  if (props.disabled) return
  const value = liveSliderValue.value ?? props.modelValue
  if (value == null) return
  sliderDraft.value = props.displayFormat === 'percent'
    ? String(Math.round((value as number) * 100))
    : String(value)
  sliderEditing.value = true
  nextTick(() => {
    sliderInputRef.value?.focus()
    sliderInputRef.value?.select()
  })
}

function cancelSliderInput() {
  sliderEditing.value = false
}

/**
 * Commit the typed value.
 *
 * Anything unparseable (empty, "abc", a lone "-") is treated as a cancel: the
 * readout returns to the value in effect rather than inventing one. A number
 * outside [min, max] is clamped — the slider has no way to represent it, and
 * silently keeping the typed value would show a thumb that disagrees with the
 * label.
 */
function commitSliderInput() {
  if (!sliderEditing.value) return
  sliderEditing.value = false
  const raw = sliderDraft.value.replace('%', '').trim()
  if (raw === '') return
  const typed = Number(raw)
  if (!Number.isFinite(typed)) return

  let value = props.displayFormat === 'percent' ? typed / 100 : typed
  const lo = props.min ?? Number.NEGATIVE_INFINITY
  const hi = props.max ?? Number.POSITIVE_INFINITY
  value = Math.min(Math.max(value, lo), hi)
  if (props.sliderStops && props.sliderStops.length > 0) {
    const target = value
    value = props.sliderStops.reduce((best, stop) =>
      Math.abs(stop - target) < Math.abs(best - target) ? stop : best)
  } else if (props.step && props.step > 0) {
    const base = Number.isFinite(props.min) ? (props.min as number) : 0
    const snapped = base + Math.round((value - base) / props.step) * props.step
    // Re-clamp: snapping can step just past a bound when `max` is off-grid.
    value = Math.min(Math.max(snapped, lo), hi)
  }
  if (!props.sliderStops) value = Number(value.toFixed(stepDecimals(props.step)))
  // A drag may still be waiting on its debounce; that emit would overwrite the
  // typed value a moment later, so the typed value wins and the drag is dropped.
  clearSliderDebounce()
  if (value === props.modelValue) {
    // Already in effect: just end the preview so the readout matches it.
    liveSliderValue.value = null
    return
  }
  // Show it immediately; the watch above hands control back to the parent
  // once it has stored the value.
  liveSliderValue.value = value
  emit('update:modelValue', value)
}

function resetSlider() {
  clearSliderDebounce()
  // Reset is the value now in effect. Show it immediately (falling back to
  // modelValue would flash the old value when the parent does not echo) and
  // wait for the parent to confirm it like any other change.
  liveSliderValue.value =
    typeof props.defaultValue === 'number' ? props.defaultValue : null
  emit('update:modelValue', props.defaultValue)
}

function handleClick() {
  if (props.type === 'header') return
  if (props.type === 'action') {
    emit('click')
    return
  }
  // switch / slider / info: no click action (controls handle their own input)
  if (props.type === 'switch' || props.type === 'slider' || props.type === 'info') {
    return
  }
  // select / multi-select: open BottomSheet picker (theme grid when previews
  // are provided — only single selects use it).
  if (props.type === 'select' || props.type === 'multi-select') {
    if (props.type === 'select' && isThemeSelect.value) {
      themePicker.open()
      selectPicker.close()
    } else {
      selectPicker.open()
      themePicker.close()
      // Fresh search each open, like the chat model drawer.
      searchQuery.value = ''
      refreshDisplayOptions()
    }
    emit('editToggle', true)
    return
  }
  // number / text / password / textarea / date / datetime: toggle inline editor
  editing.value = !editing.value
  if (editing.value) {
    editValue.value = props.modelValue
    showPassword.value = false
    if (props.type === 'datetime') {
      const parts = splitDatetimeValue(props.modelValue)
      datetimeDraft.date = parts.date
      datetimeDraft.time = parts.time
    }
  }
  emit('editToggle', editing.value)
}

/** Current multi-selection as a plain array (never the raw prop). */
const selectedValues = computed<(string | number)[]>(() =>
  Array.isArray(props.modelValue) ? (props.modelValue as (string | number)[]) : [],
)

/** 全选 = clear the filter: an empty list means "every agent", and it keeps
 *  meaning that when a new agent is created later. */
function selectAllOptions() {
  emit('update:modelValue', [])
}

function closeMultiPicker() {
  closeSelectPicker()
  emit('editToggle', false)
}

function isOptionSelected(value: unknown): boolean {
  if (props.type === 'multi-select') {
    return Array.isArray(props.modelValue) && (props.modelValue as unknown[]).includes(value)
  }
  return props.modelValue === value
}

function selectOption(value: unknown) {
  if (props.type === 'multi-select') {
    const current = Array.isArray(props.modelValue) ? [...(props.modelValue as (string | number)[])] : []
    const idx = current.indexOf(value as string | number)
    if (idx >= 0) current.splice(idx, 1)
    else current.push(value as string | number)
    // Deliberately stays open: the footer's 完成 closes it.
    emit('update:modelValue', current)
    return
  }
  closeSelectPicker()
  themePicker.close()
  emit('editToggle', false)
  if (props.revealOnSelect) {
    // Let the sheet disappear before wiping, so it is not captured in the
    // transition snapshots. The reveal starts from the same top-right spot as
    // the header's quick picker — identical effect on both entry points.
    void nextTick().then(() => {
      applyThemeWithReveal(() => { emit('update:modelValue', value) }, {
        origin: headerThemeOrigin(),
      })
    })
    return
  }
  emit('update:modelValue', value)
}

/**
 * Split a stored anchor into the two editor inputs.
 *
 * Accepts both shapes the server stores: "YYYY-MM-DD" (a pre-existing rule, or
 * a rule whose time is midnight) and "YYYY-MM-DDTHH:MM[:SS]". An empty time
 * means "date only" and is shown as 00:00 — the two are the same instant, and
 * the canonical form the server writes back drops a midnight time anyway.
 */
function splitDatetimeValue(value: unknown): { date: string; time: string } {
  const raw = String(value ?? '').trim()
  if (!raw) return { date: '', time: '' }
  const sep = raw.indexOf('T')
  if (sep < 0) return { date: raw, time: '' }
  return { date: raw.slice(0, sep), time: raw.slice(sep + 1) }
}

/**
 * Assemble the two editor inputs into the value the server accepts.
 *
 * A time of 00:00 (or an untouched time field) collapses to the date-only form:
 * sending "2026-10-05T00:00:00" and "2026-10-05" mean the same thing to the
 * meter, and the short form keeps config.yaml readable. Seconds are kept only
 * when non-zero, matching the canonical format in model.FormatUsageMeterAnchor.
 */
function joinDatetimeValue(date: string, time: string): string {
  const d = date.trim()
  if (!d) return ''
  const t = time.trim()
  if (!t || t === '00:00' || t === '00:00:00') return d
  // `time` inputs yield "HH:MM" or "HH:MM:SS" depending on the step; normalise
  // to seconds so the server has one shape to parse.
  return `${d}T${t.length === 5 ? `${t}:00` : t}`
}

function confirmEdit() {
  if (props.type === 'number') {
    const num = Number(editValue.value)
    if (!isNaN(num)) {
      emit('update:modelValue', num)
    }
  } else if (props.type === 'date') {
    // A cleared native date input yields "". Emitting it would send an empty
    // anchor_date, which the server rejects — the row would then look edited
    // but stay unchanged with no explanation. Keep the old value instead.
    const v = String(editValue.value ?? '').trim()
    if (v) emit('update:modelValue', v)
  } else if (props.type === 'datetime') {
    // Same empty-guard as the date editor: a cleared date half must not emit an
    // empty anchor. A cleared TIME half is fine — it means "date only", which
    // the server reads as local midnight.
    const v = joinDatetimeValue(datetimeDraft.date, datetimeDraft.time)
    if (v) emit('update:modelValue', v)
  } else {
    emit('update:modelValue', editValue.value)
  }
  editing.value = false
  emit('editToggle', false)
}
</script>

<style scoped>
.settings-item {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  padding: calc(5 * var(--dp)) var(--space-7);
  min-height: 0;
  cursor: pointer;
  gap: var(--space-2);
  background: var(--bg-primary);
  position: relative;
}

.settings-item::after {
  content: '';
  position: absolute;
  bottom: 0;
  left: 0;
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}

.settings-item--no-divider::after {
  display: none;
}

.settings-item--disabled {
  opacity: var(--opacity-muted);
  pointer-events: none;
}

/* Reached by a settings search but hidden by its own condition: dim it the
   same way as a disabled row, so the row reads as "shown for this search" and
   not as the normal state of the panel. */
.settings-item--search-forced {
  opacity: var(--opacity-muted);
}

.settings-item__forced-hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  white-space: nowrap;
}

.settings-item__left {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  flex-shrink: 1;
  min-width: 0;
}

.settings-item__text {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.settings-item__label {
  font-size: var(--font-size-md);
  color: var(--text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.settings-item__badge {
  font-size: var(--font-size-xs);
  padding: 1px var(--space-3);
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-muted);
  white-space: nowrap;
  flex-shrink: 0;
}

/* Shared AI-summary-model config status pill. Tinted via color-mix on the
   theme-aware success/warning tokens, matching the forge "configured" pill. */
.settings-item__status-pill {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  padding: 1px var(--space-4);
  border-radius: var(--radius-full);
  border: 1px solid transparent;
  white-space: nowrap;
}

.settings-item__status-pill--configured {
  color: var(--color-success);
  background: color-mix(in srgb, var(--color-success) 12%, transparent);
  border-color: color-mix(in srgb, var(--color-success) 35%, transparent);
}

.settings-item__status-pill--unconfigured {
  color: var(--color-yellow);
  background: color-mix(in srgb, var(--color-yellow) 12%, transparent);
  border-color: color-mix(in srgb, var(--color-yellow) 35%, transparent);
}

/* Warning tint on the row label when the shared model is unconfigured, so the
   row reads as "needs attention" rather than just carrying a small pill. */
.settings-item--warn .settings-item__label {
  color: var(--color-yellow);
}

/* Inline description (always visible below label row) */
.settings-item__desc {
  width: 100%;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  line-height: var(--line-height-normal);
  overflow-wrap: break-word;
  margin-top: 0;
}

/* Inline note: a "when does this take effect" caveat. Muted like the desc but
   with a leading info glyph so it reads as an aside, not part of the field's
   own description. */
.settings-item__note {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
  width: 100%;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  line-height: var(--line-height-normal);
  overflow-wrap: break-word;
  margin-top: var(--space-2);
}
.settings-item__note-icon {
  flex-shrink: 0;
  margin-top: calc(2 * var(--dp));
}

.settings-item__right {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
}

/* At large UI scales, keep the track and reset button inside a narrow row. */
.settings-item__right--scale {
  max-width: 100%;
}

.settings-item__right--scale .settings-item__slider-reset {
  flex-shrink: 0;
}

.settings-item__value {
  font-size: var(--font-size-md);
  color: var(--text-secondary);
  max-width: calc(160 * var(--dp));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Copy action on rows that expose a literal value (repository URL). Kept a
   square icon target so the row height does not change when it is present. */
.settings-item__copy-btn {
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border-radius: calc(6 * var(--dp));
  color: var(--text-muted);
}
@media (hover: hover) {
  .settings-item__copy-btn:hover {
    background: var(--bg-secondary);
    color: var(--text-primary);
  }
}

/* Info-type: detail row with quantity text and action icons */
.settings-item__info-row {
  width: 100%;
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

.settings-item__info-detail {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-md);
  color: var(--text-secondary);
  word-break: break-all;
  line-height: var(--line-height-snug);
}

/* Progress bar for info-type items (rendered via parent, not in info-row) */
.settings-item__progress {
  width: 100%;
  margin-top: var(--space-4);
}

.settings-item__progress-track {
  height: calc(3 * var(--dp));
  background: var(--bg-tertiary);
  border-radius: var(--radius-xs);
  overflow: visible;
  position: relative;
}

.settings-item__progress-bar {
  height: 100%;
  background: var(--accent-color);
  border-radius: var(--radius-xs);
  transition: width 0.5s ease;
}

.settings-item__progress-bar--active {
  background-image: linear-gradient(
    -45deg,
    rgba(255, 255, 255, 0.15) 25%,
    transparent 25%,
    transparent 50%,
    rgba(255, 255, 255, 0.15) 50%,
    rgba(255, 255, 255, 0.15) 75%,
    transparent 75%
  );
  background-size: calc(12 * var(--dp)) calc(12 * var(--dp));
  animation: progress-stripe 0.8s linear infinite;
}

@keyframes progress-stripe {
  0% { background-position: 0 0; }
  100% { background-position: 12px 0; }
}

/* Refresh icon in info row */
.settings-item__refresh {
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--space-3);
  margin: calc(-6 * var(--dp)) 0;
  color: var(--text-muted);
  cursor: pointer;
  flex-shrink: 0;
  transition: color var(--duration-base) ease;
}

.settings-item__refresh.refresh-spin--active {
  color: var(--accent-color);
}

@media (hover: hover) {
  .settings-item__refresh:hover {
    color: var(--accent-color);
  }
}

/* Section header */
.settings-item__header {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  padding: var(--space-7) var(--space-7) var(--space-2);
  text-transform: uppercase;
  letter-spacing: calc(0.5 * var(--dp));
  font-weight: var(--font-weight-medium);
}

/* ── Inline Editor ── */
.settings-item__editor {
  background: var(--bg-primary);
  border-top: 0.5px solid var(--border-color);
  padding: var(--space-2) 0;
}

/* Input row (number / text / password) */
.settings-item__input-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-7);
}

/* Date + time editor: the two inputs share the row's free space so the
   confirm button keeps its natural width. Without `min-width: 0` a native
   date input refuses to shrink below its intrinsic width and pushes the
   button off the row on narrow screens. */
.settings-item__input-row--datetime :deep(.settings-item__text-input) {
  min-width: 0;
  flex: 1 1 auto;
}

/* The time half needs less room than the date half, but must not collapse to
   the spinner-only width. */
.settings-item__input-row--datetime :deep(.settings-item__text-input[type='time']) {
  flex: 0 1 9em;
}

/* 24px tall to match the .fbtn buttons in the same rows, but kept
   RECTANGULAR (--radius-sm) so a field never reads as a pill button. Font
   size is not reduced — a value must not render smaller than its label. */
.settings-item__number-input,
.settings-item__input-row :deep(.picker-field),
.settings-item__text-input {
  flex: 1;
  min-width: 0;
  height: calc(24 * var(--dp));
  padding: 0 var(--space-6);
  font-size: var(--font-size-lg);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  outline: none;
}

.settings-item__number-input:focus,
.settings-item__text-input:focus {
  border-color: var(--accent-color);
}

/* Password toggle button */
.settings-item__editor-toggle {
  flex-shrink: 0;
  padding: var(--space-4);
  border: none;
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
  font-size: var(--font-size-2xl);
  cursor: pointer;
  line-height: 1;
}

/* Shape/colour come from the shared .fbtn pill; only layout is local. */
.settings-item__editor-confirm {
  flex-shrink: 0;
}

/* Textarea editor */
.settings-item__textarea-row {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-7);
}

.settings-item__textarea-input {
  width: 100%;
  min-height: calc(120 * var(--dp));
  padding: var(--space-4) var(--space-6);
  font-size: var(--font-size-md);
  font-family: inherit;
  line-height: var(--line-height-normal);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  outline: none;
  resize: vertical;
}

.settings-item__textarea-input:focus {
  border-color: var(--accent-color);
}

.settings-item__textarea-actions {
  display: flex;
  justify-content: flex-end;
}

.settings-item__textarea-warning {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  padding: var(--space-2) var(--space-7) var(--space-4);
  line-height: var(--line-height-snug);
}
</style>

<!-- Non-scoped styles for BottomSheet-teleported select option rows -->
<style>
/* Model-picker search row: sticky so it stays put while the list scrolls. */
.settings-item__search-row {
  position: sticky;
  top: 0;
  z-index: 1;
  padding: var(--space-4) var(--space-7);
  background: var(--bg-secondary);
  border-bottom: 0.5px solid var(--border-color);
  flex-shrink: 0;
}

.settings-item__option-empty {
  padding: calc(24 * var(--dp)) var(--space-7);
  text-align: center;
  color: var(--text-muted);
  font-size: var(--font-size-md);
  flex-shrink: 0;
}

.settings-item__option {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  padding: var(--space-4) var(--space-7);
  cursor: pointer;
  min-height: calc(38 * var(--dp));
  position: relative;
  /* The option rows are flex children of the scrolling `.bs-body` column. Without
     this they default to flex-shrink:1, so a long list (many models) squashes
     every row toward `min-height` instead of scrolling — the two-line ModelRow
     gets clipped. Pin the natural height and let the body scroll. */
  flex-shrink: 0;
}

.settings-item__option::after {
  content: '';
  position: absolute;
  bottom: 0;
  left: 0;
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}

.settings-item__option:last-child::after {
  display: none;
}

@media (hover: hover) {
  .settings-item__option:hover {
    background: var(--bg-tertiary);
  }
}

.settings-item__option:active {
  background: var(--bg-tertiary);
}

.settings-item__option--active {
  background: color-mix(in srgb, var(--accent-color, #4a90d9) 8%, var(--bg-primary, #fff));
}

/* Plain (non-model) option label takes the flexible middle slot. */
.settings-item__option-labels {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: baseline;
  gap: var(--space-2);
}

.settings-item__option-label {
  font-size: var(--font-size-md);
  color: var(--text-primary);
  min-width: 0;
}

.settings-item__option-check {
  font-size: var(--font-size-xl);
  color: var(--accent-color);
  font-weight: var(--font-weight-semibold);
  flex-shrink: 0;
  margin-left: auto;
}

/* Group header inside the select option list (font picker). */
.settings-item__option-group {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-muted);
  text-transform: uppercase;
  letter-spacing: calc(0.5 * var(--dp));
  padding: var(--space-5) var(--space-7) var(--space-2);
  background: var(--bg-secondary);
}

/* Small badge (e.g. "内置" for bundled fonts). */
.settings-item__option-badge {
  font-size: var(--font-size-xs);
  line-height: 1;
  padding: calc(3 * var(--dp)) var(--space-3);
  border-radius: var(--radius-sm);
  color: var(--text-secondary);
  background: var(--bg-tertiary);
  flex-shrink: 0;
  white-space: nowrap;
}

/* ── Theme picker grid ── */
.theme-picker-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(calc(96 * var(--dp)), 1fr));
  gap: var(--space-5);
  padding: var(--space-6) var(--space-7) var(--space-8);
}

.theme-picker-grid--wide {
  grid-template-columns: repeat(auto-fill, minmax(calc(140 * var(--dp)), 1fr));
}

/* Terminal theme lazy-load failure banner (spans full grid width) */
.theme-picker-error {
  grid-column: 1 / -1;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-6);
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, #ef4444 10%, var(--bg-secondary));
  border: 1px solid color-mix(in srgb, #ef4444 30%, transparent);
}

.theme-picker-error-text {
  font-size: var(--font-size-sm);
  color: #ef4444;
  line-height: var(--line-height-snug);
}

/* Shape/colour come from the shared .fbtn pill; only layout is local. */
.theme-picker-error-retry {
  flex-shrink: 0;
}

.theme-picker-swatch--terminal {
  height: calc(88 * var(--dp));
  border: none;
  background: transparent;
}

.theme-picker-cell {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: var(--space-3);
  cursor: pointer;
  position: relative;
}

.theme-picker-swatch {
  height: calc(64 * var(--dp));
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-color);
  position: relative;
  overflow: hidden;
  transition: box-shadow var(--duration-base) ease, transform var(--duration-base) ease;
}

.theme-picker-swatch--auto {
  /* light/dark split is set via inline background */
  border: 2px dashed var(--border-color);
}

/* Light/dark indicator icon in the top-right corner of a color swatch */
.theme-picker-swatch-base-icon {
  position: absolute;
  top: calc(5 * var(--dp));
  right: calc(5 * var(--dp));
  color: var(--swatch-accent, var(--text-muted));
  flex-shrink: 0;
}

.theme-picker-swatch-label {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  text-align: center;
  padding: var(--space-2) var(--space-3);
}

.theme-picker-swatch-label-text {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  line-height: 1.3;
  color: inherit;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
  overflow-wrap: break-word;
}

.theme-picker-swatch--auto .theme-picker-swatch-label-text {
  color: #666666;
}

.theme-picker-cell--active .theme-picker-swatch {
  box-shadow: 0 0 0 calc(2 * var(--dp)) var(--accent-color);
  transform: scale(1.02);
}

.theme-picker-cell-label {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  text-align: center;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.theme-picker-cell-check {
  position: absolute;
  top: calc(2 * var(--dp));
  left: calc(2 * var(--dp));
  width: calc(18 * var(--dp));
  height: calc(18 * var(--dp));
  border-radius: 50%;
  background: var(--accent-color);
  color: #fff;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-bold);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 1;
}

@media (hover: hover) {
  .theme-picker-cell:hover .theme-picker-swatch {
    box-shadow: 0 0 0 1px var(--accent-color);
  }
}
</style>
