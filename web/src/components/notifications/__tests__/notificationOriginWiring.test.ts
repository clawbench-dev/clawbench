import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * Opening a notification must be able to come BACK.
 *
 * The notification center is a dock tab whose rows jump to the row's source
 * (session / task / forge). That jump has to record the log as its origin, or
 * Back (header button, edge swipe, Android hardware back) returns the user to
 * whatever tab preceded the log — a place they were never in.
 *
 * The dispatch and the recording live in two different files (the panel
 * dispatches a window event; App.vue's handlers do the navigation), so neither
 * side can be verified by mounting the other. This pins the contract between
 * them at the source level:
 *
 *   - the panel must flag its dispatches as coming from the log, and
 *   - App.vue must act on that flag for all three event kinds.
 *
 * It also pins the cross-project rule: the origin is deliberately NOT recorded
 * when the jump switches projects (that path tears the subtree down and drops
 * the previous project's navigation context, so a Back target pointing into the
 * old project would be a lie). The confirmation dialog is what covers that case
 * — asserted here so a future refactor cannot quietly drop both.
 *
 * cwd differs between a bare `vitest` run (web/) and scripts/vitest-run.sh
 * (repo root), so probe both roots.
 */

function readWebFile(relPath: string): string {
  for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
    try {
      return readFileSync(join(base, relPath), 'utf8')
    } catch {
      // try the next candidate root
    }
  }
  throw new Error(`${relPath} not found from cwd: ` + process.cwd())
}

const panelRaw = readWebFile('src/components/notifications/NotificationsPanelContent.vue')
/**
 * The per-kind table: destinations live there now (see notificationKinds.ts).
 * It receives `jump` from the panel, so every dispatch still goes through the
 * one flagged dispatcher — the guard follows the code rather than pinning a
 * file that no longer owns the destinations.
 */
const kindsRaw = readWebFile('src/utils/notificationKinds.ts')
/** Plugin sources: deep-link handlers live there now (see usePluginDeeplinks). */
const PLUGIN_SOURCES = Object.entries(
  import.meta.glob('../../../plugins/*/plugin.ts', { eager: true, query: '?raw', import: 'default' }) as Record<
    string,
    string
  >,
).map(([path, src]) => ({ path, src: stripComments(src) }))
const appRaw = readWebFile('src/App.vue')
const coordinatorRaw = readWebFile('src/composables/useNavigationCoordinator.ts')
const surfacesRaw = readWebFile('src/composables/navigationSurfaces.ts')

/**
 * Strip `//` line comments and `/* *​/` blocks before matching.
 *
 * Without this, a mutation that comments a line out still satisfies a `toMatch`
 * on the surrounding text — the guard would report success on exactly the
 * change it exists to catch.
 */
function stripComments(src: string): string {
  return src
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/(^|[^:])\/\/[^\n]*/g, '$1')
}

const panel = stripComments(panelRaw)
const kinds = stripComments(kindsRaw)
const app = stripComments(appRaw)
const coordinator = stripComments(coordinatorRaw)
const surfaces = stripComments(surfacesRaw)

