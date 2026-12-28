<template>
  <!-- 一行 = 方框 + 文字。方框是共享的 `.settings-item__choice`（16dp / margin 0 /
       accent-color，在 web/css/components.css）；这一行只负责排布。 -->
  <label class="form-checkbox" :title="title">
    <input
      :type="type"
      class="settings-item__choice"
      :checked="!!modelValue"
      :disabled="disabled"
      :id="id"
      :name="name"
      :value="value"
      @change="onChange"
    />
    <slot />
  </label>
</template>

<script setup lang="ts">
/**
 * 一行勾选（或单选）：方框 + 文字，点整行都能切换。
 *
 * 方框只有一份样式：`.settings-item__choice`（`web/css/components.css`）。
 * 以前这里是 `.form-checkbox input[type=checkbox]` 又写了一遍 16dp + margin 0 +
 * accent-color，和设置页那份是同规格的第二份实现——已删，只留行布局。
 *
 * 需要图标、附注、计数等富内容的一行（会议创建页的 `.meeting-check`、
 * 表格筛选的 `.dt-pop-check`）不套这个组件，直接把 `.settings-item__choice`
 * 挂在 `<input>` 上即可。
 */
import '@/assets/form-controls.css'

withDefaults(defineProps<{
  /** 选中状态。`undefined` 当作未选（服务端字段常是可选的布尔）。 */
  modelValue?: boolean
  type?: 'checkbox' | 'radio'
  disabled?: boolean
  id?: string
  name?: string
  value?: string | number | boolean
  /** 悬停提示（`v-tip` 的短名口径；这里沿用原生 title）。 */
  title?: string
}>(), {
  modelValue: false,
  type: 'checkbox',
  disabled: false,
  id: undefined,
  name: undefined,
  value: undefined,
  title: undefined,
})

const emit = defineEmits<{ 'update:modelValue': [value: boolean] }>()

function onChange(e: Event) {
  emit('update:modelValue', (e.target as HTMLInputElement).checked)
}
</script>
