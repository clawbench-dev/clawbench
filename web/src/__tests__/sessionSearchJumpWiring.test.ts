import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Session-search hit → jump to the matched message (issue #580).
 *
 * The chain spans four files and every link is easy to drop silently:
 *
 *   SessionSearchDrawer  chunk jump button → emit('open', session, messageId)
 *   App.vue              parks setPendingMessageNavigation BEFORE opening
 *   ChatPanelContent     consumes it and reaches the message by PAGING
 *   ChatMessageList      exposes the paging jump, not just the loaded-only one
 *
 * App.vue and ChatPanelContent have no mountable component test for this path
 * (App.vue is only ever read as source text, and the chat panel needs a live
 * session), so the routing is pinned here as source guards. The behaviour of
 * each piece is covered by its own suite: SessionSearchDrawer.test.ts for the
 * emit, useUserMsgIndex.test.ts for the paging + return value.
 */
describe('session-search jump wiring', () => {
  const app = readWebFile('src/App.vue')
  const panel = readWebFile('src/components/chat/ChatPanelContent.vue')
  const list = readWebFile('src/components/chat/ChatMessageList.vue')
  const drawer = readWebFile('src/components/session/SessionSearchDrawer.vue')

  /**
   * Strip comments before asserting on source text.
   *
   * Without this, every `indexOf` below can be satisfied by the EXPLANATORY
   * COMMENT rather than the code: the consume block documents itself with
   * "The target is reached via `jumpToUserMessage`", which is the first
   * occurrence in the file — so deleting the real call still left the guard
   * green (verified by mutating the call to `found = true`). Same convention
   * as platformAxes.test.ts.
   */
  function stripComments(text: string): string {
    return text.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^[ \t]*\/\/.*$/gm, '')
  }

  const panelCode = stripComments(panel)

  // Slice to the END of the handler rather than a fixed character count: the
  // explanatory comments grow over time, and a too-small window silently
  // truncates the very statements being asserted (indexOf then returns -1).
  function openFromSearchBody(): string {
    const start = app.indexOf('function handleOpenFromSearch')
    expect(start).toBeGreaterThan(-1)
    return app.slice(start, app.indexOf('\n}', start) + 2)
  }

  it('App parks the target message BEFORE opening the session', () => {
    const body = openFromSearchBody()
    const park = body.indexOf('setPendingMessageNavigation(session.session_id, messageId')
    const open = body.indexOf('handleSessionSelect(')
    expect(park).toBeGreaterThan(-1)
    expect(open).toBeGreaterThan(-1)
    // Parking after the switch would race the panel's consumer: it fires on the
    // session-identity change, which the switch produces.
    expect(park).toBeLessThan(open)
  })

  it('App tags the request as a search hit (failure copy depends on it)', () => {
    // Quote/notification jumps share this channel; claiming "that search result
    // is gone" for them would be wrong.
    expect(openFromSearchBody()).toContain("'search'")
  })

  it('App routes a CURRENT-session hit around the already-active guard', () => {
    // handleSessionSelect returns early when the id matches the current one (it
    // exists to stop list navigation from reloading the open session). A search
    // hit for the session already on screen must still scroll, so the handler
    // has to short-circuit before calling it.
    const body = openFromSearchBody()
    const sameSessionCheck = body.indexOf('sessionIdentity.currentSessionId.value')
    expect(sameSessionCheck).toBeGreaterThan(-1)
    expect(sameSessionCheck).toBeLessThan(body.indexOf('handleSessionSelect('))
    // handleSessionSelect is the only other place that closes the list drawer,
    // so the short-circuit has to close it too (on mobile the list sits under
    // the search sheet).
    const branch = body.slice(sameSessionCheck)
    expect(branch).toContain('sessionIdentity.sessionDrawer.close()')
  })

  it('the panel reaches the target by PAGING, not by the loaded-only scroll', () => {
    // scrollToMessage only searches the already-loaded window (20 messages) and
    // silently does nothing when the hit is older. A search hit routinely is.
    //
    // Assert the CALL ITSELF, not the identifier: the identifier also appears in
    // the block's own documentation, so `indexOf('jumpToUserMessage')` was
    // satisfied by a comment and survived deleting the call.
    //
    // Everything below is scoped to the CONSUME PATH, not the whole file:
    // `jumpToUserMessage` is also called from the group member panel's
    // jump-to-latest handler, and a whole-file `indexOf` finds that one first —
    // so the "comes after consume" assertion was really asserting that the
    // member handler sits further down the file.
    const consume = panelCode.indexOf('consumePendingMessageNavigation()')
    expect(consume).toBeGreaterThan(-1)
    const consumePath = panelCode.slice(consume)
    expect(consumePath).toContain('await messageListRef.value?.jumpToUserMessage?.(')
    // The old loaded-only call must be gone from the consume path.
    expect(consumePath).not.toContain('scrollToMessage(')
  })

  it('the panel re-runs when the request itself arrives (watch source)', () => {
    // Searching the CURRENT session leaves both the session id and the message
    // count unchanged, so a watch on those alone never fires: the request would
    // sit parked until an unrelated arrival happened to satisfy it.
    //
    // Anchor on the CONSUME call and search backwards for its watcher: the
    // identifier also appears in the import at the top of the file, so a forward
    // search from the top finds the import instead of the watcher.
    const consume = panelCode.indexOf('consumePendingMessageNavigation()')
    expect(consume).toBeGreaterThan(-1)
    const watchStart = panelCode.lastIndexOf('watch(', consume)
    expect(watchStart).toBeGreaterThan(-1)
    // The dependency array closes with `],` before the callback; slicing to the
    // first ')' or '=>' would stop inside the array's own entries.
    const deps = panelCode.slice(watchStart, panelCode.indexOf('],', watchStart))
    expect(deps).toContain('pendingMessageNavigation')
    // …and the watcher must be the one that consumes, not an unrelated watch.
    expect(consume - watchStart).toBeLessThan(1200)
  })

  it('the panel waits for the session switch to finish before judging the target', () => {
    // switchSession clears the array synchronously and refetches. Consuming
    // during that window searches an empty list, concludes the message is gone
    // and shows a spurious failure toast.
    //
    // The decision now lives in decidePendingNavigation (see
    // pendingNavigation.test.ts for its behaviour); this pins that the panel
    // passes the switching flag in and only consumes on a `jump` verdict, so
    // the guard cannot be dropped by editing the call site.
    const callStart = panelCode.indexOf('decidePendingNavigation(')
    expect(callStart).toBeGreaterThan(-1)
    const call = panelCode.slice(callStart, panelCode.indexOf(')', callStart) + 1)
    expect(call).toContain('session.switching.value')

    const consume = panelCode.indexOf('consumePendingMessageNavigation()')
    expect(consume).toBeGreaterThan(-1)
    const gate = panelCode.indexOf("if (decision.kind !== 'jump') return")
    expect(gate).toBeGreaterThan(-1)
    // The gate must precede the consume call: a request consumed before the
    // verdict is checked is gone for good, and the jump never happens.
    expect(gate).toBeLessThan(consume)
  })

  it('the list exposes the paging jump so the panel can reach it', () => {
    const expose = list.slice(list.indexOf('defineExpose({'))
    expect(expose).toContain('jumpToUserMessage')
  })

  it('the drawer passes the matched message id with the open event', () => {
    expect(drawer).toContain("emit('open', selectedSession, chunk.message_id)")
    // Browse previews / title-only matches are not search hits.
    expect(drawer).toContain('!isBrowseMode && !selectedSession?.title_only')
  })

  it('the drawer keeps the jump on ARCHIVED sessions (they open read-only now)', () => {
    // Archived sessions open in the read-only chat shell
    // (GET /api/ai/chat?include_archived=1), so jumping to a match works there
    // too — the jump is no longer gated on `archived`.
    const btn = drawer.slice(drawer.indexOf('class="detail-chunk-jump"') - 700)
    const cond = btn.slice(0, btn.indexOf('type="button"'))
    expect(cond).not.toContain('!selectedSession?.archived')
  })
})

