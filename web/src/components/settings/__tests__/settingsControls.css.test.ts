import { describe, expect, it } from 'vitest'
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'

/**
 * Contract for the shared settings-panel controls.
 *
 * Why this exists: the switch was declared verbatim in BOTH SettingsItem.vue
 * and WallpaperSetting.vue (same class name, byte-identical rules) and a third
 * time in SettingsGroupPanel.vue under `.group-panel__switch`; the slider trio
 * (slider / slider-value / slider-reset) was likewise copied into two files.
 * A size change had to be made in two or three places and silently diverged
 * when one was missed — which is exactly what happened when the controls were
 * shrunk to match the `.fbtn` button height.
 *
 * They now live once in the global sheet (css/components.css), and the
 * components keep only layout. The trap this guards is the same one
 * countBadge.css.test.ts documents: a scoped rule compiles to `.foo[data-v-x]`
 * (0,2,0) and OUTRANKS the global single class (0,1,0), so re-adding geometry
 * in a component's scoped block would silently win and undo the shared size,
 * with nothing failing. That is asserted here.
 *
 * jsdom has no CSS engine, so these are source-sniffing checks. components.css
 * lives outside the vitest source root (web/css), so it is read off disk; the
 * cwd differs between a bare `vitest` run (web/) and scripts/vitest-run.sh
 * (repo root), so probe both.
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

function readWebDir(relPath: string): string[] {
  for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
    try {
      return readdirSync(join(base, relPath))
    } catch {
      // try the next candidate root
    }
  }
  throw new Error(`${relPath} not found from cwd: ` + process.cwd())
}

const SETTINGS_DIR = 'src/components/settings'
const SHARED_CSS = 'css/components.css'

const componentsCss = readWebFile(SHARED_CSS)

/** The directory that `readWebFile` resolves against. */
function webRoot(): string {
  for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
    try {
      readdirSync(join(base, 'src'))
      return base
    } catch {
      // try the next candidate root
    }
  }
  throw new Error('web root not found from cwd: ' + process.cwd())
}

/** Every `.vue` under `relDir`, recursively, as web/-relative paths. */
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
  walk(join(webRoot(), relDir), relDir)
  return out
}

let sharedControlFiles: string[] | null = null

/**
 * Files every shared-control net looks at: the settings panel itself, plus any
 * `.vue` that already wears a shared control class.
 *
 * Why the second half, and why BOTH nets use it: opting into the shared switch
 * while leaving a naked tick next to it is the same divergence this file is
 * about, and `TaskFormPage.vue` did exactly that. But expanding only the
 * template net leaves the shape net behind, and then the very defect that was
 * just removed (a scoped `14dp` + hardcoded `#0066cc` radio rule) can be pasted
 * back green. The two nets must watch the same set or the boundary is half a
 * boundary.
 *
 * Coverage premise: every `.vue` under `src/` that wears one of these classes
 * lives under `src/components/` (checked by a test below — 18 of the 329 `.vue`
 * files are outside it and none of them wears one). If that ever changes, the
 * widening is needed and that test goes red; the comment must not stay true by
 * accident.
 */
function filesWithSharedControls(): string[] {
  if (sharedControlFiles) return sharedControlFiles
  const out = new Set<string>()
  for (const file of vueFilesUnder(SETTINGS_DIR)) out.add(file)
  for (const file of vueFilesUnder('src/components')) {
    if (/settings-item__(?:switch|choice)/.test(readWebFile(file))) out.add(file)
  }
  sharedControlFiles = [...out]
  return sharedControlFiles
}

