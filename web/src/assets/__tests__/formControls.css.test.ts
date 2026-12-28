import { describe, expect, it } from 'vitest'
import { readFileSync, readdirSync } from 'node:fs'
import { join, resolve } from 'node:path'

/**
 * 表单原语只有一份，在 `web/src/assets/form-controls.css`（全局）。
 *
 * 背景：表单控件是全站最散的一块——`item-edit-form.css` 只给两个编辑弹窗用，
 * `TaskFormPage.vue` 又自己抄了一份同样的 `.form-group/.form-label/.form-input`，
 * 还有十几处私有输入框（`.mail-input` / `.provider-input` / `.ms-input` /
 * `.st-input` / `.wf-input` / `.meeting-input` …，高度 24~38dp 不等）。
 *
 * 这条守卫钉三件事：
 *   1. 表单原语（.form-*）只在共享表里声明，组件 scoped 块不得重声明；
 *   2. 任何在模板里用了 `.form-*` 类的组件都必须自己 import 这张表
 *      （不能依赖祖先恰好导过——同 shareStylesheetParity 的契约）；
 *   3. 两档高度（--form-control-height / --form-control-height-compact）
 *      只在 variables.css 声明一次，且共享表确实消费它们。
 */

function webRoot(): string {
  for (const base of [process.cwd(), resolve(process.cwd(), 'web')]) {
    try {
      readdirSync(join(base, 'src'))
      return base
    } catch {
      // try the next candidate
    }
  }
  throw new Error('web root not found from cwd: ' + process.cwd())
}

const ROOT = webRoot()
const SHARED = 'src/assets/form-controls.css'

/** 共享表里声明的表单原语类。 */
const PRIMITIVES = [
  'form-group',
  'form-label',
  'form-input',
  'form-select',
  'form-textarea',
  'form-hint',
  'form-error',
  'form-checkbox',
]

function read(rel: string): string {
  return readFileSync(join(ROOT, rel), 'utf8')
}

function stripComments(css: string): string {
  return css.replace(/\/\*[\s\S]*?\*\//g, '')
}

function vueFilesUnder(relDir: string): string[] {
  const out: string[] = []
  const walk = (abs: string, rel: string) => {
    for (const entry of readdirSync(abs, { withFileTypes: true })) {
      if (entry.isDirectory()) {
        if (entry.name === '__tests__' || entry.name === 'node_modules') continue
        walk(join(abs, entry.name), `${rel}/${entry.name}`)
      } else if (entry.name.endsWith('.vue')) {
        out.push(`${rel}/${entry.name}`)
      }
    }
  }
  walk(join(ROOT, relDir), relDir)
  return out
}

describe('form primitives are declared once, globally', () => {
  const sheet = stripComments(read(SHARED))

  it.each(PRIMITIVES)('.%s has a base rule in form-controls.css', (cls) => {
    const re = new RegExp(`(?:^|[},])\\s*\\.${cls}\\s*[,{]`, 'm')
    expect(re.test(sheet), `.${cls} must be declared in ${SHARED}`).toBe(true)
  })

  it('no component re-declares a form primitive in its scoped block', () => {
    const offenders: string[] = []
    for (const file of vueFilesUnder('src')) {
      const src = read(file)
      for (const m of src.matchAll(/<style[^>]*>([\s\S]*?)<\/style>/g)) {
        const css = stripComments(m[1])
        for (const cls of PRIMITIVES) {
          if (new RegExp(`(?:^|[},])\\s*\\.${cls}\\s*[,{]`, 'm').test(css)) {
            offenders.push(`${file}: .${cls}`)
          }
        }
      }
    }
    expect(
      offenders,
      `these re-declare a form primitive in their own <style> — it belongs in ${SHARED}:\n${offenders.join('\n')}`,
    ).toEqual([])
  })

  it('every component that wears a .form-* class imports the sheet itself', () => {
    const missing: string[] = []
    for (const file of vueFilesUnder('src')) {
      if (file === 'src/components/common/FormField.vue') continue // 它自己 import
      const src = read(file)
      // 只认模板里的 class 属性（注释里提到类名不算用法）。
      const template = src.split('<script')[0].replace(/<!--[\s\S]*?-->/g, '')
      // 按 class 属性里的空格分隔 token 匹配（`kb-form-error` 不是 `form-error`）。
      const usesPrimitive = [...template.matchAll(/class="([^"]*)"/g)].some((m) =>
        m[1].split(/\s+/).some((t) => PRIMITIVES.includes(t)),
      )
      if (!usesPrimitive) continue
      if (!/^\s*import\s+['"]@\/assets\/form-controls\.css['"]\s*$/m.test(src)) {
        missing.push(file)
      }
    }
    expect(
      missing,
      `these use .form-* classes without importing ${SHARED}:\n${missing.join('\n')}`,
    ).toEqual([])
  })
})

describe('two control densities, one pair of tokens', () => {
  const vars = read('css/variables.css')

  it('declares both heights once in variables.css', () => {
    expect(vars).toMatch(/--form-control-height:\s*calc\(32 \* var\(--dp\)\);/)
    expect(vars).toMatch(/--form-control-height-compact:\s*calc\(24 \* var\(--dp\)\);/)
  })

  it('the sheet consumes both tokens', () => {
    const sheet = stripComments(read(SHARED))
    expect(sheet).toMatch(/height:\s*var\(--form-control-height\)/)
    expect(sheet).toMatch(/height:\s*var\(--form-control-height-compact\)/)
  })

  it('the compact height equals the shared control baseline (24dp)', () => {
    // 与 `.fbtn` / `.settings-item__switch` / `.seg-btn` 同一基准；改一边要改另一边。
    expect(vars).toMatch(/--toolbar-btn-size:\s*calc\(24 \* var\(--dp\)\);/)
  })
})

describe('the tick box has ONE geometry: .settings-item__choice', () => {
  const sheet = stripComments(read(SHARED))
  const components = stripComments(read('css/components.css'))

  it('.form-checkbox no longer sizes the box (only the row)', () => {
    // 以前 `.form-checkbox input[type=checkbox]` 又写了一遍 16dp + margin 0 +
    // accent-color，和设置页 `.settings-item__choice` 是同规格的第二份实现。
    const rule = sheet.match(/\.form-checkbox\s+input[^\{]*\{([^}]*)\}/)
    expect(rule, 'a `.form-checkbox input[…]` rule would be a second box geometry').toBeNull()
    // 行本身仍在（flex + gap + 光标），否则 CheckboxRow 就只剩一个裸 input。
    const row = sheet.match(/\.form-checkbox\s*\{([^}]*)\}/)
    expect(row, '.form-checkbox row rule must exist').not.toBeNull()
    expect(row![1]).toMatch(/display:\s*flex/)
    expect(row![1]).toMatch(/gap:/)
  })

  it('.settings-item__choice is the one box geometry', () => {
    const rule = components.match(/\.settings-item__choice\s*\{([^}]*)\}/)
    expect(rule, '.settings-item__choice must exist in css/components.css').not.toBeNull()
    expect(rule![1]).toMatch(/width:\s*calc\(\s*16\s*\*\s*var\(--dp\)\s*\)/)
    expect(rule![1]).toMatch(/height:\s*calc\(\s*16\s*\*\s*var\(--dp\)\s*\)/)
    expect(rule![1]).toMatch(/margin:\s*0/)
    expect(rule![1]).toMatch(/accent-color:\s*var\(--accent-color\)/)
  })
})
