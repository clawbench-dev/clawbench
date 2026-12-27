import { describe, it, expect } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Guard: the chat header's session title + rename pencil is ONE button, same
 * pattern as the workflow canvas name button (WorkflowCanvas.vue .wf-name-btn):
 * title text and a 12dp pencil inside the same clickable row, hover/focus adds a
 * 1px border + light fill, and the pencil sits right after the text (not pushed
 * to the right edge).
 *
 * App.vue is the whole application and has no mount test, and the icon is a
 * component tag rather than a literal in the bundle, so this is asserted at the
 * source level (same approach as dragDropHighlightScope.test.ts).
 */
describe('chat title bar rename button', () => {
  const APP = 'src/App.vue'
  const CANVAS = 'src/components/workflow/WorkflowCanvas.vue'

  /** Slice the `.chat-title-bar` block out of the template so the assertions
   *  cannot accidentally match a button elsewhere in App.vue. The title bar is
   *  immediately followed by the chat TabPanel, which bounds the slice. */
  function titleBarBlock(src: string): string {
    const open = src.indexOf('<div class="chat-title-bar">')
    expect(open, '.chat-title-bar must exist').toBeGreaterThan(-1)
    const close = src.indexOf('<TabPanel class="chat-tab-panel"', open)
    expect(close, '.chat-title-bar must be followed by the chat TabPanel').toBeGreaterThan(open)
    return src.slice(open, close)
  }

  /** The single title+pencil button block. */
  function nameButtonBlock(src: string): string {
    const block = titleBarBlock(src)
    const start = block.indexOf('class="chat-title-name-btn"')
    expect(start, '.chat-title-name-btn must exist').toBeGreaterThan(-1)
    const btnStart = block.lastIndexOf('<button', start)
    const btnEnd = block.indexOf('</button>', start)
    expect(btnStart).toBeGreaterThan(-1)
    expect(btnEnd).toBeGreaterThan(start)
    return block.slice(btnStart, btnEnd)
  }

  it('renders a rename button in the chat title bar', () => {
    const block = titleBarBlock(readWebFile(APP))

    expect(block).toContain('data-action="rename-session"')
    expect(block).toContain('class="chat-title-name-btn"')
  })

  it('wires the button to the existing rename handler', () => {
    const block = nameButtonBlock(readWebFile(APP))

    expect(block).toContain('@click="handleRenameSession"')
  })

  it('puts the title text and the 12dp pencil in the same button, text first', () => {
    const src = readWebFile(APP)
    const block = nameButtonBlock(src)

    // Same icon and size as the workflow name button.
    expect(block).toContain('<Pencil :size="12" />')
    const textAt = block.indexOf('class="chat-title-name-text"')
    const pencilAt = block.indexOf('<Pencil')
    expect(textAt, 'the title text must be inside the button').toBeGreaterThan(-1)
    expect(pencilAt, 'the pencil must be inside the button').toBeGreaterThan(textAt)
    // No separate pencil-only button left behind.
    expect(titleBarBlock(src)).not.toContain('chat-title-edit-btn')
    // …and the icon must actually be imported, or the template fails to render.
    expect(src).toMatch(/import\s*\{[^}]*\bPencil\b[^}]*\}\s*from\s*'lucide-vue-next'/)
  })

  it('uses the same tooltip key as the workflow rename affordance', () => {
    const src = readWebFile(APP)
    const block = nameButtonBlock(src)

    expect(block).toContain(':title="t(\'chat.sessionRename.tooltip\')"')
    expect(readWebFile(CANVAS)).toContain("t('workflow.list.renamePrompt')")
  })

  it('only shows the button when a session is selected', () => {
    const block = nameButtonBlock(readWebFile(APP))

    // Hidden during a session switch too: the title it acts on is a skeleton
    // at that point, so the affordance would target nothing. Workflow run
    // sessions get the same button (the backend allows renaming them).
    expect(block).toContain('v-if="sessionIdentity.currentSessionId.value && !switching"')
  })

  describe('workflow-style sizing and hover', () => {
    /** A rule's declarations, up to its first closing brace. */
    function rule(src: string, selector: string): string {
      const start = src.indexOf(selector + ' {')
      expect(start, `${selector} rule must exist`).toBeGreaterThan(-1)
      const end = src.indexOf('}', start)
      expect(end).toBeGreaterThan(start)
      return src.slice(start, end)
    }

    it('sizes the button to its content with an 80dp floor', () => {
      const decls = rule(readWebFile(APP), '.chat-title-name-btn')

      expect(decls).toMatch(/flex:\s*0 1 auto/)
      expect(decls).toMatch(/min-width:\s*calc\(80 \* var\(--dp\)\)/)
      expect(decls).not.toContain('margin-left: auto')
    })

    it('keeps the pencil unshrinkable while the title text is the part that truncates', () => {
      const src = readWebFile(APP)
      const text = rule(src, '.chat-title-name-text')

      expect(text).toContain('text-overflow: ellipsis')
      expect(text).toMatch(/min-width:\s*0/)
      // The pencil svg must never be squashed.
      expect(src).toMatch(/\.chat-title-name-btn\s*>\s*svg\s*\{[^}]*flex:\s*none/)
    })

    it('uses the workflow hover treatment: border + light fill, no underline or colour change', () => {
      const src = readWebFile(APP)
      const hover = src.indexOf('.chat-title-name-btn:hover')

      expect(hover, 'hover rule must exist').toBeGreaterThan(-1)
      const end = src.indexOf('}', hover)
      const decl = src.slice(hover, end)
      expect(decl).toContain('border-color: var(--border-color)')
      expect(decl).toContain('color-mix(in srgb, var(--text-primary) 10%, var(--bg-secondary))')
      expect(decl).not.toContain('text-decoration')
      // The old clickable-title underline / accent colour hover is gone.
      expect(src).not.toContain('bs-header-title-editable')
    })

    it('shows the border + fill on keyboard focus too', () => {
      const src = readWebFile(APP)
      const focus = src.indexOf('.chat-title-name-btn:focus-visible')

      expect(focus, 'focus-visible rule must exist').toBeGreaterThan(-1)
      const end = src.indexOf('}', focus)
      const decl = src.slice(focus, end)
      expect(decl).toContain('border-color: var(--border-color)')
      expect(decl).toContain('color-mix(')
      expect(decl).toContain('outline')
    })

    it('matches the workflow name button metrics (sm font, 4px gap, 3/2 padding)', () => {
      const chat = rule(readWebFile(APP), '.chat-title-name-btn')
      const workflow = rule(readWebFile(CANVAS), '.wf-name-btn')

      for (const decl of ['gap: 4px', 'font-size: var(--font-size-sm)', 'font-weight: var(--font-weight-medium)',
        'padding: calc(3 * var(--dp)) var(--space-2)', 'border: 1px solid transparent']) {
        expect(workflow, `workflow rule must contain ${decl}`).toContain(decl)
        expect(chat, `chat rule must contain ${decl}`).toContain(decl)
      }
    })
  })
})
