import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Wiring contract for the long-action busy feedback (fork / ACP sync).
 *
 * Why a source guard instead of a mount test: `ChatPanelContent.test.ts` covers
 * pure helpers only (it never mounts the component — the panel pulls in the
 * whole chat tree). A wiring bug here is exactly the silent kind: the indicator
 * simply never appears, nothing throws, and no behavioural test notices.
 *
 * The two things that must stay true:
 *   1. `startBusy` is CLAIM-based (returns false when the indicator is taken).
 *      It used to call `stopBusy()` first, which let a second action steal the
 *      indicator — and then the first action's `finally` cleared the second's.
 *      The sticky toast is a singleton, so the two tickers also fought over it.
 *   2. Each caller only releases what it claimed (`stopBusy('fork')` /
 *      guarded by `claimed`), so a late `finally` cannot clear someone else.
 */
const PANEL = readWebFile('src/components/chat/ChatPanelContent.vue')

/** Source of a function, from its declaration to the next top-level `\n}`. */
function fnBody(name: string): string {
  const start = PANEL.indexOf(name)
  expect(start, `${name} should exist in ChatPanelContent.vue`).toBeGreaterThanOrEqual(0)
  const end = PANEL.indexOf('\n}\n', start)
  expect(end, `${name} should have a top-level closing brace`).toBeGreaterThan(start)
  return PANEL.slice(start, end)
}

