import { describe, expect, it, beforeAll, afterAll } from 'vitest'
import { execFileSync } from 'node:child_process'
import { mkdtempSync, mkdirSync, writeFileSync, rmSync, readFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'

/**
 * The desktop packages published by a release, and the one property that keeps
 * failing: which of them is allowed to carry the server.
 *
 * The check exists because a dirty package already shipped twice — v0.152.0
 * put the server inside the thin Windows/Linux builds, and v0.153.0 carried it
 * forward. The release now verifies both variants on every build, so the
 * property is checked where it is produced.
 *
 * These tests build real archives and run the real scripts. A source guard
 * ("the script contains the word server/") would not have caught either
 * release: both scripts already mentioned the field.
 */

const repo = resolve(__dirname, '..', '..')
const verify = join(repo, 'scripts', 'lib', 'verify-desktop-package.sh')

let work: string

/** Zip `entries` (path → contents) into `<work>/<name>.zip`. Empty contents = a directory entry. */
function makeZip(name: string, entries: Record<string, string>): string {
  const dir = join(work, `src-${name}`)
  for (const [path, body] of Object.entries(entries)) {
    const full = join(dir, path)
    mkdirSync(join(full, '..'), { recursive: true })
    if (body === '') mkdirSync(full, { recursive: true })
    else writeFileSync(full, body)
  }
  const out = join(work, `${name}.zip`)
  execFileSync('bash', ['-c', `cd "${dir}" && zip -qr "${out}" .`])
  return out
}

function runVerify(
  mode: 'thin' | 'integrated' | 'executable',
  zips: string[],
  env?: NodeJS.ProcessEnv,
) {
  try {
    return {
      ok: true,
      out: execFileSync('bash', [verify, mode, ...zips], { encoding: 'utf8', stdio: 'pipe', env }),
    }
  } catch (err) {
    const e = err as { status: number; stderr: string }
    return { ok: false, status: e.status, err: e.stderr }
  }
}

/** The bare minimum of a thin package: the shell, no server. */
const shellEntries = {
  'clawbench-desktop.exe': 'app',
  'resources/app.asar': 'asar',
}

beforeAll(() => {
  work = mkdtempSync(join(tmpdir(), 'desktop-package-'))
})

afterAll(() => {
  rmSync(work, { recursive: true, force: true })
})

describe('verify-desktop-package', () => {
  it('accepts a thin package and rejects one carrying a server', () => {
    const good = makeZip('thin-good', shellEntries)
    expect(runVerify('thin', [good]).ok).toBe(true)

    // The exact shape of the v0.152.0 Windows thin package.
    const dirty = makeZip('thin-dirty', { ...shellEntries, 'server/clawbench.exe': 'srv' })
    const result = runVerify('thin', [dirty])
    expect(result.ok).toBe(false)
    expect(result.err).toContain('must not embed one')
  })

  it('rejects a server nested under resources/ in a thin package too', () => {
    // electron-builder's extraResources placement. A name-based check looking
    // only for `server/` at the root would wave this through.
    const dirty = makeZip('thin-nested', { ...shellEntries, 'resources/server/clawbench.exe': 'srv' })
    expect(runVerify('thin', [dirty]).ok).toBe(false)
  })

  it('accepts both server placements and rejects a misplaced one', () => {
    // Windows / Linux: next to the executable.
    expect(runVerify('integrated', [makeZip('int-root', { ...shellEntries, 'server/clawbench.exe': 'srv' })]).ok).toBe(true)
    // macOS: beside the signed bundle, one directory in.
    expect(
      runVerify('integrated', [makeZip('int-mac', { ...shellEntries, 'mac-arm64/server/clawbench': 'srv' })]).ok,
    ).toBe(true)

    const misplaced = runVerify('integrated', [makeZip('int-bad', { ...shellEntries, 'resources/server/clawbench.exe': 'srv' })])
    expect(misplaced.ok).toBe(false)
    expect(misplaced.err).toContain('resources/')

    // No binary at all: a `server/` directory entry is not a shipped server.
    const missing = runVerify('integrated', [makeZip('int-missing', { ...shellEntries, 'server/': '' })])
    expect(missing.ok).toBe(false)
  })

  it('accepts a macOS integrated package with many entries', () => {
    // v0.154.0: the server WAS in the zip, yet the check reported it missing.
    // `printf | grep -q` under `set -o pipefail` — grep exits on the match,
    // printf gets SIGPIPE, the pipeline counts as failed. A real macOS package
    // has thousands of entries, which is what made the race land.
    const entries: Record<string, string> = {
      'mac-arm64/server/clawbench': 'srv',
      'mac-arm64/clawbench-desktop.app/Contents/MacOS/clawbench-desktop': 'app',
    }
    // A real macOS package has thousands of entries — 2000 already reproduces
    // the SIGPIPE every time, 400 does not, which is why the shipped scripts
    // looked fine.
    for (let i = 0; i < 2000; i++) entries[`mac-arm64/clawbench-desktop.app/Contents/Frameworks/f${i}`] = 'x'
    const result = runVerify('integrated', [makeZip('int-mac-big', entries)])
    expect(result.err ?? '').not.toContain('Broken pipe')
    expect(result.ok).toBe(true)
  })

  it('finds the executable in a package with many entries', () => {
    // v0.154.1: the check used `^clawbench-desktop(\.exe)?$`, which in bash
    // anchors to the whole blob of newline-joined names, not to each line. It
    // only ever matched a single-entry archive, so the real Windows package
    // (hundreds of entries) was rejected as "has no desktop executable" and
    // the npm publish was skipped with it.
    const entries: Record<string, string> = { ...shellEntries }
    for (let i = 0; i < 50; i++) entries[`locales/f${i}.pak`] = 'x'
    const result = runVerify('executable', [makeZip('exe-many', entries)])
    expect(result.ok, result.err).toBe(true)
  })

  it('rejects a package whose executable is not at the archive root', () => {
    // The name is present, just in the wrong place: a substring match would
    // pass it, which is why the check is anchored to line boundaries.
    const nested = runVerify('executable', [
      makeZip('exe-nested', { 'win-unpacked/clawbench-desktop.exe': 'app', 'resources/app.asar': 'asar' }),
    ])
    expect(nested.ok).toBe(false)
    expect(nested.err).toContain('no desktop executable')

    const missing = runVerify('executable', [makeZip('exe-missing', { 'resources/app.asar': 'asar' })])
    expect(missing.ok).toBe(false)
  })

  it('rejects payload artifacts in the executable package', () => {
    const dirty = runVerify('executable', [makeZip('exe-payload', { ...shellEntries, 'payload/x': 'x' })])
    expect(dirty.ok).toBe(false)
    expect(dirty.err).toContain('payload')
  })

  it('tolerates CRLF from a native python on Windows', () => {
    // v0.154.2: the same check passed on macOS and failed on Windows. The
    // runner's python is a native build, so `print()` writes CRLF and every
    // entry ends with `\r`; the line-boundary patterns then never match. Shim
    // python3 to emit exactly that, and the package must still be accepted.
    const shim = join(work, 'bin-crlf')
    mkdirSync(shim, { recursive: true })
    writeFileSync(
      join(shim, 'python3'),
      "#!/bin/sh\nprintf 'clawbench-desktop.exe\\r\\nresources/app.asar\\r\\n'\n",
      { mode: 0o755 },
    )
    const zip = makeZip('exe-crlf', shellEntries)
    const result = runVerify('executable', [zip], { ...process.env, PATH: `${shim}:${process.env.PATH}` })
    expect(result.err ?? '').not.toContain('no desktop executable')
    expect(result.ok).toBe(true)
  })

  it('checks every package it is given, not just the first', () => {
    const good = makeZip('multi-good', shellEntries)
    const dirty = makeZip('multi-dirty', { ...shellEntries, 'server/clawbench.exe': 'srv' })
    expect(runVerify('thin', [good, dirty]).ok).toBe(false)
  })
})
