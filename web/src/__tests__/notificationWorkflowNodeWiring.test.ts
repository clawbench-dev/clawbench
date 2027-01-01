import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Cold-start notification tap → workflow node view.
 *
 * The browser click path (useGlobalEvents) already carries workflow_node; the
 * native shells (Android / HarmonyOS) now pass it along too, and the cold-start
 * bridge (getPendingNavigation → App.vue) is what they hand it to. A dropped
 * link there lands the user on the run overview instead of the waiting node,
 * and nothing in a mountable component test covers that branch — pin it here.
 */
describe('cold-start notification workflow node wiring', () => {
  const app = readWebFile('src/App.vue')

  function pollBody(): string {
    const start = app.indexOf('const pollPendingNav')
    expect(start).toBeGreaterThan(-1)
    return app.slice(start, app.indexOf('// Poll immediately', start))
  }

  it('reads workflowNode from the pending navigation payload', () => {
    expect(pollBody()).toContain('mailMessageId, workflowNode } = parsed')
  })

  it('requests the node view before switching to the session', () => {
    const body = pollBody()
    const nodeReq = body.indexOf('requestOpenWorkflowNode({')
    const switchCall = body.indexOf('processPendingSessionNav(sessionId, messageId)')
    expect(nodeReq).toBeGreaterThan(-1)
    expect(switchCall).toBeGreaterThan(nodeReq)
    expect(body).toContain('sessionId: workflowNode.runSessionId || sessionId')
  })
})