function stripComments(css: string): string {
  return css.replace(/\/\*[\s\S]*?\*\//g, '')
}

/** Every `<style>` block in a .vue source, concatenated. */
function styleBlocks(sfc: string): string {
  return [...sfc.matchAll(/<style[^>]*>([\s\S]*?)<\/style>/g)].map(m => m[1]).join('\n')
}

interface CssRule {
  selector: string
  body: string
  /** Nested inside an at-rule or another rule's block (see `cssRules`). */
  nested: boolean
}

/** Index of the `}` matching the `{` at `open` (quotes ignored, nesting counted). */
function matchingBrace(css: string, open: number): number {
  let depth = 0
  let quote = ''
  for (let i = open; i < css.length; i++) {
    const ch = css[i]
    if (quote) {
      if (ch === '\\') i++
      else if (ch === quote) quote = ''
      continue
    }
    if (ch === '"' || ch === "'") quote = ch
    else if (ch === '{') depth++
    else if (ch === '}') {
      depth--
      if (depth === 0) return i
    }
  }
  return css.length
}

/** The declarations of a block, with any nested rule blocks removed. */
function blockDecls(inner: string): string {
  let out = ''
  let depth = 0
  let quote = ''
  for (let i = 0; i < inner.length; i++) {
    const ch = inner[i]
    // Quotes are tracked for the same reason `matchingBrace` tracks them: the
    // two readers consume the same text, so they must agree on what is a brace.
    // `content: "}"` before a `width` used to close the depth on the quote's
    // `}` and swallow every declaration after it — the `width` was unreachable,
    // i.e. a silent green. (No copy in the repo today; three lines, so it is
    // closed rather than documented.)
    if (quote) {
      if (ch === '\\') {
        out += ch + (inner[i + 1] ?? '')
        i++
        continue
      }
      if (ch === quote) quote = ''
      out += ch
      continue
    }
    if (ch === '"' || ch === "'") {
      quote = ch
      out += ch
      continue
    }
    if (ch === '{') depth++
    else if (ch === '}') depth--
    else if (depth === 0) out += ch
  }
  return out
}

/**
 * Every rule in `css`, at-rules flattened.
 *
 * The regex this replaces (`/([^{}]+)\{([^}]*)\}/g`) read the PRELUDE of a
 * conditional block as a selector: on `@media (max-width: 720px) { .a { … } }`
 * the "selector" was `@media (max-width: 720px)` and the body swallowed the
 * block's FIRST rule, so that rule came back invisible while the second rule in
 * the same block was still reported. A guard whose blind spot depends on which
 * line you happened to write first is worse than no guard.
 *
 * Flattening is the right semantics: a rule under `@media` / `@supports` /
 * `@container` still compiles to `.a[data-v-x]` and still outranks the global
 * single class, so it is the same defect. `@layer comp { … }` is the same
 * cascade question. CSS nesting recurses too, so
 * `.a { .settings-item__choice { margin: 0 } }` is reported.
 *
 * `@keyframes` bodies are NOT descended into — `50% { width: 44px }` is an
 * animation frame, not a control — and at-statements (`@import`, `@charset`,
 * `@layer a, b;`) end at `;` and produce nothing.
 */
function cssRules(css: string, out: CssRule[] = [], nested = false): CssRule[] {
  let prelude = ''
  let quote = ''
  for (let i = 0; i < css.length; i++) {
    const ch = css[i]
    if (quote) {
      if (ch === '\\') {
        prelude += ch + (css[i + 1] ?? '')
        i++
        continue
      }
      if (ch === quote) quote = ''
      prelude += ch
      continue
    }
    if (ch === '"' || ch === "'") {
      quote = ch
      prelude += ch
      continue
    }
    if (ch === '{') {
      const close = matchingBrace(css, i)
      const inner = css.slice(i + 1, close)
      const head = prelude.trim()
      prelude = ''
      if (head.startsWith('@')) {
        if (!/^@(?:-[a-z]+-)?keyframes\b/i.test(head)) cssRules(inner, out, true)
      } else {
        out.push({ selector: head, body: blockDecls(inner), nested })
        cssRules(inner, out, true)
      }
      i = close
      continue
    }
    if (ch === '}') {
      prelude = '' // stray close brace: nothing pending belongs to it
      continue
    }
    // A `;` ends whatever is pending, and that is TWO things: an at-statement
    // (`@import url(…);`) and the last DECLARATION of a block that nests
    // something after it. Gating this on `prelude.trim().startsWith('@')` only
    // handled the first: `.a { margin: 0; .c { width: 1px } }` reached the `{`
    // with the prelude `margin: 0; .c`, so `baseRule` — which wants the selector
    // to BE `.c` — returned null, and an assertion guarded by `if (rule === null)
    // return` went silently green.
    //
    // The nets themselves are NOT blinded by the gate: the mis-read block is
    // still recursed into, so `.foo { display: flex; & .settings-item__choice
    // { … } }` is reported either way. What the gate corrupts there is the
    // ADDRESS: the reported selector came out as `display: flex; &
    // .settings-item__choice`, naming text nobody wrote as if it were a
    // selector. Counts are not the only thing a guard owes you. A selector
    // cannot contain an unquoted `;`, and quotes are tracked above, so
    // `[data-k="a;b"]` survives.
    if (ch === ';') {
      prelude = ''
      continue
    }
    prelude += ch
  }
  return out
}

/**
 * Declarations of the first TOP-LEVEL rule in `css` whose selector is exactly
 * `.cls`; falls back to rules nested in an at-rule only if there is none.
 *
 * Top level first on purpose: this reads the canonical design size out of the
 * shared sheet, and a responsive override (`@media (max-width: …) { .switch {
 * height: … } }`) must not become the value the size assertions compare against.
 * Handles comma-separated selector groups (the number/text input pair).
 */
function baseRule(css: string, cls: string): string | null {
  const target = `.${cls}`
  const rules = cssRules(stripComments(css)).filter((r) => splitSelectorList(r.selector).includes(target))
  return (rules.find((r) => !r.nested) ?? rules[0])?.body ?? null
}

/**
 * Split a selector GROUP on its top-level commas only.
 *
 * `group.split(',')` looks right and is not: it cuts `:not(.a, .b)` in half at
 * the CALL SITE, so the bracket-depth guards inside `lastCompoundClasses` and
 * `targetsTick` never get to run. Quotes and square brackets are tracked for the
 * same reason — `[type="a,b"]` is one selector, not two.
 */
function splitSelectorList(group: string): string[] {
  const out: string[] = []
  let cur = ''
  let depth = 0
  let quote = ''
  for (const ch of group) {
    if (quote) {
      if (ch === quote) quote = ''
    } else if (ch === '"' || ch === "'") {
      quote = ch
    } else if (ch === '(' || ch === '[') {
      depth++
    } else if (ch === ')' || ch === ']') {
      depth--
    } else if (ch === ',' && depth === 0) {
      out.push(cur.trim())
      cur = ''
      continue
    }
    cur += ch
  }
  out.push(cur.trim())
  return out.filter(Boolean)
}

/**
 * Drop the arguments of `:not()` / `:has()`, whose classes the SUBJECT does not
 * wear: `:not(.a)` styles everything EXCEPT `.a`, and `:has(.a)` styles an
 * ancestor OF `.a`. `:is()` / `:where()` are kept on purpose — their arguments
 * match the same element, so `.x:is(.settings-item__choice)` really is the
 * shared control and must still be reported.
 *
 * Both halves are needed. Splitting the group correctly keeps
 * `.gm-setting-label:not(.settings-item__choice, .gm-setting-desc)` in one piece;
 * dropping the argument stops the class named INSIDE `:not()` from being read as
 * "this element wears it". Without the second half the same rule is still a
 * false positive, just with an unbroken selector in the message.
 */
function dropNonSubjectArgs(selector: string): string {
  let out = ''
  let quote = ''
  for (let i = 0; i < selector.length; i++) {
    const ch = selector[i]
    if (quote) {
      out += ch
      if (ch === '"' || ch === "'") quote = ''
      continue
    }
    if (ch === '"' || ch === "'") {
      quote = ch
      out += ch
      continue
    }
    const m = /^:(?:not|has)\(/i.exec(selector.slice(i))
    if (!m) {
      out += ch
      continue
    }
    // Skip the whole `:not(...)` / `:has(...)` group, nested parentheses
    // included. An attribute value inside it can hold a `)` —
    // `:not([data-t=")"], .x)` — so quotes have to be tracked here too, or the
    // scan stops early and leaves `"], .settings-item__choice)` behind as if it
    // were the subject. `splitSelectorList` tracks quotes; this must agree with
    // it, since it consumes the same text.
    let depth = 1
    let j = i + m[0].length
    let innerQuote = ''
    while (j < selector.length && depth > 0) {
      const c = selector[j]
      if (innerQuote) {
        if (c === '\\') j++
        else if (c === innerQuote) innerQuote = ''
      } else if (c === '"' || c === "'") {
        innerQuote = c
      } else if (c === '(') {
        depth++
      } else if (c === ')') {
        depth--
      }
      j++
    }
    i = j - 1
  }
  return out
}

/**
 * Box size on one axis. `inline-size` / `block-size` ARE `width` / `height`
 * (see `PROP_ALIASES`); reading only the physical name made the proportion net
 * blind to `.x { inline-size: 44px; block-size: 26px }` while the shape net
 * reported it — the same half-covered map, one reader later. `min-` / `max-`
 * are not read here: they constrain a box, they are not its size, and letting
 * them in would make declaration ORDER decide what was measured.
 */
const SIZE_ALIASES: Record<string, string> = {
  width: '(?:width|inline-size)',
  height: '(?:height|block-size)',
}

/**
 * The DESIGN px value of a `prop:` declaration, or NaN.
 *
 * Sizes are no longer bare `px` — they are `calc(N * var(--dp))` so the control
 * scales with the root font size. The invariant this file protects is the
 * design size (a 32×18 switch, a 100px slider, a 24px field), which must hold
 * whatever expression wraps it. Accepts both spellings so a deliberately
 * literal value (a pill radius, a hairline) can be asserted the same way.
 *
 * Known limit, accepted: this reads the number, not the factor. A scoped
 * `{ --dp: 0.6 }` (or a `scale: 0.7`) re-bases the control instead of resizing
 * it, so every design-size assertion below stays green while the control shrinks.
 * Catching it would mean redefining what `px()` means here (design value versus
 * rendered value) for a spelling the repo has no copy of — `--dp` is declared in
 * exactly one place, `:root` in `web/src/assets/variables.css`, and there is no
 * legitimate local override; the scale belongs to `utils/uiScale.ts`, which
 * writes `--ui-scale` on the root. If someone ever needs a local `--dp`, that is
 * the moment to add the one-line scan, not before.
 */
function px(decls: string, prop: string): number {
  const name = SIZE_ALIASES[prop] ?? prop
  const viaDp = decls.match(
    new RegExp(`(?:^|;)\\s*${name}:\\s*calc\\(\\s*(-?[\\d.]+)\\s*\\*\\s*var\\(--dp\\)\\s*\\)`),
  )
  if (viaDp) return Number(viaDp[1])
  const literal = decls.match(new RegExp(`(?:^|;)\\s*${name}:\\s*(-?[\\d.]+)px`))
  return literal ? Number(literal[1]) : NaN
}

/**
 * Property name -> the regex that recognises it in a declaration list.
 *
 * `margin:` alone is not enough: `margin-top`, `padding-left` and `max-height`
 * are ordinary ways to write the exact same override (a `max-height: calc(16 *
 * var(--dp))` squeezes the 26-high switch to 16 just as well as `height`), and
 * `margin-left` in particular is the spelling this repo reaches for
 * (VoiceprintSetting.vue has a dozen). Matching the shorthand only made those
 * silent — a longhand is not a different intent, it is the same intent typed
 * differently.
 */
const PROP_ALIASES: Record<string, string> = {
  // `inline-size` / `block-size` are width / height under their logical names:
  // the same box, the same override, one alternation. Covering only half of the
  // longhand map is its own defect — whoever writes the logical spelling gets a
  // silent green. `border-width` is deliberately NOT here: that is a stroke
  // thickness, not a control's size, and folding it in would report every
  // hairline as a resized control.
  width: '(?:min-|max-)?(?:width|inline-size)',
  height: '(?:min-|max-)?(?:height|block-size)',
  margin: 'margin(?:-(?:top|right|bottom|left|block|inline)(?:-(?:start|end))?)?',
  padding: 'padding(?:-(?:top|right|bottom|left|block|inline)(?:-(?:start|end))?)?',
  // The four logical corners are the physical four under another name, so they
  // come in the same alternation rather than as a second, half-covered map.
  'border-radius': 'border(?:-(?:top|bottom)-(?:left|right)|-(?:start|end)-(?:start|end))?-radius',
}

/** Does `decls` declare `prop`, shorthand or longhand? */
function declaresProp(decls: string, prop: string): boolean {
  const name = PROP_ALIASES[prop] ?? prop
  return new RegExp(`(?:^|;)\\s*${name}\\s*:`, 'i').test(decls)
}

/** Controls whose SHAPE must be owned solely by the shared sheet. */
const SHARED_CONTROLS = [
  'settings-item__switch',
  'settings-item__switch-track',
  // The `<input>` is the 0x0 transparent proxy behind the 32x18 track: a scoped
  // `width: 44px` there silently grows the click target without moving the
  // visual, so it is a shape this sheet owns too. It is in the list for the
  // OTHER reason as well: it wears the shared switch's name, so the proportion
  // net must exempt it (see `proportionOffenders`) while the shape net polices
  // it — leaving it in neither list was a real blind spot.
  'settings-item__switch-input',
  'settings-item__slider',
  'settings-item__slider-value',
  'settings-item__slider-reset',
  'settings-item__choice',
]

/**
 * Properties a scoped rule must never re-declare for a shared control.
 *
 * `margin` and `accent-color` are here, not only in the tick-box net's
 * `CHOICE_PROPS`: that net recognises a tick box by the classes on the
 * `<input>`s in the SAME template, so a file that wears `.settings-item__choice`
 * on a child component's markup (GroupSettingsSheet, AgentGrantPicker, …) has no
 * local tick for it to find, and `.settings-item__choice { accent-color: #0066cc }`
 * there came back green. This list does not depend on the template at all.
 */
const SHAPE_PROPS = [
  'width',
  'height',
  'margin',
  'padding',
  'border-radius',
  'font-size',
  'accent-color',
  'aspect-ratio',
]

/**
 * Properties a native tick/radio must not re-declare either.
 *
 * `accent-color` is in the list because the defect this net was written for
 * carried a `var(--accent-color, #0066cc)` fallback: a scoped rule declaring only
 * the colour beats the shared themed one just as silently as a width.
 */
const CHOICE_PROPS = ['width', 'height', 'margin', 'accent-color']

/**
 * Class names on a selector's LAST compound: `.gm-setting .settings-item__choice:hover`
 * -> ['settings-item__choice'].
 *
 * The shape net below used to require the selector to be EXACTLY `.cls`, so a
 * descendant-qualified form went green — and `.gm-setting .settings-item__choice`
 * compiles to (0,3,0), i.e. it outranks the global single class (0,1,0) just as
 * surely as the bare form does. `GroupSettingsSheet.vue` already writes
 * `.gm-setting .settings-item__switch` for layout, so that spelling is the
 * natural one to reach for. Matching the last compound still allows a
 * layout-only companion (`.settings-item__slider-row`, `.a .b { flex-shrink }`)
 * because only `SHAPE_PROPS` are reported.
 *
 * Parenthesised parts stay in one compound so a functional pseudo-class is not
 * cut at a space. It expects ONE selector, not a group — call
 * `splitSelectorList()` first: a caller doing `group.split(',')` cuts
 * `:not(.a, .b)` before this depth guard can see it, which is the false red that
 * `:not(.settings-item__choice, .gm-setting-desc)` used to produce.
 */
function lastCompound(selector: string): string {
  let depth = 0
  let last = ''
  for (const ch of dropNonSubjectArgs(selector).trim()) {
    if (ch === '(') depth++
    if (ch === ')') depth--
    if (depth === 0 && /[\s>+~]/.test(ch)) {
      last = ''
      continue
    }
    last += ch
  }
  return last
}

/** Class names on a selector's last compound (see `lastCompound`). */
function lastCompoundClasses(selector: string): string[] {
  return [...lastCompound(selector).matchAll(/\.([A-Za-z0-9_-]+)/g)].map((m) => m[1])
}

/**
 * Rules in `css` that re-declare a shared control's shape from a scoped block.
 * Extracted from the test body so the selector parsing can be unit-tested on
 * synthetic CSS instead of only through whatever the repo happens to contain.
 */
function shapeOffenders(css: string, file: string): string[] {
  const offenders: string[] = []
  for (const rule of cssRules(css)) {
    for (const selector of splitSelectorList(rule.selector)) {
      // Only a rule whose subject IS the shared control: a layout-only
      // companion (e.g. `.settings-item__slider-row`) is fine, but any
      // qualifier in front of it (`.a .b`, `.a > .b`, `.b:hover`) still
      // outranks the global single class, so it is the same rule.
      const worn = lastCompoundClasses(selector).filter((c) => SHARED_CONTROLS.includes(c))
      if (!worn.length) continue
      for (const prop of SHAPE_PROPS) {
        if (declaresProp(rule.body, prop)) {
          offenders.push(`${file}: \`${selector}\` re-declares ${prop}`)
        }
      }
    }
  }
  return offenders
}

describe('settings controls are defined once, globally', () => {
  it.each(SHARED_CONTROLS)('.%s is declared in the shared sheet', (cls) => {
    expect(baseRule(componentsCss, cls), `.${cls} must exist in ${SHARED_CSS}`).not.toBeNull()
  })

  it('nothing that wears .settings-item__choice / __switch re-declares its shape', () => {
    // A scoped `.settings-item__switch { width: ... }` would compile to
    // (0,2,0) and silently beat the global rule (0,1,0).
    const offenders: string[] = []
    for (const file of filesWithSharedControls()) {
      offenders.push(...shapeOffenders(stripComments(styleBlocks(readWebFile(file))), file))
    }
    expect(
      offenders,
      `these belong to the shared sheet (${SHARED_CSS}), not a scoped block:\n${offenders.join('\n')}`,
    ).toEqual([])
  })

  it('the third switch copy under .group-panel__switch is gone', () => {
    expect(componentsCss).not.toMatch(/\.group-panel__switch\s*\{/)
    for (const file of readWebDir(SETTINGS_DIR)) {
      if (!file.endsWith('.vue')) continue
      expect(
        readWebFile(`${SETTINGS_DIR}/${file}`),
        `${file} must reuse .settings-item__switch, not its own copy`,
      ).not.toContain('group-panel__switch')
    }
  })
})

describe('settings controls are sized to the .fbtn control height', () => {
  it('the switch is 32x18 with a 14px thumb travelling 14px', () => {
    const sw = baseRule(componentsCss, 'settings-item__switch')!
    expect(px(sw, 'width')).toBe(32)
    expect(px(sw, 'height')).toBe(18)

    const thumb = componentsCss.match(
      /\.settings-item__switch-track::after\s*\{([^}]*)\}/,
    )![1]
    expect(px(thumb, 'width')).toBe(14)
    expect(px(thumb, 'height')).toBe(14)
    // Travel must match width - thumb - 2*gap, or the knob over/undershoots.
    // The offset is a --dp multiple now, so read the design number out of it.
    const checked = componentsCss.match(
      /\.settings-item__switch-input:checked \+ \.settings-item__switch-track::after\s*\{([^}]*)\}/,
    )?.[1] ?? ''
    const travel = Number(
      checked.match(/translateX\(calc\((-?[\d.]+) \* var\(--dp\)\)\)/)?.[1]
      ?? checked.match(/translateX\((-?[\d.]+)px\)/)?.[1],
    )
    expect(travel).toBe(32 - 14 - 2 * 2)
  })

  it('the slider is 100px wide', () => {
    expect(px(baseRule(componentsCss, 'settings-item__slider')!, 'width')).toBe(100)
  })

  it('inputs are 24px tall and stay RECTANGULAR, not pill-shaped', () => {
    // 24px matches the .fbtn button height; --radius-sm keeps a field visually
    // distinct from a clickable pill button. Inputs are single-definition (they
    // were never duplicated), so they live in the component, not the shared
    // sheet — this asserts the size wherever they are declared.
    const input =
      baseRule(componentsCss, 'settings-item__number-input') ??
      baseRule(styleBlocks(readWebFile(`${SETTINGS_DIR}/SettingsItem.vue`)), 'settings-item__number-input')
    expect(input, 'the number-input rule must exist').not.toBeNull()
    expect(px(input!, 'height')).toBe(24)
    expect(input!).toContain('border-radius: var(--radius-sm);')
    expect(input!, 'an input must not use the pill radius').not.toContain('--radius-full')
  })
})

/**
 * Classes that a `type="checkbox"` / `type="radio"` <input> actually wears in
 * this component's template.
 *
 * Why the template and not just the type selector: the rule this guard
 * replaces was `.persona-check { width: 18px; height: 18px }` — a CLASS on a
 * checkbox, which an `input[type="checkbox"]` regex would happily watch come
 * back. Reading the classes off the template closes that hole without
 * hard-coding any one file.
 */
function tickInputClasses(sfc: string): Set<string> {
  const out = new Set<string>()
  for (const m of sfc.matchAll(/<input\b[^>]*>/g)) {
    if (!/\btype=["'](?:checkbox|radio)["']/.test(m[0])) continue
    const cls = m[0].match(/\bclass="([^"]*)"/)?.[1] ?? ''
    for (const c of cls.split(/\s+/)) if (c) out.add(c)
  }
  return out
}

/**
 * Does this selector style a native tick/radio box?
 *
 * Expects ONE selector — `splitSelectorList()` first. `:not(.x)` / `:has(.x)`
 * arguments are dropped, so a rule that merely names the tick box in order to
 * EXCLUDE it is not mistaken for a rule that sizes it.
 *
 * Only the SUBJECT (last compound) counts. Matching any class in the selector
 * made `.settings-item__choice + .settings-item-label { width: 18px }` red —
 * sizing the label BESIDE a tick is legal, and the shape net in the same file
 * already said so, so the two nets disagreed about one selector. A sibling is
 * not the subject.
 */
function targetsTick(selector: string, tickClasses: Set<string>): boolean {
  const subject = lastCompound(selector)
  if (/input\s*\[\s*type\s*=\s*["']?(?:checkbox|radio)/i.test(subject)) return true
  for (const m of subject.matchAll(/\.([A-Za-z0-9_-]+)/g)) {
    if (tickClasses.has(m[1])) return true
  }
  return false
}

/**
 * Rules in `css` that give a native tick/radio its own geometry. Split out of
 * the test body so the parsing can be unit-tested on synthetic CSS.
 */
function tickOffenders(css: string, tickClasses: Set<string>, file: string): string[] {
  const offenders: string[] = []
  for (const rule of cssRules(css)) {
    for (const selector of splitSelectorList(rule.selector)) {
      if (!targetsTick(selector, tickClasses)) continue
      for (const prop of CHOICE_PROPS) {
        if (declaresProp(rule.body, prop)) {
          offenders.push(`${file}: \`${selector}\` re-declares ${prop}`)
        }
      }
    }
  }
  return offenders
}

/**
 * Rules in `css` whose shape matches the shared SWITCH while not wearing its
 * class — i.e. a switch that was renamed instead of shared.
 *
 * Split out of the test body so the group-versus-selector question can be
 * pinned on synthetic CSS.
 */
function proportionOffenders(css: string, switchW: number, switchH: number, file: string): string[] {
  const switchRatio = switchW / switchH
  const offenders: string[] = []
  for (const rule of cssRules(css)) {
    const selectors = splitSelectorList(rule.selector)
    // A control's parts (thumb, tick mark, coloured swatch) are not controls.
    // This exemption belongs to THIS net only: here the subject is by definition
    // some OTHER class, so a `::before` is a decorative part of it. The shape and
    // tick nets report `::before` / `::after` on a shared control on purpose —
    // re-sizing the shared switch's own thumb from a scoped block is exactly the
    // re-declaration they exist to catch, so "the parts are not the control" does
    // not carry over to them.
    //
    // Judge per SELECTOR, not per group, for both halves of this filter.
    // `selectors.every(::before)` let one decorative member launder the whole
    // group: `.a::before, .gm-toggle-redesign { 44x26 }` reported both, so the
    // message accused a `::before` of being a renamed switch.
    //
    // And `some('@')`-style matching over the group let one
    // `:not(.settings-item__switch)` member silence the genuine rename beside it:
    // `.a:not(.settings-item__switch), .gm-toggle-redesign { 44x26 }` came back
    // green, while either half alone was read correctly. The other two nets
    // already decide per selector; this one now agrees.
    //
    // Classes are compared EXACTLY, not with `\b`. `\b` also sits between `h` and
    // `-`, so `.settings-item__switch-legacy { 44x26 }` counted as "it mentions
    // the shared class" and was exempted — while the shape net, which compares
    // class names, did not recognise `__switch-legacy` either. Appending a suffix
    // made a duplicated switch invisible to BOTH nets. `(?![\w-])` is not the fix
    // either: it would red on `.settings-item__switch-track`, which IS shared and
    // IS 44x26 by design. A pure `:not()` member still NAMES the class in its
    // source text, so it stays quiet — the hole closes without re-admitting the
    // false red that stripping `:not()` produced.
    //
    // Known limits, accepted (both need deliberately evasive or invalid CSS, and
    // both were weighed against the cost of the fix):
    //   1. `::before` is judged on the selector TEXT, not on the subject. A
    //      pseudo-element cannot have descendants, so `.a::before .x-toggle
    //      { 44x26 }` is invalid CSS and does not occur; judging `lastCompound(s)`
    //      would be more precise, but nothing valid reaches the difference.
    //   2. the shared-class exemption is a textual MENTION, so an off-subject
    //      member still exempts: `.x-toggle:not(.settings-item__switch)` and
    //      `.settings-item__switch-input + .x-toggle`. Judging the subject
    //      instead would bring back the `:not()` false red above, because
    //      `lastCompound` drops `:not()` arguments and `.a:not(.x)` has subject
    //      `.a`. This is the price of that fix, not an oversight. Live repo: 0.
    const candidates = selectors.filter(
      (s) =>
        !/::?(?:before|after)\b/.test(s) &&
        ![...s.matchAll(/\.([A-Za-z0-9_-]+)/g)].some((m) => SHARED_CONTROLS.includes(m[1])),
    )
    if (!candidates.length) continue
    const w = px(rule.body, 'width')
    const h = px(rule.body, 'height')
    if (Number.isNaN(w) || Number.isNaN(h)) continue
    if (h >= 16 && h <= switchH + 6 && Math.abs(w / h - switchRatio) < switchRatio * 0.05) {
      offenders.push(
        `${file}: \`${candidates.join(', ')}\` is ${w}x${h} — switch proportions; use .settings-item__switch`,
      )
    }
  }
  return offenders
}

describe('native tick boxes are sized once, in the shared sheet', () => {

  it('the scanned set covers the settings panel plus every external wearer', () => {
    // Pins the premise the nets rest on. If this goes red because a page outside
    // `src/components/` now wears a shared control, widen `filesWithSharedControls`
    // (and the comment above it) rather than deleting this test.
    const files = filesWithSharedControls()
    expect(files).toContain(`${SETTINGS_DIR}/SettingsItem.vue`)
    expect(files).toContain('src/components/task/TaskFormPage.vue')
    expect(files).toContain('src/components/chat/GroupSettingsSheet.vue')

    const wearers = vueFilesUnder('src')
      .filter((f) => !f.startsWith('src/components/'))
      // 组件样例库是给开发者看的文档页，不是应用界面：它故意展示
      // `.settings-item__switch` 等原语本身（不是应用里的一行设置），
      // 没有自己的几何声明，不在这两条网的范围内。
      .filter((f) => !f.startsWith('src/gallery/'))
      .filter((f) => /settings-item__(?:switch|choice)/.test(readWebFile(f)))
    expect(
      wearers,
      'a .vue outside src/components/ wears a shared control class — the scan must be widened',
    ).toEqual([])
  })

  it('.settings-item__choice is 16dp, flush at margin 0, themed accent', () => {
    // 16 sits level with the 24dp pill and the 32x18 switch. The UA default was
    // 13px — nobody chose it — and the old shared size was 18.
    const rule = baseRule(componentsCss, 'settings-item__choice')
    expect(rule, `.settings-item__choice must exist in ${SHARED_CSS}`).not.toBeNull()
    expect(px(rule!, 'width')).toBe(16)
    expect(px(rule!, 'height')).toBe(16)
    // Native ticks carry ~3px of UA margin; leaving it in is what made rows
    // drift against their neighbours.
    expect(rule!).toMatch(/(?:^|;)\s*margin:\s*0\s*;/)
    expect(rule!).toContain('accent-color: var(--accent-color);')
    // A hardcoded fallback belongs to no theme and glares in the dark ones.
    expect(rule!, 'no hardcoded accent fallback').not.toMatch(/#[0-9a-f]{3,8}/i)
  })

  it('nothing that wears .settings-item__choice sizes a tick/radio box itself', () => {
    const offenders: string[] = []
    for (const file of filesWithSharedControls()) {
      const sfc = readWebFile(file)
      const tickClasses = tickInputClasses(sfc)
      offenders.push(...tickOffenders(stripComments(styleBlocks(sfc)), tickClasses, file))
    }
    expect(
      offenders,
      `a native checkbox/radio is sized once — \`.settings-item__choice\` in ${SHARED_CSS}, ` +
        `because a scoped rule (0,2,0) silently beats it (0,1,0):\n${offenders.join('\n')}`,
    ).toEqual([])
  })

  it('a disabled switch is dimmed by the shared rule, not by each component', () => {
    expect(componentsCss).toMatch(
      /\.settings-item__switch-input:disabled\s*\+\s*\.settings-item__switch-track\s*\{[^}]*opacity:\s*var\(--opacity-disabled\)/,
    )
  })

  it('the switch puts the keyboard focus ring somewhere visible', () => {
    // The input is a 0x0 transparent proxy, so a native ring is drawn on empty
    // space. Before the controls were shared, `.persona-check` was a real 18dp
    // box and the browser drew its ring for free; without this rule, tabbing to
    // a switch in the persona detail panel gives no feedback at all.
    const rule = componentsCss.match(
      /\.settings-item__switch-input:focus-visible\s*\+\s*\.settings-item__switch-track\s*\{([^}]*)\}/,
    )
    expect(rule, 'the switch track must show the keyboard focus ring').not.toBeNull()
    expect(rule![1]).toMatch(/(?:^|;)\s*outline:\s*calc\(\s*2\s*\*\s*var\(--dp\)\s*\)\s*solid\s+var\(--accent-color\)/)
    expect(rule![1], 'the ring must clear the track, not sit on it').toMatch(/outline-offset:/)
    // :focus (not :focus-visible) would leave a ring after every mouse click.
    expect(rule![0]).toContain(':focus-visible')
  })

  /**
   * The positive half of the tick-box rule, and the one that actually catches a
   * NEW site: the CSS guards above only fire once somebody has re-declared a
   * size, so an `<input type="checkbox">` that simply carries no class picks up
   * the 13px UA default and nothing fails. Reading the templates closes that.
   *
   * Scope: `filesWithSharedControls()` — the settings panel, PLUS any file that
   * already wears a shared control class. Opting into the shared switch and then
   * leaving a naked tick next to it is the same divergence this whole file is
   * about — `TaskFormPage.vue` did exactly that (two 13px UA checkboxes, three
   * radios with their own 14dp rule and a hardcoded `#0066cc` accent fallback)
   * until this rule reached it.
   *
   * Known limits, both deliberate:
   *  - Literal `type="checkbox"` / `type='radio'` are caught (either quote
   *    character). A DYNAMIC type is not: `:type="a ? 'radio' : 'checkbox'"` and
   *    `v-bind:type="kind"` slip through. Note `:type="checkbox"` also matches,
   *    but only because `\b` sits at the colon — that is not evidence that
   *    bindings are covered, so do not read it as one. No native `<input>` in
   *    the repo types itself dynamically today (the dynamic `:type=` sites are
   *    `text`/`password` toggles and `<SettingsItem>` props), so this residual
   *    has no copy — same standing as the hand-drawn tick below.
   *  - A tick drawn by hand with a `div`/`span` matches neither this rule nor
   *    the switch-proportion net.
   */
  it('every native tick/radio in a scanned template wears a shared control class', () => {
    const SHARED = ['settings-item__choice', 'settings-item__switch-input']
    const offenders: string[] = []
    for (const file of filesWithSharedControls()) {
      const sfc = readWebFile(file)
      for (const m of sfc.matchAll(/<input\b[^>]*>/g)) {
        if (!/\btype=["'](?:checkbox|radio)["']/.test(m[0])) continue
        const classes = (m[0].match(/\bclass="([^"]*)"/)?.[1] ?? '').split(/\s+/)
        if (!SHARED.some((c) => classes.includes(c))) {
          const line = sfc.slice(0, m.index).split('\n').length
          offenders.push(`${file}:${line}: \`${m[0].replace(/\s+/g, ' ').trim()}\``)
        }
      }
    }
    expect(
      offenders,
      `a native tick/radio must wear .settings-item__choice (16dp box) or ` +
        `.settings-item__switch-input (32x18 switch). Unclassed, it is the 13px UA default ` +
        `with ~3px of UA margin, and it drifts against every control around it:\n${offenders.join('\n')}`,
    ).toEqual([])
  })

  /**
   * The second net: a copy that renamed BOTH the class and the markup — e.g. a
   * `<span>`-based switch like the retired `.ent-switch` (38x22, own track, own
   * thumb). No template check can recognise that as a switch, but its SHAPE gives
   * it away. Proportions are read from the shared sheet, so this stays right if
   * the switch is ever resized.
   *
   * Only the SWITCH is shape-matched. A 16dp square is not evidence of a
   * checkbox: this repo has four legitimate 18dp squares that are not controls
   * (`.models-check` and `.theme-picker-cell-check` draw a tick, `.vp-slot-index`
   * is a numbered badge, `.appcenter-toggle-icon` is an icon — an `<img>`), and
   * none of them can wear `accent-color`. A renamed tick box that is still an
   * `<input>` is covered by the template rule above and `targetsTick`; one drawn
   * by hand with a `div`/`span` is a KNOWN GAP that neither net sees (accepting
   * that: today there is no such copy, and closing it would mean matching size
   * alone, which re-admits the four squares above).
   */
  it('nothing that wears a shared control re-declares its shape under another name', () => {
    const switchRule = baseRule(componentsCss, 'settings-item__switch')!
    const switchW = px(switchRule, 'width')
    const switchH = px(switchRule, 'height')

    const offenders: string[] = []
    for (const file of filesWithSharedControls()) {
      const css = stripComments(styleBlocks(readWebFile(file)))
      offenders.push(...proportionOffenders(css, switchW, switchH, file))
    }
    expect(
      offenders,
      `a control is not a place to redesign a shared one. Wearing the shared class is what keeps ` +
        `size, colours, disabled dimming and the focus ring in one file:\n${offenders.join('\n')}`,
    ).toEqual([])
  })
})

describe('settings buttons use the shared .fbtn pill', () => {
  it('.settings-item__action no longer owns any geometry', () => {
    // The wallpaper row buttons are `.fbtn` now; a leftover scoped rule here
    // would re-square them without failing anything else.
    const src = readWebFile(`${SETTINGS_DIR}/WallpaperSetting.vue`)
    const rule = baseRule(styleBlocks(src), 'settings-item__action')
    if (rule === null) return // no rule at all is the expected end state
    for (const prop of SHAPE_PROPS) {
      expect(declaresProp(rule, prop), `.settings-item__action must not re-declare ${prop}`).toBe(false)
    }
  })

  it('the wallpaper and editor buttons carry the .fbtn class', () => {
    const wallpaper = readWebFile(`${SETTINGS_DIR}/WallpaperSetting.vue`)
    expect(wallpaper).toMatch(/class="fbtn fbtn-primary settings-item__action"/)
    expect(wallpaper).toMatch(/class="fbtn settings-item__action"/)

    const item = readWebFile(`${SETTINGS_DIR}/SettingsItem.vue`)
    expect(item).toMatch(/class="fbtn fbtn-primary settings-item__editor-confirm"/)
    // The component must load the pill stylesheet itself rather than depend on
    // an ancestor happening to have imported it.
    expect(item).toMatch(/import '@\/assets\/modal-footer-btn\.css'/)
  })
})

/**
 * How the two nets above read a selector. Both are load-bearing guards — a false
 * red is how a guard gets deleted by the next person who hits it — so the parsing
 * is pinned on synthetic CSS here, not only through whatever the repo happens to
 * contain today.
 */
describe('the nets read selector lists by syntax, not by comma', () => {
  const TICKS = new Set(['choice-box'])

  it('a `:not()` list keeps its commas — the rule excludes the control', () => {
    // The false red this pins: `m[1].split(',')` cut this into
    // `.gm-setting-label:not(.settings-item__choice` and `.gm-setting-desc)`,
    // and the first half was reported as styling the tick box.
    const css = '.gm-setting-label:not(.settings-item__choice, .gm-setting-desc) { margin: 0; }'
    expect(shapeOffenders(css, 'x.vue')).toEqual([])
    expect(tickOffenders(css, new Set(['settings-item__choice']), 'x.vue')).toEqual([])
  })

  it('a `:has()` argument is not the subject either', () => {
    expect(shapeOffenders('.row:has(.settings-item__choice) { width: 44px; }', 'x.vue')).toEqual([])
    expect(tickOffenders('.row:has(.choice-box) { width: 18px; }', TICKS, 'x.vue')).toEqual([])
  })

  it('`:is()` / `:where()` arguments ARE the subject — still reported', () => {
    expect(shapeOffenders('.row:is(.settings-item__switch) { width: 44px; }', 'x.vue')).toHaveLength(1)
    expect(tickOffenders('.row:where(.choice-box) { height: 18px; }', TICKS, 'x.vue')).toHaveLength(1)
  })

  it('a qualified subject behind `:not()` is still caught', () => {
    // Dropping `:not()` arguments must not drop the part that matters.
    expect(shapeOffenders('.a:not(.b) .settings-item__choice { margin: 0; }', 'x.vue')).toHaveLength(1)
    expect(tickOffenders('.a:not(.b) .choice-box { width: 18px; }', TICKS, 'x.vue')).toHaveLength(1)
  })

  it('a comma inside an attribute value is one selector', () => {
    expect(shapeOffenders('.a[data-k="x,y"] .settings-item__choice { width: 18px; }', 'x.vue'))
      .toHaveLength(1)
  })

  it('a `)` inside a `:not()` argument does not end the argument early', () => {
    // The scan that drops `:not()` must track quotes exactly like
    // `splitSelectorList` does, or it stops at the `)` in the attribute value and
    // leaves `"], .settings-item__choice)` behind as if THAT were the subject.
    const css = '.x:not([data-t=")"], .settings-item__choice) { margin: 0; }'
    expect(shapeOffenders(css, 'x.vue')).toEqual([])
    expect(tickOffenders(css, new Set(['settings-item__choice']), 'x.vue')).toEqual([])
  })

  it('a SIBLING of the tick box is not the tick box', () => {
    // Both nets must answer the same thing for one selector. Sizing the label
    // next to a tick is legal; the shape net already said so, and the tick net
    // used to red on it because it matched any class in the selector.
    const css = '.settings-item__choice + .settings-item-label { width: 18px; }'
    expect(shapeOffenders(css, 'x.vue')).toEqual([])
    expect(tickOffenders(css, new Set(['settings-item__choice']), 'x.vue')).toEqual([])
    // ... while the tick box as the subject is still reported.
    expect(tickOffenders('.settings-item-label + .settings-item__choice { width: 18px; }',
      new Set(['settings-item__choice']), 'x.vue')).toHaveLength(1)
  })

  it('a group with a `:not()` member does not launder the real rename beside it', () => {
    // Per-selector judgement. `some()` over the group meant the `:not()` member
    // silenced the genuine rename in the same rule.
    const mixed = '.a:not(.settings-item__switch), .gm-toggle-redesign { width: 44px; height: 26px; }'
    expect(proportionOffenders(mixed, 44, 26, 'x.vue')).toHaveLength(1)
    expect(proportionOffenders(mixed, 44, 26, 'x.vue')[0]).toContain('.gm-toggle-redesign')
    // The pure `:not()` half stays quiet — closing the hole must not re-admit the
    // false red that stripping `:not()` produced.
    expect(proportionOffenders('.a:not(.settings-item__switch) { width: 44px; height: 26px; }', 44, 26, 'x.vue'))
      .toEqual([])
  })

  it('a class that only LOOKS like a shared one is a rename, not a mention', () => {
    // `\b` sits between `h` and `-`, so `.settings-item__switch-legacy` counted as
    // "mentioning the shared class" here — while the shape net, which compares
    // class names, did not recognise `__switch-legacy` either. Appending a suffix
    // made a duplicated switch invisible to BOTH nets.
    for (const cls of ['settings-item__switch-legacy', 'settings-item__choice-x']) {
      const css = `.${cls} { width: 44px; height: 26px; }`
      expect(proportionOffenders(css, 44, 26, 'x.vue'), `.${cls} must be reported`).toHaveLength(1)
    }
    // `(?![\w-])` would be the wrong fix: these two ARE shared (the track is
    // 44x26 by design, the input is the transparent proxy), so a lookahead reds
    // on them. The shape net polices both of them instead.
    for (const cls of ['settings-item__switch-track', 'settings-item__switch-input']) {
      expect(proportionOffenders(`.${cls} { width: 44px; height: 26px; }`, 44, 26, 'x.vue'), cls).toEqual([])
    }
    // ... and the transparent proxy's geometry is now someone's job, not nobody's.
    expect(shapeOffenders('.settings-item__switch-input { width: 44px; }', 'x.vue')).toHaveLength(1)
  })

  it('a decorative member does not launder the rename beside it, and is not accused', () => {
    // Group-level `every()` meant one `::before` member silenced nothing but
    // did get REPORTED, so the message accused a decorative part of being a
    // renamed switch. Both halves are per selector now.
    const mixed = '.a::before, .gm-toggle-redesign { width: 44px; height: 26px; }'
    const offenders = proportionOffenders(mixed, 44, 26, 'x.vue')
    expect(offenders).toHaveLength(1)
    expect(offenders[0]).toContain('.gm-toggle-redesign')
    expect(offenders[0]).not.toContain('::before')
    // A rule that is only parts stays quiet, and so does the `:after` spelling.
    expect(proportionOffenders('.a::before, .b::after { width: 44px; height: 26px; }', 44, 26, 'x.vue'))
      .toEqual([])
  })
})

/**
 * The rule bodies the nets read, not only the selectors.
 *
 * Three ways to write the same override used to come back silent: putting it in
 * a conditional at-rule, spelling it as a longhand, or moving the scale factor
 * instead of the number.
 */
describe('the nets read rule bodies wherever they are written', () => {
  it('a rule inside `@media` / `@supports` / `@layer` / nesting is still a rule', () => {
    // The FIRST rule in the block used to be eaten by the at-rule prelude: the
    // opening `{` was read as the rule's own brace, so the prelude
    // `@media (max-width: 720px)` became the "selector" and the body swallowed
    // `.settings-item__choice { width: … }`. Order-dependent blindness.
    const media = '@media (max-width: 720px) { .settings-item__choice { width: 18px; } }'
    expect(shapeOffenders(media, 'x.vue')).toHaveLength(1)
    expect(tickOffenders(media, new Set(['settings-item__choice']), 'x.vue')).toHaveLength(1)
    // Both rules in the block, not just the second one.
    const twoRules =
      '@media (max-width: 720px) { .settings-item__choice { width: 18px; } .settings-item__switch { height: 26px; } }'
    expect(shapeOffenders(twoRules, 'x.vue')).toHaveLength(2)

    expect(shapeOffenders('@supports (display: grid) { .settings-item__choice { margin: 0; } }', 'x.vue'))
      .toHaveLength(1)
    expect(shapeOffenders('@layer comp { .settings-item__choice { margin: 0; } }', 'x.vue')).toHaveLength(1)
    // CSS nesting: the inner selector's subject is still the control.
    expect(shapeOffenders('.gm-setting { .settings-item__choice { margin: 0; } }', 'x.vue')).toHaveLength(1)
  })

  it('at-rule and nesting parsing does not invent offenders', () => {
    expect(shapeOffenders('@import url("a.css");\n.row { margin: 0; }', 'x.vue')).toEqual([])
    // Animation frames are not controls, and a `%` selector must not become one.
    expect(
      proportionOffenders('@keyframes pulse { 50% { width: 44px; height: 26px; } }', 44, 26, 'x.vue'),
    ).toEqual([])
    expect(baseRule('@media (hover: hover) { .c { margin: 0; } } .c { width: 18px; }', 'c')).toContain('width')
  })

  it('a declaration before a nested rule does not hide the nested rule', () => {
    // The `;` that ends a declaration is the same `;` that ends an at-statement.
    // Gating the prelude reset on `startsWith('@')` left `margin: 0; .c` as the
    // "selector", so an exact-selector reader found nothing and the nested
    // control was invisible — and the message quoted the parent's declaration.
    expect(baseRule('.a { margin: 0; .c { width: 1px } }', 'c')).toContain('width')
    // Same thing with the styling in front, which is how it would really be
    // written, and through the net that consumes the selector text.
    const offenders = shapeOffenders('.a { position: relative; .settings-item__choice { margin: 0 } }', 'x.vue')
    expect(offenders).toHaveLength(1)
    expect(offenders[0]).toContain('`.settings-item__choice`')
    expect(offenders[0]).not.toContain('position')
    // Two declarations, and two nested rules after them.
    expect(shapeOffenders('.a { position: relative; z-index: 1; .settings-item__choice { margin: 0 } .settings-item__switch { height: 26px } }', 'x.vue'))
      .toHaveLength(2)
    // A quoted `;` is not a declaration boundary: the selector survives intact.
    expect(shapeOffenders('[data-k="a;b"] .settings-item__choice { width: 18px; }', 'x.vue')).toHaveLength(1)
  })

  it('a declaration before a nested at-rule leaves no declaration in the selector', () => {
    // Conditional blocks are reached by recursing into the mis-read block, so the
    // COUNT of offenders is the same with or without the unconditional `;` — this
    // half pins coverage, not the gate. What the gate changes is the ADDRESS the
    // message quotes, pinned below on the `&` spelling.
    for (const head of [
      '@media (max-width: 720px)',
      '@supports (display: grid)',
      '@container (min-width: 400px)',
    ]) {
      const css = `.foo { display: flex; ${head} { .settings-item__choice { margin: 0 } } }`
      expect(shapeOffenders(css, 'x.vue'), head).toHaveLength(1)
    }
    // The selector must be the one that was written. Before the gate was
    // unconditional this came back as `display: flex; & .settings-item__choice`,
    // i.e. a declaration quoted as part of a selector that exists nowhere.
    const amped = shapeOffenders('.foo { display: flex; & .settings-item__choice { margin: 0 } }', 'x.vue')
    expect(amped).toHaveLength(1)
    expect(amped[0]).toContain('`& .settings-item__choice`')
    expect(amped[0]).not.toContain('display')
    // Two declarations in front of two conditional blocks: both, not just the last.
    expect(
      shapeOffenders(
        '.foo { display: flex; gap: 4px; @media (max-width: 720px) { .settings-item__choice { margin: 0 } } @media (min-width: 721px) { .settings-item__switch { height: 26px } } }',
        'x.vue',
      ),
    ).toHaveLength(2)
  })

  it('a longhand is the same override as the shorthand', () => {
    const FILE = 'x.vue'
    const TICK = new Set(['choice-box'])
    const cases: [string, string][] = [
      ['margin-top', 'calc(2 * var(--dp))'],
      ['margin-left', '0'],
      ['padding-left', '4px'],
      ['padding-bottom', 'calc(2 * var(--dp))'],
      ['max-height', 'calc(16 * var(--dp))'],
      ['min-width', '0'],
      ['max-width', '44px'],
      ['aspect-ratio', '44 / 26'],
      ['border-top-left-radius', 'var(--radius-sm)'],
      ['accent-color', '#0066cc'],
      // The logical spellings of the same box. Covering half the map meant the
      // other half was a silent green.
      ['inline-size', '44px'],
      ['block-size', '26px'],
      ['min-inline-size', '0'],
      ['max-block-size', 'calc(16 * var(--dp))'],
      ['border-start-start-radius', 'var(--radius-sm)'],
      ['border-end-end-radius', 'var(--radius-sm)'],
    ]
    for (const [prop, value] of cases) {
      const css = `.settings-item__choice { ${prop}: ${value}; }`
      expect(shapeOffenders(css, FILE), `${prop} must be reported`).toHaveLength(1)
    }
    for (const prop of ['margin-top', 'margin-left', 'max-height', 'min-width']) {
      const css = `.choice-box { ${prop}: 4px; }`
      expect(tickOffenders(css, TICK, FILE), `tick ${prop} must be reported`).toHaveLength(1)
    }
  })

  it('the proportion net reads the logical size names too', () => {
    // `px()` accepted only the physical spelling, so once `PROP_ALIASES` learned
    // `inline-size` the two nets disagreed about the SAME rule: the shape net
    // reported `.x { inline-size: 44px; block-size: 26px }` while the net that
    // actually measures a switch measured nothing and stayed green. Half a map
    // again, one reader later — closed on the measuring side.
    const FILE = 'x.vue'
    for (const body of [
      'inline-size: 44px; block-size: 26px;',
      'inline-size: calc(44 * var(--dp)); block-size: calc(26 * var(--dp));',
      // Only one axis logical: the physical `height` was silently ignored too.
      'inline-size: 44px; height: 26px;',
    ]) {
      expect(proportionOffenders(`.x-toggle { ${body} }`, 44, 26, FILE), body).toHaveLength(1)
    }
    // A constraint is not a size, so `min-` / `max-` stay out of `SIZE_ALIASES`:
    // letting them in would make declaration ORDER decide what got measured.
    expect(proportionOffenders('.x-toggle { max-width: 20px; width: 44px; height: 26px; }', 44, 26, FILE))
      .toHaveLength(1)
    expect(proportionOffenders('.x-toggle { max-inline-size: 20px; block-size: 26px; }', 44, 26, FILE))
      .toEqual([])
  })

  it('the longhand matching does not spill over to other properties', () => {
    // `height` must not match `line-height`, `padding` must not match
    // `scroll-padding`, and a layout-only companion stays green.
    expect(shapeOffenders('.settings-item__choice { line-height: 18px; display: flex; }', 'x.vue')).toEqual([])
    expect(shapeOffenders('.settings-item__slider-row { scroll-padding: 0; }', 'x.vue')).toEqual([])
    expect(shapeOffenders('.gm-setting-label { margin-left: 8px; }', 'x.vue')).toEqual([])
    // `inline-size` is a VALUE there (a containment axis), not a property, so the
    // logical width alias must not read it as one.
    expect(shapeOffenders('.settings-item__choice { container-type: inline-size; }', 'x.vue')).toEqual([])
    // `border-width` is a stroke thickness, not a control's size: deliberately
    // outside the alias map, pinned here so nobody "completes" the map with it.
    expect(shapeOffenders('.settings-item__choice { border-width: 1px; }', 'x.vue')).toEqual([])
    expect(shapeOffenders('.settings-item__choice { border-top-width: 2px; }', 'x.vue')).toEqual([])
  })

  it('a quoted brace in a declaration does not end the block', () => {
    // `blockDecls` counts braces, so `content: "}"` closed the depth early and
    // every declaration after it was unreachable — the `width` below was silent.
    // It tracks quotes now, exactly like `matchingBrace`.
    expect(shapeOffenders('.settings-item__choice::before { content: "}"; width: 18px; }', 'x.vue'))
      .toHaveLength(1)
    expect(shapeOffenders(".settings-item__choice::before { content: '{'; margin: 0; }", 'x.vue'))
      .toHaveLength(1)
  })
})

// Long per-agent lists (skills, MCP servers) are capped and scroll inside the
// card, so the page does not grow without bound. One shared class keeps the two
// lists from drifting to different heights.
describe('settings scroll list', () => {
  it('caps the height and scrolls inside', () => {
    const match = componentsCss.match(/\.settings-scroll-list\s*\{([^}]*)\}/)
    expect(match).not.toBeNull()
    const body = match![1]
    expect(body).toContain('max-height: calc(360 * var(--dp))')
    expect(body).toContain('overflow-y: auto')
    expect(body).toContain('overscroll-behavior: contain')
  })
})
