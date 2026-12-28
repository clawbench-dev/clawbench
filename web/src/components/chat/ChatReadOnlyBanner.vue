<template>
  <!-- 只读壳顶部提示条：这条会话不在会话列表里，用户是从别处点进来的（定时任务
        的一次执行，或会话检索里的归档会话）。消息区照常渲染，只是不能写、不能改。

        它只回答「这是什么」，动作按钮（继续对话 / 返回任务 / 恢复会话）全在底部
        的 ChatReadOnlyFooter —— 与工作流运行概览「状态在顶、命令在底」同一套。

        两种只读靠色系区分：定时任务 = 主题强调色（accent-color），归档 = 中性灰。
        顶部条自己带淡底 + 左缘 3px 竖线；消息区（AI 气泡与系统行）的斜纹由
        ChatMessageItem 的全局样式按 .chat-readonly-shell 祖先收口，颜色同色系。 -->
  <div
    class="chat-readonly-banner"
    data-role="chat-readonly-banner"
    :data-mode="mode"
  >
    <div class="chat-readonly-main">
      <span class="chat-readonly-glyph" aria-hidden="true">
        <Clock v-if="mode === 'scheduled'" :size="13" />
        <Archive v-else :size="13" />
      </span>
      <template v-if="mode === 'scheduled'">
        <span class="chat-readonly-title" data-role="chat-readonly-title">{{ taskTitle }}</span>
        <span v-if="at" class="chat-readonly-meta" data-role="chat-readonly-time">{{ formatDateTime(at) }}</span>
      </template>
      <template v-else>
        <span class="chat-readonly-title">{{ t('chat.readOnly.archivedTitle') }}</span>
        <span class="chat-readonly-meta">{{ t('chat.readOnly.archivedHint') }}</span>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 只读壳的顶部提示条（见 docs/plans/2026-12-27-session-readonly-shell-design.md）。
 *
 * 两种会话共用它，区别只在文案与色系：
 *   - scheduled：定时任务的一次执行（会话类型 scheduled / workflow_cron，本来
 *     就不在会话列表里）→ 主题强调色，「⏰ 任务名 · 实际执行时间」
 *   - archived：归档会话（在会话检索里搜到，点「查看」进来的）
 *     → 中性灰 + 淡斜纹，「已归档 · 只读查看，恢复后才能继续对话」
 *
 * 按钮不在这里：继续对话 / 返回任务 / 恢复会话在底部的 ChatReadOnlyFooter。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Archive, Clock } from 'lucide-vue-next'
import { formatDateTime } from '@/utils/format.ts'

const props = defineProps<{
  mode: 'scheduled' | 'archived'
  /** 定时任务名（mode='scheduled' 时用）。 */
  taskName?: string
  /** 这次实际执行的时间（task_executions.created_at，SQLite 文本）。 */
  at?: string
}>()

const { t } = useI18n()

const taskTitle = computed(() => {
  const name = props.taskName || ''
  return name ? t('chat.readOnly.taskTitle', { name }) : t('chat.readOnly.taskTitleUnnamed')
})
</script>

<style scoped>
/* 色系：定时任务跟主题的 --accent-color 走（与气泡斜纹同色相），归档 = 主题的
   中性灰 --text-muted。混进主题 token，36 套主题各自协调。 */
.chat-readonly-banner {
  --readonly-accent: var(--accent-color, #4a90d9);
  --readonly-tint: color-mix(in srgb, var(--readonly-accent) 8%, var(--bg-secondary));
  --readonly-edge: color-mix(in srgb, var(--readonly-accent) 70%, transparent);
  position: sticky;
  top: 0;
  z-index: 4;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  flex: none;
  padding: var(--space-2) var(--space-4);
  padding-left: calc(var(--space-4) + 3px);
  background: var(--readonly-tint);
  border-bottom: 1px solid color-mix(in srgb, var(--readonly-accent) 30%, var(--border-color));
  /* 左缘 3px 色条：整条最醒目的「这不是普通对话」标记。 */
  box-shadow: inset 3px 0 0 var(--readonly-edge);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  min-width: 0;
}

.chat-readonly-banner[data-mode="archived"] {
  --readonly-accent: var(--text-muted);
  --readonly-tint: color-mix(in srgb, var(--text-primary) 5%, var(--bg-secondary));
  --readonly-edge: color-mix(in srgb, var(--text-muted) 55%, transparent);
  /* 归档：极淡 45° 斜纹，「冻结」感；色相与气泡斜纹同源（--readonly-accent =
     --text-muted），两处看起来是同一套。 */
  background-image: repeating-linear-gradient(
    45deg,
    transparent 0 6px,
    color-mix(in srgb, var(--readonly-accent) 10%, transparent) 6px 12px
  );
  border-bottom-color: var(--border-color);
}

.chat-readonly-main {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex: 1;
}

/* 图标放进实心色块里：比一个 13px 的线框图标醒目得多。 */
.chat-readonly-glyph {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
  width: calc(18 * var(--dp));
  height: calc(18 * var(--dp));
  border-radius: var(--radius-sm);
  background: var(--readonly-accent);
  color: var(--bg-primary);
}

.chat-readonly-title {
  font-weight: 600;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.chat-readonly-meta {
  color: var(--text-secondary);
  white-space: nowrap;
}
</style>
