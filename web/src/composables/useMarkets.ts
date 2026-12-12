// Market layer for MCP / skills / apps: source list, browsing, detail and
// install. The market only discovers and installs — what it writes lands in the
// existing stores (mcp.servers, the skills dir, the apps dir), so the pages keep
// owning "what is installed" and reload through their own loaders.
//
// One module-level cache per kind: the source bar in the settings page and the
// sheet opened from it must agree on the same source list, and switching source
// tabs inside the sheet must not refetch the sources every time.
import { computed, ref, type Ref } from 'vue'
import { apiDelete, apiGet, apiPatch, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'

export type MarketKind = 'mcp' | 'skills' | 'apps'

export interface MarketSource {
  id: string
  name: string
  type: string
  url: string
  builtin: boolean
  enabled: boolean
  has_token: boolean
}

export interface MarketItem {
  source_id: string
  id: string
  name: string
  /** The key the item lands under (MCP server name, skill name, app id); the
   *  display `name` may be a pretty title. Optional: older payloads omit it. */
  install_name?: string
  publisher: string
  description: string
  version: string
  icon: string
  installs: number
  verified: boolean
  categories: string[]
}

export interface MarketEnvField {
  name: string
  required: boolean
  secret: boolean
  description: string
  default: string
  /** Header variant: value is carried in `headers` instead of `env`. */
  kind?: 'env' | 'header'
}

export interface MarketItemDetail extends MarketItem {
  homepage: string
  license: string
  mcp?: {
    transport: string
    command: string
    args: string[]
    url: string
    env: MarketEnvField[]
    headers: MarketEnvField[]
    tools: number
    tool_names: string[]
    suggested_name: string
  }
  skill?: {
    files: number
    preview: string
    install_dir: string
  }
  app?: {
    size: number
    sha256: string
    capabilities: string[]
    agents: number
    mcp: number
    skills: number
    min_platform_version: string
  }
}

export interface MarketInstallRequest {
  source_id: string
  id: string
  env?: Record<string, string>
  headers?: Record<string, string>
  name?: string
  replace?: boolean
}

export interface MarketInstallResult {
  ok: boolean
  name: string
  version: string
  replaced: boolean
}

export interface MarketUpdate {
  kind: MarketKind
  local_key: string
  name: string
  source_id: string
  item_id: string
  current_version: string
  latest_version: string
}

interface MarketsResponse {
  mcp?: { sources?: MarketSource[] }
  skills?: { sources?: MarketSource[] }
  apps?: { sources?: MarketSource[] }
}

const sourcesByKind: Record<MarketKind, Ref<MarketSource[]>> = {
  mcp: ref([]),
  skills: ref([]),
  apps: ref([]),
}
/** True once a load for that kind has succeeded at least once. */
const loaded: Record<MarketKind, Ref<boolean>> = {
  mcp: ref(false),
  skills: ref(false),
  apps: ref(false),
}

function normalizeSources(list: unknown): MarketSource[] {
  if (!Array.isArray(list)) return []
  return list.map((raw) => {
    const s = raw as Partial<MarketSource>
    return {
      id: String(s.id ?? ''),
      name: String(s.name ?? ''),
      type: String(s.type ?? ''),
      url: String(s.url ?? ''),
      builtin: !!s.builtin,
      enabled: s.enabled !== false,
      has_token: !!s.has_token,
    }
  }).filter((s) => s.id !== '')
}

/** The market item id never goes into a path segment (it may contain "/"). */
function itemsQuery(kind: MarketKind, source: string, q: string, cursor?: string): string {
  const params = new URLSearchParams()
  params.set('source', source || 'all')
  if (q.trim()) params.set('q', q.trim())
  if (cursor) params.set('cursor', cursor)
  return `/api/markets/${kind}/items?${params.toString()}`
}

export async function loadMarketSources(kind?: MarketKind, force = false): Promise<void> {
  const kinds: MarketKind[] = kind ? [kind] : ['mcp', 'skills', 'apps']
  // A concurrent caller (bar mounted twice, sheet opened while the page loads)
  // reuses the in-flight request instead of stacking one per component.
  const requests = await Promise.all(kinds.map(async (k) => {
    if (loaded[k].value && !force) return null
    try {
      return await apiGet<MarketsResponse>('/api/markets')
    } catch (err) {
      appLog.w('useMarkets', 'load sources failed', err)
      return null
    }
  }))
  for (const data of requests) {
    if (!data) continue
    for (const k of kinds) {
      const list = (data[k]?.sources) ?? []
      sourcesByKind[k].value = normalizeSources(list)
      loaded[k].value = true
    }
  }
}

export function fetchMarketItems(
  kind: MarketKind,
  source: string,
  q: string,
  cursor?: string,
  signal?: AbortSignal,
): Promise<{ items: MarketItem[]; next_cursor: string }> {
  return apiGet<{ items: MarketItem[]; next_cursor: string }>(itemsQuery(kind, source, q, cursor), {
    signal,
    // Aggregated browsing fans out to every enabled source; a slow private
    // one must not turn into a client-side timeout while the server is still
    // merging. The server timeboxes each source itself.
    timeoutMs: 30_000,
  })
}

export function fetchMarketItem(kind: MarketKind, sourceId: string, id: string): Promise<MarketItemDetail> {
  const params = new URLSearchParams({ source: sourceId, id })
  return apiGet<MarketItemDetail>(`/api/markets/${kind}/item?${params.toString()}`, { timeoutMs: 30_000 })
}

export function installMarketItem(kind: MarketKind, req: MarketInstallRequest): Promise<MarketInstallResult> {
  // Cloning a large skill repository can take minutes on a slow link; the
  // server bounds the clone itself, so the client waits past that bound.
  return apiPost<MarketInstallResult>(`/api/markets/${kind}/install`, req, { timeoutMs: 330_000 })
}

/** The server's own text for a failed call; never replaced by a generic one. */
export function marketErrorMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback
}

