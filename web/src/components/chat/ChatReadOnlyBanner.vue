<template>
  <!-- 只读壳顶栏内容：这条会话不在会话列表里，用户是从别处点进来的（定时任务
        的一次执行，或会话检索里的归档会话）。

        它就是会话顶栏（App.vue 的 .chat-title-bar）在只读两态下换上的内容，
        不是另起一条提示条：底色与左缘色条由 .chat-title-bar[data-state=…]
        给（定时任务 = 主题强调色，归档 = 中性灰），这里只负责「这是什么」。

        动作按钮（继续对话 / 返回任务 / 恢复会话）全在底部的 ChatReadOnlyFooter
        —— 与工作流运行概览「状态在顶、命令在底」同一套。 -->
  <div
    class="chat-readonly-banner"
    data-role="chat-readonly-banner"
    :data-mode="mode"
  >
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
</template>

<script setup lang="ts">
/**
 * 只读壳的顶栏内容（见 docs/plans/2026-12-27-session-readonly-shell-design.md）。
 *
 * 挂在 App.vue 的 `.chat-title-bar` 里，只在只读两态（isReadOnlySession）出现；
 * 普通会话的顶栏仍是智能体 + 会话标题那一套。两种只读的区别只在文案与色系：
 *   - scheduled：定时任务的一次执行（会话类型 scheduled / workflow_cron，本来
 *     就不在会话列表里）→ 主题强调色，「⏰ 任务名 · 实际执行时间」
 *   - archived：归档会话（在会话检索里搜到，点「查看」进来的）
 *     → 中性灰，「已归档 · 只读查看，恢复后才能继续对话」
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
/* 只负责内容排版：底色、底边与左缘 3px 色条在 .chat-title-bar[data-state=…]
   （App.vue）。这里跟着顶栏的同一行排布，吃掉左侧剩余宽度（右侧的侧栏按钮
   仍靠自己的 margin-left: auto 贴右）。 */
.chat-readonly-banner {
  --readonly-accent: var(--accent-color, #4a90d9);
  display: flex;
  align-items: center;
  gap: 6px;
  flex: 1 1 auto;
  min-width: 0;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.chat-readonly-banner[data-mode="archived"] {
  --readonly-accent: var(--text-muted, #6c757d);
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
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.chat-readonly-meta {
  color: var(--text-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
</style>
