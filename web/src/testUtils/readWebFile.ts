import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'

/**
 * Read a file from the repository, tolerating either working directory the test
 * runner may use.
 *
 * The frontend lives in `web/`, but the two ways to run the suite disagree on
 * cwd: a bare `vitest` from `web/` has cwd = web/, while the official
 * `npm test` → scripts/vitest-run.sh cds to the repo root. A spec that resolves
 * a path against a single assumed cwd passes locally and fails in CI (or the
 * reverse) with ENOENT — a failure that looks like a missing file rather than a
 * cwd mismatch.
 *
 * Pass a path relative to `web/` (e.g. 'src/components/chat/ContentBlocks.vue'
 * or 'css/variables.css'); both candidate roots are probed.
 */
export function readWebFile(relPath: string): string {
  const candidates = [process.cwd(), resolve(process.cwd(), 'web'), resolve(process.cwd(), '../web')]
  for (const base of candidates) {
    try {
      return readFileSync(resolve(base, relPath), 'utf8')
    } catch {
      // try the next candidate
    }
  }
  throw new Error(`${relPath} not found from cwd: ${process.cwd()}`)
}

/**
 * Write a file from the repository, resolving `relPath` the same way
 * `readWebFile` does.
 *
 * Only used by generators that live inside a spec (the dock registry list has to
 * come from the plugin manifests, and those are only loadable through the vite
 * module graph — a plain node script cannot import them). The directory must
 * already exist: a generator is not allowed to invent new directories, only to
 * rewrite a file that is checked in.
 */
export function writeWebFile(relPath: string, contents: string): string {
  const candidates = [process.cwd(), resolve(process.cwd(), 'web'), resolve(process.cwd(), '../web')]
  for (const base of candidates) {
    const target = resolve(base, relPath)
    if (existsSync(dirname(target))) {
      writeFileSync(target, contents)
      return target
    }
  }
  throw new Error(`no directory for ${relPath} from cwd: ${process.cwd()}`)
}
