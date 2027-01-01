<template>
  <!-- 「会话列表」胶囊：聊天输入栏动作区与工作流运行概览底部命令栏共用同一个
       按钮，样式与动效只有这一份（`chat-primary-pill` 的中性款）。
       宽屏且会话侧栏已展开时隐藏（列表已经在屏幕上，按钮不该指向自己）；
       窄屏没有侧栏（用抽屉），按钮一直在。
       文字标签跟聊天输入栏同一口径：桌面上显示，触摸屏（`pointer: coarse`）
       收起；底栏空间够的地方（工作流运行概览）传 `show-label` 强制保留。
       尺寸两档：`md`（默认，聊天输入栏那一排的 22dp 胶囊）/ `lg`（底栏里跟
       `.fbtn--lg` 并排时的 28dp，几何与它逐项相同，填充仍是自己的中性款）。 -->
  <button
    v-if="!sessionListPinned"
    type="button"
    class="chat-action-btn chat-primary-pill"
    :class="{
      'has-unread': chatUnreadCount > 0,
      'has-running': chatRunning,
      'chat-primary-pill--labeled': showLabel,
      'chat-primary-pill--lg': size === 'lg',
    }"
    data-action="session"
    :title="t('chat.actions.actionSession')"
    :aria-label="t('chat.actions.actionSession')"
    @click="emit('open')"
  >
    <List :size="size === 'lg' ? 12 : 14" />
    <span class="chat-primary-pill-label">{{ t('chat.actions.actionSession') }}</span>
  </button>
</template>

<script setup lang="ts">
/**
 * 会话列表胶囊（中性款主按钮）。
 *
 * 同一个组件挂在两处：
 *  - 聊天输入栏 `ChatInputBar.vue` 的 `.chat-primary-actions`（与「新建会话」并排）；
 *  - 工作流运行概览的底部命令栏 `WorkflowRunFooter.vue` 最左侧（概览页没有输入栏）。
 * 两边点它都是打开会话抽屉，`@open` 由宿主接到各自已有的动作上。
 *
 * 未读小圆点（`has-unread`）与运行中扫光（`has-running`）跟聊天界面完全一致：
 * 两个状态类挂在同一个按钮上，可叠加。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { List } from 'lucide-vue-next'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'
import { useSessionSidebar } from '@/composables/useSessionSidebar'

withDefaults(
  defineProps<{
    /** 未读会话数：> 0 时按钮右上角显示主题色小圆点。 */
    chatUnreadCount?: number
    /** 有没有会话正在跑：有则按钮上扫过一道光带。 */
    chatRunning?: boolean
    /** 触摸屏上也保留文字标签（桌面端的样式）：底栏这类空间够的地方用。 */
    showLabel?: boolean
    /** 尺寸档位：`md` = 聊天输入栏那一排的 22dp 胶囊；`lg` = 与 `.fbtn--lg`
     *  并排的底栏用（28dp、13dp 字，几何逐项照 `fbtn--lg`）。 */
    size?: 'md' | 'lg'
  }>(),
  { chatUnreadCount: 0, chatRunning: false, showLabel: false, size: 'md' },
)

const emit = defineEmits<{
  /** 点了按钮：宿主负责打开会话抽屉。 */
  open: []
}>()

const { t } = useI18n()

// 宽屏且会话侧栏已展开时，列表已经在屏幕上，入口藏起来（与侧栏同一个
// useSessionSidebar，两边不会打架）。
const { isWideScreen } = useWideScreenLayout()
const sessionSidebar = useSessionSidebar()
const sessionListPinned = computed(() => isWideScreen.value && sessionSidebar.open.value)
</script>

<style scoped>
/* 几何照抄 ChatInputBar 的 `.chat-action-btn` / `.chat-primary-pill`：这个
   按钮在输入栏里就带着那两个类，单独挂到别处（概览底栏）时也要长得一样。 */
.chat-action-btn {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  background: none;
  border: none;
  cursor: pointer;
  color: var(--text-secondary);
  padding: calc(5 * var(--dp)) var(--space-4);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  line-height: 1;
  transition: color var(--duration-base), background var(--duration-base), transform var(--duration-fast);
  -webkit-tap-highlight-color: transparent;
  user-select: none;
  flex-shrink: 0;
}

