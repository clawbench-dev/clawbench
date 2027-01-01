import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * 智能体运行框架页 / 创建专家向导 / 智能体运行框架详情页必须跟其它设置页穿同一套衣服。
 *
 * 这三页是 1a83f3ea7 一次加进来的，当时没有跟旁边的页面比过，结果是：
 *
 *  - 根元素没有 `padding: var(--space-4)` + `background: var(--panel-page-bg)`：
 *    卡片贴着页面边缘，页面底色也不是别页那层（SettingsCategory /
 *    SettingsAgentsIndex / SettingsAgentDetail 都有）；
 *  - 自己写了一个 Teleport 的弹层（`.harnesses-add-overlay` / `-box`）当「添加
 *    智能体运行框架」对话框：设置里所有弹层都是 `BottomSheet`（宽屏自动居中卡片、跟随
 *    页签隐藏、按打开顺序叠放），自造的遮罩既盖不住页签切换，也不会被返回键关掉；
 *  - 输入框/表单字段用自己发明的 `--input` / `-field` 类而不是共享的
 *    `form-controls.css`（`.form-group` / `.form-label` / `.form-input`）；
 *  - 用了一堆 variables.css 里根本不存在的令牌（`--border` / `--accent` /
 *    `--danger` / `--warning`），在 36 套主题下全部落回继承值；
 *  - 主按钮写成 `fbtn--primary`（双横线）而不是 `.fbtn-primary`，等于没有主按钮。
 *
 * jsdom 没有 CSS 引擎，所以这是源码嗅探（同 settingsCardInset.css.test.ts /
 * settingsButtonLanguage.css.test.ts）。cwd 在裸 vitest（web/）与
 * scripts/vitest-run.sh（仓库根）下不同，两个候选都试。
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

/** The declaration block of the first rule whose selector is exactly `.cls`. */
function baseRule(css: string, cls: string): string | null {
  const target = `.${cls}`
  for (const m of css.matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    if (m[1].trim() === target) return m[2]
  }
  return null
}

const SETTINGS_DIR = 'src/components/settings'

const HARNESS_FILES = [
  'SettingsHarnessesIndex.vue',
  'HarnessDetailPage.vue',
  'CreateAgentWizard.vue',
]

const source = (file: string) => readWebFile(`${SETTINGS_DIR}/${file}`)

describe('Harness pages share the settings page surface', () => {
  it.each([
    ['SettingsHarnessesIndex.vue', 'settings-harnesses-index'],
    ['HarnessDetailPage.vue', 'harness-detail'],
  ])('%s .%s paints the shared page surface with the 8dp inset', (file, cls) => {
    const decls = baseRule(styleBlock(source(file)), cls)
    expect(decls, `.${cls} rule must exist in ${file}`).not.toBeNull()
    expect(decls, `${file} must paint --panel-page-bg`).toMatch(/background:\s*var\(--panel-page-bg\)/)
    expect(decls, `${file} must use the shared 8dp page inset`).toMatch(/padding:\s*var\(--space-4\)/)
  })

  it('the wizard body fills its BottomSheet with the shared drawer inset', () => {
    const decls = baseRule(styleBlock(source('CreateAgentWizard.vue')), 'create-agent-wizard')
    expect(decls, '.create-agent-wizard rule must exist').not.toBeNull()
    // BottomSheet 的 body 没有内边距（见 BottomSheet.vue），调用方自己补。
    expect(decls).toMatch(/padding:\s*var\(--space-6\)\s+var\(--space-7\)/)
  })
})

