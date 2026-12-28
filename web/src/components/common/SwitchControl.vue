<template>
  <!-- 共享开关的唯一标记：label > input + track 三件套。
       外观（32×18、滑块、焦点环画在 track 上、禁用变灰）全部在
       web/css/components.css 的 `.settings-item__switch*`，这里只是把它们
       写一次，调用方不用每次抄三行。
       行布局不归它管：标签在左还是右、行高多少，由调用方自己摆。 -->
  <label class="settings-item__switch" :class="$attrs.class" :title="titleAttr()">
    <input
      type="checkbox"
      class="settings-item__switch-input"
      :checked="!!modelValue"
      :disabled="disabled"
      v-bind="inputAttrs()"
      @change="onChange"
      @click.stop
    />
    <span class="settings-item__switch-track"></span>
  </label>
</template>

<script setup lang="ts">
/**
 * 一个开关（开 / 关）。
 *
 * 以前 14 个文件、17 处手抄同一段 `<label class="settings-item__switch">
 * <input class="settings-item__switch-input" type="checkbox" />
 * <span class="settings-item__switch-track"></span></label>`，还抄出 4 份
 * 「换了个类名自己画」的副本（`.wf-switch` 两份、`.market-switch`、
 * `.toggle-switch`）。现在标记只有这一处，形状只有 `.settings-item__switch*`
 * 一处（见 docs/spec/client/design-guide.md「表单控件」）。
 *
 * 用法：`<SwitchControl v-model="enabled" />`
 *
 * 属性怎么分：
 *   - `class` / `title` 留在外层 `<label>` 上——那是行的布局钩子与悬停提示
 *     （`.plugin-switch` / `.ent-panel__switch` 这类修饰类挂在 label 上）；
 *   - 其余透传属性（`id` / `data-role` / `aria-label` / `data-setting-key`）
 *     交给真正的 `<input>`——属性挂在 label 上读屏与 E2E 都找不到那个控件。
 */
import { useAttrs } from 'vue'

defineOptions({ inheritAttrs: false })

const attrs = useAttrs()

function inputAttrs(): Record<string, unknown> {
  // `class` / `title` stay on the <label> (row layout hook + hover title);
  // everything else is the real control's attribute.
  const out: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(attrs)) {
    if (k === 'class' || k === 'title') continue
    out[k] = v
  }
  return out
}

function titleAttr(): string | undefined {
  return attrs.title as string | undefined
}

withDefaults(defineProps<{
  /** 开 / 关。`undefined` 当作关（服务端字段常是可选的布尔）。 */
  modelValue?: boolean
  disabled?: boolean
}>(), {
  modelValue: false,
  disabled: false,
})

const emit = defineEmits<{ 'update:modelValue': [value: boolean] }>()

function onChange(e: Event) {
  emit('update:modelValue', (e.target as HTMLInputElement).checked)
}
</script>
