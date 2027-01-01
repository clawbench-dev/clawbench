<template>
  <component
    :is="interactive ? 'button' : 'span'"
    class="scope-badge"
    :class="{ 'is-global': scope === 'global', 'is-static': !interactive, 'scope-badge--md': size === 'md' }"
    :type="interactive ? 'button' : undefined"
    :disabled="interactive ? disabled : undefined"
    :title="title"
  >
    <Globe v-if="scope === 'global'" :size="size === 'md' ? 12 : 11" />
    <Folder v-else :size="size === 'md' ? 12 : 11" />
    <span>{{ label }}</span>
  </component>
</template>

<script setup lang="ts">
/**
 * 作用域胶囊：全站「项目级 / 全局级」的唯一展示与切换形状（原工作流卡片和
 * 画布各有一份，现已合并到这里）。项目级低调描边、全局级主题色；传了
 * interactive 就是可点的切换按钮（点一下在两级之间切换），否则只读展示。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Folder, Globe } from 'lucide-vue-next'

const props = withDefaults(defineProps<{
  /** project = 项目级（只有当前项目可见），global = 全局级（所有项目可见）。 */
  scope: 'project' | 'global'
  /** 悬停说明；不传就用通用说明（不含「点一下」这类动作措辞）。 */
  hint?: string
  /** 可点击切换：渲染成 <button>。 */
  interactive?: boolean
  disabled?: boolean
  /** 尺寸：sm（卡片 / 列表里的胶囊）或 md（表单字段里，跟输入框同高）。 */
  size?: 'sm' | 'md'
}>(), {
  hint: '',
  interactive: false,
  disabled: false,
  size: 'sm',
})

const { t } = useI18n()

const label = computed(() =>
  props.scope === 'global' ? t('common.scopeGlobal') : t('common.scopeProject'),
)

const title = computed(() =>
  props.hint
    || (props.scope === 'global' ? t('common.scopeGlobalHint') : t('common.scopeProjectHint')),
)
</script>

<style scoped>
.scope-badge {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 3px 6px 2px;
  border: 1px solid var(--border-color);
  border-radius: 999px;
  background: var(--bg-primary);
  font-size: calc(10 * var(--dp));
  line-height: 1;
  color: var(--text-muted);
  cursor: pointer;
  white-space: nowrap;
}

.scope-badge--md {
  gap: var(--space-2);
  height: var(--form-control-height-compact, calc(24 * var(--dp)));
  padding: 0 var(--space-3);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.scope-badge.is-static {
  cursor: default;
}

.scope-badge:not(.is-static):hover:not(:disabled) {
  border-color: color-mix(in srgb, var(--accent-color) 55%, var(--border-color));
  color: var(--text-primary);
}

.scope-badge.is-global {
  border-color: color-mix(in srgb, var(--accent-color) 55%, var(--border-color));
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
}

.scope-badge:disabled {
  opacity: 0.6;
  cursor: default;
}
</style>
