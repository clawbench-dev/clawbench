<template>
  <ModalDialog
    :open="open"
    :title="card?.title || fallbackTitle"
    size="narrow"
    :z-index="2500"
    @close="dismiss"
  >
    <div v-if="card" class="card-dialog">
      <ConfirmCard v-if="card.tag === CONFIRM_TAG" :card="card" :on-answer="submit" :footer-el="footerActionsEl" />
      <!-- 凭证卡：登记在 cardreq 里的 secret 卡，弹在调它的那个会话里。 -->
      <SecretCard v-else-if="card.tag === SECRET_TAG" :card="card" :on-answer="respondSecret" :footer-el="footerActionsEl" />
      <!-- 阻塞式提问（ACP 表单）：同一张 ask 卡，只是不画在消息流里，弹在这里。
           弹层自己已经有标题栏，所以去掉卡片自带的标题条。 -->
      <AskCard v-else ref="askRef" :questions="askQuestions" :state="''" headless :on-answer="submit" />
    </div>
    <template #footer>
      <button type="button" class="fbtn fbtn--lg card-dialog__later" @click="dismiss">{{ t('cardConfirm.later') }}</button>
      <!-- 需确认 / 凭证卡的作答按钮由卡片 Teleport 到这里（选项按钮落在弹窗底部栏）。 -->
      <div ref="footerActionsEl" class="card-dialog__footer-actions"></div>
    </template>
  </ModalDialog>

  <!-- 收起后留一枚小胶囊：卡片还在等，点一下再打开（关闭不等于拒绝）。 -->
  <button
    v-if="!open && card"
    type="button"
    class="card-dialog-chip"
    @click="dismissed = false"
  >
    <ShieldAlert :size="13" />
    {{ t('cardConfirm.pendingChip', { count: cards.length }) }}
  </button>
</template>

<script setup lang="ts">
/**
 * 需确认卡、阻塞式提问与凭证卡的弹出层：挂在**所属会话**的聊天面板里，不在消息流中。
 *
 * 待答卡片按会话分开（useCardPending）：用户在看别的会话时这里什么都不弹，由
 * 通知把人叫回来（会话列表盾牌、浮条、系统通知、通知中心）。一次只弹一张（最早
 * 的那张），其余排队；每张卡过期或结清后由 card_update 事件把它从列表里拿掉。
 *
 * 关闭弹层不是拒绝：它只收起这一屏（底部留一枚胶囊可以再打开），一张卡只有
 * 作答、过期、取消三条结束路径。
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ShieldAlert } from 'lucide-vue-next'
import ModalDialog from '@/components/common/ModalDialog.vue'
import ConfirmCard from '@/components/chat/ConfirmCard.vue'
import AskCard, { type AskQuestion } from '@/components/chat/AskCard.vue'
import SecretCard from '@/components/chat/SecretCard.vue'
import {
  answerPendingCard,
  dropPendingCard,
  pendingCardsOf,
  refreshPendingCards,
  respondSecretCard,
  type PendingCard,
} from '@/composables/useCardPending'
import { appLog } from '@/utils/appLog'
import { ASK_TAG, CONFIRM_TAG, SECRET_TAG } from '@/utils/builtinCards'
import { useToast } from '@/composables/useToast'
import { useTabPanelScope } from '@/composables/tabPanelScope'
import { gt } from '@/composables/useLocale'

const props = defineProps<{ sessionId: string }>()

const { t } = useI18n()

/**
 * 能在这个弹层里作答的卡片类型：`confirm`（需确认的工具调用 / ACP 权限请求）、
 * `ask`（阻塞式 ACP 表单提问）与 `secret`（向用户要凭证，作答走
 * /api/secrets/request/respond）。模型写的 ask 卡是 inline 呈现，不走这里。
 */
const ANSWERABLE_TAGS = new Set([CONFIRM_TAG, ASK_TAG, SECRET_TAG])

const cards = computed<PendingCard[]>(() =>
  pendingCardsOf(props.sessionId).filter((c) => ANSWERABLE_TAGS.has(c.tag)),
)
const card = computed<PendingCard | null>(() => cards.value[0] ?? null)
/** 卡片没带标题时的兜底文案（凭证卡与需确认卡各用各的）。 */
const fallbackTitle = computed(() =>
  card.value?.tag === SECRET_TAG ? t('secretRequest.title') : t('cardConfirm.title'),
)
/** ask 卡的问题列表（数据的形状就是 ask 卡的 questions）。 */
const askQuestions = computed<AskQuestion[]>(() => {
  const raw = card.value?.data?.questions
  if (!Array.isArray(raw)) return []
  return (raw as AskQuestion[]).filter((q) => !!q && typeof q.id === 'string' && q.id !== '')
})
/** 本地收起弹层（不代答）；换会话或换卡自动恢复。 */
const dismissed = ref(false)
const open = computed(() => !!card.value && !dismissed.value)

