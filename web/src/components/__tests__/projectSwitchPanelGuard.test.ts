import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * Regression guards for issue #474 — the left panel's open state is remembered
 * per project across a switch.
 *
 * The bug had two halves, and BOTH must stay fixed:
 *  1. `leftTab` was persisted under a single global key, so one project
 *     overwrote another's.
 *  2. During a switch, resetProjectState() nulls `currentFile`, which fired the
 *     "file closed → fall back to the file manager" watcher. That rewrote the
 *     left tab to 'browse' — actively destroying the very tab being restored.
 *
 * These assert on the source because App.vue is a single large component with no
 * mount-level test (same approach as unreadNoAutoClear.test.ts). Comments are
 * stripped first: without that, an assertion can be satisfied by prose describing
 * the behaviour instead of the code that implements it.
 */

const APP_VUE = readFileSync(join(__dirname, '..', '..', 'App.vue'), 'utf8')

/**
 * Strip comments so an assertion cannot be satisfied by prose.
 *
 * Without this, `expect(src).toContain('loadTasks()')` passed even after the
 * real call was deleted, because a nearby explanatory comment also contained
 * the literal text — the test guarded nothing.
 *
 * Trailing (`// …` after code) comments are removed too, not just whole-line
 * ones. Otherwise `if (!file && prevFile) { // isPanelSwitchInFlight()` would
 * satisfy a same-line `toContain` assertion for the guard while the guard is
 * absent from the condition.
 *
 * Note this is deliberately naive about strings — App.vue contains no `//`
 * inside a string literal on a line this file asserts about. If that changes,
 * switch to a real parser rather than loosening this.
 */