describe('chat panel busy wiring', () => {
  it('startBusy claims instead of preempting', () => {
    const startFn = fnBody('function startBusy')
    expect(startFn, 'startBusy must refuse to preempt an in-flight action').toMatch(
      /if \(busy\.value !== null\) return false/,
    )
    expect(startFn, 'startBusy must report whether it won the claim').toMatch(/return true/)
    // The old (buggy) shape released first, so a concurrent action won the
    // indicator and the first one's finally then wiped the second's state.
    expect(startFn, 'startBusy must NOT release an action it does not own').not.toMatch(/stopBusy\(/)
  })

  it('each caller releases only the kind it claimed', () => {
    const forkFn = fnBody('async function runFork')
    expect(forkFn, 'the fork path must bail out if it lost the claim').toMatch(/if \(!startBusy\('fork'\)\) return/)
    expect(forkFn, 'the fork path must release its own kind').toMatch(/stopBusy\('fork'\)/)

    const syncFn = fnBody('async function handleSyncAcpSession')
    expect(syncFn, 'the sync path must honour the claim result').toMatch(/const claimed = startBusy\('sync'\)/)
    expect(syncFn, 'the sync path must release its own kind').toMatch(/stopBusy\('sync'\)/)
    expect(syncFn, 'the sync path must not release a claim it never won').toMatch(/if \(claimed\) stopBusy\('sync'\)/)

    // stopBusy(kind) itself must refuse to clear a different action's state.
    const stopFn = fnBody('function stopBusy')
    expect(stopFn, 'stopBusy must ignore a kind it does not own').toMatch(/if \(kind && busy\.value !== kind\) return/)
  })

  it('renders the BusyBar and passes the busy kind to the input bar', () => {
    // The bar is the only indicator visible regardless of scroll/viewport; the
    // busyKind prop is what blocks a concurrent sync.
    expect(PANEL).toMatch(/<BusyBar[^>]*:visible="busy !== null"/)
    expect(PANEL).toMatch(/:busyKind="busy"/)
  })

  it('clears the ticker on unmount so it cannot outlive the panel', () => {
    // A fork/sync request keeps running after the panel unmounts; without this
    // the interval would keep writing to a toast no panel owns.
    const unmountFn = PANEL.slice(PANEL.indexOf('onUnmounted(() =>'), PANEL.indexOf('</script>'))
    expect(unmountFn).toMatch(/stopBusy\(\)/)
  })

  it('feeds the forked message id down to the message list', () => {
    // Drives the in-place spinner on the clicked message's fork button.
    expect(PANEL).toMatch(/:forkingMessageId="forkingMessageId"/)
  })
})

/**
 * Wiring contract for the first-handshake lock.
 *
 * The panel is too heavy to mount (see the header), so this guards the two
 * connections that would otherwise fail silently — exactly the way a wiring bug
 * does here: the input simply stays usable, nothing throws, and no behavioural
 * test notices.
 *
 *   1. ChatInputBar must bind the COMBINED lock. Binding `inputDisabled` alone
 *      was the previous shape; it would leave the box usable while the agent has
 *      no reported models, letting a turn ride on a guessed model.
 *   2. The waiting notice must be driven by the same condition, so the box is
 *      never locked without saying why.
 */
describe('chat panel model-init lock wiring', () => {
  it('binds the combined lock to the input bar', () => {
    expect(PANEL).toMatch(/:inputDisabled="effectiveInputDisabled"/)
  })

  it('derives the lock from both the UI flag and the server condition', () => {
    // effectiveInputDisabled is a ONE-LINE declaration, so slicing to the next
    // blank line yields exactly that line — a toMatch on it would still pass if
    // the expression were replaced by `false`. Assert the whole line instead:
    // all three operands must be there (UI flag, server condition, workflow
    // node lock), wired together, and nothing else.
    const line = PANEL.split('\n').find(l => l.includes('const effectiveInputDisabled'))
    expect(line, 'effectiveInputDisabled must exist').toBeTruthy()
    expect(line!.trim()).toBe(
      'const effectiveInputDisabled = computed(() => inputDisabled.value || modelInitPending.value || workflowNodeLocked.value)',
    )
  })

  it('shows the waiting state as a mask, driven by the same condition', () => {
    // A mask OVER the pane, not a block that replaces part of it: the layout
    // underneath must keep its geometry so the pane does not reflow when the
    // wait lifts.
    expect(PANEL).toMatch(/v-if="modelInitPending"\s+class="model-init-mask"/)
    // Both strings must be INSIDE that block, not merely present in the file —
    // dropping one would otherwise leave the assertion green. Bound the slice by
    // the mask's own closing tag at the SAME indent level.
    const start = PANEL.indexOf('class="model-init-mask"')
    expect(start, 'the waiting mask must exist').toBeGreaterThanOrEqual(0)
    const end = PANEL.indexOf('\n    </div>', start)
    expect(end, 'the waiting mask must be closed').toBeGreaterThan(start)
    const block = PANEL.slice(start, end + 1)
    expect(block).toMatch(/t\('chat\.modelInit\.pendingTitle'\)/)
  })

  it('never hides the transcript behind the waiting mask', () => {
    // Hiding or replacing the message list was the previous shape and is the bug
    // this guards: the pane reflowed the moment the wait lifted, and the same
    // session looked different before and after its first handshake. The mask
    // must sit ON TOP of an unmodified layout.
    expect(PANEL).not.toMatch(/<ChatMessageList\s[^>]*v-if=/)
  })

  it('never infers the lock from an empty model list', () => {
    // An agent with genuinely no models (built-in, before a provider is bound)
    // must stay usable; only the server flag may lock the input.
    //
    // Assert on the SERVER-pending derivation, which is where the source of the
    // fact lives; modelInitPending is only that value AND the local budget.
    const body = PANEL.slice(
      PANEL.indexOf('const modelInitServerPending = computed('),
      PANEL.indexOf('const modelInitPending = computed('),
    )
    expect(body, 'the pending flag must come from the server marker').toMatch(/isAgentModelInitPending\(aid\)/)
    expect(body, 'the lock must not be derived from the model list length').not.toMatch(/models\.length/)
  })

  it('keeps the shared ring turning, like every other loading indicator', () => {
    // This ring used to be the app's only reduced-motion opt-out, which made it
    // the one loading indicator that stopped while every other .li-spinner kept
    // turning (they are plain CSS with no opt-out, or WAAPI-driven — the API
    // never consults the preference). The rotation is the only channel that
    // separates "still starting" from "hung", so it must not be frozen.
    expect(PANEL, 'the waiting ring must not opt out of reduced motion').not.toMatch(
      /@media \(prefers-reduced-motion: reduce\) \{\s*\.model-init-card :deep\(\.li-spinner\) \{\s*animation: none;/,
    )
    // Guard against the other way of losing the rotation: dropping the ring.
    expect(PANEL, 'the mask must still render the shared ring').toContain(
      '<LoadingIndicator size="md" inline />',
    )
  })

  it('stops waiting on its own after the local budget', () => {
    // The mask has no exit of its own: it lifts only when an agents_updated
    // arrives, and that broadcast can be dropped (closed socket, reload racing
    // it). Without a local cap the user sits behind a mask that never clears.
    const cap = PANEL.split('\n').find(l => l.includes('const MODEL_INIT_MAX_WAIT_MS'))
    expect(cap, 'the wait must be bounded').toBeTruthy()
    expect(cap!.trim()).toBe('const MODEL_INIT_MAX_WAIT_MS = 180_000')

    // And the budget must actually gate the mask, not just be declared.
    const decl = PANEL.split('\n').find(l => l.includes('const modelInitPending = computed'))
    expect(decl, 'modelInitPending must exist').toBeTruthy()
    expect(decl!.trim()).toBe(
      'const modelInitPending = computed(() => modelInitServerPending.value && !modelInitTimedOut.value)',
    )
  })
})

/**
 * A failed wait must SAY WHY, and when the reason is "not signed in" it must say
 * what to do about it.
 *
 * Guarded here (source wiring) rather than by mounting: the panel pulls in the
 * whole chat tree. The failure mode this catches is the silent kind — the banner
 * never renders, or renders the raw English without the sign-in title, and no
 * behavioural test notices.
 */
describe('model-init failure reporting', () => {
  it('renders the agent\'s own reason, not a generic one', () => {
    expect(PANEL).toMatch(/class="model-init-error-desc">\{\{ modelInitFailure \}\}/)
  })

  it('swaps in the sign-in title when the reason is an auth failure', () => {
    expect(PANEL).toMatch(/const modelInitFailureNeedsLogin = computed\(\(\) => looksLikeAgentAuthError\(modelInitFailure\.value\)\)/)
    expect(PANEL).toMatch(/modelInitFailureNeedsLogin\s*\n?\s*\?\s*t\('chat\.modelInit\.failedNeedsLogin'/)
    // ...and keeps the fallback title for every other failure.
    expect(PANEL).toMatch(/t\('chat\.modelInit\.failedTitle'\)/)
  })

  it('reports the reason from SETTLED state, not from an edge', () => {
    // Edge-driven reporting silently skipped the case this notice exists for: a
    // probe that fails in milliseconds can finish before the client's first
    // /api/agents response lands, so `syncing` is never observed as true and no
    // falling edge occurs. The reason must therefore be derived from "not
    // syncing AND an error is reported".
    expect(PANEL, 'must not gate reporting on observing a transition').not.toMatch(/if \(!wasSyncing\) return/)
    expect(PANEL, 'must read the settled reason').toMatch(
      /agentModelSyncError\(identity\.currentAgentId\.value\)/,
    )
    // The dismissal rules — including "a new attempt forgets the old verdict" —
    // live in utils/modelInitNotice.ts and are tested behaviourally there. Pin
    // that the panel delegates instead of re-implementing them.
    expect(PANEL, 'must delegate the decision').toMatch(/decideModelInitFailure\(\{/)
    expect(PANEL, 'must adopt the cleared dismissal').toMatch(
      /modelInitFailureDismissed\.value = decision\.dismissedKey/,
    )
    // The attempt counter is what makes an identical message from a NEW attempt
    // a new key — including when the client never observed `pending`.
    expect(PANEL, 'the dismissal key must include the attempt').toMatch(/agentModelSyncAttempt\(/)
    // Dismissal has to be remembered, or the derived watch would re-show the same
    // verdict on its next tick.
    expect(PANEL, 'dismissal must be keyed so it does not bounce back').toMatch(
      /modelInitFailureDismissed/,
    )
  })

  it('renders the backend-declared login hint on an auth failure', () => {
    // The hint is a backend capability (BackendSpec.LoginHint → Agent.loginHint),
    // not a client-side backend-id table.
    expect(PANEL).toMatch(/v-if="modelInitFailureNeedsLogin && agentLoginHint\(/)
    expect(PANEL).toMatch(/t\('chat\.modelInit\.loginHint'/)
  })

  it('offers the in-app scan action when the failure is an auth error', () => {
    // A backend with an in-app sign-in (doubao) must not send the user to a
    // terminal command on a device that has none: the banner reuses the same
    // button as the auth_required card.
    expect(PANEL).toMatch(/v-if="modelInitFailureNeedsLogin && \([\s\S]{0,120}supportsQRLogin\(/)
    expect(PANEL).toMatch(/<LoginQRButton[\s\S]{0,80}:backend="currentAgent\?\.backend \|\| ''"/)
    // A completed scan makes the "not signed in" verdict stale — the banner
    // must clear itself instead of telling the user to do what they just did.
    expect(PANEL).toMatch(/@success="onQRLoginSuccess"/)
  })

  it('offers "run in terminal" from the structured login command', () => {
    // The command is a backend capability (BackendSpec.LoginCmd → Agent.loginCmd),
    // not something scraped out of the prose hint or a backend-id table.
    expect(PANEL).toMatch(/v-if="modelInitFailureNeedsLogin && \(agentLoginCmd\(/)
    expect(PANEL).toMatch(/<LoginCommandButton[\s\S]{0,80}:command="agentLoginCmd\(/)
  })

  it('keeps a failure up until the user closes it', () => {
    // A sync failure needs an action (sign in, fix the binary). Auto-withdrawing
    // it after a few seconds hid the only explanation the user gets.
    expect(PANEL).not.toMatch(/MODEL_INIT_FAILURE_MS/)
    expect(PANEL).not.toMatch(/setTimeout\(dismissModelInitFailure/)
    expect(PANEL).toMatch(/@click="dismissModelInitFailure"/)
  })

  it('never blocks the composer for a failure', () => {
    // The lock is keyed on the WAIT (modelInitPending) only. A failure means the
    // attempt is over, so the box must be usable — locking it would repeat the
    // "stuck" feeling the wait itself has to avoid.
    //
    // Distinct from the test above (which pins the expression): this one guards
    // the failure path specifically, so the two are not the same assertion twice.
    const line = PANEL.split('\n').find(l => l.includes('const effectiveInputDisabled'))
    expect(line, 'the lock expression must exist').toBeTruthy()
    expect(line, 'a FAILURE must never feed the lock').not.toMatch(/modelInitFailure/)
    // The failure notice is rendered from its own state, independently of the lock.
    expect(PANEL).toMatch(/v-if="modelInitFailure"/)
  })
})
