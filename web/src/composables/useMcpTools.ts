import { computed, ref } from 'vue'
import { apiGet, apiPut } from '@/utils/api'
import { appLog } from '@/utils/appLog'

/**
 * ClawBench 内置 MCP 工具的开关状态。
 *
 * 数据以后端 `GET /api/mcp/tools` 为准（label / group / dangerous / readOnly
 * 全部由服务端给出）；前端只在后端字段缺失时用下面的本地兜底表。
 */

export type McpToolGroup = 'search' | 'task' | 'agent' | 'config' | 'todo' | 'other'

export interface McpTool {
    name: string
    label: string
    group: McpToolGroup
    description: string
    readOnly: boolean
    dangerous: boolean
    bytes: number
    enabled: boolean
}

export interface McpToolsResponse {
    tools: McpTool[]
    enabledCount: number
    totalCount: number
}

/**
 * TODO(mcp-tools): 后端 /api/mcp/tools 已返回 label/group 后删除本表。
 * 现在保留只是为了让后端未就绪时界面可看，长期以服务端为准。
 *
 * 只记录「名字不在下面」时怎么落位；label / dangerous 等仍优先取后端。
 */
const FALLBACK_GROUPS: Record<string, McpToolGroup> = {
    search_conversations: 'search',
    list_projects: 'search',
    get_message: 'search',
    get_session: 'search',
    search_sessions: 'search',
    search_knowledge_base: 'search',
    list_kb_collections: 'search',
    list_kb_documents: 'search',
    query_usage: 'search',
    read_user_guide: 'search',
    list_tasks: 'task',
    get_task: 'task',
    create_task: 'task',
    update_task: 'task',
    delete_task: 'task',
    list_task_executions: 'task',
    get_forge_binding: 'task',
    list_agents: 'agent',
    get_agent: 'agent',
    create_agent: 'agent',
    update_agent: 'agent',
    delete_agent: 'agent',
    self_test_agent: 'agent',
    deep_self_test_agent: 'agent',
    list_mcp_servers: 'config',
    update_mcp_servers: 'config',
    get_agent_mcp_policy: 'config',
    update_agent_mcp_policy: 'config',
    list_todos: 'todo',
    create_todo: 'todo',
    get_todo: 'todo',
    toggle_todo: 'todo',
    delete_todo: 'todo',
}

/** 后端没给 group 时按名字兜底；未知名字归「其他」。 */
export function fallbackGroup(name: string): McpToolGroup {
    return FALLBACK_GROUPS[name] ?? 'other'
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
        dangerous: raw.dangerous === true,
        bytes: typeof raw.bytes === 'number' ? raw.bytes : 0,
        enabled: raw.enabled === true,
    }
}

const tools = ref<McpTool[]>([])
const enabledCount = computed(() => tools.value.filter((t) => t.enabled).length)
const totalCount = computed(() => tools.value.length)
const loading = ref(false)
const loadError = ref('')

function applyResponse(resp: McpToolsResponse | null | undefined) {
    const list = Array.isArray(resp?.tools) ? resp!.tools : []
    tools.value = list
        .map((t) => normalizeTool(t as unknown as Record<string, unknown>))
        .filter((t): t is McpTool => t !== null)
}

async function load(): Promise<void> {
    loading.value = true
    loadError.value = ''
    try {
        const resp = await apiGet<McpToolsResponse>('/api/mcp/tools')
        applyResponse(resp)
    } catch (err) {
        loadError.value = err instanceof Error ? err.message : String(err)
        appLog.w('McpTools', 'load failed', loadError.value)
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
