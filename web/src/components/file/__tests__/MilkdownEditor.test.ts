import { describe, expect, it, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { editorViewCtx } from '@milkdown/kit/core'
import { TextSelection } from '@milkdown/kit/prose/state'
import MilkdownEditor from '../MilkdownEditor.vue'

// The double-click handler asks for the new source through the shared dialog;
// resolving it here is the only way to drive that path without mounting it.
const { promptMock } = vi.hoisted(() => ({ promptMock: vi.fn(async (): Promise<string | null> => null) }))

vi.mock('@/composables/useDialog', async (importOriginal) => {
    const actual = await importOriginal<typeof import('@/composables/useDialog')>()
    return { ...actual, useDialog: () => ({ ...actual.useDialog(), prompt: promptMock }) }
})

const i18n = createI18n({
    legacy: false,
    locale: 'en',
    messages: {
        en: {
            file: {
                editor: {
                    save: 'Save',
                    cancel: 'Cancel',
                    undo: 'Undo',
                    redo: 'Redo',
                    exitEdit: 'Exit edit',
                    confirmExit: 'Save changes?',
                    dontSave: "Don't save",
                    table: {
                        insert: 'Insert table',
                        row: 'Row',
                        col: 'Column',
                        rowAbove: 'Insert row above',
                        rowBelow: 'Insert row below',
                        deleteRow: 'Delete row',
                        colLeft: 'Insert column left',
                        colRight: 'Insert column right',
                        deleteCol: 'Delete column',
                        alignLeft: 'Align left',
                        alignCenter: 'Align center',
                        alignRight: 'Align right',
                        deleteTable: 'Delete table',
                    },
                    format: {
                        bold: 'Bold',
                        italic: 'Italic',
                        strikethrough: 'Strikethrough',
                        code: 'Inline code',
                        link: 'Link',
                        linkPrompt: 'Link URL',
                    },
                },
            },
            common: { cancel: 'Cancel', confirm: 'Confirm' },
        },
    },
})

function mountEditor(content: string, file: Record<string, unknown> | null = null) {
    return mount(MilkdownEditor, {
        props: { content, file },
        global: { plugins: [i18n] },
    })
}

/** The editor is created asynchronously in onMounted. */
async function waitForEditor(wrapper: ReturnType<typeof mount>) {
    for (let i = 0; i < 40; i++) {
        await flushPromises()
        if (wrapper.find('.ProseMirror').exists()) return
    }
    throw new Error('Milkdown editor did not mount')
}

describe('MilkdownEditor', () => {
    beforeEach(() => {
        document.body.innerHTML = ''
    })
    afterEach(() => {
        document.body.innerHTML = ''
    })

    it('renders the markdown as an editable document', async () => {
        const wrapper = mountEditor('# 标题\n\n- 第一项\n- 第二项\n')
        await waitForEditor(wrapper)

        const prose = wrapper.find('.ProseMirror')
        expect(prose.exists()).toBe(true)
        expect(prose.attributes('contenteditable')).toBe('true')
        expect(wrapper.text()).toContain('标题')
        expect(wrapper.text()).toContain('第一项')

        wrapper.unmount()
    })

    it('stamps heading anchor ids so the TOC can jump to them', async () => {
        const wrapper = mountEditor('# 标题\n\n## 小节\n\n## 小节\n\n### !!!\n')
        await waitForEditor(wrapper)

        const ids = wrapper
            .findAll('.ProseMirror h1, .ProseMirror h2, .ProseMirror h3')
            .map((el) => el.attributes('id'))
        // Same slug + `-2` dedupe as the rendered preview; a heading whose text
        // slugifies to nothing still gets a usable anchor.
        expect(ids).toEqual(['标题', '小节', '小节-2', 'heading-1'])

        wrapper.unmount()
    })

    it('exposes its file path on the host so the TOC can scope to this file', async () => {
        const wrapper = mountEditor('# Title\n', { path: '/docs/notes.md' })
        await waitForEditor(wrapper)

        expect(wrapper.find('.md-editor-host').attributes('data-file-path')).toBe('/docs/notes.md')

        wrapper.unmount()
    })

    it('starts clean and serializes the document back to markdown', async () => {
        const source = '# Title\n\nSome **bold** text.\n'
        const wrapper = mountEditor(source)
        await waitForEditor(wrapper)

        expect(wrapper.vm.isDirty()).toBe(false)
        const value = wrapper.vm.getValue()
        expect(value).toContain('# Title')
        expect(value).toContain('**bold**')

        wrapper.unmount()
    })

    it('exits immediately when nothing changed', async () => {
        const wrapper = mountEditor('# Title\n')
        await waitForEditor(wrapper)

        const exited = await wrapper.vm.handleExit()
        expect(exited).toBe(true)
        expect(wrapper.emitted('exitEdit')).toBeTruthy()

        wrapper.unmount()
    })

    it('starts clean even when the serializer rewrites the source formatting', async () => {
        // Milkdown pads table columns and escapes `_` inside cells. The editor
        // must treat that normalization as the baseline, otherwise opening such
        // a file looks like "unsaved changes" before the user touched anything.
        const source = '| 列一 | 列二 |\n|---|---|\n| a_b | >10 |\n'
        const wrapper = mountEditor(source)
        await waitForEditor(wrapper)

        expect(wrapper.vm.getValue()).not.toBe(source)
        expect(wrapper.vm.isDirty()).toBe(false)

        wrapper.unmount()
    })

    it('adopts an external content change instead of ignoring it', async () => {
        // The file was rewritten on disk (or the user accepted the "reload?"
        // prompt). Keeping the stale buffer would let the next save overwrite
        // the new text, so the editor must take the new document.
        const wrapper = mountEditor('# 旧标题\n')
        await waitForEditor(wrapper)

        await wrapper.setProps({ content: '# 新标题\n\n外部改动\n' })
        await flushPromises()

        expect(wrapper.text()).toContain('外部改动')
        expect(wrapper.vm.getValue()).toContain('# 新标题')
        expect(wrapper.vm.isDirty()).toBe(false)

        wrapper.unmount()
    })

    it('rewrites a relative image src to a served URL without touching the document', async () => {
        const source = '# Title\n\n![shot](screenshots/a.png)\n'
        const wrapper = mountEditor(source, { name: 'app.md', path: 'docs/user-guide/app.md' })
        await waitForEditor(wrapper)

        // ProseMirror adds its own invisible separator <img>; target ours.
        const img = wrapper.find('.ProseMirror img.md-editor-image')
        expect(img.exists()).toBe(true)
        expect(img.attributes('src')).toMatch(/^\/api\/fs\/raw\/docs\/user-guide\/screenshots\/a\.png\?t=/)
        // The markdown must still carry the original relative path.
        expect(wrapper.vm.getValue()).toContain('![shot](screenshots/a.png)')

        wrapper.unmount()
    })

    it('renders inline and display formulas and keeps their source', async () => {
        const source = '行内 $a_1 + b_2$ 公式\n\n$$\n\\int_0^1 x^2 dx\n$$\n'
        const wrapper = mountEditor(source)
        await waitForEditor(wrapper)

        expect(wrapper.findAll('.ProseMirror .katex').length).toBeGreaterThan(0)
        expect(wrapper.find('.ProseMirror .md-math-inline').exists()).toBe(true)
        expect(wrapper.find('.ProseMirror .md-math-block').exists()).toBe(true)

        const value = wrapper.vm.getValue()
        expect(value).toContain('$a_1 + b_2$')
        expect(value).toContain('\\int_0^1 x^2 dx')

        wrapper.unmount()
    })

    it('renders a raw HTML block in place instead of showing its tags', async () => {
        // A README hero image: `<p align="center">` only exists to centre the
        // image, which has no markdown spelling — so it must render, not read
        // as literal tags, and it must survive the round trip byte-for-byte.
        const source = '# Title\n\n<p align="center">\n  <img src="docs/hero.png" alt="hero" width="960">\n</p>\n'
        const wrapper = mountEditor(source, { name: 'README.md', path: 'README.md' })
        await waitForEditor(wrapper)

        const block = wrapper.find('.ProseMirror .md-html-block')
        expect(block.exists()).toBe(true)
        expect(block.find('p').attributes('align')).toBe('center')
        const img = block.find('img')
        expect(img.attributes('src')).toMatch(/^\/api\/fs\/raw\/docs\/hero\.png\?t=/)
        expect(img.attributes('alt')).toBe('hero')
        // The tags themselves must not be visible as text.
        expect(wrapper.text()).not.toContain('<p align="center">')
        // Rendering is presentation only: the source is untouched.
        expect(wrapper.vm.getValue()).toBe(source)

        wrapper.unmount()
    })

    it('keeps inline HTML as literal text', async () => {
        // Inline tags arrive as separate atoms; rendering half a tag paints
        // nothing, so those keep showing their source.
        const wrapper = mountEditor('前 <b>粗</b> 后\n')
        await waitForEditor(wrapper)

        expect(wrapper.find('.ProseMirror .md-html-block').exists()).toBe(false)
        expect(wrapper.find('.ProseMirror').text()).toContain('<b>粗</b>')

        wrapper.unmount()
    })

    it('edits a rendered HTML block through the double-click prompt', async () => {
        const source = '<p align="center"><img src="a.png"></p>\n'
        promptMock.mockResolvedValueOnce('<div class="note">替换</div>')
        const wrapper = mountEditor(source, { name: 'a.md', path: 'a.md' })
        await waitForEditor(wrapper)

        await wrapper.find('.ProseMirror .md-html-block').trigger('dblclick')
        await flushPromises()

        expect(promptMock).toHaveBeenCalledWith(expect.any(String), expect.objectContaining({ value: source.trim() }))
        expect(wrapper.vm.getValue()).toContain('<div class="note">替换</div>')
        expect(wrapper.find('.ProseMirror .md-html-block').exists()).toBe(true)

        wrapper.unmount()
    })

    it('leaves the block alone when the prompt is cancelled', async () => {
        const source = '<p align="center"><img src="a.png"></p>\n'
        promptMock.mockResolvedValueOnce(null)
        const wrapper = mountEditor(source, { name: 'a.md', path: 'a.md' })
        await waitForEditor(wrapper)

        await wrapper.find('.ProseMirror .md-html-block').trigger('dblclick')
        await flushPromises()

        expect(wrapper.vm.getValue()).toBe(source)

        wrapper.unmount()
    })

    it('colours a fenced code block with the shared highlight classes', async () => {
        const source = '```js\nconst answer = 42\n```\n'
        const wrapper = mountEditor(source)
        await waitForEditor(wrapper)

        const code = wrapper.find('.ProseMirror .md-code-block code')
        expect(code.exists()).toBe(true)
        // Decorations are computed when the editor state is created.
        expect(code.findAll('span[class*="hljs-"]').length).toBeGreaterThan(0)
        // The document still holds plain text (decorations never rewrite it).
        expect(wrapper.vm.getValue()).toContain('const answer = 42')

        wrapper.unmount()
    })

    it('keeps a mermaid fence editable and mounts a preview slot for it', async () => {
        const source = '```mermaid\ngraph TD\n  A --> B\n```\n'
        const wrapper = mountEditor(source)
        await waitForEditor(wrapper)

        expect(wrapper.find('.ProseMirror .md-code-block .md-code-preview').exists()).toBe(true)
        expect(wrapper.find('.ProseMirror .md-code-block pre code').text()).toContain('graph TD')
        expect(wrapper.vm.getValue()).toContain('```mermaid')

        // The preview slot is revealed after the debounce, even if the diagram
        // itself cannot be measured in jsdom (the util paints its own card).
        // Poll instead of sleeping: a fixed delay is timing-dependent on CI.
        await vi.waitFor(
            () => {
                expect(wrapper.find('.ProseMirror .md-code-preview').attributes('hidden')).toBeUndefined()
            },
            { timeout: 3000, interval: 50 },
        )

        wrapper.unmount()
    })
})

/** The live ProseMirror view: the bars' commands act on it, not on the DOM. */
function editorView(wrapper: ReturnType<typeof mount>) {
    return wrapper.vm.getEditor().ctx.get(editorViewCtx)
}

/** Put the caret inside the cell at [row, col]; row 0 is the header row. */
function caretInCell(wrapper: ReturnType<typeof mount>, row: number, col: number) {
    const view = editorView(wrapper)
    const cells = wrapper.findAll('.ProseMirror table tr')[row].findAll('th, td')
    // posAtDOM lands on the cell's content start; +1 steps inside its paragraph.
    const pos = view.posAtDOM(cells[col].element, 0) + 1
    view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, pos)))
    return view
}

