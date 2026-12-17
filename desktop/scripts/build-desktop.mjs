#!/usr/bin/env node
/**
 * Build the desktop shell with an explicit choice about the embedded server.
 *
 * `npm run build` keeps its existing meaning: `prebuild` stages the server and
 * electron-builder puts it at the app root — the integrated package (整合包).
 *
 * This script is the opt-in THIN entry: it compiles the shell and packages it
 * with NO server at all, so the app asks for a server address on first run.
 * It deliberately does not run `build-server.mjs`, which means a thin build
 * does not need a prebuilt server for the target platform.
 *
 * Usage:
 *   node scripts/build-desktop.mjs --thin [--win|--linux|--mac] [--x64|--arm64] [--zip]
 *
 * This entry always builds the thin package; the integrated build remains
 * `npm run build`. The platform flags choose the target; the arch flags choose
 * the architecture (Windows defaults to x64, Linux/macOS to the host).
 */
import { execFileSync } from 'node:child_process'
import { existsSync, mkdirSync, readdirSync, renameSync, rmSync } from 'node:fs'
import { createRequire } from 'node:module'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const desktop = join(here, '..')
const args = new Set(process.argv.slice(2))
const thin = args.has('--thin')
const zip = args.has('--zip')
if (!thin) {
  console.error('build-desktop.mjs builds the THIN package. Use `npm run build` for the integrated one.')
  process.exit(1)
}
const target = args.has('--win') ? 'win' : args.has('--linux') ? 'linux' : args.has('--mac') ? 'mac' : ''
// Windows cross-builds default to x64 (what almost every tester wants); pass
// `--arm64` for a native Windows-on-ARM package. Linux/macOS keep
// electron-builder's default (the host architecture).
const arch = args.has('--arm64') ? 'arm64' : args.has('--x64') ? 'x64' : target === 'win' ? 'x64' : ''
const buildArch = arch || process.arch

const isWindows = process.platform === 'win32'
const npx = isWindows ? 'npx.cmd' : 'npx'

// Electron's binary download goes to GitHub release assets, which is slow or
// unreachable from many local networks (the project already points npm at
// npmmirror). Only fill these in when the caller has not chosen a mirror, and
// only for this local build entry — the release CI keeps its own environment.
const require = createRequire(import.meta.url)
const electronVersion = require('electron/package.json').version
process.env.ELECTRON_MIRROR ||= 'https://npmmirror.com/mirrors/electron/'
process.env.ELECTRON_CUSTOM_DIR ||= electronVersion
process.env.ELECTRON_BUILDER_BINARIES_MIRROR ||= 'https://npmmirror.com/mirrors/electron-builder-binaries/'

function run(command, argv, cwd = desktop, useShell = false) {
  console.log(`\n$ ${command} ${argv.join(' ')}`)
  execFileSync(command, argv, {
    cwd,
    stdio: 'inherit',
    // .cmd shims (npx) need a shell on Windows. Every argument here is static,
    // so this is not an injection surface.
    shell: useShell,
  })
}

/** electron-builder's `--dir` output directory for the requested target. */
function unpackedDir() {
  const suffix = buildArch === 'arm64' ? '-arm64' : ''
  if (target === 'win') return join(desktop, 'release', `win${suffix}-unpacked`)
  if (target === 'linux') return join(desktop, 'release', `linux${suffix}-unpacked`)
  if (target === 'mac') return join(desktop, 'release', `mac${suffix}`)
  if (process.platform === 'win32') return join(desktop, 'release', `win${suffix}-unpacked`)
  if (process.platform === 'darwin') return join(desktop, 'release', `mac${suffix}`)
  return join(desktop, 'release', `linux${suffix}-unpacked`)
}

const serverDir = join(desktop, 'assets', 'server')
const backupDir = join(desktop, 'assets', 'server.__thin_backup__')

if (thin) {
  // A previous run killed between the rename and the restore leaves the real
  // server in the backup with only an empty placeholder in `assets/server`.
  // Recover it — the backup is the only copy — instead of deleting it.
  if (existsSync(backupDir)) {
    const placeholderEmpty = !existsSync(serverDir) || readdirSync(serverDir).length === 0
    if (placeholderEmpty) {
      rmSync(serverDir, { recursive: true, force: true })
      renameSync(backupDir, serverDir)
    } else {
      // Both present: `assets/server` was staged again after the interrupted
      // run, so the backup is the stale copy.
      rmSync(backupDir, { recursive: true, force: true })
    }
  }
  // Do not stage the server: build-server.mjs would copy a ~180MB binary into
  // the package. Move any staged copy aside so electron-builder's `extraFiles`
  // source stays valid, then restore it after packaging — an integrated build
  // the user runs later keeps its server instead of rebuilding it.
  if (existsSync(serverDir)) renameSync(serverDir, backupDir)
  mkdirSync(serverDir, { recursive: true })
}

try {
  // The thin entry still needs the small input helper (remote control) and the
  // compiled shell; it deliberately skips build-server.mjs.
  run(process.execPath, [join('scripts', 'build-input-helper.mjs')])
  run(npx, ['tsc', '-p', 'tsconfig.json'], desktop, isWindows)

  const eb = ['electron-builder', '--dir']
  if (target === 'win') {
    eb.push('--win')
    if (!isWindows) {
      // A Linux/macOS cross-build cannot edit the exe's icon/version resource;
      // a Windows host can, so only skip it when crossing.
      eb.push('-c.win.signAndEditExecutable=false')
    }
  } else if (target === 'linux') {
    eb.push('--linux')
  } else if (target === 'mac') {
    eb.push('--mac')
  }
  if (arch) eb.push(`--${arch}`)
  run(npx, eb, desktop, isWindows)

  if (thin) {
    // `extraFiles` may copy an empty `server/`; a thin package must not have
    // one at all — the app uses its presence to decide integrated vs thin.
    const out = unpackedDir()
    const serverOut = join(out, 'server')
    if (existsSync(serverOut)) rmSync(serverOut, { recursive: true, force: true })

    if (zip) {
      const label = target === 'win' ? 'windows' : target === 'mac' ? 'macos' : target || process.platform
      const outZip = join(desktop, 'release', `clawbench-desktop-${label}-${buildArch}-thin.zip`)
      if (isWindows) {
        run('powershell', [
          '-NoProfile',
          '-Command',
          `Compress-Archive -Path '${join(out, '*')}' -DestinationPath '${outZip}' -Force`,
        ])
      } else {
        rmSync(outZip, { force: true })
        run('zip', ['-r', '-q', outZip, '.'], out)
      }
      console.log(`\nThin package: ${outZip}`)
    } else {
      console.log(`\nThin package: ${out}`)
    }
  }
} finally {
  if (thin) {
    // Drop the empty placeholder and put the staged server back.
    rmSync(serverDir, { recursive: true, force: true })
    if (existsSync(backupDir)) renameSync(backupDir, serverDir)
  }
}
