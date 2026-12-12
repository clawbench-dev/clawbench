import { ref } from 'vue'
import { appLog } from '@/utils/appLog'
import { gt } from './useLocale'
import { useToast } from './useToast'

/**
 * MCP 危险动作的确认队列。
 *
 * 后端在 AI 要执行删除任务 / 删除智能体 / 发邮件 / 改配置这类动作前，会经
 * WebSocket 推一条 `mcp_tool_confirm` 事件；前端把用户的选择 POST 回
 * `/api/mcp/confirm`，后端才真正执行。后端等不到回应按拒绝处理，所以这里
 * 必须保证**每一条入队请求最终都会有一个明确的答复**（允许 / 拒绝 / 超时）。
 *
 * 同一时刻只弹队首那一条；处理完（无论允许、拒绝还是关闭）出队，接着弹下一条。
 */

/** 一条待确认请求（线上字段是 snake_case，这里原样保留以免和协议脱节）。 */
export interface McpConfirmRequest {
    id: string
    tool: string
    title: string
    detail: string
    /** 毫秒时间戳 */
    expires_at: number
}

/** 已入队、尚未答复的请求。 */
const queue = ref<McpConfirmRequest[]>([])

/** 已经答复过的 id。同一请求可能通过重连补发再来一次，不能重复弹。 */
const answered = new Set<string>()
const MAX_ANSWERED_IDS = 200

function markAnswered(id: string) {
    answered.add(id)
    if (answered.size > MAX_ANSWERED_IDS) {
        // 按插入顺序淘汰最旧的
        const iter = answered.values()
        const toRemove = answered.size - MAX_ANSWERED_IDS
        for (let i = 0; i < toRemove; i++) {
            const val = iter.next().value
            if (val !== undefined) answered.delete(val)
        }
    }
}

/** 把服务端事件里的 data 转成请求；字段不全时返回 null（视为畸形事件）。 */
export function parseConfirmRequest(data: unknown): McpConfirmRequest | null {
    if (!data || typeof data !== 'object') return null
    const d = data as Record<string, unknown>
    const id = typeof d.id === 'string' ? d.id : ''
    if (!id) return null
    return {
        id,
        tool: typeof d.tool === 'string' ? d.tool : '',
        title: typeof d.title === 'string' ? d.title : '',
        detail: typeof d.detail === 'string' ? d.detail : '',
        expires_at: typeof d.expires_at === 'number' ? d.expires_at : 0,
    }
}

/** 收到一条 `mcp_tool_confirm` 事件：去重后入队。 */
function enqueue(req: McpConfirmRequest) {
    if (answered.has(req.id) || queue.value.some((r) => r.id === req.id)) return
    queue.value.push(req)
}

/**
 * 把决策发给后端。失败时提示用户「确认没送达，操作已取消」——
 * 后端等不到响应会按拒绝处理，用户必须知道这次操作并没有执行。
 */
async function postDecision(id: string, allow: boolean): Promise<boolean> {
    try {
        const resp = await fetch('/api/mcp/confirm', {
            method: 'POST',
            credentials: 'same-origin',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ id, allow }),
        })
        if (!resp.ok) throw new Error(`HTTP ${resp.status}`)
        return true
    } catch (err) {
        appLog.w('McpConfirm', `decision (id=${id} allow=${allow}) not delivered: ${err}`)
        useToast().show(gt('mcpConfirm.notDelivered'), { type: 'error', icon: 'error', duration: 6000 })
        return false
    }
}

/**
 * 答复队首（或指定的）请求：从队列移除并 POST 决策。
 *
 * 先出队再发请求：无论请求成败这条都已答复过，不能因为失败让同一条原地卡住。
 */
async function respond(id: string, allow: boolean): Promise<void> {
    const idx = queue.value.findIndex((r) => r.id === id)
    if (idx === -1) return
    const [req] = queue.value.splice(idx, 1)
    markAnswered(id)
    appLog.i('McpConfirm', `respond id=${id} tool=${req.tool} allow=${allow}`)
    await postDecision(id, allow)
}

/** 测试用：清空队列与已答复记录。 */
export function _resetMcpConfirmForTesting() {
    queue.value = []
    answered.clear()
}

export function useMcpConfirm() {
    return {
        /** 待确认队列，[0] 是当前展示的那一条。 */
        queue,
        enqueue,
        /** 允许 / 拒绝（也用于关闭弹窗 = 拒绝）。 */
        respond,
    }
}
