/**
 * A workflow run session's header stack: the agents its run's graph uses.
 *
 * The run session itself is a plain session row (`session_type = 'workflow'`)
 * with no agent of its own, so the chat header has nothing to show there. The
 * agents come from the run's snapshot graph (`GET /api/workflow-runs?sessionId=`
 * → `GET /api/workflow-runs/{id}`), the same source the speaker resolver reads.
 */
import { ref, watch, type Ref } from 'vue'
import { appLog } from '@/utils/appLog'
import { getRun, getRunBySession } from '@/components/workflow/api'

const TAG = 'WorkflowRunAgents'

/** Distinct agent ids of the run's snapshot graph, in node order. */
export function agentsOfRunGraph(graph: { nodes?: Array<{ type?: string; agentId?: string }> } | null | undefined): string[] {
  const seen = new Set<string>()
  for (const n of graph?.nodes ?? []) {
    if (n.type === 'agent' && n.agentId) seen.add(n.agentId)
  }
  return [...seen]
}

export function useWorkflowRunAgents(sessionId: Ref<string>, enabled: Ref<boolean>) {
  const agentIds = ref<string[]>([])
  // Ignore a response that belongs to an earlier session (the user switched away).
  let seq = 0

  watch(
    [sessionId, enabled],
    async ([sid, on]) => {
      const mine = ++seq
      if (!on || !sid) {
        agentIds.value = []
        return
      }
      try {
        const run = await getRunBySession(sid)
        if (!run) {
          if (mine === seq) agentIds.value = []
          return
        }
        const detail = await getRun(run.id)
        if (mine !== seq) return
        agentIds.value = agentsOfRunGraph(detail.graph)
      } catch (err) {
        appLog.w(TAG, 'load run agents failed', err)
        if (mine === seq) agentIds.value = []
      }
    },
    { immediate: true },
  )

  return { agentIds }
}
