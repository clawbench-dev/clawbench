import { describe, expect, it } from 'vitest'
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'

/**
 * One button language across the settings pages.
 *
 * Every settings button is the shared `.fbtn` pill (design-guide §按钮):
 * primary = `.fbtn-primary`, destructive = `.fbtn-danger`, row icon actions =
 * `.icon-btn` / `.icon-btn--danger`, one-of-N pickers = `.seg` / `.seg-btn`.
 * A page that re-declares its own colours or size drifts the moment the shared
 * pill is retuned — which is how the project page ended up with a solid red
 * delete button next to soft red ones, and the enterprise page with square
 * buttons next to pills.
 *
 * Body action rows (inside a card, not a fixed-height footer) share one layout:
 * content-sized pills, left-aligned, `gap: var(--space-4)`, and they WRAP.
 * Wrapping is load-bearing: a phone cannot fit five labels on one line, and a
 * non-wrapping row pushed the whole page sideways (the delete button was cut
 * off). `flex: 1` cannot wrap — its 0% basis keeps every button on line one.
 *
 * jsdom has no CSS engine, so these are source checks (same pattern as
 * settingsHeaderAlignment.css.test.ts). cwd differs between a bare `vitest`
 * run (web/) and scripts/vitest-run.sh (repo root), so probe both.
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

function stripComments(css: string): string {
  return css.replace(/\/\*[\s\S]*?\*\//g, '')
}

function styleBlock(sfc: string): string {
  const m = sfc.match(/<style[^>]*>([\s\S]*?)<\/style>/)
  return m ? stripComments(m[1]) : ''
}

/** The first rule whose selector list contains `selector`. */
function ruleFor(css: string, selector: string): string | null {
  for (const m of css.matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    if (m[1].includes(selector)) return m[2]
  }
  return null
}

const SETTINGS_DIR = 'src/components/settings'
const settingsFiles = readdirSync(
  (() => {
    for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
      try {
        readdirSync(join(base, SETTINGS_DIR))
        return join(base, SETTINGS_DIR)
      } catch {
        // try the next candidate root
      }
    }
    throw new Error('settings dir not found from cwd: ' + process.cwd())
  })(),
).filter((f) => f.endsWith('.vue'))

const source = (name: string) => readWebFile(`${SETTINGS_DIR}/${name}`)

/** Body action rows and the component that owns each one. */
const ACTION_ROWS: Array<[file: string, selector: string]> = [
  ['SettingsAgentDetail.vue', '.settings-agent-detail__actions'],
  // The agent list's add / rescan pills sit at the bottom of the page, the same
  // row every other settings page ends with.
  ['SettingsAgentsIndex.vue', '.settings-agents-index__actions'],
  // The self-test row moved into the "about this agent" sheet; the wrapping
  // rule moved with it.
  ['AgentAboutDrawer.vue', '.agent-about__selftest-actions'],
  ['AppCenterSetting.vue', '.ac-actions'],
  ['AppDetailSetting.vue', '.acd-actions'],
  ['KbSetting.vue', '.kb-actions'],
  ['MCPSetting.vue', '.mcp-footer-actions'],
  ['MeetingRelaySetting.vue', '.relay-panel__actions'],
  ['NotificationsSetting.vue', '.notifications-actions'],
  ['ProjectDetailSetting.vue', '.project-detail__actions'],
  ['TlsCertPanel.vue', '.tls-panel__actions'],
  ['VoiceprintSetting.vue', '.vp-slot-actions'],
  ['EnterpriseLoginSetting.vue', '.ent-panel__actions'],
  ['SkillsDiscoveredSetting.vue', '.skills-discovered__actions'],
]

describe('settings action rows share one layout', () => {
  it.each(ACTION_ROWS)('%s → %s wraps with the standard gap', (file, selector) => {
    const decls = ruleFor(styleBlock(source(file)), selector)
    expect(decls, `${selector} rule must exist in ${file}`).not.toBeNull()
    expect(decls, `${selector} must wrap instead of overflowing`).toMatch(/flex-wrap:\s*wrap/)
    expect(decls, `${selector} must use the 16px row gap`).toMatch(/gap:\s*var\(--space-4\)/)
  })
})

describe('primary and destructive buttons come from the shared pill', () => {
  it.each([
    ['ProjectDetailSetting.vue', '.project-detail__actions'],
    ['EnterpriseLoginSetting.vue', '.ent-panel__actions'],
  ])('%s declares no local button colours', (file) => {
    const src = source(file)
    const css = styleBlock(src)
    // A local background/colour on a button rule is the drift we are removing;
    // the shared `.fbtn-*` variants own the palette.
    expect(css, `${file} must not paint its own buttons`).not.toMatch(
      /\.(?:ent-btn|project-detail__btn)[^{]*\{[^}]*(?:background|color):/,
    )
  })

  it('project detail uses the shared primary / danger classes', () => {
    const src = source('ProjectDetailSetting.vue')
    expect(src).toMatch(/fbtn fbtn-primary/)
    expect(src).toMatch(/fbtn fbtn-danger/)
  })

  it('enterprise login uses pills for save and test', () => {
    const src = source('EnterpriseLoginSetting.vue')
    expect(src).toMatch(/class="fbtn fbtn-primary"[^>]*data-action="ent-save"/)
    expect(src).toMatch(/class="fbtn"[^>]*data-action="ent-test"/)
    expect(src).not.toContain('ent-btn')
  })
})

describe('one-of-N pickers use the shared segmented control', () => {
  it.each(['EnterpriseLoginSetting.vue', 'ProviderFormDialog.vue', 'WallpaperSetting.vue'])(
    '%s uses .seg / .seg-btn',
    (file) => {
      const src = source(file)
      expect(src).toMatch(/class="seg[ "]|class="seg seg--fill"/)
      expect(src).toMatch(/class="seg-btn"/)
      expect(src).not.toMatch(/class="(?:ent-segmented|provider-seg-btn|wallpaper-mode__btn)/)
    },
  )
})

describe('row icon buttons use the shared primitive', () => {
  it.each([
    ['MailSetting.vue', 'mail-icon-btn'],
    ['ProviderSetting.vue', 'provider-icon-btn'],
    // The gear moved into the shared row component (DockFeatureRow draws both
    // the plugin and the app rows), so that is where the shared class is pinned.
    ['DockFeatureRow.vue', 'plugin-gear'],
    ['ProviderSetting.vue', 'provider-catalog-refresh'],
  ])('%s has no local icon-button class %s', (file, legacy) => {
    const src = source(file)
    expect(src).not.toContain(legacy)
    expect(src).toMatch(/class="icon-btn/)
  })

  it('defines .icon-btn once, globally, at the 24dp control height', () => {
    const css = stripComments(readWebFile('css/components.css'))
    const decls = ruleFor(css, '.icon-btn')
    expect(decls, '.icon-btn must live in components.css').not.toBeNull()
    expect(decls).toMatch(/width:\s*calc\(24 \* var\(--dp\)\)/)
    // The danger tint lives inside a `@media (hover: hover)` block, which the
    // flat rule regex cannot parse — match the selector instead.
    expect(css).toContain('.icon-btn--danger:hover')
  })
})

describe('settings components that use .fbtn import its stylesheet', () => {
  it.each(settingsFiles.filter((f) => source(f).includes('fbtn')))(
    '%s imports modal-footer-btn.css',
    (file) => {
      // The stylesheet is global once loaded, but a component must not depend on
      // an ancestor having imported it (design-guide §按钮).
      expect(source(file)).toContain("import '@/assets/modal-footer-btn.css'")
    },
  )
})