/**
 * Cross-project session search (issue #883).
 *
 * The hit carries its owning project; every jump path must forward it, or the
 * switch stays in the old project and the target session 403s.
 */
describe('cross-project search jump wiring', () => {
  const app = readWebFile('src/App.vue')
  const drawer = readWebFile('src/components/session/SessionSearchDrawer.vue')
  const search = readWebFile('src/composables/useSessionSearch.ts')

  function functionBody(name: string): string {
    const start = app.indexOf(`function ${name}`)
    expect(start).toBeGreaterThan(-1)
    return app.slice(start, app.indexOf('\n}', start) + 2)
  }

  it('handleOpenFromSearch forwards the hit project_path to handleSessionSelect', () => {
    const body = functionBody('handleOpenFromSearch')
    expect(body).toContain('handleSessionSelect(session.session_id, session.backend, session.project_path')
  })

  it('a cross-project ARCHIVED hit switches projects in the read-only shell', () => {
    const body = functionBody('handleOpenFromSearch')
    expect(body).toContain('hotSwitchProject(session.project_path, session.session_id, null, true)')
  })

  it('handleResumeFromSearch sends project_path and forwards it on open', () => {
    const body = functionBody('handleResumeFromSearch')
    expect(body).toContain('project_path: session.project_path')
    expect(body).toContain('handleSessionSelect(session.session_id, session.backend, session.project_path')
  })

  it('hotSwitchProject forwards pendingArchived as includeArchived to Phase 7', () => {
    const body = functionBody('hotSwitchProject')
    expect(body).toContain('includeArchived: !!pendingArchived')
  })

  it('the search composable sends scope and remembers it', () => {
    expect(search).toContain('scope: state.scope')
    expect(search).toContain("setLocalConfig('sessionSearchScope'")
  })

  it('the drawer offers the scope dropdown and tags cross-project rows', () => {
    expect(drawer).toContain("data-role=\"search-scope-trigger\"")
    expect(drawer).toContain("searchState.scope === 'all' && session.project_path")
    expect(drawer).toContain('projectTagStyle(session.project_path')
  })
})

