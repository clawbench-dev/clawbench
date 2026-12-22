import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

/**
 * Serial tab wiring in the terminal panel.
 *
 * The regression this guards: `<SerialConnectDialog>` was mounted in the
 * template (and `openSerialDialog` flipped `showSerialDialog` to true) but the
 * component was never imported. Vue then rendered an unresolved tag, so
 * clicking 「串口…」 did NOTHING — no dialog, no error, no console message.
 *
 * The rule is general: every PascalCase component used in the template must be
 * imported in the script block. A missing import fails silently at runtime, so
 * the guard checks the source.
 */
describe('serial tabs — terminal panel wiring', () => {
  const vue = readFileSync(resolve(__dirname, '../TerminalPanelContent.vue'), 'utf8')
  // Split on the <script> tag, NOT on the first `</template>`: the template has
  // nested <template v-if> blocks whose closing tag comes long before the end.
  const scriptStart = vue.indexOf('<script')
  const tpl = vue.slice(0, scriptStart)
  const script = vue.slice(scriptStart)

  it('mounts SerialConnectDialog and imports it (an unimported tag renders nothing)', () => {
    expect(tpl).toContain('<SerialConnectDialog')
    expect(vue).toContain("import SerialConnectDialog from '@/components/terminal/SerialConnectDialog.vue'")
  })

  it('the add menu offers a serial entry that opens the dialog', () => {
    const menu = vue.slice(vue.indexOf('<!-- New-tab menu'), vue.indexOf('<!-- SSH connect dialog'))
    expect(menu).toContain('data-action="new-serial-tab"')
    expect(menu).toContain('@click="openSerialDialog"')
  })

  it('every PascalCase tag in the template has a matching import', () => {
    const used = new Set<string>()
    for (const m of tpl.matchAll(/<([A-Z][A-Za-z0-9]*)/g)) used.add(m[1])
    const imported = new Set<string>()
    for (const m of script.matchAll(/import\s+([A-Za-z0-9_]+)?\s*,?\s*(?:\{([^}]*)\})?/g)) {
      if (m[1]) imported.add(m[1])
      if (m[2]) {
        for (const part of m[2].split(',')) {
          const p = part.trim()
          if (!p) continue
          imported.add(p.includes(' as ') ? p.split(' as ')[1].trim() : p)
        }
      }
    }
    // Vue's built-in components are resolved without an import.
    const BUILTIN = new Set(['Transition', 'TransitionGroup', 'KeepAlive', 'Teleport', 'Suspense'])
    const missing = [...used].filter((n) => !imported.has(n) && !BUILTIN.has(n)).sort()
    expect(missing, 'components used in the template but not imported').toEqual([])
  })
})