/** A bar button found by its tooltip, which survives icon-only layouts. */
function barButton(wrapper: ReturnType<typeof mount>, bar: string, title: string) {
    return wrapper.findAll(`${bar} .md-bar-btn`).find((btn) => btn.attributes('title') === title)
}

const TABLE = '| 名称 | 数量 |\n|---|---|\n| 苹果 | 3 |\n| 香蕉 | 5 |\n'

describe('MilkdownEditor table controls', () => {
    beforeEach(() => {
        document.body.innerHTML = ''
    })
    afterEach(() => {
        document.body.innerHTML = ''
    })

    it('shows the table bar only while the caret is inside a table', async () => {
        const wrapper = mountEditor(`# 标题\n\n${TABLE}`)
        await waitForEditor(wrapper)

        expect(wrapper.find('.md-table-bar').exists()).toBe(false)

        caretInCell(wrapper, 1, 0)
        await flushPromises()
        expect(wrapper.find('.md-table-bar').exists()).toBe(true)

        // Moving the caret into the heading leaves the table: the bar goes away.
        const view = editorView(wrapper)
        view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, 1)))
        await flushPromises()
        expect(wrapper.find('.md-table-bar').exists()).toBe(false)

        wrapper.unmount()
    })

    it('deletes the row under the caret and keeps the header', async () => {
        const wrapper = mountEditor(TABLE)
        await waitForEditor(wrapper)

        caretInCell(wrapper, 1, 0) // 苹果
        await flushPromises()
        barButton(wrapper, '.md-table-bar', 'Delete row')!.trigger('click')
        await flushPromises()

        const value = wrapper.vm.getValue()
        expect(value).not.toContain('苹果')
        expect(value).toContain('香蕉')
        expect(value).toContain('名称')

        wrapper.unmount()
    })

    it('disables deleting the header row and the last body row', async () => {
        const wrapper = mountEditor('| A | B |\n|---|---|\n| 1 | 2 |\n')
        await waitForEditor(wrapper)

        caretInCell(wrapper, 0, 0) // header
        await flushPromises()
        expect(barButton(wrapper, '.md-table-bar', 'Delete row')!.attributes('disabled')).toBeDefined()

        caretInCell(wrapper, 1, 0) // the only body row
        await flushPromises()
        expect(barButton(wrapper, '.md-table-bar', 'Delete row')!.attributes('disabled')).toBeDefined()

        wrapper.unmount()
    })

    it('inserts a row below the caret and above a body row', async () => {
        const wrapper = mountEditor(TABLE)
        await waitForEditor(wrapper)

        caretInCell(wrapper, 1, 0)
        await flushPromises()
        barButton(wrapper, '.md-table-bar', 'Insert row below')!.trigger('click')
        await flushPromises()
        expect(wrapper.findAll('.ProseMirror table tr').length).toBe(4)

        caretInCell(wrapper, 2, 0)
        await flushPromises()
        barButton(wrapper, '.md-table-bar', 'Insert row above')!.trigger('click')
        await flushPromises()
        expect(wrapper.findAll('.ProseMirror table tr').length).toBe(5)
        // The header row is still first: "above" never lands in front of it.
        expect(wrapper.find('.ProseMirror table tr').attributes('data-is-header')).toBe('true')

        wrapper.unmount()
    })

    it('deletes a column and writes the column alignment into the delimiter row', async () => {
        const wrapper = mountEditor(TABLE)
        await waitForEditor(wrapper)

        caretInCell(wrapper, 1, 0)
        await flushPromises()
        barButton(wrapper, '.md-table-bar', 'Delete column')!.trigger('click')
        await flushPromises()
        expect(wrapper.findAll('.ProseMirror table tr')[0].findAll('th, td').length).toBe(1)
        expect(wrapper.vm.getValue()).not.toContain('名称')
        // A one-column table cannot lose another column.
        expect(barButton(wrapper, '.md-table-bar', 'Delete column')!.attributes('disabled')).toBeDefined()

        caretInCell(wrapper, 1, 0)
        await flushPromises()
        barButton(wrapper, '.md-table-bar', 'Align center')!.trigger('click')
        await flushPromises()
        expect(wrapper.vm.getValue()).toContain(':-:')

        wrapper.unmount()
    })

    it('formats a text selection from the inline bar', async () => {
        const wrapper = mountEditor('Hello world\n')
        await waitForEditor(wrapper)

        const view = editorView(wrapper)
        view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, 1, 6)))
        await flushPromises()
        expect(wrapper.find('.md-format-bar').exists()).toBe(true)

        barButton(wrapper, '.md-format-bar', 'Bold')!.trigger('click')
        await flushPromises()
        expect(wrapper.vm.getValue()).toContain('**Hello** world')

        wrapper.unmount()
    })

    it('renders the bottom action row as shared icon buttons with 14px glyphs', async () => {
        const wrapper = mountEditor('段落\n')
        await waitForEditor(wrapper)

        const buttons = wrapper.findAll('.code-editor-actions button')
        expect(buttons.length).toBeGreaterThan(0)
        for (const btn of buttons) {
            expect(btn.classes()).toContain('icon-btn')
            expect(btn.classes()).not.toContain('editor-btn')
            const svg = btn.find('svg')
            expect(svg.exists()).toBe(true)
            expect(svg.attributes('width')).toBe('14')
            expect(svg.attributes('height')).toBe('14')
        }

        wrapper.unmount()
    })

    it('inserts a table from the editor toolbar', async () => {
        const wrapper = mountEditor('段落\n')
        await waitForEditor(wrapper)

        const button = wrapper.find('.code-editor-actions button[title="Insert table"]')
        expect(button.attributes('disabled')).toBeUndefined()
        button.trigger('click')
        await flushPromises()

        expect(wrapper.findAll('.ProseMirror table tr').length).toBe(3)
        expect(wrapper.vm.getValue()).toContain('| :- |')

        wrapper.unmount()
    })

    it('disables table insertion inside a cell, where it would split the table', async () => {
        const wrapper = mountEditor(TABLE)
        await waitForEditor(wrapper)

        caretInCell(wrapper, 1, 0)
        await flushPromises()

        const button = wrapper.find('.code-editor-actions button[title="Insert table"]')
        expect(button.attributes('disabled')).toBeDefined()
        // Clicking anyway must not touch the document.
        button.trigger('click')
        await flushPromises()
        expect(wrapper.findAll('.ProseMirror table').length).toBe(1)

        wrapper.unmount()
    })
})