/**
 * Workflow node sessions in session search.
 *
 * A node session (session_type = 'workflow_node') is a hidden row and cannot be
 * opened as a plain chat. A hit on one must open its RUN session and ask the
 * chat panel to enter that node's view (requestOpenWorkflowNode), and the
 * pending message jump must be matched against the NODE session id once the
 * node view is on screen.
 */
describe('workflow node session search jump wiring', () => {
  const app = readWebFile('src/App.vue')
  const panel = readWebFile('src/components/chat/ChatPanelContent.vue')
  const drawer = readWebFile('src/components/session/SessionSearchDrawer.vue')
  const search = readWebFile('src/composables/useSessionSearch.ts')

  function openFromSearchBody(): string {
    const start = app.indexOf('function handleOpenFromSearch')
    expect(start).toBeGreaterThan(-1)
    return app.slice(start, app.indexOf('\n}', start) + 2)
  }

  it('App routes a workflow_node hit to its run session and requests the node view', () => {
    const body = openFromSearchBody()
    expect(body).toContain("session.session_type === 'workflow_node'")
    expect(body).toContain('requestOpenWorkflowNode({')
    expect(body).toContain('run_session_id')
    // The run is opened through the ordinary session select path.
    expect(body).toContain('handleSessionSelect(target.run_session_id')
  })

  it('App imports requestOpenWorkflowNode', () => {
    expect(app).toContain("import { requestOpenWorkflowNode } from '@/components/workflow/nodeRequest'")
  })

  it('the panel matches a pending jump against the node session id in the node view', () => {
    expect(panel).toContain('nodeViewActive.value')
    expect(panel).toContain('workflowNode.value?.sessionId')
    const consume = panel.indexOf('consumePendingMessageNavigation()')
    expect(consume).toBeGreaterThan(-1)
    const watchStart = panel.lastIndexOf('watch(', consume)
    const deps = panel.slice(watchStart, panel.indexOf('],', watchStart))
    expect(deps).toContain('visibleMessages.value.length')
  })

  it('the search composable and drawer carry the workflow type and target', () => {
    expect(search).toContain("| 'workflow'")
    expect(search).toContain('workflow_target?: WorkflowNodeTarget')
    expect(drawer).toContain("sessionTypeLabel")
    expect(drawer).toContain("sessionType === 'workflow_node'")
    expect(drawer).toContain("sessionSearch.typeWorkflow")
  })
})
