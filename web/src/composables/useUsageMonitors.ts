import { computed, onMounted, onUnmounted, ref, watch, type Ref } from 'vue'
import { apiDelete, apiGet, apiPost, apiPut } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { USAGE_ROTATION_MS } from '@/utils/usageMonitor'

/** One window (or a balance row) returned by the backend. */
export interface UsageWindow {
  label?: string
  usedPercent?: number
  used?: number
  limit?: number
  remaining?: number
  unit?: string
  resetsAt?: string
  status?: string
}

export interface UsageSnapshot {
  monitorId: number
  plan?: string
  account?: string
  fetchedAt?: string
  stale?: boolean
  error?: string
  windows: Record<'5h' | 'week' | 'month', UsageWindow | null>
  extras?: UsageWindow[]
  balances?: UsageWindow[]
}

export interface UsageMonitor {
  id: number
  name: string
  provider: string
  command?: string
  intervalSeconds: number
  timeoutSeconds: number
  enabled: boolean
  notifyThreshold: number
  notifyExhausted: boolean
  hasSecret: boolean
  createdAt?: string
  updatedAt?: string
  snapshot?: UsageSnapshot | null
}

export interface UsageProviderInfo {
  id: string
  name: string
  description?: string
  detected: boolean
  requiresKey: boolean
  hint?: string
}

export interface MonitorPayload {
  name: string
  provider: string
  command?: string
  secret?: string
  clearSecret?: boolean
  intervalSeconds?: number
  timeoutSeconds?: number
  enabled?: boolean
  notifyThreshold?: number
  notifyExhausted?: boolean
}

export interface TestResult {
  ok: boolean
  snapshot?: UsageSnapshot
  error?: string
}

const SELECTED_KEY = 'clawbench_usage_monitor_selected'

const monitors = ref<UsageMonitor[]>([])
const providers = ref<UsageProviderInfo[]>([])
const selectedId = ref<number | null>(readSelected())
const loading = ref(false)
const loaded = ref(false)
const error = ref('')
const openRequest = ref(0)

let inflight: Promise<void> | null = null
let subscribed = false

function readSelected(): number | null {
  try {
    const raw = localStorage.getItem(SELECTED_KEY)
    if (!raw) return null
    const n = Number(raw)
    return Number.isFinite(n) && n > 0 ? n : null
  } catch {
    return null
  }
}

function writeSelected(id: number | null) {
  try {
    if (id == null) localStorage.removeItem(SELECTED_KEY)
    else localStorage.setItem(SELECTED_KEY, String(id))
  } catch {
    // storage may be unavailable (private mode / embedded webview)
  }
}

function ensureSubscribed() {
  if (subscribed) return
  subscribed = true
  void import('@/composables/useGlobalEvents')
    .then(({ useGlobalEvents }) => {
      useGlobalEvents().onEvent((event, data) => {
        if (event !== 'usage_monitor_update') return
        const payload = data as Record<string, unknown> | undefined
        const monitorId = Number(payload?.monitorId)
        const snapshot = payload?.snapshot as UsageSnapshot | undefined
        if (!monitorId || !snapshot) return
        applySnapshot(monitorId, snapshot)
      })
    })
    .catch((err: unknown) => {
      appLog.e('UsageMonitor', 'failed to subscribe to usage_monitor_update', err)
    })
}

function applySnapshot(monitorId: number, snapshot: UsageSnapshot) {
  const idx = monitors.value.findIndex((m) => m.id === monitorId)
  if (idx < 0) return
  const next = monitors.value.slice()
  next[idx] = { ...next[idx], snapshot }
  monitors.value = next
}

function ensureSelected() {
  // Keep the local selection when it is still an enabled monitor; otherwise
  // fall back to the first enabled one.
  if (selectedId.value != null && monitors.value.some((m) => m.id === selectedId.value && m.enabled)) return
  const first = monitors.value.find((m) => m.enabled) ?? monitors.value[0]
  selectedId.value = first ? first.id : null
  writeSelected(selectedId.value)
}

function load(): Promise<void> {
  if (inflight) return inflight
  loading.value = true
  error.value = ''
  inflight = (async () => {
    try {
      const data = await apiGet<{ monitors: UsageMonitor[]; providers: UsageProviderInfo[] }>('/api/usage/monitors')
      monitors.value = data.monitors ?? []
      providers.value = data.providers ?? []
      ensureSelected()
      loaded.value = true
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
      appLog.w('UsageMonitor', 'failed to load usage monitors', err)
    } finally {
      loading.value = false
      inflight = null
    }
  })()
  return inflight
}

