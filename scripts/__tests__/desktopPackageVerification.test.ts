import { describe, expect, it, beforeAll, afterAll } from 'vitest'
import { execFileSync } from 'node:child_process'
import { mkdtempSync, mkdirSync, writeFileSync, rmSync, cpSync, readFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'

/**
 * The desktop packages published by a release, and the one property that keeps
 * failing: which of them is allowed to carry the server.
 *
 * Both checks here exist because a dirty package already shipped twice —
 * v0.152.0 put the server inside the thin Windows/Linux builds, and v0.153.0
 * reused that package verbatim because the reuse step only looked at the
 * FILE NAME, never at the contents.
 *
 * These tests build real archives and run the real scripts. A source guard
 * ("the script contains the word server/") would not have caught either
 * release: both scripts already mentioned the field.
 */

const repo = resolve(__dirname, '..', '..')
const verify = join(repo, 'scripts', 'lib', 'verify-desktop-package.sh')
const reuse = join(repo, 'scripts', 'lib', 'reuse-client-artifact.sh')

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

describe('reuse-client-artifact', () => {
  /**
   * Stand in for `gh release download`, which the script calls. It copies the
   * prepared assets into `--dir`; everything else about the script is real.
   */
  function fakeGh(assets: Record<string, string>): string {
    const bin = join(work, 'bin')
    const store = join(work, 'assets')
    mkdirSync(bin, { recursive: true })
    rmSync(store, { recursive: true, force: true })
    mkdirSync(store, { recursive: true })
    for (const [name, zip] of Object.entries(assets)) cpSync(zip, join(store, name))

    writeFileSync(
      join(bin, 'gh'),
      `#!/bin/sh
dir=""
while [ $# -gt 0 ]; do
  case "$1" in
    --dir) dir="$2"; shift 2 ;;
    *) shift ;;
  esac
done
cp "${store}"/*.zip "$dir"/ 2>/dev/null
exit 0
`,
      { mode: 0o755 },
    )
    return `${bin}:${process.env.PATH}`
  }

  function runReuse(path: string, dest: string) {
    try {
      const out = execFileSync('bash', [reuse, 'desktop', 'base', 'v1.0.0', dest], {
        encoding: 'utf8',
        stdio: 'pipe',
        env: { ...process.env, PATH: path },
      })
      return { ok: true, out }
    } catch (err) {
      const e = err as { status: number; stderr: string }
      return { ok: false, status: e.status, err: e.stderr }
    }
  }

  it('picks the thin package even though the integrated one matches the glob', () => {
    const path = fakeGh({
      'base-v1.0.0.zip': makeZip('r-thin', shellEntries),
      'base-local-v1.0.0.zip': makeZip('r-int', { ...shellEntries, 'server/clawbench.exe': 'srv' }),
    })
    const dest = join(work, 'picked-thin.zip')
    const result = runReuse(path, dest)
    expect(result.ok).toBe(true)
    // The right file, not merely "a file".
    const names = execFileSync('python3', ['-c', 'import sys,zipfile;print("\\n".join(zipfile.ZipFile(sys.argv[1]).namelist()))', dest], {
      encoding: 'utf8',
    })
    expect(names).not.toContain('server/')
  })

  it('refuses to reuse a thin package that already carries a server', () => {
    // v0.152.0's actual state: the published thin package was dirty. Reusing it
    // again is how v0.153.0 shipped a 232MB "thin" package.
    const path = fakeGh({
      'base-v1.0.0.zip': makeZip('r-dirty', { ...shellEntries, 'server/clawbench.exe': 'srv' }),
      'base-local-v1.0.0.zip': makeZip('r-int2', { ...shellEntries, 'server/clawbench.exe': 'srv' }),
    })
    const result = runReuse(path, join(work, 'never.zip'))
    // Non-zero is what makes the workflow fall back to a real build; a silent
    // success here is exactly the bug.
    expect(result.ok).toBe(false)
    expect(result.err).toContain('no thin package')
  })

  it('refuses when the only candidate is corrupt', () => {
    const bin = join(work, 'bin-corrupt')
    const store = join(work, 'assets-corrupt')
    mkdirSync(bin, { recursive: true })
    mkdirSync(store, { recursive: true })
    writeFileSync(join(store, 'base-v1.0.0.zip'), '<html>proxy error</html>')
    writeFileSync(
      join(bin, 'gh'),
      `#!/bin/sh
dir=""
while [ $# -gt 0 ]; do case "$1" in --dir) dir="$2"; shift 2 ;; *) shift ;; esac; done
cp "${store}"/*.zip "$dir"/
exit 0
`,
      { mode: 0o755 },
    )
    const result = runReuse(`${bin}:${process.env.PATH}`, join(work, 'never2.zip'))
    expect(result.ok).toBe(false)
    expect(result.err).toContain('not a zip archive')
  })
})

describe('release workflow', () => {
  const yml = readFileSync(join(repo, '.github', 'workflows', 'release.yml'), 'utf8')

  it('verifies the thin package on every platform', () => {
    // macOS had no thin check at all, and Windows/Linux only asserted that the
    // integrated package was fine — so nothing stood between a dirty build and
    // a published thin package.
    const thinCalls = yml.match(/verify-desktop-package\.sh thin/g) ?? []
    expect(thinCalls.length).toBeGreaterThanOrEqual(3)
    expect(yml).toMatch(/verify-desktop-package\.sh integrated/)
  })

  it('runs the Windows verification on a shell that has the tools', () => {
    // `pwsh` has no python3 and the Git Bash image has no `unzip`; the shared
    // checker needs the former. Asserting the shell is cheaper than debugging a
    // red release.
    const block = yml.split('- name: Verify packages (Windows)')[1]?.split('- name:')[0] ?? ''
    expect(block).toContain('shell: bash')
    expect(block).toContain('verify-desktop-package.sh thin')
  })
})
