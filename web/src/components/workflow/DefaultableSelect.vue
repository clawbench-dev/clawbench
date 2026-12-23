<template>
  <MenuSelect
    ref="selectRef"
    :model-value="modelValue"
    :options="mergedOptions"
    block
    :match-trigger-width="true"
    :disabled="disabled"
    :placeholder="placeholder"
    @update:model-value="(v: unknown) => pick(String(v))"
  >
    <template #trigger="{ label }">
      <span class="wf-ds-trigger">
        <span class="menu-select-label">{{ label }}</span>
        <span v-if="modelValue === ''" class="wf-ds-tag">{{ t('workflow.node.defaultTag') }}</span>
        <ChevronDown class="menu-select-caret" :size="14" />
      </span>
    </template>
    <template #options>
      <button
        type="button"
        class="menu-select-item"
        :class="{ active: modelValue === '' }"
        :title="defaultLabel || t('workflow.node.defaultTag')"
        @click="pick('')"
      >
        <span class="wf-ds-option">
          <span class="menu-select-item-label">{{ defaultLabel || '—' }}</span>
          <span class="wf-ds-tag">{{ t('workflow.node.defaultTag') }}</span>
        </span>
        <Check v-if="modelValue === ''" class="menu-select-item-check" :size="14" />
      </button>
      <button
        v-for="opt in options"
        :key="String(opt.value)"
        type="button"
        class="menu-select-item"
        :class="{ active: modelValue === String(opt.value) }"
        :title="opt.label"
        @click="pick(String(opt.value))"
      >
        <span class="menu-select-item-label">{{ opt.label }}</span>
        <Check v-if="modelValue === String(opt.value)" class="menu-select-item-check" :size="14" />
      </button>
    </template>
  </MenuSelect>
</template>

<script setup lang="ts">
/**
 * 选「跟随专家默认」的字段（模型 / 思考深度 / 模式）。
 *
 * 空值不是「没选」，而是一条真实选项：下拉第一行就是专家当前的实际默认值 +
 * 「默认」小标签，触发器也只显示这个实际值并带上标签 —— 光写一个「默认」看不
 * 出现在到底在用什么。专家没配默认值时值的位置写「—」占位，「默认」标签照旧
 * 画出来、靠右对齐，不退回成一个光秃秃的「默认」。标签放在值的后面，对齐以值为准。
 *
 * 宽度：永远全宽（`block`），和同一列里的输入框、文本域左边对齐。
 */
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, ChevronDown } from 'lucide-vue-next'
import MenuSelect from '@/components/common/MenuSelect.vue'

const props = withDefaults(defineProps<{
  modelValue: string
  /** 可选项（不含「默认」那一行，组件自己加）。 */
  options: Array<{ value: string; label: string }>
  /** 专家当前的默认值（显示名）；空 = 专家没配。 */
  defaultLabel?: string
  disabled?: boolean
  placeholder?: string
}>(), {
  defaultLabel: '',
  disabled: false,
  placeholder: '',
})

const emit = defineEmits<{ 'update:modelValue': [value: string] }>()
const { t } = useI18n()
const selectRef = ref<{ close: () => void } | null>(null)

// 默认行的 label 就是实际值（触发器标题与无障碍名字都读它）；专家没有默认值时
// 用「—」占位，和下拉里「默认」那一行写的一致 —— 空就是空，但「默认」标签照旧
// 画出来、照旧靠右，不退回成一个光秃秃的「默认」文字。
const mergedOptions = computed(() => [
  { value: '', label: props.defaultLabel || '—' },
  ...props.options,
])

// 自定义 #options 插槽的菜单不会自己收，选完手动关掉（与专家选择器同一做法）。
function pick(value: string) {
  selectRef.value?.close()
  if (value === props.modelValue) return
  emit('update:modelValue', value)
}
</script>

<style scoped>
.wf-ds-trigger {
  display: inline-flex;
  align-items: center;
  gap: calc(6 * var(--dp));
  min-width: 0;
  flex: 1;
}

.wf-ds-trigger .menu-select-label {
  flex: 1;
}

.wf-ds-option {
  display: inline-flex;
  align-items: center;
  gap: calc(6 * var(--dp));
  min-width: 0;
}

/* 与下拉框文字同一量级的小标签，不是另一个字号体系 */
.wf-ds-tag {
  flex: none;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-xs);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  font-size: var(--font-size-2xs);
  line-height: 1.5;
  padding: 0 calc(4 * var(--dp));
}
</style>
