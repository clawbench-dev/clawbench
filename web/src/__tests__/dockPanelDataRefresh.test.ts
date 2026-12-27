import { describe, expect, it } from 'vitest'
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'

/**
 * Every left-dock panel that shows data an AI turn can change must refetch when
 * a turn ends while the panel is on screen.
 *
 * The signal is the server's `data_changed` event → App.vue bumps the
 * `project` revision → panels subscribed with `useDataRefresh(['project'], …)`
 * refetch. A panel that only loads on `onEnter` / `active` stays stale for as
 * long as it stays open (待办 was the reported case).
 *
 * This guard reads the plugin manifests to find every dock panel component and
 * asserts it either subscribes to the bus or is named below with the reason it
 * does not need to. New panels therefore cannot quietly miss the subscription.
 */

const SRC = join(__dirname, '..')
const PLUGINS = join(SRC, 'plugins')

/** Strip comments so an assertion cannot be satisfied by prose. */
function stripComments(src: string): string {
  return src
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/\/\/.*$/gm, '')
}

/**
 * Panels that deliberately do NOT subscribe to the `project` revision.
 * Keyed by plugin id; the value is why.
 */
const EXEMPT: Record<string, string> = {
  // Not data-driven: a terminal session and an embedded browser page keep
  // their own live state and have nothing to re-read after a turn.
  terminal: 'not data-driven',
  browser: 'not data-driven',
  // Settings is a form over server config; config changes arrive through
  // their own reload paths and a turn does not rewrite config.
  settings: 'config form, not project data',
  // Subscribes to the narrower `selfimprove` scope (bumped when a summary run
  // adds suggestions), not the coarse `project` one.
  selfimprove: 'subscribes to selfimprove scope',
  // The task tab's subscription lives in App.vue next to the tab-switch check.
  tasks: 'subscribed in App.vue',
  // MeetingPanel delegates to MeetingList, which carries the subscription.
  live: 'subscribed in MeetingList.vue',
}

interface PanelRef {
  plugin: string
  file: string
}

function panelComponents(): PanelRef[] {
  const out: PanelRef[] = []
  for (const name of readdirSync(PLUGINS)) {
    const manifest = join(PLUGINS, name, 'plugin.ts')
    let src: string
    try {
      src = readFileSync(manifest, 'utf8')
    } catch {
      continue
    }
    const m = /load:\s*\(\)\s*=>\s*import\('@\/([^']+)'\)/.exec(src)
    if (!m) continue
    out.push({ plugin: name, file: join(SRC, m[1]) })
  }
  return out
}

describe('dock panels refetch when a turn ends', () => {
  it('every data-driven dock panel subscribes to the project revision', () => {
    const missing: string[] = []
    for (const { plugin, file } of panelComponents()) {
      if (EXEMPT[plugin]) continue
      const src = stripComments(readFileSync(file, 'utf8'))
      if (!/useDataRefresh\(\s*\['project'\]/.test(src)) {
        missing.push(`${plugin} → ${file}`)
      }
    }
    expect(missing, 'panel never refetches on data_changed').toEqual([])
  })

  it('the exemption list has no stale entries (a plugin that now subscribes)', () => {
    const stale: string[] = []
    for (const { plugin, file } of panelComponents()) {
      if (!EXEMPT[plugin]) continue
      const src = stripComments(readFileSync(file, 'utf8'))
      if (/useDataRefresh\(\s*\['project'\]/.test(src)) stale.push(plugin)
    }
    expect(stale, 'remove these from EXEMPT').toEqual([])
  })

  it('App.vue wires data_changed to the project revision and refreshes the task tab', () => {
    // App.vue carries CSS/HTML comments, so only drop line comments here.
    const src = readFileSync(join(SRC, 'App.vue'), 'utf8').replace(/^\s*\/\/.*$/gm, '')
    expect(src).toMatch(/event !== 'data_changed'/)
    expect(src).toMatch(/bumpDataRevision\('project'/)
    expect(src).toMatch(/useDataRefresh\(\['project'\][\s\S]{0,200}loadTasks\(\)/)
  })
})
