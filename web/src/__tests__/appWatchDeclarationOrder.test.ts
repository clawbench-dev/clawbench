import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * A `watch` getter is evaluated once at creation, i.e. synchronously inside
 * setup. Reading a `const` that is declared further down therefore throws
 * `Cannot access '<x>' before initialization`. Vue catches it, so the app keeps
 * rendering and the only visible trace is one red console line — but the
 * watcher also loses the baseline its first comparison needs.
 *
 * App.vue had exactly that: the "chat panel became visible ⇒ mark read" watcher
 * sat above `const sessionIdentity = useSessionIdentity()`. App.vue has no
 * component test (mounting it needs the whole app graph), so the ordering is
 * pinned in the source — the same technique as `appEventListeners.test.ts`.
 */
describe('App.vue watch source declaration order', () => {
  const source = readWebFile('src/App.vue')
  const script = source.slice(
    source.indexOf('<script setup'),
    source.indexOf('</script>'),
  )

  const declAt = script.indexOf('const sessionIdentity = useSessionIdentity()')

  /** The text of the `watch(...)` call whose opening paren is at `from`. */
  function watchCall(from: number): string {
    let depth = 0
    for (let i = from; i < script.length; i++) {
      const ch = script[i]
      if (ch === '(') depth++
      else if (ch === ')') {
        depth--
        if (depth === 0) return script.slice(from, i + 1)
      }
    }
    return script.slice(from)
  }

  const watchCalls: string[] = []
  for (let i = script.indexOf('watch('); i !== -1; i = script.indexOf('watch(', i + 1)) {
    watchCalls.push(watchCall(i))
  }
  const referencing = watchCalls.filter((call) => call.includes('sessionIdentity'))

  it('finds the watcher this guard protects (a rename must not turn it into a no-op)', () => {
    expect(declAt).toBeGreaterThan(-1)
    expect(referencing.length).toBeGreaterThan(0)
  })

  it('declares sessionIdentity before every watcher that reads it', () => {
    for (const call of referencing) {
      expect(script.indexOf(call)).toBeGreaterThan(declAt)
    }
  })
})