watch(() => props.sessionId, (sid) => {
  dismissed.value = false
  void refreshPendingCards(sid)
}, { immediate: true })

watch(() => card.value?.cardId, () => {
  dismissed.value = false
})

const askRef = ref<{ submit: () => Promise<void> } | null>(null)
/** 弹窗底部栏里的槽位：需确认 / 凭证卡的作答按钮由卡片 Teleport 到这里。 */
const footerActionsEl = ref<HTMLElement | null>(null)
const { active: panelActive } = useTabPanelScope()

/**
 * 弹层里的提问卡也要能 Ctrl/Cmd+Enter 提交。卡片自己的 keydown 只在焦点位于
 * 卡片内时才触发，而弹层一打开就把焦点放在遮罩上（ModalDialog 让 Escape 立刻
 * 可用），所以在窗口上补一次转发：只在弹层开着的这个页签里注册，卡片自己已经
 * 处理过（`defaultPrevented`）时让路，避免同一个组合键提交两次。
 */
function onWindowKeydown(e: KeyboardEvent): void {
  if (e.defaultPrevented) return
  if (e.key !== 'Enter' || !(e.ctrlKey || e.metaKey) || e.shiftKey || e.altKey) return
  if (e.isComposing) return
  const ask = askRef.value
  if (!ask) return
  e.preventDefault()
  void ask.submit()
}

watch(() => open.value && panelActive.value, (listening) => {
  if (listening) window.addEventListener('keydown', onWindowKeydown)
  else window.removeEventListener('keydown', onWindowKeydown)
}, { immediate: true })

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onWindowKeydown)
})

function dismiss(): void {
  dismissed.value = true
}

async function submit(answers: Array<{ id: string; selected: string[]; custom?: string }>): Promise<void> {
  const target = card.value
  if (!target) return
  try {
    await answerPendingCard(props.sessionId, target.cardId, answers)
    dropPendingCard(props.sessionId, target.cardId)
  } catch (err) {
    const status = (err as { status?: number })?.status
    if (status === 409) {
      // 已经结算 / 过期 / 取消（别人先答了或超时）：卡片不再等待，直接收起。
      dropPendingCard(props.sessionId, target.cardId)
      return
    }
    appLog.w('CardDialog', `answer failed: ${err}`)
    useToast().show(gt('cardConfirm.notDelivered'), { type: 'error', icon: 'error', duration: 6000 })
    throw err
  }
}

/**
 * 凭证卡的作答：走 /api/secrets/request/respond（值直接进凭证库，不进卡片结算）。
 * 成功或 404（已超时 / 别处已答）都把卡片拿掉，弹层自动切到下一张；其它失败
 * （400 校验、5xx）原样抛出，卡片不关、由卡片自己显示错误。
 */
async function respondSecret(save: boolean, value: string): Promise<void> {
  const target = card.value
  if (!target) return
  try {
    await respondSecretCard(target.cardId, save, value)
    dropPendingCard(props.sessionId, target.cardId)
  } catch (err) {
    const status = (err as { status?: number })?.status
    if (status === 404) {
      dropPendingCard(props.sessionId, target.cardId)
      return
    }
    appLog.w('CardDialog', `secret respond failed: status=${status ?? 'unknown'}`)
    throw err
  }
}
</script>

<style scoped>
.card-dialog {
  padding: var(--space-4, 14px);
}

/* 需确认 / 凭证卡的作答按钮被卡片 Teleport 到这个槽位，与「稍后处理」同一行靠右。 */
.card-dialog__footer-actions {
  margin-left: auto;
  display: flex;
  align-items: center;
  gap: var(--space-2, 8px);
  flex-shrink: 0;
}

.card-dialog-chip {
  position: absolute;
  right: var(--space-4, 16px);
  bottom: var(--space-4, 16px);
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 6px 12px;
  border: 1px solid var(--border-color, rgba(127, 127, 127, 0.3));
  border-radius: 999px;
  background: var(--bg-secondary, #fff);
  color: inherit;
  cursor: pointer;
  box-shadow: 0 2px 10px rgba(0, 0, 0, 0.12);
  z-index: 20;
}
</style>
