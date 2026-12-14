<template>
  <!-- 类型徽标 + 动作徽标（设计 10）。修订/合并/升全局/归档必须和「新增」看起来
       不一样：只标类型的话，一条修订会和新增长得一模一样，用户采纳后才发现
       它替换掉了原来那条。 -->
  <span
    class="si-type-badge"
    :class="`is-${kind}`"
    :data-badge="kind"
  >{{ t(typeBadgeKey(kind)) }}</span>
  <span
    v-if="kind === 'memory' && action !== 'add'"
    class="si-type-badge is-action"
    :class="`is-action-${action}`"
    :data-badge="`action-${action}`"
  >{{ t(actionKey(action)) }}</span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  actionKey,
  suggestionAction,
  suggestionType,
  typeBadgeKey,
} from '@/plugins/selfimprove/helpers'
import type { Suggestion } from '@/plugins/selfimprove/types'

const props = defineProps<{ suggestion: Suggestion }>()
const { t } = useI18n()

const kind = computed(() => suggestionType(props.suggestion))
const action = computed(() => suggestionAction(props.suggestion))
</script>

<style scoped>
.si-type-badge {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  padding: 0 var(--space-2);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  line-height: 1.6;
  white-space: nowrap;
  background: var(--bg-tertiary);
  color: var(--text-secondary);
}

.si-type-badge.is-memory {
  background: color-mix(in srgb, var(--color-purple) 14%, transparent);
  color: var(--color-purple);
}

.si-type-badge.is-skill {
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color);
}

/* 动作徽标：修订/合并 ⇒ 黄（动到了已有内容），升全局/归档 ⇒ 中性。 */
.si-type-badge.is-action-revise,
.si-type-badge.is-action-merge {
  background: color-mix(in srgb, var(--color-yellow) 16%, transparent);
  color: var(--color-yellow);
}
</style>
