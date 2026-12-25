import { describe, it, expect, afterEach } from 'vitest'
import {
  DEFAULT_INSTANCE,
  INSTANCE_FLAG,
  INSTANCE_ROOT_FLAG,
  _resetInstanceForTests,
  appRootFor,
  currentInstanceArgs,
  instanceIdFor,
  isInsideDir,
  normalizeRoot,
  parseInstanceFlag,
  parseInstanceRootFlag,
  profileDirFor,
  profileUserData,
  resolveInstanceProfile,
  setActiveInstanceId,
  setActiveRoot,
  type InstanceInput,
} from './instanceProfile'

/**
 * The instance rules, without Electron.
 *
 * Getting these wrong is silent: a copy either shares the original's settings
 * (and the single-instance lock makes it inert), or it loses the user's
 * settings after an upgrade because the id was derived from a path that moved.
 */

afterEach(() => _resetInstanceForTests())

describe('parseInstanceFlag', () => {
  it('accepts both spellings', () => {
    expect(parseInstanceFlag(['exe', '--instance', 'work'])).toBe('work')
    expect(parseInstanceFlag(['exe', '--instance=work'])).toBe('work')
  })

  it('is empty when absent, blank, or unsafe', () => {
    expect(parseInstanceFlag(['exe'])).toBe('')
    expect(parseInstanceFlag(['exe', '--instance'])).toBe('')
    expect(parseInstanceFlag(['exe', '--instance', ''])).toBe('')
    // The id becomes a directory name: these must never reach the filesystem.
    expect(parseInstanceFlag(['exe', '--instance', '../evil'])).toBe('')
    expect(parseInstanceFlag(['exe', '--instance', 'a/b'])).toBe('')
    expect(parseInstanceFlag(['exe', '--instance', 'x'.repeat(33)])).toBe('')
  })
})

describe('parseInstanceRootFlag', () => {
  it('accepts both spellings and trims', () => {
    expect(parseInstanceRootFlag(['exe', '--instance-root', '/opt/ClawBench 副本'])).toBe('/opt/ClawBench 副本')
    expect(parseInstanceRootFlag(['exe', '--instance-root=/opt/ClawBench 副本'])).toBe('/opt/ClawBench 副本')
  })

  it('is empty when absent or blank', () => {
    expect(parseInstanceRootFlag(['exe'])).toBe('')
    expect(parseInstanceRootFlag(['exe', '--instance-root'])).toBe('')
    expect(parseInstanceRootFlag(['exe', '--instance-root', '  '])).toBe('')
  })
})

describe('appRootFor', () => {
  it('is the directory holding the executable', () => {
    expect(appRootFor('/opt/ClawBench/clawbench-desktop', 'linux')).toBe('/opt/ClawBench')
    expect(appRootFor('C:\\Apps\\ClawBench\\clawbench-desktop.exe', 'win32')).toBe('C:\\Apps\\ClawBench')
  })

  it('identifies a macOS install by its .app bundle', () => {
    // Two copies normally sit side by side in /Applications, so the containing
    // directory is shared and cannot be the identity.
    expect(appRootFor('/Applications/ClawBench.app/Contents/MacOS/clawbench-desktop', 'darwin')).toBe(
      '/Applications/ClawBench.app',
    )
    expect(appRootFor('/Users/x/Applications/ClawBench.app/Contents/MacOS/clawbench-desktop', 'darwin')).toBe(
      '/Users/x/Applications/ClawBench.app',
    )
  })

  it('falls back to the executable directory for a non-bundle macOS binary', () => {
    expect(appRootFor('/Users/x/bin/clawbench-desktop', 'darwin')).toBe('/Users/x/bin')
  })
})

describe('normalizeRoot', () => {
  it('folds case on the case-insensitive platforms only', () => {
    expect(normalizeRoot('C:\\Apps\\ClawBench', 'win32')).toBe('c:\\apps\\clawbench')
    expect(normalizeRoot('/Users/x/Applications', 'darwin')).toBe('/users/x/applications')
    expect(normalizeRoot('/opt/ClawBench', 'linux')).toBe('/opt/ClawBench')
  })

  it('drops a trailing separator so two spellings match', () => {
    expect(normalizeRoot('/opt/ClawBench/', 'linux')).toBe('/opt/ClawBench')
  })
})

