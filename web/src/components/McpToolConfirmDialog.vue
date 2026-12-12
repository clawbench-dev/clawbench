<template>
  <ModalDialog
    :open="!!request"
    :title="request?.title || t('mcpConfirm.title')"
    size="narrow"
    :z-index="2600"
    @close="decide(false)"
  >
    <div v-if="request" class="mcp-confirm">
      <p class="mcp-confirm__label">{{ targetLabel }}</p>
      <p class="mcp-confirm__target">{{ request.detail }}</p>
      <div class="mcp-confirm__meta">
        <span
          v-if="remaining >= 0"
          class="mcp-confirm__chip"
          :class="{ 'mcp-confirm__chip--expired': remaining === 0 }"
        >
          <Clock :size="11" />
          {{ remaining > 0 ? t('mcpConfirm.countdown', { seconds: remaining }) : t('mcpConfirm.expired') }}
        </span>
        <span class="mcp-confirm__warn">{{ t('mcpConfirm.irreversible') }}</span>
      </div>
    </div>

    <template #footer>
      <button type="button" class="fbtn mcp-confirm__reject" @click="decide(false)">
        {{ t('mcpConfirm.reject') }}
      </button>
      <button type="button" class="fbtn fbtn-primary mcp-confirm__allow" @click="decide(true)">
        {{ t('mcpConfirm.allow') }}
      </button>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Clock } from 'lucide-vue-next'
import ModalDialog from './common/ModalDialog.vue'
import { useMcpConfirm } from '@/composables/useMcpConfirm'

/**
 * MCP 危险动作确认弹窗。
 *
 * 只展示队首那条请求：点允许 / 拒绝 / 关闭（遮罩、Esc、右上角 ×）
 * 都通过 `respond` 把决策发给后端。关闭一律等同于拒绝。
 *
 * 倒计时按 `expires_at` 算，归零自动按拒绝处理——后端已经过期作废，
 * 继续显示一个点了也没用的弹窗只会让人以为还能同意。
 */

const { t } = useI18n()
const { queue, respond } = useMcpConfirm()

const request = computed(() => queue.value[0] ?? null)

/**
 * 「即将删除 / 发送 / 修改」这行小标签。
 *
 * 标题由后端按危险动作清单给（删除任务、发送邮件、修改配置…），前端只
 * 按动词挑一句更贴切的说法；认不出来时退回中性的「即将执行」，不会说错。
 */
const targetLabel = computed(() => {
    const title = request.value?.title ?? ''
    if (title.includes('删除')) return t('mcpConfirm.aboutToDelete')
    if (title.includes('发送')) return t('mcpConfirm.aboutToSend')
    if (title.includes('修改')) return t('mcpConfirm.aboutToChange')
    return t('mcpConfirm.aboutToRun')
})

// 剩余秒数；每 500ms 刷新一次足够让「3 → 2 → 1」的展示跟得上。
const remaining = ref(0)
let ticker: ReturnType<typeof setInterval> | null = null

function stopTicker() {
    if (ticker) {
        clearInterval(ticker)
        ticker = null
    }
}

function updateRemaining() {
    if (!request.value) {
        remaining.value = 0
        return
    }
    const ms = request.value.expires_at - Date.now()
    remaining.value = ms > 0 ? Math.ceil(ms / 1000) : 0
    if (remaining.value <= 0) {
        // 过期：自动拒绝并出队，队列接着处理下一条
        void decide(false)
    }
}

watch(request, (req) => {
    stopTicker()
    if (!req) return
    if (!req.expires_at) {
        // 没有给出过期时间就只等用户操作，不自己超时（remaining 置 -1 隐藏提示）
        remaining.value = -1
        return
    }
    updateRemaining()
    if (request.value?.id === req.id) {
        ticker = setInterval(updateRemaining, 500)
    }
}, { immediate: true })

let responding = false

/** 答复当前队首。`allow=false` 会被关闭按钮、Esc、遮罩共用。 */
function decide(allow: boolean) {
    const req = request.value
    if (!req || responding) return
    responding = true
    stopTicker()
    // respond 内部会先出队，watch(request) 立刻把 UI 切到下一条
    void respond(req.id, allow).finally(() => {
        responding = false
    })
}

onBeforeUnmount(() => {
    stopTicker()
})
</script>

<style scoped>
/* .modal-body 本身没有内边距（见 modal-card.css），这里必须自己补；
   否则内容会贴着标题栏下的分隔线、左右也顶到卡片边缘。 */
.mcp-confirm {
  display: flex;
  flex-direction: column;
  padding: var(--space-6) var(--space-7) var(--space-7);
}

.mcp-confirm__label {
  margin: 0 0 var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  letter-spacing: 0.02em;
}

.mcp-confirm__target {
  margin: 0;
  padding: var(--space-5) var(--space-6);
  border: 1px solid color-mix(in srgb, var(--border-color) 70%, transparent);
  border-radius: var(--radius-md);
  background: var(--bg-tertiary);
  font-size: var(--font-size-md);
  line-height: 1.6;
  color: var(--text-primary);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.mcp-confirm__meta {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  margin-top: var(--space-5);
}

/* 倒计时收成一枚橙色胶囊：和正文分开层级，一眼看出「还有多久」。 */
.mcp-confirm__chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px var(--space-4);
  border: 1px solid color-mix(in srgb, var(--color-orange) 28%, transparent);
  border-radius: var(--radius-full);
  background: color-mix(in srgb, var(--color-orange) 14%, transparent);
  font-size: var(--font-size-xs);
  color: var(--color-orange);
}

.mcp-confirm__chip--expired {
  border-color: color-mix(in srgb, var(--color-red) 28%, transparent);
  background: color-mix(in srgb, var(--color-red) 14%, transparent);
  color: var(--color-red);
}

.mcp-confirm__warn {
  margin-left: auto;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
</style>
