import { describe, expect, it } from 'vitest'
import { existsSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * Regression guard: `Publish to npm` must not be gated on desktop packaging.
 *
 * The npm package is assembled from build artifacts it downloads itself
 * (per-platform Go binaries + frontend). It has nothing to do with the
 * desktop zips or the SHA256SUMS manifest. But release.yml used to declare
 * `publish-npm.needs: [release-notes, desktop-checksums]`, and
 * `desktop-checksums` needs all four desktop build jobs. So any single
 * desktop job failing skipped npm too — on v0.154.0 the macOS package
 * verification died on a false SIGPIPE (fixed separately in PR #814) and the
 * Windows fix for #802 never reached npm.
 *
 * `continue-on-error` on publish-npm does not help here: it controls whether
 * the job's own failure propagates, not whether an unmet `needs` skips the
 * job outright. When `needs` are not satisfied the job never starts.
 *
 * Scanned as text with comments stripped — the workflow documents this trap
 * in comments, and a guard that trips over its own documentation invites the
 * wrong fix (loosening the assertion).
 */

function repoPath(rel: string): string {
  for (const base of [process.cwd(), resolve(process.cwd(), '..')]) {
    const p = resolve(base, rel)
    if (existsSync(p)) return p
  }
  throw new Error(`${rel} not found from cwd: ${process.cwd()}`)
}

function stripComments(src: string): string {
  return src
    .split('\n')
    .filter((l) => !/^\s*#/.test(l))
    .join('\n')
}

interface Job {
  key: string
  text: string
}

/** Split a workflow into its job blocks (keys at two spaces under `jobs:`). */
function parseJobs(src: string): Job[] {
  const lines = stripComments(src).split('\n')
  const jobsAt = lines.findIndex((l) => /^jobs:\s*$/.test(l))
  if (jobsAt < 0) return []

  const jobs: Job[] = []
  let job: Job | null = null
  for (let i = jobsAt + 1; i < lines.length; i++) {
    const line = lines[i]
    const m = line.match(/^ {2}([A-Za-z0-9_-]+):\s*$/)
    if (m) {
      if (job) jobs.push(job)
      job = { key: m[1], text: line }
      continue
    }
    if (job) job.text += '\n' + line
  }
  if (job) jobs.push(job)
  return jobs
}

const JOBS = parseJobs(readFileSync(repoPath('.github/workflows/release.yml'), 'utf8'))

function needsOf(jobKey: string): string[] {
  const job = JOBS.find((j) => j.key === jobKey)
  if (!job) throw new Error(`job ${jobKey} not found in release.yml`)
  // Both `needs: [a, b]` and `needs: [a,\n b]` forms occur in the repo.
  const m = job.text.match(/^\s*needs:\s*\[([^\]]*)\]/m)
  if (!m) return []
  return m[1]
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean)
}

const DESKTOP_JOB_KEYS = [
  'desktop-checksums',
  'build-desktop-linux',
  'build-desktop-linux-arm64',
  'build-desktop-windows',
  'build-desktop-macos',
]

describe('release.yml — npm publishing is not gated on desktop packaging', () => {
  it('parses the workflow into jobs', () => {
    // Guard against a parser that matches nothing: every assertion below
    // would otherwise pass vacuously.
    expect(JOBS.length).toBeGreaterThanOrEqual(5)
    expect(JOBS.find((j) => j.key === 'publish-npm')).toBeDefined()
  })

  it('publish-npm does not need desktop-checksums or any desktop build job', () => {
    // The failing dependency must be gone *and* not smuggled back in through
    // another desktop job (e.g. needs build-desktop-windows directly).
    const needs = needsOf('publish-npm')
    for (const dep of DESKTOP_JOB_KEYS) {
      expect(
        needs,
        `publish-npm must not depend on ${dep}: a desktop packaging failure ` +
          `would skip npm entirely (this is what v0.154.0 hit)`
      ).not.toContain(dep)
    }
  })

  it('publish-npm still waits for the release artifacts it needs', () => {
    // The legit dependency must stay: it produces the per-platform binaries.
    expect(needsOf('publish-npm')).toContain('release-notes')
  })

  it('no desktop job was made to depend on publish-npm', () => {
    for (const key of DESKTOP_JOB_KEYS) {
      expect(
        needsOf(key),
        `${key} must not depend on publish-npm`
      ).not.toContain('publish-npm')
    }
  })
})