describe('Harness pages use the shared dialog shell, not a hand-rolled overlay', () => {
  it.each(HARNESS_FILES)('%s does not teleport its own modal overlay', (file) => {
    const src = source(file)
    // The only sanctioned Teleport is the action row landing in the settings
    // page's persistent footer (`panelFooterTarget`); a modal overlay of its
    // own must stay gone.
    for (const m of src.matchAll(/<Teleport\b[^>]*>/g)) {
      expect(m[0], `${file}: Teleport is only for the panel footer`).toContain('panelFooterTarget')
    }
    expect(src).not.toMatch(/__overlay\b|overlay\s*\{/)
  })

  it('the add-harness dialog is a BottomSheet with a footer slot', () => {
    const src = source('SettingsHarnessesIndex.vue')
    expect(src).toMatch(/<BottomSheet[\s\S]*:open="addOpen"/)
    expect(src).toMatch(/<template #footer>[\s\S]*data-action="harness-add-confirm"/)
  })

  it.each(HARNESS_FILES)('%s imports the shared form primitives', (file) => {
    expect(source(file)).toContain("import '@/assets/form-controls.css'")
  })

  it.each(HARNESS_FILES)('%s uses .form-group / .form-label / .form-input', (file) => {
    const src = source(file)
    expect(src).toMatch(/class="form-group"/)
    expect(src).toMatch(/class="form-label"/)
    expect(src).toMatch(/class="form-input/)
  })
})

describe('Harness pages only use tokens that exist', () => {
  // variables.css 里没有 --border / --accent / --danger / --warning：
  // 写了它们等于什么都没设，在 36 套主题下都落回继承值。
  const MISSING = ['--border', '--accent', '--danger', '--warning']

  it.each(HARNESS_FILES)('%s references no undefined design token', (file) => {
    const css = styleBlock(source(file))
    for (const name of MISSING) {
      // `var(--border)` / `var(--border, …)` 都算；`var(--border-color)` 不算。
      const re = new RegExp(`var\\(${name}(?=[,\\s)])`)
      expect(css, `${file} uses undefined token ${name}`).not.toMatch(re)
    }
  })
})

describe('Harness pages use the shared pill variants', () => {
  it.each(HARNESS_FILES)('%s writes .fbtn-primary, never .fbtn--primary', (file) => {
    // 双横线的变体类名不存在，按钮会退化成普通灰色药丸。
    expect(source(file)).not.toContain('fbtn--primary')
  })

  it('the harness delete action is a danger pill', () => {
    // Bottom action bar → the large size (design-guide §按钮).
    expect(source('HarnessDetailPage.vue')).toMatch(/fbtn fbtn--lg fbtn-danger[\s\S]*data-action="harness-delete"/)
  })
})

describe('Harness rows: name + usage share line 1, actions on line 2', () => {
  const css = styleBlock(source('SettingsHarnessesIndex.vue'))
  const tpl = source('SettingsHarnessesIndex.vue').match(/<template>([\s\S]*?)<\/template>/)![1]

  it('the group title reads 已扫描到 (reusing harnessDetected), not 智能体运行框架', () => {
    expect(source('SettingsHarnessesIndex.vue'))
      .toMatch(/listTitle = computed\(\(\) => `\$\{t\('settings\.items\.harnessDetected'\)\} · \$\{filteredHarnesses\.value\.length\}`\)/)
  })

  it('drops the per-row 已扫描到 label and the internal vendor name', () => {
    const row = tpl.slice(tpl.indexOf('settings-harnesses-index__row'))
    expect(row).not.toContain('harnessDetected')
    expect(row).not.toMatch(/__vendor/)
  })

  it('keeps the 未找到 CLI warning for undetected rows', () => {
    expect(tpl).toContain('harnessNotDetected')
  })

  it('puts the usage count inside the top line, not the actions row', () => {
    const top = tpl.slice(tpl.indexOf('settings-harnesses-index__top'), tpl.indexOf('settings-harnesses-index__actions-row'))
    expect(top).toContain('harnessAgentCount')
  })

  it('the actions row only holds the two buttons and is right-aligned', () => {
    const actions = tpl.slice(tpl.indexOf('settings-harnesses-index__actions-row'))
    expect(actions).toContain('data-install-harness')
    expect(actions).toContain('data-create-agent')
    expect(actions).not.toContain('harnessAgentCount')
    expect(css).toMatch(/\.settings-harnesses-index__actions-row\s*\{[^}]*justify-content:\s*flex-end/)
  })
})
