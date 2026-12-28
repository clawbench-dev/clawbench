<template>
  <div class="form-group" :class="{ 'form-group--compact': compact }">
    <label v-if="label" class="form-label" :for="controlId">
      {{ label }}
      <span v-if="required" class="required" aria-hidden="true">*</span>
    </label>
    <!-- 控件由调用方给：input / textarea / select / MenuSelect / DateTimeField 都行，
         外观走 assets/form-controls.css 的 .form-input，这里只管字段那一层
         （标签、必填星号、提示、错误、无障碍关联）。 -->
    <slot :id="controlId" :described-by="describedBy" :invalid="!!error" :required="required" />
    <div v-if="error" :id="errorId" class="form-error" role="alert">{{ error }}</div>
    <div v-else-if="hint" :id="hintId" class="form-hint">{{ hint }}</div>
  </div>
</template>

<script setup lang="ts">
/**
 * 一个表单字段的外壳：标签 + 控件 + 提示 / 错误。
 *
 * 为什么要组件而不是只用 `.form-group` 的 CSS 类：以前每个页面自己拼
 * `<div class="form-group"><label class="form-label">…<span class="required">*</span></label>
 * <input class="form-input" />…`，结果是 label 与输入框的 `for`/`id` 大多没连
 * （点标签聚焦不到输入框、读屏用户听不到字段名），必填星号有的有有的没有，
 * 错误行有的用 `.form-error` 有的是自己的 `.sshconn-form-hint`。
 *
 * 外观不在这里——输入框的样子（两档高度、焦点环、禁用态）全在
 * `assets/form-controls.css`，所以直接写 `<input class="form-input">` 的旧代码
 * 与这里渲染出来的完全一致，迁移可以一处一处来。
 */
import { computed, useId } from 'vue'
import '@/assets/form-controls.css'

const props = withDefaults(defineProps<{
  /** 字段名。空着就不渲染 label（只包一层错误 / 提示）。 */
  label?: string
  /** 必填标记：只画星号并把 `required` 交给插槽（给控件挂 `aria-required`），不替你做校验。 */
  required?: boolean
  /** 控件 id。不传就用 `useId()` 生成的稳定 id，通过插槽参数交给控件。 */
  id?: string
  /** 字段说明。错误存在时不渲染它（错误更重要，两条挤在一起读起来像两个人说话）。 */
  hint?: string
  /** 校验失败的原因。有值时给控件挂 `aria-invalid`，并作为 `aria-describedby`。 */
  error?: string
  /** 紧凑档（24dp 高），对齐 `.fbtn` / 开关的控件基准。 */
  compact?: boolean
}>(), {
  label: '',
  required: false,
  hint: '',
  error: '',
  compact: false,
})

const autoId = useId()
const controlId = computed(() => props.id || `field-${autoId}`)
const hintId = computed(() => `${controlId.value}-hint`)
const errorId = computed(() => `${controlId.value}-error`)
const describedBy = computed(() => (props.error ? errorId.value : props.hint ? hintId.value : undefined))
</script>

<style scoped>
/* 只有布局：外壳的间距与两档密度的修饰类都在 assets/form-controls.css。 */
.form-group--compact {
  gap: var(--space-1);
}
</style>
