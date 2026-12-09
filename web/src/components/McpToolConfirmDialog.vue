<template>
  <ModalDialog
    :open="!!request"
    :title="request?.title || t('mcpConfirm.title')"
    size="narrow"
    :z-index="2600"
    @close="decide(false)"
  >
    <div v-if="request" class="mcp-confirm">
      <p class="mcp-confirm__detail">{{ request.detail }}</p>
      <p
        v-if="remaining >= 0"
        class="mcp-confirm__countdown"
        :class="{ 'mcp-confirm__countdown--expired': remaining === 0 }"
      >
        {{ remaining > 0 ? t('mcpConfirm.countdown', { seconds: remaining }) : t('mcpConfirm.expired') }}
      </p>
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
.mcp-confirm {
  display: flex;
  flex-direction: column;
  gap: calc(10 * var(--dp));
  padding: 0 var(--space-6) var(--space-4);
}

.mcp-confirm__detail {
  margin: 0;
  font-size: var(--font-size-md);
  line-height: 1.55;
  color: var(--text-primary);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.mcp-confirm__countdown {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.mcp-confirm__countdown--expired {
  color: #ef4444;
}
</style>
