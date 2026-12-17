import { ref } from 'vue'
import { apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { gt } from './useLocale'
import { useToast } from './useToast'

/**
 * 「缺凭证时向用户要」的队列。
 *
 * 后端在 AI 调用 secret_request 时经 WebSocket 推一条 `secret_request` 事件；
 * 用户填完或拒绝后 POST /api/secrets/request/respond。保存成功时值直接写进
 * 凭证库，前端不保留、不打印。和 MCP 确认一样，同一时刻只弹队首一条。
 */

export interface SecretRequest {
    id: string
    name: string
    description: string
    reason: string
    /** 毫秒时间戳 */
    expires_at: number
}

const queue = ref<SecretRequest[]>([])
const answered = new Set<string>()
const MAX_ANSWERED_IDS = 200

function markAnswered(id: string) {
    answered.add(id)
    if (answered.size > MAX_ANSWERED_IDS) {
        const iter = answered.values()
        const toRemove = answered.size - MAX_ANSWERED_IDS
        for (let i = 0; i < toRemove; i++) {
            const val = iter.next().value
            if (val !== undefined) answered.delete(val)
        }
    }
}

export function parseSecretRequest(data: unknown): SecretRequest | null {
    if (!data || typeof data !== 'object') return null
    const d = data as Record<string, unknown>
    const id = typeof d.id === 'string' ? d.id : ''
    const name = typeof d.name === 'string' ? d.name : ''
    if (!id || !name) return null
    return {
        id,
        name,
        description: typeof d.description === 'string' ? d.description : '',
        reason: typeof d.reason === 'string' ? d.reason : '',
        expires_at: typeof d.expires_at === 'number' ? d.expires_at : 0,
    }
}

function enqueue(req: SecretRequest) {
    if (answered.has(req.id) || queue.value.some(r => r.id === req.id)) return
    queue.value.push(req)
}

/** 关闭一张已失效的卡（超时/回合取消），不向后端发请求。 */
function close(id: string) {
    if (!id) return
    markAnswered(id)
    const idx = queue.value.findIndex(r => r.id === id)
    if (idx !== -1) queue.value.splice(idx, 1)
}

async function respond(id: string, save: boolean, value = ''): Promise<{ ok: boolean; error?: string; expired?: boolean }> {
    const idx = queue.value.findIndex(r => r.id === id)
    if (idx === -1) return { ok: true }

    if (!save) {
        queue.value.splice(idx, 1)
        markAnswered(id)
        try {
            await apiPost('/api/secrets/request/respond', { id, save: false })
        } catch (err) {
            appLog.w('SecretRequest', `cancel not delivered: ${err}`)
            useToast().show(gt('secretRequest.cancelFailed'), { type: 'error', icon: 'error', duration: 4000 })
        }
        return { ok: true }
    }

    try {
        await apiPost('/api/secrets/request/respond', { id, save: true, value })
        const cur = queue.value.findIndex(r => r.id === id)
        if (cur !== -1) queue.value.splice(cur, 1)
        markAnswered(id)
        return { ok: true }
    } catch (err) {
        const status = (err as { status?: number })?.status
        if (status === 404) {
            // The request timed out or was answered elsewhere; drop the stale card.
            const cur = queue.value.findIndex(r => r.id === id)
            if (cur !== -1) queue.value.splice(cur, 1)
            markAnswered(id)
            return { ok: false, expired: true }
        }
        const msg = err instanceof Error ? err.message : String(err)
        appLog.w('SecretRequest', `save failed: ${msg}`)
        return { ok: false, error: msg }
    }
}

/** 测试用：清空队列与已答复记录。 */
export function _resetSecretRequestForTesting() {
    queue.value = []
    answered.clear()
}

export function useSecretRequest() {
    return { queue, enqueue, close, respond }
}