describe('notification navigation origin wiring', () => {
  it('every jump goes through the single flagged dispatcher', () => {
    // The panel must not dispatch a navigation event itself: it goes through
    // `jumpTo`, the one function that stamps `fromNotificationCenter`. A raw
    // dispatch added for a new row kind would silently drop the origin, and
    // Back would land on whatever tab preceded the log (or exit the app).
    const raw = panel.match(/dispatchEvent\(new CustomEvent\('clawbench-open-/g) ?? []
    expect(raw, 'the panel must not dispatch navigation events directly').toHaveLength(0)
    // The kind table must not touch dispatchEvent AT ALL. Its `open` functions
    // receive the panel's `jumpTo`, so a table that grew its own dispatcher —
    // under any event name — is caught here rather than passing because the
    // event name happened not to match.
    expect(kinds, 'the kind table must navigate only through the injected jump').not.toMatch(/dispatchEvent/)
    expect(panel).toMatch(/function jumpTo\(/)
    expect(panel).toMatch(/fromNotificationCenter: true/)
    // The table can only navigate through the injected dispatcher.
    expect(panel).toMatch(/spec\.open\(n, jumpTo\)/)
    expect(kinds).toMatch(/open\?: \(n: NotificationItem, jump: NotificationJump\)/)
  })

  it('every navigating kind reaches jumpTo', () => {
    // One call per navigating kind. Kinds are enumerated here rather than
    // counted, so a missing destination names itself: session / task / forge /
    // usage / meeting / mail. (`NotificationKind` is also pinned by the table's
    // `satisfies Record<NotificationKind, …>` — this is the runtime half of
    // that guard, catching a kind declared without a destination.)
    for (const event of [
      'clawbench-open-session',
      'clawbench-open-task',
      'clawbench-open-forge',
      'clawbench-open-usage-meter',
      'clawbench-open-meeting',
      'clawbench-open-mail',
    ]) {
      expect(kinds, `${event} must be dispatched through the injected jump`).toContain(`jump('${event}'`)
    }
  })

  it('App.vue records the log as origin for every event kind', () => {
    // The helper is the single place that arms the origin.
    expect(app).toMatch(/function recordNotificationOrigin\(/)
    expect(app).toMatch(/beginExternalJump\('notifications', surfaceLabel\('notifications'\)/)
    // Called from each shell handler: session / task / usage-meter (forge, mail
    // and meeting moved into their plugins and record through `ctx`). The
    // usage-meter handler is the one that used to be missed — it dispatches to
    // the settings page on narrow screens, so without it Back could only pop
    // the settings nav stack and then exited the app.
    const calls = app.match(/recordNotificationOrigin\(detail\)/g) ?? []
    expect(calls.length, 'handleOpenSession / handleOpenTask must each record the origin').toBeGreaterThanOrEqual(2)
    expect(app).toMatch(/function handleOpenUsageMeter\(e\?: Event\)/)
    expect(app).toMatch(/handleOpenUsageMeter[\s\S]{0,400}recordNotificationOrigin\(/)
  })

  it('does NOT record an origin on the cross-project path', () => {
    // The origin is only armed when the jump stays in this project. Both the
    // session and task handlers gate on the same `crossProject` value.
    expect(app).toMatch(/const crossProject = [^\n]+\n\s*if \(!crossProject\) recordNotificationOrigin\(detail\)/)
    // The forge handler has no `crossProject` local — it gates on its own
    // (inverted) project check, with the recording on the same-project branch.
    // It lives in the plugin now, so the assertion follows it there.
    const forgePlugin = PLUGIN_SOURCES.find((p) => p.path.includes('/forge/'))?.src ?? ''
    expect(forgePlugin).toMatch(/if \(!projectPath \|\| projectPath === ctx\.currentProject\(\)\) \{[^}]*recordNotificationOrigin\(detail\)/)
  })

  it('records the usage-meter origin only on the narrow path', () => {
    // Wide screens open a popover over the still-visible log, so there is no
    // navigation to return FROM: arming an origin whose tab is already active
    // makes the press consume itself with no visible effect. Narrow replaces
    // the whole tab and needs the origin.
    const at = app.indexOf('function handleOpenUsageMeter')
    const body = app.slice(at, at + 900)
    const wideReturn = body.indexOf('requestOpenUsageMeter()')
    const record = body.indexOf('recordNotificationOrigin(')
    expect(wideReturn).toBeGreaterThan(-1)
    expect(record).toBeGreaterThan(-1)
    expect(record, 'the origin must be recorded AFTER the wide-screen early return').toBeGreaterThan(wideReturn)
  })

  it('every clawbench-open-* the panel dispatches has a handler that records the origin', () => {
    // Self-maintaining half of the guard: whatever events the panel (or the
    // kind table it drives) dispatches today, each one must have a listener in
    // App.vue, and that listener must call recordNotificationOrigin. Adding a
    // new row kind therefore cannot ship a jump whose Back target was never
    // armed — the failure names the event.
    //
    // This complements (does not replace) the per-kind assertions above: those
    // pin the CURRENT set, this one covers whatever the set becomes.
    const dispatched = [...new Set([
      ...[...panel.matchAll(/jumpTo\('([^']+)'/g)].map((m) => m[1]),
      ...[...kinds.matchAll(/\bjump\('([^']+)'/g)].map((m) => m[1]),
    ])]
    expect(dispatched.length, 'the panel must dispatch at least one jump').toBeGreaterThan(0)

    for (const event of dispatched) {
      // Two legitimate owners: a shell handler in App.vue (session / task /
      // usage meter), or a plugin's declared deep link (forge / meeting / mail).
      const shell = app.match(new RegExp(`addEventListener\\('${event}', (handle\\w+)\\)`))
      if (shell) {
        const handlerName = shell[1]
        const at = app.indexOf(`function ${handlerName}`)
        expect(at, `${handlerName} must be defined`).toBeGreaterThan(-1)
        const body = app.slice(at, at + 1200)
        expect(body, `${handlerName} must arm the log as its return target`).toContain(
          'recordNotificationOrigin(',
        )
        continue
      }
      const plugin = PLUGIN_SOURCES.find((p) => p.src.includes(`event: '${event}'`))
      expect(plugin, `${event} must be handled by App.vue or a plugin's deeplinks`).toBeDefined()
      expect(
        plugin!.src,
        `${plugin!.path} must arm the log as its return target`,
      ).toContain('recordNotificationOrigin(')
    }
  })

  it('the panel confirms before a cross-project jump, and cancelling aborts', () => {
    // The dialog is what replaces Back for the cross-project case; without it
    // the jump would be both irreversible AND unreturnable.
    expect(panel).toMatch(/crossProjectConfirm/)
    expect(panel).toMatch(/if \(!ok\) return/)
    // The confirmation must use the SAME canonical comparison as the row
    // marker — an exact `!==` here would pop a "switch project?" dialog for
    // the project the user is already in, whenever the two sides are spelled
    // differently (raw POST path vs canonical DB path).
    expect(panel).toMatch(/const crossProject = isExternalProject\(n\)/)
    expect(panel).not.toMatch(/n\.projectPath !== activeProject\.value/)
  })

  it('gives the jump origin a Back label of its own', () => {
    // A surface with no label falls through to the generic "Back", which tells
    // the user nothing about where Back goes. The keys now live in the surface
    // table (navigationSurfaces.ts) instead of an if-chain in the coordinator.
    expect(coordinator).toMatch(/surfaceLabelKey\(surface\)/)
    expect(surfaces).toMatch(/\['notifications', \{[^}]*labelKey: 'file\.nav\.backToNotifications'/)
  })
})
