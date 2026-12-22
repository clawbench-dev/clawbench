import { ref } from 'vue'
import { apiDelete, apiGet, apiPatch, apiPost, apiPut } from '@/utils/api'
import { appLog } from '@/utils/appLog'

const TAG = 'Harnesses'

/**
 * One Harness instance as `GET /api/harnesses` reports it.
 *
 * A Harness is one runnable AI on this machine: which vendor it belongs to,
 * its ACP spawn command, whether the last scan found its CLI, and the
 * capability snapshot its handshake answered. Agents point at one through
 * `agents.harnessId`; scanning creates harnesses, not agents.
 */
export interface HarnessRecord {
  id: string
  vendor: string
  name: string
  specialty?: string
  acpCommand?: string
  /** Whether the last scan found this vendor's CLI on this machine. */
  detected: boolean
  sortOrder?: number
  models?: Array<{ id: string; name: string; default: boolean }>
  modelsAutoDetected?: boolean
  thinkingEffortLevels?: string[]
  acpInitialized?: boolean
  /** How many agents run on this harness. */
  agentCount?: number
  /** The first agent on this harness — the "open chat" target. */
  defaultAgentId?: string
  installCmd?: string
  canRefreshModels?: boolean
  modelSources?: { login: boolean; custom: boolean; official: boolean }
  backendHasSpec?: boolean
  builtinBackend?: boolean
  loginHint?: string
  loginCmd?: string
  supportsQrLogin?: boolean
}

const harnesses = ref<HarnessRecord[]>([])

/** Fetch the harness list. `silent` skips the error log for background polls. */
async function loadHarnesses(silent = false): Promise<HarnessRecord[]> {
  try {
    const data = await apiGet<{ harnesses?: HarnessRecord[] }>('/api/harnesses')
    harnesses.value = data?.harnesses || []
  } catch (err) {
    if (!silent) appLog.w(TAG, 'failed to load harnesses', err)
  }
  return harnesses.value
}

/** Re-probe every vendor CLI and refresh the harness rows. */
async function rescanHarnesses(): Promise<void> {
  const data = await apiPost<{ harnesses?: HarnessRecord[] }>('/api/harnesses/rescan', {}, { timeoutMs: 60_000 })
  harnesses.value = data?.harnesses || []
}

/**
 * Add a harness the user defined: a name and a spawn command.
 *
 * No vendor: the scan owns one row per vendor whose CLI is on this machine, and
 * a hand-added row for one of those vendors could not differ from it. These are
 * the `custom-acp` rows — a command of your own, belonging to no vendor.
 */
async function createHarness(payload: { name: string; acp_command: string }): Promise<HarnessRecord> {
  const data = await apiPost<{ harness: HarnessRecord }>('/api/harnesses', payload)
  await loadHarnesses(true)
  return data.harness
}

/** Patch a harness instance (name / specialty / command / sort order). */
async function patchHarness(id: string, patch: Partial<Pick<HarnessRecord, 'name' | 'specialty' | 'acpCommand' | 'sortOrder'>>): Promise<HarnessRecord> {
  const body: Record<string, unknown> = { id }
  if (patch.name !== undefined) body.name = patch.name
  if (patch.specialty !== undefined) body.specialty = patch.specialty
  if (patch.acpCommand !== undefined) body.acp_command = patch.acpCommand
  if (patch.sortOrder !== undefined) body.sort_order = patch.sortOrder
  const data = await apiPatch<{ harness: HarnessRecord }>('/api/harnesses', body)
  await loadHarnesses(true)
  return data.harness
}

/** Delete a harness instance. Refused (409) while agents still point at it. */
async function deleteHarness(id: string): Promise<void> {
  await apiDelete('/api/harnesses', { body: { id } })
  await loadHarnesses(true)
}

/** Persist a manual drag order for the harness list. */
async function reorderHarnesses(ids: string[]): Promise<void> {
  await apiPut('/api/harnesses/reorder', { ids })
  await loadHarnesses(true)
}

/** Re-discover one harness's model list. */
async function refreshHarnessModels(id: string): Promise<void> {
  await apiPost(`/api/harnesses/${id}/refresh-models`, {}, { timeoutMs: 180_000 })
  await loadHarnesses(true)
}

export function useHarnesses() {
  return {
    harnesses,
    loadHarnesses,
    rescanHarnesses,
    createHarness,
    patchHarness,
    deleteHarness,
    reorderHarnesses,
    refreshHarnessModels,
  }
}
