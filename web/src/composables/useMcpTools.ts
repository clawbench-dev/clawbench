import { computed, ref } from 'vue'
import { apiGet, apiPut } from '@/utils/api'
import { appLog } from '@/utils/appLog'

/**
 * ClawBench 内置 MCP 工具的开关状态。
 *
 * 数据以后端 `GET /api/mcp/tools` 为准（label / group / dangerous / readOnly
 * 全部由服务端给出）；前端只在后端字段缺失时用下面的本地兜底表。
 */

export type McpToolGroup =
    | 'history'
    | 'session'
    | 'kb'
    | 'usage'
    | 'task'
    | 'todo'
    | 'workflow'
    | 'agent'
    | 'skill'
    | 'memory'
    | 'mcp'
    | 'profile'
    | 'secret'
    | 'device'
    | 'proxy'
    | 'browser'
    | 'other'

export interface McpTool {
    name: string
    label: string
    group: McpToolGroup
    description: string
    readOnly: boolean
    needsConfirm: boolean
    bytes: number
    enabled: boolean
}

export interface McpToolsResponse {
    tools: McpTool[]
    enabledCount: number
    totalCount: number
}

/**
 * 后端没给 group 时的落位。
 *
 * 后端 registry.go 里每个工具都必须在 toolMetas 登记元数据，缺一条直接 panic
 * （有测试钉住），所以 /api/mcp/tools 的 group 永远是那几类之一；这里只是对
 * 「字段意外缺失」的最后一道兜底，统一归「其他」，不再在前端维护一份按
 * 工具名的分组表（那样改名/新增工具时一定会漏）。
 */
export function fallbackGroup(_name: string): McpToolGroup {
    return 'other'
}

/** GET 的返回做一次归一化：字段缺失按安全默认（false），并补齐兜底 group/label。 */
export function normalizeTool(raw: Record<string, unknown>): McpTool | null {
    const name = typeof raw.name === 'string' ? raw.name : ''
    if (!name) return null
    const group = typeof raw.group === 'string' ? (raw.group as McpToolGroup) : fallbackGroup(name)
    return {
        name,
        label: typeof raw.label === 'string' && raw.label ? raw.label : name,
        group,
        description: typeof raw.description === 'string' ? raw.description : '',
        readOnly: raw.readOnly === true,
        needsConfirm: raw.needsConfirm === true,
        bytes: typeof raw.bytes === 'number' ? raw.bytes : 0,
        enabled: raw.enabled === true,
    }
}

const tools = ref<McpTool[]>([])
/**
 * 后端给出的权威统计（openapi 里的 enabledCount / totalCount）。
 * 服务端可能只下发一部分工具（例如将来按项目裁剪），此时从 tools 重算会算少，
 * 进度条就与真实状态不符，所以一律优先用它们；只有字段缺失时才回落重算。
 */
const serverEnabledCount = ref<number | null>(null)
const serverTotalCount = ref<number | null>(null)
const enabledCount = computed(() =>
    serverEnabledCount.value ?? tools.value.filter((t) => t.enabled).length,
)
const totalCount = computed(() => serverTotalCount.value ?? tools.value.length)
const loading = ref(false)
const loadError = ref('')

function applyResponse(resp: McpToolsResponse | null | undefined) {
    const list = Array.isArray(resp?.tools) ? resp!.tools : []
    tools.value = list
        .map((t) => normalizeTool(t as unknown as Record<string, unknown>))
        .filter((t): t is McpTool => t !== null)
    serverEnabledCount.value =
        typeof resp?.enabledCount === 'number' ? resp.enabledCount : null
    serverTotalCount.value =
        typeof resp?.totalCount === 'number' ? resp.totalCount : null
}

/**
 * 拉取工具列表。返回是否成功——调用方据此决定要不要重建草稿：
 * 失败时 tools 是空或旧数据，据此重建草稿会变成「全不选」，保存即清空配置。
 */
async function load(): Promise<boolean> {
    loading.value = true
    loadError.value = ''
    try {
        const resp = await apiGet<McpToolsResponse>('/api/mcp/tools')
        applyResponse(resp)
        return true
    } catch (err) {
        loadError.value = err instanceof Error ? err.message : String(err)
        appLog.w('McpTools', 'load failed', loadError.value)
        return false
    } finally {
        loading.value = false
    }
}

/**
 * 保存启用列表。成功时用返回的数据刷新本地状态（统计以后端为准），
 * 失败抛出——由调用方弹窗提示，不能静默。
 */
async function save(enabled: string[]): Promise<void> {
    const resp = await apiPut<McpToolsResponse>('/api/mcp/tools', { enabled })
    applyResponse(resp)
}

/** 测试用：重置模块级状态。 */
export function _resetMcpToolsForTesting() {
    tools.value = []
    serverEnabledCount.value = null
    serverTotalCount.value = null
    loadError.value = ''
    loading.value = false
}

export function useMcpTools() {
    return {
        tools,
        enabledCount,
        totalCount,
        loading,
        loadError,
        load,
        save,
    }
}