describe('isInsideDir', () => {
  it('matches the directory itself and anything below it', () => {
    expect(isInsideDir('/home/u/.clawbench-desktop', '/home/u/.clawbench-desktop', 'linux')).toBe(true)
    expect(isInsideDir('/home/u/.clawbench-desktop/app-1.0.0', '/home/u/.clawbench-desktop', 'linux')).toBe(true)
    expect(isInsideDir('/home/u/.clawbench-desktop-copy', '/home/u/.clawbench-desktop', 'linux')).toBe(false)
  })
})

describe('instanceIdFor', () => {
  it('is stable for a directory and different for a copy', () => {
    const a = instanceIdFor('/opt/ClawBench', 'linux')
    expect(a).toBe(instanceIdFor('/opt/ClawBench', 'linux'))
    expect(a).toMatch(/^[0-9a-f]{8}$/)
    expect(instanceIdFor('/opt/ClawBench - 副本', 'linux')).not.toBe(a)
  })

  it('ignores case on Windows so the same folder cannot become two copies', () => {
    expect(instanceIdFor('C:\\Apps\\ClawBench', 'win32')).toBe(instanceIdFor('c:\\apps\\clawbench', 'win32'))
  })
})

describe('profileUserData', () => {
  it('leaves the default profile where it was', () => {
    expect(profileUserData('/home/u/.config/ClawBench', DEFAULT_INSTANCE)).toBe('/home/u/.config/ClawBench')
  })

  it('puts a copy beside it, not inside it', () => {
    expect(profileUserData('/home/u/.config/ClawBench', 'abcd1234')).toBe('/home/u/.config/ClawBench-abcd1234')
  })
})

const base: InstanceInput = {
  rootFlag: '',
  legacyIdFlag: '',
  isPackaged: true,
  execPath: '/opt/ClawBench/clawbench-desktop',
  platform: 'linux',
  defaultUserData: '/home/u/.config/ClawBench',
  installRoot: '/home/u/.clawbench-desktop',
  primaryRoot: '',
  primaryRootExists: false,
}

describe('profileDirFor', () => {
  it('puts the data folder inside the install directory on Windows and Linux', () => {
    expect(profileDirFor('/opt/ClawBench', 'linux')).toBe('/opt/ClawBench/profile')
    expect(profileDirFor('C:\\Apps\\ClawBench', 'win32')).toBe('C:\\Apps\\ClawBench\\profile')
  })

  it('puts it beside the bundle on macOS, where the .app cannot be written', () => {
    expect(profileDirFor('/Applications/ClawBench.app', 'darwin')).toBe('/Applications/ClawBench.profile')
    expect(profileDirFor('/Applications/ClawBench 副本.app', 'darwin')).toBe('/Applications/ClawBench 副本.profile')
  })
})