function stripComments(src: string): string {
  return src
    .replace(/\/\*[\s\S]*?\*\//g, '')   // block comments
    .replace(/\/\/.*$/gm, '')           // line comments, whole-line or trailing
}

/**
 * Extract a top-level function body by brace matching from its `function` keyword.
 *
 * Skips the parameter list first: `hotSwitchProject` has an inline object type in
 * its signature (`pendingTaskNav?: { taskId: string }`), so taking the first `{`
 * after the function name would match that type instead of the body.
 */
function functionBody(src: string, name: string): string {
  const start = src.indexOf(`function ${name}(`)
  if (start === -1) throw new Error(`function ${name} not found`)
  // Walk the parameter list to its closing paren.
  let parenDepth = 0
  let i = src.indexOf('(', start)
  for (; i < src.length; i++) {
    if (src[i] === '(') parenDepth++
    else if (src[i] === ')') {
      parenDepth--
      if (parenDepth === 0) break
    }
  }
  const open = src.indexOf('{', i)
  if (open === -1) throw new Error(`no body for ${name}`)
  let depth = 0
  for (let j = open; j < src.length; j++) {
    if (src[j] === '{') depth++
    else if (src[j] === '}') {
      depth--
      if (depth === 0) return src.slice(open, j + 1)
    }
  }
  throw new Error(`unbalanced braces in ${name}`)
}

const code = stripComments(APP_VUE)

describe('project switch suppresses panel writes', () => {
  const body = functionBody(code, 'hotSwitchProject')

  it('opens the suppression window before the store is reset', () => {
    const beginAt = body.indexOf('beginPanelSwitch()')
    const setProjectAt = body.indexOf('store.setProject(')
    expect(beginAt, 'beginPanelSwitch() missing from hotSwitchProject').toBeGreaterThan(-1)
    expect(setProjectAt, 'store.setProject() missing from hotSwitchProject').toBeGreaterThan(-1)
    // setProject() is what nulls currentFile and fires the fallback watcher, so
    // the guard has to be armed first — otherwise the write slips through.
    expect(beginAt).toBeLessThan(setProjectAt)
  })

  it('releases the suppression window on every exit path', () => {
    // Release must not depend on reaching the end of the function: callers
    // invoke hotSwitchProject fire-and-forget with a swallowing `.catch()`, so an
    // early return or a thrown error would otherwise strand the flag at >= 1 and
    // silently disable panel persistence for the rest of the session.
    expect(body, 'no try/finally around the switch body').toContain('finally {')
    // The backstop is the idempotent releaser, called from the finally.
    const finallyAt = body.lastIndexOf('finally {')
    expect(body.slice(finallyAt)).toContain('releasePanelSwitch()')
  })

  it('makes the release idempotent so the finally cannot double-count', () => {
    // The normal path releases before Phase 7 (so the pending navigation's
    // landing panel gets recorded); the finally then runs too. Without the guard
    // flag the counter would go negative and later switches would leak.
    expect(body).toContain('panelSwitchReleased')
    const guardAt = body.indexOf('if (panelSwitchReleased) return')
    expect(guardAt, 'release is not idempotent').toBeGreaterThan(-1)
    expect(body.indexOf('endPanelSwitch()')).toBeGreaterThan(guardAt)
  })

  it('releases the window before the pending-navigation phase', () => {
    // Phase 7 switches to tasks / opens a session; that landing panel is what the
    // user should return to, so persistence must be live again by then.
    const releaseAt = body.indexOf('releasePanelSwitch()')
    const phase7At = body.indexOf('if (pendingTaskNav)', releaseAt)
    expect(releaseAt).toBeGreaterThan(-1)
    expect(phase7At, 'Phase 7 must still follow the release').toBeGreaterThan(-1)
  })

  it('applies the remembered panel only after the workspace restore', () => {
    const restoreAt = body.indexOf('await restoreProjectWorkspace()')
    const applyAt = body.indexOf('applyProjectPanel(')
    expect(restoreAt).toBeGreaterThan(-1)
    expect(applyAt).toBeGreaterThan(-1)
    // currentFile must already be populated, or a remembered 'view' panel would
    // resolve to an empty viewer.
    expect(restoreAt).toBeLessThan(applyAt)
  })

  it('stands down when a newer switch already landed on another project', () => {
    // Two switches can overlap (callers are not serialized). If a newer one
    // finished first, applying this older switch's panel would drag the user to
    // the wrong project's tab and record the wrong panel under this key.
    const guardAt = body.indexOf('store.state.projectRoot === resolvedProjectPath')
    expect(guardAt, 'missing re-entrancy guard before applying the panel').toBeGreaterThan(-1)
    const applyAt = body.indexOf('applyProjectPanel(')
    expect(applyAt).toBeGreaterThan(guardAt)
  })

  it('writes the applied tab back to the target project explicitly', () => {
    // The save watcher is still suppressed at this point, so the write must be
    // explicit — otherwise the first switch to a project never records anything.
    const applyBody = functionBody(code, 'applyProjectPanel')
    expect(applyBody).toContain('saveProjectPanel(root, currentPanelTab.value)')
  })

  it('leaves the collapsed flag alone (it is global, not per-project)', () => {
    // The column's collapse is a device-level state now. A project switch must
    // not read or write it — otherwise a project would appear to "remember" a
    // collapse that is really global.
    const applyBody = functionBody(code, 'applyProjectPanel')
    expect(applyBody).not.toContain('leftCollapsed')
    expect(applyBody).not.toContain('Collapsed')
    // And the switch must not apply it before the keyed rebuild either.
    expect(body).not.toContain('loadProjectPanelCollapsed')
  })
})

describe('a live meeting blocks the project switch', () => {
  const body = functionBody(code, 'hotSwitchProject')

  it('refuses the switch while a meeting is running', () => {
    // The meeting's uploads and transcript socket are answered for the CURRENT
    // project only (the server reads the project cookie per request). After a
    // switch, every remaining segment answers 404, is retried three times and is
    // counted as lost — a permanent hole in the transcript and the recording.
    const guardAt = body.indexOf("useLiveShare().state.value !== 'idle'")
    expect(guardAt, 'hotSwitchProject no longer refuses a switch during a meeting').toBeGreaterThan(-1)
    const nextStepAt = body.indexOf('fileEditor.confirmLeave()')
    expect(nextStepAt).toBeGreaterThan(guardAt)
    const guard = body.slice(guardAt, nextStepAt)
    expect(guard, 'the refusal must actually return').toContain('return')
    // And it must be a refusal the user can see: a bare return leaves the menu
    // looking broken, which is indistinguishable from the switch silently failing.
    expect(guard, 'the refusal is silent').toContain('toast.show(')
  })

  it('refuses before anything about the switch has been touched', () => {
    // store.setProject() is what flips the project cookie; past that point the
    // recording is already broken, so the check cannot be "warn and continue".
    const guardAt = body.indexOf("useLiveShare().state.value !== 'idle'")
    expect(guardAt).toBeGreaterThan(-1)
    expect(guardAt).toBeLessThan(body.indexOf('fileEditor.confirmLeave()'))
    expect(guardAt).toBeLessThan(body.indexOf('store.setProject('))
    expect(guardAt).toBeLessThan(body.indexOf('beginPanelSwitch()'))
  })

  it('says why, in the shared locale keys', () => {
    // A silent refusal reads as a broken menu. The message is the whole point:
    // the user has to learn that the meeting is what is holding the switch.
    expect(body).toContain("t('appHeader.switchProjectBlockedByMeeting')")
    for (const file of ['zh.ts', 'en.ts']) {
      const locale = readFileSync(join(__dirname, '..', '..', 'i18n', 'locales', file), 'utf8')
      expect(locale, `${file} is missing the blocked-switch message`)
        .toContain('switchProjectBlockedByMeeting:')
    }
  })
})

describe('project switch guards unsaved file edits', () => {
  const body = functionBody(code, 'hotSwitchProject')

  it('consults the file-editor leave guard before touching any switch state', () => {
    // The switch destroys the editor subtree (Phase 4), so the save/discard
    // confirmation has to run first — otherwise unsaved edits vanish silently.
    const guardAt = body.indexOf('fileEditor.confirmLeave()')
    expect(guardAt, 'confirmLeave() missing from hotSwitchProject').toBeGreaterThan(-1)
    // Awaited: the confirm dialog is async, and the switch must not proceed
    // until the user has answered.
    expect(body.slice(guardAt - 6, guardAt)).toContain('await ')
    const beginAt = body.indexOf('beginPanelSwitch()')
    const setProjectAt = body.indexOf('store.setProject(')
    expect(beginAt).toBeGreaterThan(-1)
    expect(setProjectAt).toBeGreaterThan(-1)
    expect(guardAt).toBeLessThan(beginAt)
    expect(guardAt).toBeLessThan(setProjectAt)
  })

  it('aborts the switch when the guard refuses to leave', () => {
    // Cancelling the save prompt (or a failed save) must return early — an
    // unguarded fall-through would switch projects and drop the edits anyway.
    const guardAt = body.indexOf('fileEditor.confirmLeave()')
    const lineEnd = body.indexOf('\n', guardAt)
    expect(body.slice(guardAt, lineEnd)).toContain('return')
  })
})

describe('project switch does not leak staged input across projects', () => {
  const body = functionBody(code, 'hotSwitchProject')

  it('captures the leaving session before the first await, not just before resetIdentity', () => {
    // The capture must precede ANY await: setProject() flips the project cookie,
    // so a later read could pick up a NEW-project session id resolved by the
    // old subtree's in-flight loadHistory, snapshotting the old quote under the
    // new session (re-introducing the leak).
    const captureAt = body.indexOf('const leavingSessionId = sessionIdentity.currentSessionId.value')
    const firstAwaitAt = body.indexOf('await ')
    const resetAt = body.indexOf('resetIdentity()')
    expect(captureAt, 'leaving session id is not captured').toBeGreaterThan(-1)
    expect(firstAwaitAt).toBeGreaterThan(-1)
    expect(resetAt).toBeGreaterThan(-1)
    expect(captureAt, 'capture must precede the first await').toBeLessThan(firstAwaitAt)
    expect(captureAt).toBeLessThan(resetAt)
  })

  it('clears the live staged input via leaveInputDraft', () => {
    // Without this the previous project's quote stays in the live refs and
    // reappears in the new project's input box.
    expect(body, 'hotSwitchProject never clears the staged input').toContain('leaveInputDraft(leavingSessionId)')
  })
})

describe('cross-project jump loads the clicked session exactly once', () => {
  const body = functionBody(code, 'hotSwitchProject')

  it('arms the pending target before identity is reset', () => {
    // The remounted chat panel's first loadHistory runs with an empty identity;
    // without the armed target it recovers the project's most-recent session
    // and renders THAT conversation for a frame before Phase 7 opens the one
    // the user clicked — the reported cross-project flicker. The arm must
    // precede resetIdentity(), the point where identity is cleared.
    const armAt = body.indexOf('armPendingOpenSession(pendingSessionId)')
    const resetAt = body.indexOf('resetIdentity()')
    expect(armAt, 'hotSwitchProject never arms the pending target').toBeGreaterThan(-1)
    expect(resetAt).toBeGreaterThan(-1)
    expect(armAt).toBeLessThan(resetAt)
  })

  it('disarms the pending target on every exit path', () => {
    // Armed state is single-use. An early return (project gone) or a rejected
    // await leaves it armed, and it would then hijack the NEXT project's first
    // load — opening a session that belongs to a different project.
    const finallyAt = body.lastIndexOf('finally {')
    expect(body.slice(finallyAt), 'finally does not disarm the pending target')
      .toContain('clearPendingOpenSession(')
    // Only a switch that armed something may clear: a plain project switch
    // (no pending session) completing late must not wipe the target an
    // overlapping newer switch just armed.
    expect(body.slice(finallyAt), 'clear is unconditional — a late plain switch would disarm the newer one')
      .toContain('if (pendingSessionId) clearPendingOpenSession(pendingSessionId)')
  })

  it('passes the target to initSessionFromAPI', () => {
    // Identity is what Phase 7 compares against; resolving it to the wrong
    // session reintroduces the second half of the flicker (a switch away from
    // what is already on screen).
    expect(body, 'initSessionFromAPI must receive the pending session id')
      .toContain('await sessionIdentity.initSessionFromAPI(pendingSessionId)')
  })

  it('adopts an already-loaded target instead of re-switching', () => {
    // Phase 6 resolves identity TO the target, and the first loadHistory has
    // already fetched its messages. switchSession would clear that array and
    // refetch it — the visible flash. Phase 7 must supply the adopt hook so the
    // read-marking side effects still happen.
    const phase7At = body.indexOf('openPendingSessionWhenReady({')
    expect(phase7At, 'Phase 7 no longer opens the pending session').toBeGreaterThan(-1)
    const phase7 = body.slice(phase7At, body.indexOf('})', phase7At))
    expect(phase7, 'no adoption hook — an already-loaded target would be cleared and refetched')
      .toContain('markReadAndRefresh')
    // The hook must forward the owning project so the backend can prove
    // ownership; without it the cross-project unread badge stays stuck.
    expect(phase7, 'mark-as-read must carry project_path').toContain('resolvedProjectPath')
  })

  it('restores the current session draft after identity resolves, without clobbering fresh input', () => {
    // The switch bypasses the session manager (which restores on a session
    // switch), so the restore has to happen here or a returning user loses
    // their draft. The ARGUMENT matters: restoreAttachments('') is a permanent
    // no-op, so asserting only the call name would let that regression pass.
    // onlyIfLiveEmpty matters too: the new subtree is already interactive when
    // this runs, so input staged during the round-trip must not be discarded.
    // The call carries the cross-project target: without it identity resolves
    // to the project's remembered session and Phase 7 then switches away from
    // it (two conversations in one jump). Assert the ARGUMENT too, not just the
    // call, so dropping it fails here.
    const initAt = body.indexOf('await sessionIdentity.initSessionFromAPI(pendingSessionId)')
    const restoreAt = body.indexOf('restoreAttachments(sessionIdentity.currentSessionId.value')
    expect(initAt, 'initSessionFromAPI must be awaited with the pending session id').toBeGreaterThan(-1)
    expect(restoreAt, 'staged input is never restored after the switch').toBeGreaterThan(-1)
    expect(initAt).toBeLessThan(restoreAt)
    expect(body.slice(restoreAt), 'restore must not clobber input staged meanwhile')
      .toContain('onlyIfLiveEmpty: true')
  })
})

describe('the session-switch path shares the same staged-input clear', () => {
  it('ChatPanelContent routes its clearInputState through leaveInputDraft', () => {
    // The commit's whole point is that the project-switch and session-switch
    // paths share one helper so they cannot drift. Without this guard the
    // ChatPanelContent half could be reverted to its own inline copy silently.
    const cpc = stripComments(readFileSync(
      join(__dirname, '..', 'chat', 'ChatPanelContent.vue'),
      'utf8',
    ))
    expect(cpc, 'ChatPanelContent no longer uses the shared leaveInputDraft')
      .toContain('leaveInputDraft(getSessionId())')
  })
})

describe('worktree jumps go through hotSwitchProject, not a direct setProject', () => {
  // A worktree jump IS a project switch. Calling store.setProject directly
  // skips the keyed subtree rebuild AND the staged-input clear, so the previous
  // project's staged quote leaks into the new one — the exact bug this change
  // fixes. Each component must inject hotSwitchProject and prefer it, keeping
  // setProject only as the provider-absent fallback.
  const sites = [
    ['chat', 'ToolDetailDrawer.vue'],
    ['task', 'TaskOverviewTab.vue'],
    ['task', 'TaskExecDetail.vue'],
  ] as const

  for (const [dir, file] of sites) {
    it(`${file} prefers the injected hotSwitchProject`, () => {
      const src = stripComments(readFileSync(join(__dirname, '..', dir, file), 'utf8'))
      expect(src, `${file} does not inject hotSwitchProject`)
        .toContain("inject('hotSwitchProject'")
      expect(src, `${file} does not guard on the injected hotSwitchProject`)
        .toMatch(/if \(hotSwitchProject\)/)
      expect(src, `${file} does not call the injected hotSwitchProject`)
        .toMatch(/await hotSwitchProject\(/)
    })
  }
})

describe('the file-closed fallback watcher respects the switch guard', () => {
  it('is guarded by isPanelSwitchInFlight()', () => {
    const src = code
    const watcherAt = src.indexOf('watch(() => currentFile.value')
    expect(watcherAt).toBeGreaterThan(-1)
    // Take the watcher's own block and assert the guard sits in its condition.
    const conditionAt = src.indexOf('if (!file && prevFile', watcherAt)
    expect(conditionAt).toBeGreaterThan(-1)
    const lineEnd = src.indexOf('\n', conditionAt)
    expect(src.slice(conditionAt, lineEnd)).toContain('isPanelSwitchInFlight()')
  })
})

describe('panel persistence', () => {
  it('saves the current panel on change, guarded by the switch flag', () => {
    const at = code.indexOf('watch(currentPanelTab')
    expect(at, 'panel-save watcher missing').toBeGreaterThan(-1)
    const body = code.slice(at, code.indexOf('\n})', at))
    expect(body).toContain('isPanelSwitchInFlight()')
    expect(body).toContain('saveProjectPanel(store.state.projectRoot, tab)')
  })

  it('routes the restored panel through the layout that owns it', () => {
    const body = functionBody(code, 'applyPanelTab')
    // Wide screens use the dock; narrow ones use the plain tab. Both must be
    // reachable or one of the two layouts silently keeps the old behaviour.
    expect(body).toContain('switchLeftTab(tab)')
    expect(body).toContain('switchTab(tab)')
    expect(body).toContain('isWideScreen.value')
  })

  it('restores the panel on cold start too', () => {
    const body = functionBody(code, 'initializeApp')
    // 冷启动把「恢复工作区」与「取应用清单」并行发出（#830 的并行化），所以
    // 恢复不是单行 await：它和 loadHostApps 一起在一个 await Promise.all 里，
    // 而 applyProjectPanel 必须排在这个 await 之后 —— 它既要用 currentFile，
    // 也要用应用清单来认出记忆里的运行时应用。
    const restoreAt = body.indexOf('restoreProjectWorkspace()')
    const awaitAt = body.indexOf('await Promise.all([restoreProjectWorkspace(), loadHostApps()])')
    const applyAt = body.indexOf('applyProjectPanel(')
    expect(restoreAt, 'cold start does not restore the workspace').toBeGreaterThan(-1)
    expect(awaitAt, 'the workspace restore must be awaited together with the app list').toBeGreaterThan(-1)
    expect(applyAt, 'cold start does not restore the remembered panel').toBeGreaterThan(-1)
    expect(awaitAt).toBeLessThan(applyAt)
    expect(restoreAt).toBeLessThan(applyAt)
  })
})

describe('the left column collapse is global, not per-project', () => {
  it('keeps the left column visible when widening from a non-chat panel', () => {
    // Entering wide-screen while the single narrow column was on a non-chat
    // panel must NOT hide it — otherwise widening from the file manager lands
    // on chat with the column hidden and reads as "my panel disappeared".
    const at = code.indexOf('watch(isWideScreen')
    expect(at).toBeGreaterThan(-1)
    const block = code.slice(at, code.indexOf('}, { immediate: true })', at))
    expect(block).toContain("if (enteredTab !== 'chat') setLeftCollapsed(false)")
  })

  it('has no per-project collapsed watcher or storage', () => {
    // The collapse is a device-level panel state registered globally; a
    // per-project watcher would resurrect the scope confusion this refactor
    // removed. Regex rather than a literal so `watch( leftCollapsed` or a
    // newline before the argument cannot evade the check.
    expect(code).not.toMatch(/watch\(\s*leftCollapsed/)
    expect(code).not.toContain('saveProjectPanelCollapsed')
  })

  it('expands the column inside the wide-screen branch of switchTab', () => {
    // switchLeftTab deliberately no longer expands (it is also the programmatic
    // restore path). switchTab's wide branch is the user-intent entry point, so
    // it must expand explicitly — on the NON-chat path, i.e. after the
    // `if (tab === 'chat') return` early-out. Expanding before that would also
    // run for a chat switch (where the column should stay as the user left it).
    const body = functionBody(code, 'switchTab')
    const guardAt = body.indexOf('if (isWideScreen.value)')
    expect(guardAt, 'switchTab has no wide-screen branch').toBeGreaterThan(-1)
    const branch = body.slice(guardAt, body.indexOf('\n  }', guardAt))
    const chatReturnAt = branch.indexOf("if (tab === 'chat') return")
    const expandAt = branch.indexOf('setLeftCollapsed(false)')
    const switchAt = branch.indexOf('switchLeftTab(tab)')
    expect(chatReturnAt, 'the wide branch no longer early-returns for chat').toBeGreaterThan(-1)
    expect(expandAt, 'the wide branch does not expand the left column').toBeGreaterThan(-1)
    // Must sit after the chat early-out and before the tab switch.
    expect(expandAt).toBeGreaterThan(chatReturnAt)
    expect(switchAt).toBeGreaterThan(expandAt)
  })
})

describe('the wide-screen layout keeps no storage keys of its own', () => {
  const layoutSrc = readFileSync(
    join(__dirname, '..', '..', 'composables', 'useWideScreenLayout.ts'),
    'utf8',
  )

  it('does not write leftTab to a global localStorage key', () => {
    // A second writer would race the per-project one and reintroduce the bug.
    const stripped = stripComments(layoutSrc)
    expect(stripped).not.toContain('clawbench-widescreen-left-tab')
    expect(stripped).not.toContain('WIDE_SCREEN_LEFT_TAB_KEY')
  })

  it('declares no localStorage key literals — the registry owns them', () => {
    // Every panel-state key lives in utils/panelState.ts. A stray literal here
    // would be a second writer with its own scope decision.
    const stripped = stripComments(layoutSrc)
    expect(stripped).not.toContain('clawbench-widescreen-split-ratio')
    expect(stripped).not.toContain('clawbench-widescreen-chat-collapsed')
    expect(stripped).not.toMatch(/localStorage\.setItem/)
  })
})

describe('the panel-state registry stays a leaflet', () => {
  const registrySrc = readFileSync(
    join(__dirname, '..', '..', 'utils', 'panelState.ts'),
    'utf8',
  )
  const projectPanelSrc = readFileSync(
    join(__dirname, '..', '..', 'composables', 'useProjectPanel.ts'),
    'utf8',
  )

  it('panelState imports no composable (would create a cycle)', () => {
    // The registry is imported BY the composables that own each state, so an
    // import of any of them here closes a cycle.
    const imports = registrySrc.match(/^import .*$/gm) ?? []
    for (const line of imports) {
      expect(line).not.toMatch(/useWideScreenLayout|useProjectPanel|useTocDockPreference|useSessionSidebar/)
    }
  })

  it('useProjectPanel does not import useWideScreenLayout', () => {
    // That edge existed only to borrow DEFAULT_LEFT_COLLAPSED; the constant now
    // lives in the registry, so the edge must be gone.
    const stripped = stripComments(projectPanelSrc)
    expect(stripped).not.toContain('useWideScreenLayout')
  })
})

describe('the landing session is marked read', () => {
  // Loading history stopped marking read in 360241f44 so background reloads
  // could not clear a badge the user never saw. Every explicit-open path was
  // given its own read call; the LANDING paths (project switch, cold start)
  // were not — a project switch resolves identity in initSessionFromAPI and the
  // remounted panel's first loadHistory fetches the conversation, so no
  // switchSession runs and the session the user is now looking at keeps its
  // unread dot until they switch away and back.
  //
  // The read itself goes through sessionReadGate (which also owns the
  // visibility/foreground rule for the completion, cancel, resume and reconnect
  // paths); these assertions pin the WIRING, which is what App.vue owns.
  const body = functionBody(code, 'hotSwitchProject')

  it('marks the landed session read after the project switch settles', () => {
    const callAt = body.indexOf('markVisibleSessionRead(')
    expect(callAt, 'hotSwitchProject never marks the landed session read').toBeGreaterThan(-1)
    // Must run after the panel restore: the gate reads the layout the user
    // actually landed on, not the pre-switch one.
    expect(callAt).toBeGreaterThan(body.indexOf('applyProjectPanel('))
  })

  it('skips both pending navigations, which own their own read', () => {
    // A cross-project target marks read in Phase 7 WITH project_path (the
    // backend needs it to prove ownership); marking it here too would fire a
    // second, 403-ing POST without it. A task jump never shows the chat at all.
    const callAt = body.indexOf('markVisibleSessionRead(')
    const guardAt = body.lastIndexOf('if (!pendingTaskNav', callAt)
    expect(guardAt, 'the landing read is not guarded').toBeGreaterThan(-1)
    expect(body.slice(guardAt, callAt), 'the cross-project target is not excluded')
      .toContain('pendingSessionId')
  })

  it('marks the cold-start landing too', () => {
    // Cold start has the same shape and used to be covered by the GET handler's
    // old side effect; without this a reload leaves the remembered session
    // unread despite it being the first thing on screen.
    const initBody = functionBody(code, 'initializeApp')
    const callAt = initBody.indexOf('markVisibleSessionRead(')
    expect(callAt, 'cold start never marks the landing session read').toBeGreaterThan(-1)
    expect(callAt).toBeGreaterThan(initBody.indexOf('applyProjectPanel('))
  })
})

describe('the chat-panel visibility gate is registered and kept live', () => {
  // The gate is what stops an INFERRED read (completion, resume, landing,
  // reconnect) from clearing a badge while the user is on another panel. It
  // cannot compute visibility itself — that needs App.vue's activeTab — so the
  // predicate is registered here.
  it('registers the predicate unconditionally at setup', () => {
    // The gate fails OPEN when nothing is registered (so an unregistered host
    // keeps its old read calls). A conditional registration would therefore
    // look exactly like the bug this feature fixes: no gate, no error.
    const at = code.indexOf('registerChatPanelVisibility(')
    expect(at, 'the visibility predicate is never registered').toBeGreaterThan(-1)
    // The predicate is an inline arrow whose WHOLE body is the shared helper —
    // asserting only "contains isChatPanelVisible" let a `true || …` mutant
    // through, i.e. a registered predicate that always reports "visible" and
    // therefore gates nothing.
    const open = code.indexOf('(', at)
    const call = code.slice(open, code.indexOf('\n)', open))
    expect(call, 'the predicate does not delegate to the shared helper')
      .toMatch(/^\(\(\s*\)\s*=>\s*isChatPanelVisible\(\{/)
    // Refs must be unwrapped: `isWideScreen` used bare is a constant-true ref
    // object, which would make every panel look visible.
    expect(call).toMatch(/isWideScreen:\s*isWideScreen\.value/)
    expect(call).toMatch(/chatCollapsed:\s*chatCollapsed\.value/)
    expect(call).toMatch(/activeTab:\s*activeTab\.value/)
  })

  it('re-marks read when the panel becomes visible, so a gated badge cannot stick', () => {
    // The gate answers "was the panel on screen when the event happened?".
    // When the answer was no, the user can still reveal the panel themselves —
    // and none of those paths mark read on their own (switchTab only reloads
    // the list, ChatPanelContent only reloads history, and clicking the
    // already-current row early-returns). Without this watcher the badge would
    // stay lit while the user stares at the reply.
    const at = code.indexOf('([visible, sid])')
    expect(at, 'no watcher re-marks read when the panel becomes visible').toBeGreaterThan(-1)
    const region = code.slice(Math.max(0, at - 500), at + 500)
    expect(region).toContain('markVisibleSessionRead(')
    // Both inputs must feed the trigger: the panel can become visible because
    // the tab/column changed, OR it can start showing another session while
    // already visible (the list-click path).
    expect(region).toMatch(/isChatPanelVisible\(\{/)
    expect(region).toMatch(/sessionIdentity\.currentSessionId\.value/)
  })
})

describe('stripComments removes trailing comments too', () => {
  // The same-line `toContain` assertions above are only meaningful if a comment
  // on that line cannot satisfy them. A trailing `//` comment is the realistic
  // way that would happen, so guard the helper itself.
  it('strips a trailing comment so it cannot satisfy a same-line assertion', () => {
    const line = '    if (!file && prevFile) { // isPanelSwitchInFlight()'
    expect(line).toContain('isPanelSwitchInFlight()')
    expect(stripComments(line)).not.toContain('isPanelSwitchInFlight()')
  })

  it('strips whole-line comments', () => {
    expect(stripComments('// isPanelSwitchInFlight()')).not.toContain('isPanelSwitchInFlight()')
  })

  it('strips block comments', () => {
    expect(stripComments('/* isPanelSwitchInFlight() */')).not.toContain('isPanelSwitchInFlight()')
  })

  it('keeps real code intact', () => {
    const src = 'if (!file && prevFile && !isPanelSwitchInFlight()) {\n  x()\n}'
    expect(stripComments(src)).toContain('isPanelSwitchInFlight()')
  })

  it('does not let a trailing comment fake the re-entrancy guard', () => {
    // The exact shape the guard assertion would otherwise accept.
    const faked = 'if (true) { // store.state.projectRoot === resolvedProjectPath'
    expect(stripComments(faked)).not.toContain('store.state.projectRoot === resolvedProjectPath')
  })
})
