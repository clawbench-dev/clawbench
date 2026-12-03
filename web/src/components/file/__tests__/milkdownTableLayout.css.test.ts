import { describe, expect, it } from 'vitest'
import { readFileSync } from 'fs'
import { resolve } from 'path'

/**
 * Table rows in the visual editor must be as tight as in the preview.
 *
 * ProseMirror wraps every cell's text in a <p>, and the shared reading styles
 * give every <p> a `margin-bottom: 1em`. The preview's cells hold raw text, so
 * the same table was about 1em taller per row inside the editor — the "why is
 * every row so tall" regression. jsdom has no layout engine, so this pins the
 * declaration in the component's style block (same pattern as
 * dockedPaneStacking.css.test.ts).
 */
describe('Milkdown editor table cells must not inherit paragraph margins', () => {
    const source = readFileSync(resolve(__dirname, '../MilkdownEditor.vue'), 'utf8')

    it('zeroes the paragraph margin inside cells', () => {
        const rule = source.match(
            /\.md-editor-host \.ProseMirror th p,\s*\.md-editor-host \.ProseMirror td p\s*\{([^}]*)\}/,
        )
        expect(rule, 'cell paragraph rule must exist').not.toBeNull()
        expect(rule![1]).toMatch(/margin:\s*0/)
    })

    it('keeps a gap between multiple paragraphs in one cell', () => {
        const rule = source.match(
            /\.md-editor-host \.ProseMirror th p \+ p,\s*\.md-editor-host \.ProseMirror td p \+ p\s*\{([^}]*)\}/,
        )
        expect(rule, 'paragraph gap rule must exist').not.toBeNull()
        expect(rule![1]).toMatch(/margin-top:\s*0\.5em/)
    })
})
