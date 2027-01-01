import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Guard: the composer's two most-used actions — session list and create session
 * — are labelled PILLS beside the icon row, not icons inside it.
 *
 * Why this exists: both actions used to be two more identical grey icons in the
 * middle of a twelve-button row. Nothing on screen said which one opens the
 * session list and which one creates a session; on a phone there is no hover,
 * so only the glyph was left. They are now lifted out of the ActionBar into
 * pills with a visible label (desktop) and a tinted, larger tap target
 * (coarse pointers).
 *
 * The assertions below are source contracts (jsdom has no CSS engine and the
 * component's mount suite mocks the sidebar composable), each pinning one half
 * of the agreed design:
 *   1. the pills sit OUTSIDE the ActionBar — the bar holds icon buttons only;
 *   2. the create pill is the accent one, the session pill neutral;
 *   3. the session-list pill hides while the pinned sidebar is on screen;
 *   4. desktop shows the label, a coarse pointer hides it and squares the pill;
 *   5. the pill fill is declared AFTER `.chat-action-btn` (source order);
 *   6. both pills keep their accessible name and their actions.
 */
describe('composer primary pills: session list + create session', () => {
  const BAR = readWebFile('src/components/chat/ChatInputBar.vue')
  // Template + scoped styles only: the trailing non-scoped <style> block holds
  // the quick-send menu styles.
  const scoped = BAR.slice(0, BAR.lastIndexOf('<style>'))
  const css = scoped.slice(scoped.indexOf('<style')).replace(/\/\*[\s\S]*?\*\//g, '')
  const template = scoped.slice(0, scoped.indexOf('<script'))
  // The session-list pill is the shared SessionListPill component (the workflow
  // run footer mounts the same one), so its markup and its neutral fill /
  // unread dot / running sweep live there.
  const PILL = readWebFile('src/components/chat/SessionListPill.vue')
  const pillCss = PILL.slice(PILL.indexOf('<style')).replace(/\/\*[\s\S]*?\*\//g, '')
  const pillTemplate = PILL.slice(0, PILL.indexOf('<script'))

  /** The `<ActionBar …>…</ActionBar>` block (the icon row). */
  function actionBarBlock(src: string): string {
    const m = src.match(/<ActionBar\b[\s\S]*?<\/ActionBar>/)
    expect(m, 'the composer must keep its ActionBar').not.toBeNull()
    return m![0]
  }

  /** The opening tag of the pill carrying `marker`, sliced to its `>`. */
  function pillTag(src: string, marker: string): string {
    const at = src.indexOf(marker)
    expect(at, `pill ${marker} must exist`).toBeGreaterThan(-1)
    const start = src.lastIndexOf('<button', at)
    const end = src.indexOf('>', at)
    expect(start).toBeGreaterThan(-1)
    return src.slice(start, end + 1)
  }

  /** The whole `<button …>…</button>` block of the pill carrying `marker`. */
  function pillBlock(src: string, marker: string): string {
    const at = src.indexOf(marker)
    expect(at, `pill ${marker} must exist`).toBeGreaterThan(-1)
    const start = src.lastIndexOf('<button', at)
    const end = src.indexOf('</button>', at)
    expect(start).toBeGreaterThan(-1)
    expect(end).toBeGreaterThan(at)
    return src.slice(start, end + '</button>'.length)
  }

  it('lifts both pills out of the ActionBar (the bar stays icon-only)', () => {
    const bar = actionBarBlock(template)
    expect(bar, 'the session pill must not live inside the icon row').not.toContain('data-action="session"')
    expect(bar, 'the create pill must not live inside the icon row').not.toContain('data-action="create-session"')

    const wrapper = template.indexOf('class="chat-composer-actions"')
    expect(wrapper, 'the pills and the bar share one row container').toBeGreaterThan(-1)
    expect(wrapper, 'the pill group must precede the icon row').toBeLessThan(template.indexOf('<ActionBar'))
    expect(template).toContain('class="chat-primary-actions"')
    // The session pill is the shared component, mounted in that pill group.
    const group = template.slice(template.indexOf('class="chat-primary-actions"'), template.indexOf('<ActionBar'))
    expect(group).toContain('<SessionListPill')
    expect(group).toContain(":chat-unread-count=\"chatUnreadCount\"")
    expect(group).toContain(":chat-running=\"chatRunning\"")
  })

  it('gives the create pill the accent fill and the session pill the neutral one', () => {
    expect(pillTag(template, 'data-action="create-session"')).toContain('chat-primary-pill--create')
    expect(pillTag(pillTemplate, 'data-action="session"')).not.toContain('chat-primary-pill--create')
    expect(pillTag(pillTemplate, 'data-action="session"')).toContain('chat-primary-pill')

    // The accent recipe: accent text on a 12% accent tint (the same one
    // `.ab button.is-primary` uses for every other header's create entry).
    const create = css.match(/\.chat-primary-pill--create\s*\{([^}]*)\}/)
    expect(create, '.chat-primary-pill--create must be declared').not.toBeNull()
    expect(create![1]).toMatch(/background:\s*color-mix\(in srgb,\s*var\(--accent-color\)\s*12%/)
    expect(create![1]).toMatch(/color:\s*var\(--accent-color\)/)

    // The neutral one (the shared SessionListPill) mixes --text-primary into the
    // surface (red line 4: a fixed background step is invisible in 15 of 36 themes).
    const neutral = pillCss.match(/(?:^|\n)\.chat-primary-pill\s*\{([^}]*)\}/)
    expect(neutral, '.chat-primary-pill must be declared').not.toBeNull()
    expect(neutral![1]).toMatch(/background:\s*color-mix\(in srgb,\s*var\(--text-primary\)\s*8%/)
  })

  it('hides the session-list pill while the pinned sidebar is on screen', () => {
    expect(pillTag(pillTemplate, 'data-action="session"')).toContain('v-if="!sessionListPinned"')

    // The predicate: wide layout AND the sidebar open. Narrow screens have no
    // pinned sidebar (they use the drawer), so the pill stays there.
    const src = PILL.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\/\/[^\n]*/g, '')
    expect(src).toContain('const sessionSidebar = useSessionSidebar()')
    expect(src).toMatch(
      /const sessionListPinned = computed\(\(\) => isWideScreen\.value && sessionSidebar\.open\.value\)/,
    )
  })

  it('shows the label on desktop and drops it on a coarse pointer', () => {
    expect(pillBlock(pillTemplate, 'data-action="session"')).toContain('chat-primary-pill-label')
    expect(pillBlock(template, 'data-action="create-session"')).toContain('chat-primary-pill-label')

    const coarse = css.match(/@media \(pointer: coarse\)\s*\{([\s\S]*?)\n\}/)
    expect(coarse, 'a coarse-pointer block must exist for the phone layout').not.toBeNull()
    expect(coarse![1]).toMatch(/\.chat-primary-pill-label\s*\{\s*display:\s*none;?\s*\}/)
    // The tap target stays the row's height: an earlier 34dp square grew the
    // composer row from 30dp to 42dp and read as "the input bar got taller".
    // What carries the difference on a phone is the fill, not the size.
    expect(coarse![1]).toMatch(/\.chat-primary-pill\s*\{[^}]*padding:\s*calc\(5 \* var\(--dp\)\)/)
    expect(coarse![1], 'the phone pill must not grow the row height').not.toMatch(/height:\s*calc\(/)
    expect(css, 'the pill must not add a pseudo-element hit area').not.toMatch(
      /\.chat-primary-pill::(?:before|after)/,
    )
    // The shared session pill follows the same coarse-pointer contract.
    const pillCoarse = pillCss.match(/@media \(pointer: coarse\)\s*\{([\s\S]*?)\n\}/)
    expect(pillCoarse, 'the shared pill needs its coarse-pointer block').not.toBeNull()
    expect(pillCoarse![1]).toMatch(/\.chat-primary-pill-label\s*\{\s*display:\s*none;?\s*\}/)
    // …with one opt-out: a host with room (the workflow run footer) passes
    // `show-label` and keeps the desktop label on touch screens too.
    expect(pillCoarse![1]).toMatch(/\.chat-primary-pill--labeled\s+\.chat-primary-pill-label\s*\{\s*display:\s*inline;?\s*\}/)
    expect(pillBlock(pillTemplate, 'data-action="session"')).toContain("'chat-primary-pill--labeled': showLabel")
    expect(pillCss, 'the shared pill must not add a pseudo-element hit area').not.toMatch(
      /\.chat-primary-pill::(?:before|after)/,
    )
  })

  it('draws both pills as rounded rectangles on desktop and phone alike', () => {
    // Same shape on both input types: the pills sit right beside the ActionBar's
    // square icon buttons, and a capsule read as a different control family.
    for (const sheet of [css, pillCss]) {
      const base = sheet.match(/(?:^|\n)\.chat-primary-pill\s*\{([^}]*)\}/)
      expect(base, '.chat-primary-pill must be declared').not.toBeNull()
      expect(base![1]).toMatch(/border-radius:\s*var\(--radius-sm\)/)
      expect(sheet, 'the pill must not be a capsule').not.toMatch(
        /\.chat-primary-pill[^{]*\{[^}]*border-radius:\s*var\(--radius-full\)/,
      )

      // The coarse-pointer block must NOT re-declare a different radius: one
      // declaration on the base rule is what keeps desktop and phone identical.
      const coarse = sheet.match(/@media \(pointer: coarse\)\s*\{([\s\S]*?)\n\}/)
      expect(coarse).not.toBeNull()
      expect(coarse![1]).not.toMatch(/border-radius:/)
    }
  })

  it('matches the .fbtn--lg geometry when the bottom bar asks for the large pill', () => {
    // 底栏里会话列表胶囊与「查看快照」「无人值守」并排，那两颗是 `.fbtn--lg`
    // （28dp / 13dp 字 / 12dp 左右内边距）。尺寸要对齐，填充仍是自己的中性款。
    const lg = pillCss.match(/\.chat-primary-pill--lg\s*\{([^}]*)\}/)
    expect(lg, '.chat-primary-pill--lg must be declared').not.toBeNull()
    expect(lg![1]).toMatch(/height:\s*calc\(28 \* var\(--dp\)\)/)
    expect(lg![1]).toMatch(/padding:\s*0 var\(--space-6\)/)
    expect(lg![1]).toMatch(/font-size:\s*var\(--font-size-md\)/)
    // 填充色不在这里重声明：风格照旧（中性款那条规则管着）。
    expect(lg![1]).not.toMatch(/background:/)

    const fbtn = readWebFile('src/assets/modal-footer-btn.css').match(/\.fbtn--lg\s*\{([^}]*)\}/)
    expect(fbtn, '.fbtn--lg must exist').not.toBeNull()
    for (const decl of ['height: calc(28 * var(--dp));', 'padding: 0 var(--space-6);', 'font-size: var(--font-size-md);']) {
      expect(fbtn![1].replace(/\s+/g, ' ')).toContain(decl)
      expect(lg![1].replace(/\s+/g, ' ')).toContain(decl)
    }
    // 模板里按 size 切类，只有大档才有这颗类。
    expect(pillTemplate).toContain("'chat-primary-pill--lg': size === 'lg'")
  })

  it('declares the pill fill AFTER the base .chat-action-btn rule', () => {
    // The pills carry `.chat-action-btn` for the row's geometry; an equally
    // specific fill rule placed before it would lose on source order and the
    // pills would render transparent (measured in the browser).
    const base = css.indexOf('\n.chat-action-btn {')
    const fill = css.indexOf('\n.chat-primary-pill {')
    expect(base, '.chat-action-btn base rule must exist').toBeGreaterThan(-1)
    expect(fill, '.chat-primary-pill fill rule must exist').toBeGreaterThan(-1)
    expect(fill, 'the fill must come after the geometry it overrides').toBeGreaterThan(base)
  })

  it('keeps an accessible name and the original actions on both pills', () => {
    const session = pillBlock(pillTemplate, 'data-action="session"')
    expect(session).toContain(":title=\"t('chat.actions.actionSession')\"")
    expect(session).toContain(":aria-label=\"t('chat.actions.actionSession')\"")
    // The shared component emits `open`; the composer wires it to the same
    // event it emitted before.
    expect(session).toContain('@click="emit(\'open\')"')
    expect(template).toContain('@open="$emit(\'open-session-tab\', \'sessions\')"')
    // The unread dot / running sweep states ride the same button.
    expect(session).toMatch(/'has-unread':\s*chatUnreadCount > 0/)
    expect(session).toMatch(/'has-running':\s*chatRunning/)

    const create = pillBlock(template, 'data-action="create-session"')
    expect(create).toContain(":title=\"t('chat.actions.actionCreate')\"")
    expect(create).toContain(":aria-label=\"t('chat.actions.actionCreate')\"")
    expect(create).toContain('@click="handleCreateClick"')
    expect(create).toContain('@contextmenu.prevent="emit(\'create-session\')"')
  })

  it('names the label text from the existing chat.actions keys in both locales', () => {
    for (const locale of ['zh', 'en']) {
      const src = readWebFile(`src/i18n/locales/${locale}.ts`)
      for (const key of ['actionSession', 'actionCreate']) {
        expect(src, `chat.actions.${key} missing in ${locale}`).toMatch(new RegExp(`^\\s*${key}:`, 'm'))
      }
    }
  })
})