describe('resolveInstanceProfile', () => {
  it('uses a profile folder inside the install on the first run', () => {
    const p = resolveInstanceProfile(base)
    expect(p.portable).toBe(true)
    expect(p.userData).toBe('/opt/ClawBench/profile')
    expect(p.root).toBe('/opt/ClawBench')
    expect(p.claimPrimaryRoot).toBe('/opt/ClawBench')
    expect(p.label).toBe('')
  })

  it('gives every install its own folder — no shared profile, nothing to guess', () => {
    const a = resolveInstanceProfile({ ...base, primaryRoot: '/opt/ClawBench', primaryRootExists: true })
    const b = resolveInstanceProfile({
      ...base,
      execPath: '/opt/ClawBench - 副本/clawbench-desktop',
      primaryRoot: '/opt/ClawBench',
      primaryRootExists: true,
    })
    expect(a.userData).toBe('/opt/ClawBench/profile')
    expect(b.userData).toBe('/opt/ClawBench - 副本/profile')
    expect(b.userData).not.toBe(a.userData)
    // A second install is named after its folder so two windows/trays differ.
    expect(b.label).toBe('ClawBench - 副本')
  })

  it('keeps the folder with the install when it is renamed or moved', () => {
    const p = resolveInstanceProfile({
      ...base,
      execPath: '/opt/Moved/clawbench-desktop',
      primaryRoot: '/opt/ClawBench',
      primaryRootExists: false,
    })
    expect(p.portable).toBe(true)
    expect(p.userData).toBe('/opt/Moved/profile')
    expect(p.claimPrimaryRoot).toBe('/opt/Moved')
  })

  it('never creates a profile for a development run', () => {
    const p = resolveInstanceProfile({ ...base, isPackaged: false })
    expect(p.portable).toBe(false)
    expect(p.userData).toBe(base.defaultUserData)
  })

  it('leaves a binary started directly from the shared version store on the default profile when nothing is recorded', () => {
    const p = resolveInstanceProfile({
      ...base,
      execPath: '/home/u/.clawbench-desktop/app-0.150.0/clawbench-desktop',
    })
    expect(p.portable).toBe(false)
    expect(p.userData).toBe(base.defaultUserData)
  })

  it('uses the recorded install profile when a version starts from the shared store', () => {
    // Since the portable layout the install writes to <install>/profile, so
    // falling back to appData here would give the same install a second, empty
    // data set — the layout looked like it reset on every launch.
    const p = resolveInstanceProfile({
      ...base,
      execPath: '/home/u/.clawbench-desktop/app-0.150.0/clawbench-desktop',
      primaryRoot: '/opt/ClawBench',
      primaryRootExists: true,
    })
    expect(p.portable).toBe(true)
    expect(p.userData).toBe('/opt/ClawBench/profile')
    expect(p.root).toBe('/opt/ClawBench')
  })

  it('follows an explicit install directory — a handoff runs from the shared store', () => {
    const p = resolveInstanceProfile({
      ...base,
      rootFlag: '/opt/ClawBench - 副本',
      execPath: '/home/u/.clawbench-desktop/app-0.150.0/clawbench-desktop',
      primaryRoot: '/opt/ClawBench',
      primaryRootExists: true,
    })
    expect(p.portable).toBe(true)
    expect(p.userData).toBe('/opt/ClawBench - 副本/profile')
    expect(p.label).toBe('ClawBench - 副本')
  })

  it('keeps a legacy --instance id on its old appData folder', () => {
    const p = resolveInstanceProfile({ ...base, legacyIdFlag: 'abcd1234' })
    expect(p.portable).toBe(false)
    expect(p.userData).toBe(`${base.defaultUserData}-abcd1234`)
  })

  it('resolves a macOS install from its .app bundle', () => {
    const p = resolveInstanceProfile({
      ...base,
      platform: 'darwin',
      execPath: '/Applications/ClawBench 副本.app/Contents/MacOS/clawbench-desktop',
      primaryRoot: '/Applications/ClawBench.app',
      primaryRootExists: true,
    })
    expect(p.portable).toBe(true)
    expect(p.userData).toBe('/Applications/ClawBench 副本.profile')
    expect(p.root).toBe('/Applications/ClawBench 副本.app')
  })

  it('names the old appData folder this install used before the portable layout', () => {
    // The main install used the default folder; a copy used its hashed folder.
    const main = resolveInstanceProfile({ ...base, primaryRoot: '/opt/ClawBench', primaryRootExists: true })
    expect(main.legacyUserData).toBe(base.defaultUserData)
    const copy = resolveInstanceProfile({
      ...base,
      execPath: '/opt/ClawBench - 副本/clawbench-desktop',
      primaryRoot: '/opt/ClawBench',
      primaryRootExists: true,
    })
    expect(copy.legacyUserData).toBe(
      `${base.defaultUserData}-${instanceIdFor('/opt/ClawBench - 副本', 'linux')}`,
    )
  })
})

describe('currentInstanceArgs', () => {
  it('adds nothing for a run without an install directory', () => {
    expect(currentInstanceArgs()).toEqual([])
  })

  it('carries the install directory into the next process', () => {
    setActiveRoot('/opt/ClawBench - 副本')
    expect(currentInstanceArgs()).toEqual([INSTANCE_ROOT_FLAG, '/opt/ClawBench - 副本'])
  })

  it('still carries a legacy id', () => {
    setActiveInstanceId('abcd1234')
    expect(currentInstanceArgs()).toEqual([INSTANCE_FLAG, 'abcd1234'])
  })
})