function select(id: number) {
  selectedId.value = id
  writeSelected(id)
}

function upsert(view: UsageMonitor) {
  const idx = monitors.value.findIndex((m) => m.id === view.id)
  if (idx >= 0) {
    const next = monitors.value.slice()
    next[idx] = { ...next[idx], ...view }
    monitors.value = next
  } else {
    monitors.value = [...monitors.value, view]
  }
  ensureSelected()
}

async function createMonitor(payload: MonitorPayload): Promise<UsageMonitor> {
  const view = await apiPost<UsageMonitor>('/api/usage/monitors', payload)
  upsert(view)
  select(view.id)
  return view
}

async function updateMonitor(id: number, payload: MonitorPayload): Promise<UsageMonitor> {
  const view = await apiPut<UsageMonitor>(`/api/usage/monitors/${id}`, payload)
  upsert(view)
  return view
}

async function deleteMonitor(id: number): Promise<void> {
  await apiDelete(`/api/usage/monitors/${id}`)
  monitors.value = monitors.value.filter((m) => m.id !== id)
  ensureSelected()
}

async function refreshMonitor(id: number): Promise<UsageMonitor> {
  const view = await apiPost<UsageMonitor>(`/api/usage/monitors/${id}/refresh`, {})
  upsert(view)
  return view
}

async function testMonitor(payload: MonitorPayload): Promise<TestResult> {
  return apiPost<TestResult>('/api/usage/monitors/test', {
    provider: payload.provider,
    command: payload.command,
    secret: payload.secret,
    timeoutSeconds: payload.timeoutSeconds,
    intervalSeconds: payload.intervalSeconds,
    name: payload.name,
  })
}

const enabledMonitors = computed(() => monitors.value.filter((m) => m.enabled))
const selected = computed(() => {
  const found = monitors.value.find((m) => m.id === selectedId.value)
  return found ?? enabledMonitors.value[0] ?? monitors.value[0] ?? null
})
const hasData = computed(() => loaded.value && monitors.value.length > 0)

export function useUsageMonitors() {
  ensureSubscribed()
  return {
    monitors,
    providers,
    selectedId,
    selected,
    enabledMonitors,
    loading,
    loaded,
    error,
    hasData,
    openRequest,
    load,
    select,
    createMonitor,
    updateMonitor,
    deleteMonitor,
    refreshMonitor,
    testMonitor,
  }
}

/**
 * Cycle through the enabled monitors every `intervalMs`, for the surfaces that
 * rotate (header capsule and the phone resources panel). The stats page keeps
 * the user's own selection — this is display-only and never writes selectedId.
 *
 * `paused` lets the caller hold the current one (hover / popup open).
 */
export function useMonitorRotation(
  enabled: Ref<UsageMonitor[]>,
  paused: () => boolean = () => false,
  intervalMs: number = USAGE_ROTATION_MS,
) {
  const { selectedId } = useUsageMonitors()
  const index = ref(0)

  const current = computed<UsageMonitor | null>(() => {
    const list = enabled.value
    if (!list.length) return null
    return list[index.value % list.length] ?? list[0]
  })

  // A manual pick (chip click) becomes the one the rotation starts from.
  watch(selectedId, (id) => {
    const i = enabled.value.findIndex((m) => m.id === id)
    if (i >= 0) index.value = i
  })

  watch(() => enabled.value.length, (n) => {
    if (index.value >= n) index.value = 0
  })

  let timer: ReturnType<typeof setInterval> | null = null
  onMounted(() => {
    timer = setInterval(() => {
      const n = enabled.value.length
      if (n < 2 || paused()) return
      index.value = (index.value + 1) % n
    }, intervalMs)
  })
  onUnmounted(() => {
    if (timer) clearInterval(timer)
    timer = null
  })

  return { current, index }
}

export function requestOpen() {
  openRequest.value += 1
}

export function __resetUsageMonitorsForTest() {
  monitors.value = []
  providers.value = []
  selectedId.value = null
  loading.value = false
  loaded.value = false
  error.value = ''
  openRequest.value = 0
  inflight = null
  subscribed = false
}
