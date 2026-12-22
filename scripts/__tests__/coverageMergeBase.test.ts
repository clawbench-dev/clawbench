import { describe, expect, it } from 'vitest'
import { execFileSync } from 'node:child_process'
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'

function repoPath(rel: string): string {
  for (const base of [process.cwd(), resolve(process.cwd(), '..')]) {
    const p = resolve(base, rel)
    if (existsSync(p)) return p
  }
  throw new Error(`${rel} not found from cwd: ${process.cwd()}`)
}

/**
 * The coverage gates compute diff coverage against a merge-base. Preferring
 * `origin/main` blindly is wrong when the local `main` is ahead of a stale
 * remote ref (offline checkout): the diff then contains every local main
 * commit and fails on unrelated code. The selection must pick the merge-base
 * closest to HEAD.
 */
function mergeBaseBlock(scriptPath: string): string {
  const src = readFileSync(scriptPath, 'utf8')
  const start = src.indexOf('MERGE_BASE=""')
  const done = src.indexOf('done', start)
  if (start < 0 || done < 0) throw new Error(`merge-base block not found in ${scriptPath}`)
  return src.slice(start, src.indexOf('\n', done) + 1)
}

function git(cwd: string, ...args: string[]): string {
  return execFileSync(
    'git',
    [
      '-c',
      'user.name=test',
      '-c',
      'user.email=test@example.com',
      '-c',
      'commit.gpgsign=false',
      ...args,
    ],
    { cwd, encoding: 'utf8' },
  ).trim()
}

function runBlock(block: string, cwd: string): string {
  return execFileSync('bash', ['-c', `${block}\nprintf '%s' "$MERGE_BASE"`], {
    cwd,
    encoding: 'utf8',
  }).trim()
}

const scripts = [
  'scripts/check-go-coverage.sh',
  'scripts/check-frontend-coverage.sh',
  'scripts/check-android-coverage.sh',
]

describe.each(scripts)('coverage merge-base selection: %s', (script) => {
  const block = mergeBaseBlock(repoPath(script))

  it('uses local main when it is ahead of a stale origin/main', () => {
    const dir = mkdtempSync(join(tmpdir(), 'merge-base-'))
    try {
      git(dir, 'init', '-q', '-b', 'main')
      git(dir, 'commit', '-q', '--allow-empty', '-m', 'base')
      const base = git(dir, 'rev-parse', 'HEAD')
      git(dir, 'update-ref', 'refs/remotes/origin/main', base)
      git(dir, 'commit', '-q', '--allow-empty', '-m', 'local main')
      const localMain = git(dir, 'rev-parse', 'HEAD')
      git(dir, 'checkout', '-q', '-b', 'feature')
      git(dir, 'commit', '-q', '--allow-empty', '-m', 'feature')

      expect(runBlock(block, dir)).toBe(localMain)
    } finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('uses origin/main when local main is behind it', () => {
    const dir = mkdtempSync(join(tmpdir(), 'merge-base-'))
    try {
      git(dir, 'init', '-q', '-b', 'main')
      git(dir, 'commit', '-q', '--allow-empty', '-m', 'base')
      git(dir, 'commit', '-q', '--allow-empty', '-m', 'local main')
      git(dir, 'checkout', '-q', '-b', 'remote', 'HEAD~1')
      git(dir, 'commit', '-q', '--allow-empty', '-m', 'remote main')
      const originMain = git(dir, 'rev-parse', 'HEAD')
      git(dir, 'update-ref', 'refs/remotes/origin/main', originMain)
      git(dir, 'checkout', '-q', '-b', 'feature')
      git(dir, 'commit', '-q', '--allow-empty', '-m', 'feature')

      expect(runBlock(block, dir)).toBe(originMain)
    } finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })
})
