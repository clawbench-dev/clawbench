import { apiDelete, apiGet, apiPost, apiPut } from '@/utils/api'

export interface AgentConfig {
  agentId: string
  model: string
  thinkingEffort: string
  modeId?: string
  configOptions?: Record<string, string>
  autoApprove?: boolean
}

export interface Member extends AgentConfig {
  id: string
  name: string
  zone: 'execute' | 'readonly'
  uses: ('discuss' | 'review')[]
  brief: string
}

export interface GroupInput {
  rules?: string
  summaryLimit?: number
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
  report?: boolean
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
  direct?: boolean
  sessionId: string
  status: 'idle' | 'queued' | 'running' | 'waiting_approval' | 'waiting_user' | 'paused'
}

export interface SessionState {
  paused?: boolean
  summaryLimit?: number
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
  return apiGet<SessionState | { delegate: false; parentId?: string }>(`${base}/sessions/${encodeURIComponent(sessionId)}`, { signal })
}

export function controlGroup(id: string, pause: boolean) {
  return apiPost<{ paused: boolean }>(`${base}/sessions/${encodeURIComponent(id)}/${pause ? 'pause' : 'resume'}`, {})
}

export function updateMember(id: string, member: Member) {
  return apiPut<{ ok: boolean }>(`${base}/sessions/${encodeURIComponent(id)}/member`, member)
}

export function openMemberSession(leadId: string, id: string) {
  return apiPost<{ sessionId: string }>(`${base}/sessions/${encodeURIComponent(leadId)}/member`, { id })
}

export function reportUrl(id: string, taskId: string) {
  return `${base}/sessions/${encodeURIComponent(id)}?taskId=${encodeURIComponent(taskId)}`
}

export function stopTask(id: string) {
  return apiPost<{ ok: boolean }>(`${base}/tasks/${encodeURIComponent(id)}/stop`, {})
}

export function isActiveTask(task: TaskState) {
  return task.status === 'queued' || task.status === 'running'
}