.chat-action-btn svg {
  flex-shrink: 0;
}

@media (hover: hover) {
  .chat-action-btn:hover {
    color: var(--text-primary);
    background: color-mix(in srgb, var(--text-primary) 12%, transparent);
  }
}

.chat-action-btn:active {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
}

/* 中性款填充：文字色混进底色（不写死背景阶，36 个主题都有效）。 */
.chat-primary-pill {
  font-weight: var(--font-weight-semibold);
  border-radius: var(--radius-sm);
  padding: calc(5 * var(--dp)) var(--space-5);
  background: color-mix(in srgb, var(--text-primary) 8%, transparent);
  color: var(--text-primary);
}

@media (hover: hover) {
  .chat-action-btn.chat-primary-pill:hover {
    background: color-mix(in srgb, var(--text-primary) 14%, transparent);
    color: var(--text-primary);
  }
}

.chat-action-btn.chat-primary-pill:active {
  background: color-mix(in srgb, var(--accent-color) 22%, transparent);
}

@media (pointer: coarse) {
  /* 手机 / 平板：文字标签收起，按钮高度不变（只收紧左右内边距）。 */
  .chat-primary-pill {
    padding: calc(5 * var(--dp)) var(--space-4);
  }
  .chat-primary-pill-label {
    display: none;
  }
  /* 空间够的宿主（工作流运行概览底栏）传 `show-label`：标签照桌面端显示，
     内边距也回到桌面端那一档。 */
  .chat-primary-pill--labeled {
    padding: calc(5 * var(--dp)) var(--space-5);
  }
  .chat-primary-pill--labeled .chat-primary-pill-label {
    display: inline;
  }
}

/* 大档：与 `.fbtn--lg` 并排的底栏用（工作流运行概览、只读会话底栏），几何逐项
   照它——28dp 高、13dp 字、12dp 左右内边距，图标 12px（模板里按 size 切）——
   只有填充仍是自己的中性款：风格不变、尺寸对齐。写在粗指针块之后、选择器多带
   一个类，才压得过上面 `.chat-primary-pill` 的窄屏内边距。 */
.chat-action-btn.chat-primary-pill--lg {
  height: calc(28 * var(--dp));
  padding: 0 var(--space-6);
  font-size: var(--font-size-md);
  gap: var(--space-3);
}

/* 未读：静态主题色小圆点（不闪）。与 has-running 扫光可叠加：圆点 = 未读，
   扫光 = 运行中。 */
.chat-action-btn.has-unread {
  position: relative;
}

.chat-action-btn.has-unread::after {
  content: '';
  position: absolute;
  top: calc(2 * var(--dp));
  right: calc(2 * var(--dp));
  width: calc(6 * var(--dp));
  height: calc(6 * var(--dp));
  border-radius: 50%;
  background: var(--accent-color, #0066cc);
  z-index: 1;
}

/* 运行中：10% 主题色底 + 一道从左扫到右的光带（裁在圆角框内）。底色是圆角
   框成立的前提——没有它光带两头的斜角会被切成断条。 */
.chat-action-btn.has-running {
  position: relative;
  overflow: hidden;
  color: var(--accent-color, #0066cc);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 10%, transparent);
}

.chat-action-btn.has-running:active {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 25%, transparent);
}

@media (hover: hover) {
  .chat-action-btn.has-running:hover {
    background: color-mix(in srgb, var(--accent-color, #0066cc) 18%, transparent);
  }
}

.chat-action-btn.has-running::before {
  content: '';
  position: absolute;
  top: 0;
  left: -60%;
  width: 60%;
  height: 100%;
  background: linear-gradient(90deg, transparent, var(--running-sweep), transparent);
  animation: sweep-light 2s ease-in-out infinite;
  pointer-events: none;
  z-index: 0;
}

@keyframes sweep-light {
  0% { left: -60%; }
  100% { left: 100%; }
}
</style>
