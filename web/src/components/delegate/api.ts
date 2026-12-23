import { apiDelete, apiGet, apiPost, apiPut } from '@/utils/api'

export interface AgentConfig {
  agentId: string
  model: string
  thinkingEffort: string
}

export interface Member extends AgentConfig {
  id: string
  name: string
  zone: 'execute' | 'readonly'
  uses: ('discuss' | 'review')[]
  brief: string
}

export interface GroupInput {
  name: string
  lead: AgentConfig
  members: Member[]
  leadApproves: boolean
}

export interface Group extends GroupInput {
  id: string
  issues: string[]
  createdAt: string
  updatedAt: string
}

export interface TaskState {
  id: string
  batchId: string
  memberId: string
  member: string
  kind: string
  task: string
  status: string
  result: string
  error: string
  warning: string
  createdAt: string
  startedAt: string
  finishedAt: string
}

export interface MemberState extends Member {
  sessionId: string
  status: 'idle' | 'queued' | 'running' | 'waiting_approval'
}

export interface SessionState {
  delegate: true
  groupName: string
  leadApproves: boolean
  members: MemberState[]
  tasks: TaskState[]
}

export interface CreatedSession {
  sessionId: string
  agentId: string
  backend: string
  title: string
  model: string
}

const base = '/api/delegate'
const groupUrl = (id: string) => `${base}/groups/${encodeURIComponent(id)}`

export async function listGroups() {
  return (await apiGet<{ groups: Group[] }>(`${base}/groups`)).groups
}

export function saveGroup(id: string, input: GroupInput) {
  return id ? apiPut<Group>(groupUrl(id), input) : apiPost<Group>(`${base}/groups`, input)
}

export function deleteGroup(id: string) {
  return apiDelete<{ ok: boolean }>(groupUrl(id))
}

export function createDelegateSession(groupId: string) {
  return apiPost<CreatedSession>(`${base}/sessions`, { groupId })
}

export function getDelegateSession(sessionId: string, signal?: AbortSignal) {
  return apiGet<SessionState | { delegate: false }>(`${base}/sessions/${encodeURIComponent(sessionId)}`, { signal })
}

export function stopTask(id: string) {
  return apiPost<{ ok: boolean }>(`${base}/tasks/${encodeURIComponent(id)}/stop`, {})
}

export function isActiveTask(task: TaskState) {
  return task.status === 'queued' || task.status === 'running'
}