export function addMarketSource(
  kind: MarketKind,
  body: { name: string; type: string; url: string; token: string },
): Promise<{ source: MarketSource }> {
  return apiPost<{ source: MarketSource }>(`/api/markets/${kind}/sources`, body)
}

export function updateMarketSource(
  kind: MarketKind,
  id: string,
  body: { name?: string; url?: string; token?: string; enabled?: boolean },
): Promise<unknown> {
  return apiPatch(`/api/markets/${kind}/sources/${encodeURIComponent(id)}`, body)
}

export function deleteMarketSource(kind: MarketKind, id: string): Promise<unknown> {
  return apiDelete(`/api/markets/${kind}/sources/${encodeURIComponent(id)}`)
}

export async function checkMarketUpdates(): Promise<MarketUpdate[]> {
  const data = await apiGet<{ updates?: MarketUpdate[] }>('/api/markets/updates', { timeoutMs: 30_000 })
  return data.updates ?? []
}

export function updateMarketItem(kind: MarketKind, localKey: string): Promise<MarketInstallResult> {
  return apiPost<MarketInstallResult>(`/api/markets/${kind}/update`, { local_key: localKey }, { timeoutMs: 330_000 })
}

/** True when the request was aborted by our own client timeout. */
export function isMarketTimeout(err: unknown): boolean {
  const msg = err instanceof Error ? err.message : String(err ?? '')
  return /timed out|timeout/i.test(msg)
}

/** Test hook: module-level state must not leak between cases. */
export function resetMarketsCache(): void {
  for (const k of ['mcp', 'skills', 'apps'] as MarketKind[]) {
    sourcesByKind[k].value = []
    loaded[k].value = false
  }
}

export function useMarkets(kind: MarketKind) {
  return {
    sources: sourcesByKind[kind],
    enabledSources: computed(() => sourcesByKind[kind].value.filter((s) => s.enabled)),
    loaded: loaded[kind],
    async load(force = false) {
      await loadMarketSources(kind, force)
    },
  }
}
