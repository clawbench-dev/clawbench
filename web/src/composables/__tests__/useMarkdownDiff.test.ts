import { describe, expect, it, vi, afterEach } from 'vitest'
import { extractBlocks, computeMarkdownDiff, computeCharDiff, offscreenExtractBlocks, charDiffToLines, contentToDiffLines, contentToDiffLinesWithCtx, diffContentLines, isDiffBlock, extractBlockElements, computeCodeDiffMarkers, diffMarkers, diffDrawerVisible, diffDrawer, diffDrawerMarker, diffOldContent, diffOldFilePath, openDiffDrawer, closeDiffDrawer, clearDiffMarkers } from '@/composables/useMarkdownDiff'
import { onTabSwitch, resetTabDrawerState } from '@/composables/useTabDrawer'
import { _setWideScreenForTest, resetWideScreenState } from '@/composables/useWideScreenLayout'

// Tripwire around `diff.diffArrays`: every call is forwarded to the real
// implementation; the spy only records how many whole-file diffs ran.
const diffCalls = vi.hoisted(() => ({ fullFile: 0 }))
vi.mock('diff', async (importOriginal) => {
  const actual = await importOriginal<typeof import('diff')>()
  return {
    ...actual,
    diffArrays: (a: any, b: any, opts?: any) => {
      if (Array.isArray(a) && Array.isArray(b) && a.length === 600 && b.length === 600) {
        diffCalls.fullFile++
      }
      return actual.diffArrays(a, b, opts)
    },
  }
})

// Mock globals for renderMarkdown
vi.mock('@/utils/globals', () => ({
  marked: {
    parse: (s: string) => {
      // Minimal markdown→HTML for testing
      return s
        .replace(/^### (.+)$/gm, '<h3>$1</h3>')
        .replace(/^## (.+)$/gm, '<h2>$1</h2>')
        .replace(/^# (.+)$/gm, '<h1>$1</h1>')
        .replace(/^> (.+)$/gm, '<blockquote><p>$1</p></blockquote>')
        .replace(/^- (.+)$/gm, '<li>$1</li>')
        .replace(/```mermaid\n([\s\S]*?)```/g, '<pre class="mermaid">$1</pre>')
        .replace(/```\n?([\s\S]*?)```/g, '<pre><code>$1</code></pre>')
        .replace(/\*\*(.+?)\*\*/g, '<strong>$1</strong>')
        .replace(/\*(.+?)\*/g, '<em>$1</em>')
        .replace(/^(?!<[hupobl])/gm, (m) => m.trim() ? `<p>${m}</p>` : m)
    },
  },
  katex: { renderToString: vi.fn((math: string, opts: any) => opts?.displayMode ? `<div class="katex-display"><span class="katex">${math}</span></div>` : `<span class="katex">${math}</span>`) },
  mermaid: { render: vi.fn() },
  DOMPurify: { sanitize: (html: string) => html },
}))

vi.mock('@/utils/html', () => ({
  escapeHtml: (s: string) => s,
}))

// Helper: create a DOM element from HTML string
function htmlToElement(html: string): Element {
  const doc = new DOMParser().parseFromString(html, 'text/html')
  return doc.body
}

describe('extractBlocks', () => {
  it('extracts top-level block elements', () => {
    const el = htmlToElement('<h1>Title</h1><p>Paragraph 1</p><p>Paragraph 2</p>')
    const blocks = extractBlocks(el)
    expect(blocks).toHaveLength(3)
    expect(blocks[0].tag).toBe('H1')
    expect(blocks[1].tag).toBe('P')
    expect(blocks[2].tag).toBe('P')
  })

  it('recurses into LI elements', () => {
    const el = htmlToElement('<ul><li>Item 1</li><li>Item 2</li></ul>')
    const blocks = extractBlocks(el)
    // UL is not a block tag, so it recurses inside → finds LI elements
    expect(blocks).toHaveLength(2)
    expect(blocks[0].tag).toBe('LI')
    expect(blocks[0].textContent).toBe('Item 1')
    expect(blocks[1].tag).toBe('LI')
  })

  it('recurses into BLOCKQUOTE elements', () => {
    const el = htmlToElement('<blockquote><p>Quoted</p></blockquote>')
    const blocks = extractBlocks(el)
    // BLOCKQUOTE is a block, then recurse finds P inside
    expect(blocks).toHaveLength(2)
    expect(blocks[0].tag).toBe('BLOCKQUOTE')
    expect(blocks[1].tag).toBe('P')
  })

  it('detects div.table-wrap as a block', () => {
    const el = htmlToElement('<div class="table-wrap"><table><tr><td>cell</td></tr></table></div>')
    const blocks = extractBlocks(el)
    expect(blocks).toHaveLength(1)
    expect(blocks[0].tag).toBe('DIV')
  })

  it('detects div.mermaid as a block', () => {
    const el = htmlToElement('<div class="mermaid" data-mermaid="graph TD">svg content</div>')
    const blocks = extractBlocks(el)
    expect(blocks).toHaveLength(1)
    expect(blocks[0].tag).toBe('DIV')
    expect(blocks[0].mermaidSource).toBe('graph TD')
  })

  it('uses textContent for PRE blocks', () => {
    const el = htmlToElement('<pre><code class="hljs">const x = 1;</code></pre>')
    const blocks = extractBlocks(el)
    expect(blocks).toHaveLength(1)
    expect(blocks[0].tag).toBe('PRE')
    // innerHTML should be textContent (not the hljs markup)
    expect(blocks[0].innerHTML).toBe('const x = 1;')
  })

  it('does NOT treat generic DIVs as blocks', () => {
    const el = htmlToElement('<div><p>Inside div</p></div>')
    const blocks = extractBlocks(el)
    // Generic DIV is not a block, recurse to find P
    expect(blocks).toHaveLength(1)
    expect(blocks[0].tag).toBe('P')
  })

  it('skips non-block children and recurses', () => {
    const el = htmlToElement('<section><h1>Title</h1><span>inline</span><p>Text</p></section>')
    const blocks = extractBlocks(el)
    expect(blocks).toHaveLength(2)
    expect(blocks[0].tag).toBe('H1')
    expect(blocks[1].tag).toBe('P')
  })

  it('detects katex-display as a block', () => {
    const el = htmlToElement('<div class="katex-display">formula</div>')
    const blocks = extractBlocks(el)
    expect(blocks).toHaveLength(1)
    expect(blocks[0].tag).toBe('DIV')
  })
})

describe('computeMarkdownDiff', () => {
  it('detects added blocks', () => {
    const oldBlocks = [
      { tag: 'H1', textContent: 'Title', ownText: 'Title', innerHTML: 'Title', selector: ':scope' },
    ]
    const newBlocks = [
      { tag: 'H1', textContent: 'Title', ownText: 'Title', innerHTML: 'Title', selector: ':scope' },
      { tag: 'P', textContent: 'New paragraph', ownText: 'New paragraph', innerHTML: 'New paragraph', selector: ':scope' },
    ]
    const result = computeMarkdownDiff(oldBlocks, newBlocks)
    expect(result.hasChanges).toBe(true)
    expect(result.markers).toHaveLength(1)
    expect(result.markers[0].type).toBe('added')
    expect(result.markers[0].label).toBe('+')
  })

  it('detects deleted blocks', () => {
    const oldBlocks = [
      { tag: 'H1', textContent: 'Title', ownText: 'Title', innerHTML: 'Title', selector: ':scope' },
      { tag: 'P', textContent: 'Paragraph', ownText: 'Paragraph', innerHTML: 'Paragraph', selector: ':scope' },
    ]
    const newBlocks = [
      { tag: 'H1', textContent: 'Title', ownText: 'Title', innerHTML: 'Title', selector: ':scope' },
    ]
    const result = computeMarkdownDiff(oldBlocks, newBlocks)
    expect(result.hasChanges).toBe(true)
    expect(result.markers).toHaveLength(1)
    expect(result.markers[0].type).toBe('deleted')
  })

  it('merges multiple consecutive deleted blocks into one marker', () => {
    const oldBlocks = [
      { tag: 'H1', textContent: 'Title', ownText: 'Title', innerHTML: 'Title', selector: ':scope' },
      { tag: 'P', textContent: 'Para 1', ownText: 'Para 1', innerHTML: 'Para 1', selector: ':scope' },
      { tag: 'P', textContent: 'Para 2', ownText: 'Para 2', innerHTML: 'Para 2', selector: ':scope' },
      { tag: 'P', textContent: 'Para 3', ownText: 'Para 3', innerHTML: 'Para 3', selector: ':scope' },
    ]
    const newBlocks = [
      { tag: 'H1', textContent: 'Title', ownText: 'Title', innerHTML: 'Title', selector: ':scope' },
    ]
    const result = computeMarkdownDiff(oldBlocks, newBlocks)
    expect(result.hasChanges).toBe(true)
    // Should produce ONE merged deleted marker, not three
    expect(result.markers).toHaveLength(1)
    expect(result.markers[0].type).toBe('deleted')
    // The merged marker should contain all three paragraphs in diffLines
    const marker = result.markers[0]
    expect(marker.diffLines).toBeTruthy()
    const delLines = marker.diffLines!.filter(l => l.type === 'del')
    expect(delLines.length).toBe(3)
    expect(delLines[0].content).toBe('Para 1')
    expect(delLines[1].content).toBe('Para 2')
    expect(delLines[2].content).toBe('Para 3')
  })

  it('merges extra deleted blocks in modified pair into one marker', () => {
    // 3 old blocks replaced by 1 new block → 1 modified + 2 merged deleted
    const oldBlocks = [
      { tag: 'P', textContent: 'Line 1', ownText: 'Line 1', innerHTML: 'Line 1', selector: ':scope' },
      { tag: 'P', textContent: 'Line 2', ownText: 'Line 2', innerHTML: 'Line 2', selector: ':scope' },
      { tag: 'P', textContent: 'Line 3', ownText: 'Line 3', innerHTML: 'Line 3', selector: ':scope' },
    ]
    const newBlocks = [
      { tag: 'P', textContent: 'Line 1 changed', ownText: 'Line 1 changed', innerHTML: 'Line 1 changed', selector: ':scope' },
    ]
    const result = computeMarkdownDiff(oldBlocks, newBlocks)
    expect(result.hasChanges).toBe(true)
    const modified = result.markers.filter(m => m.type === 'modified')
    const deleted = result.markers.filter(m => m.type === 'deleted')
    expect(modified).toHaveLength(1)
    expect(deleted).toHaveLength(1)
    // The merged deleted marker should contain Line 2 and Line 3
    const delMarker = deleted[0]
    expect(delMarker.diffLines).toBeTruthy()
    const delLines = delMarker.diffLines!.filter(l => l.type === 'del')
    expect(delLines.length).toBe(2)
    expect(delLines[0].content).toBe('Line 2')
    expect(delLines[1].content).toBe('Line 3')
  })

  it('gives unique IDs to deleted markers from different positions', () => {
    const oldBlocks = [
      { tag: 'H1', textContent: 'Title', ownText: 'Title', innerHTML: 'Title', selector: ':scope' },
      { tag: 'P', textContent: 'Para A', ownText: 'Para A', innerHTML: 'Para A', selector: ':scope' },
      { tag: 'P', textContent: 'Para B', ownText: 'Para B', innerHTML: 'Para B', selector: ':scope' },
    ]
    const newBlocks = [
      { tag: 'H1', textContent: 'Title', ownText: 'Title', innerHTML: 'Title', selector: ':scope' },
    ]
    const result = computeMarkdownDiff(oldBlocks, newBlocks)
    // One merged marker, but its ID should be unique (contain old index)
    expect(result.markers).toHaveLength(1)
    expect(result.markers[0].id).toContain('old')
  })

  it('detects modified blocks', () => {
    const oldBlocks = [
      { tag: 'P', textContent: 'Hello world', ownText: 'Hello world', innerHTML: 'Hello world', selector: ':scope' },
    ]
    const newBlocks = [
      { tag: 'P', textContent: 'Hello universe', ownText: 'Hello universe', innerHTML: 'Hello universe', selector: ':scope' },
    ]
    const result = computeMarkdownDiff(oldBlocks, newBlocks)
    expect(result.hasChanges).toBe(true)
    expect(result.markers).toHaveLength(1)
    expect(result.markers[0].type).toBe('modified')
    expect(result.markers[0].charDiff).toBeTruthy()
  })

  it('returns no changes for identical blocks', () => {
    const blocks = [
      { tag: 'H1', textContent: 'Title', ownText: 'Title', innerHTML: 'Title', selector: ':scope' },
    ]
    const result = computeMarkdownDiff(blocks, blocks)
    expect(result.hasChanges).toBe(false)
    expect(result.markers).toHaveLength(0)
  })

  it('handles empty old blocks (all added)', () => {
    const newBlocks = [
      { tag: 'P', textContent: 'New', ownText: 'New', innerHTML: 'New', selector: ':scope' },
    ]
    const result = computeMarkdownDiff([], newBlocks)
    expect(result.hasChanges).toBe(true)
    expect(result.markers).toHaveLength(1)
    expect(result.markers[0].type).toBe('added')
  })

  it('handles empty new blocks (all deleted)', () => {
    const oldBlocks = [
      { tag: 'P', textContent: 'Old', ownText: 'Old', innerHTML: 'Old', selector: ':scope' },
    ]
    const result = computeMarkdownDiff(oldBlocks, [])
    expect(result.hasChanges).toBe(true)
    expect(result.markers).toHaveLength(1)
    expect(result.markers[0].type).toBe('deleted')
  })

  it('skips marker when innerHTML changes but textContent is identical', () => {
    // Formatting-only changes (e.g. <strong> removed) produce no visible
    // content change, so no marker should appear.
    const oldBlocks = [
      { tag: 'P', textContent: 'bold text', ownText: 'bold text', innerHTML: '<strong>bold</strong> text', selector: ':scope' },
    ]
    const newBlocks = [
      { tag: 'P', textContent: 'bold text', ownText: 'bold text', innerHTML: 'bold text', selector: ':scope' },
    ]
    const result = computeMarkdownDiff(oldBlocks, newBlocks)
    expect(result.hasChanges).toBe(false)
    expect(result.markers).toHaveLength(0)
  })

  it('uses textContent for PRE block diff', () => {
    const oldBlocks = [
      { tag: 'PRE', textContent: 'const x = 1;', ownText: 'const x = 1;', innerHTML: 'const x = 1;', selector: ':scope' },
    ]
    const newBlocks = [
      { tag: 'PRE', textContent: 'const x = 2;', ownText: 'const x = 2;', innerHTML: 'const x = 2;', selector: ':scope' },
    ]
    const result = computeMarkdownDiff(oldBlocks, newBlocks)
    expect(result.hasChanges).toBe(true)
    expect(result.markers[0].type).toBe('modified')
  })
})

describe('computeCharDiff', () => {
  it('produces char-level diff', () => {
    const result = computeCharDiff('hello world', 'hello universe')
    expect(result.oldText).toBe('hello world')
    expect(result.newText).toBe('hello universe')
    expect(result.changes.length).toBeGreaterThan(0)
    // Verify the diff captures the change: old text and new text are different
    const fullOld = result.changes.filter(c => c.removed).map(c => c.value).join('')
    const fullNew = result.changes.filter(c => c.added).map(c => c.value).join('')
    expect(fullOld).toBeTruthy()
    expect(fullNew).toBeTruthy()
  })
})

describe('offscreenExtractBlocks', () => {
  it('simulates mermaid transformation', () => {
    const content = '# Title\n\n```mermaid\ngraph TD\n  A-->B\n```'
    const blocks = offscreenExtractBlocks(content)
    // Should find H1 and a DIV.mermaid (not PRE.mermaid)
    expect(blocks.length).toBeGreaterThanOrEqual(1)
    const mermaidBlock = blocks.find(b => b.tag === 'DIV' && b.mermaidSource !== undefined)
    expect(mermaidBlock).toBeTruthy()
    expect(mermaidBlock!.mermaidSource).toContain('graph TD')
  })

  it('renders KaTeX in offscreen to match MarkdownPreview live DOM', () => {
    // KaTeX display math ($$...$$) IS rendered in offscreen extraction
    // (skipEnhancements=true only skips path annotations, not KaTeX),
    // so offscreen rendering SHOULD produce div.katex-display blocks.
    // This ensures block indices align with MarkdownPreview's live DOM.
    const content = '# Title\n\nSome text\n\n$$x^2$$\n\nMore text'
    const blocks = offscreenExtractBlocks(content)
    // Should have katex-display block (KaTeX is rendered)
    const katexBlocks = blocks.filter(b => b.tag === 'DIV' && b.innerHTML?.includes('katex'))
    expect(katexBlocks.length).toBeGreaterThan(0)
    // Should still find the title block
    expect(blocks.some(b => b.tag === 'H1')).toBe(true)
  })
})

describe('charDiffToLines', () => {
  it('converts CharDiff to DiffLine[] with correct line numbers', () => {
    const charDiff = computeCharDiff('hello world', 'hello universe')
    const lines = charDiffToLines(charDiff)
    expect(lines.length).toBeGreaterThan(0)
    // Single-line change: should have ctx + del + add or similar
    const hasDel = lines.some(l => l.type === 'del')
    const hasAdd = lines.some(l => l.type === 'add')
    expect(hasDel || hasAdd).toBe(true)
  })

  it('handles multi-line content correctly', () => {
    const charDiff = computeCharDiff('line1\nline2\nline3', 'line1\nline2b\nline3')
    const lines = charDiffToLines(charDiff)
    // Should produce lines with proper oldLine/newLine numbering
    expect(lines.length).toBeGreaterThan(0)
    // Verify line numbers are sequential
    const ctxLines = lines.filter(l => l.type === 'ctx')
    for (const cl of ctxLines) {
      expect(cl.oldLine).not.toBeNull()
      expect(cl.newLine).not.toBeNull()
    }
  })

  it('handles pure deletion', () => {
    const charDiff = computeCharDiff('hello', '')
    const lines = charDiffToLines(charDiff)
    if (lines.length > 0) {
      expect(lines.every(l => l.type === 'del')).toBe(true)
      expect(lines[0].oldLine).toBe(1)
      expect(lines[0].newLine).toBeNull()
    }
  })

  it('handles pure addition', () => {
    const charDiff = computeCharDiff('', 'hello')
    const lines = charDiffToLines(charDiff)
    if (lines.length > 0) {
      expect(lines.every(l => l.type === 'add')).toBe(true)
      expect(lines[0].oldLine).toBeNull()
      expect(lines[0].newLine).toBe(1)
    }
  })
})

describe('contentToDiffLines', () => {
  it('converts old/new content to DiffLine[] at line level', () => {
    const lines = contentToDiffLines('a\nb\nc', 'a\nb2\nc')
    // diffArrays produces: ctx(a) + del(b) + add(b2) + ctx(c)
    expect(lines.length).toBe(4)
    // Line 1: context
    expect(lines[0].type).toBe('ctx')
    expect(lines[0].oldLine).toBe(1)
    expect(lines[0].newLine).toBe(1)
    // Line 2: deleted
    expect(lines[1].type).toBe('del')
    expect(lines[1].content).toBe('b')
    // Line 3: added
    expect(lines[2].type).toBe('add')
    expect(lines[2].content).toBe('b2')
    // Line 4: context
    expect(lines[3].type).toBe('ctx')
  })

  it('handles empty old content', () => {
    const lines = contentToDiffLines('', 'a\nb')
    expect(lines.every(l => l.type === 'add')).toBe(true)
  })

  it('handles empty new content', () => {
    const lines = contentToDiffLines('a\nb', '')
    expect(lines.every(l => l.type === 'del')).toBe(true)
  })
})

describe('contentToDiffLinesWithCtx', () => {
  const oldContent = Array.from({ length: 20 }, (_, i) => `line ${i + 1}`).join('\n')
  const newContent = oldContent.replace('line 10', 'line 10 MODIFIED')

  it('returns context lines around the changed line', () => {
    const lines = contentToDiffLinesWithCtx(oldContent, newContent, [10], 3)
    // Should have ~3 context before + del + add + ~3 context after = ~8 lines
    const nonEllipsis = lines.filter(l => l.content !== '⋯')
    expect(nonEllipsis.length).toBeLessThan(12)
    expect(nonEllipsis.length).toBeGreaterThan(2)
    // Should contain the modified line
    expect(lines.some(l => l.content === 'line 10 MODIFIED')).toBe(true)
    expect(lines.some(l => l.content === 'line 10')).toBe(true)
  })

  it('inserts ellipsis for distant context', () => {
    const lines = contentToDiffLinesWithCtx(oldContent, newContent, [10], 2)
    expect(lines.some(l => l.content === '⋯')).toBe(true)
  })

  it('does not insert ellipsis when all lines fit', () => {
    const shortOld = 'a\nb\nc'
    const shortNew = 'a\nb2\nc'
    const lines = contentToDiffLinesWithCtx(shortOld, shortNew, [2], 3)
    expect(lines.some(l => l.content === '⋯')).toBe(false)
  })

  it('returns empty for empty content', () => {
    const lines = contentToDiffLinesWithCtx('', '', [1], 3)
    expect(lines).toEqual([])
  })

  it('works with multiple center lines', () => {
    const old2 = 'a\nb\nc\nd\ne'
    const new2 = 'a\nb2\nc\nd2\ne'
    const lines = contentToDiffLinesWithCtx(old2, new2, [2, 4], 1)
    // Should show context around both lines 2 and 4
    expect(lines.some(l => l.content === 'b2')).toBe(true)
    expect(lines.some(l => l.content === 'd2')).toBe(true)
  })

  it('produces identical output whether the full diff is passed in or recomputed', () => {
    // The precomputed-diff parameter is the fix for the 7-second freeze: the
    // caller diffs the whole file once and slices it per marker. It must not
    // change a single line of what comes out.
    const cases: Array<[string, string, number[], number]> = [
      [oldContent, newContent, [10], 3],
      [oldContent, newContent, [1], 3],
      [oldContent, newContent, [20], 0],
      ['a\nb\nc', 'a\nb2\nc', [2], 3],
      ['a\nb\nc\nd', 'a\nb', [2], 2],
      ['gone1\ngone2\nkeep', 'keep', [1], 3],
      ['', 'a\nb\nc', [1], 1],
      ['a\nb\nc', '', [1], 1],
      ['a\n\nb\n\nc', 'a\n\nb\n\nc', [1, 3], 2],
      ['a\nb\nc', 'x\ny\nz', [1, 2, 3], 3],
    ]
    for (const [oldC, newC, centres, ctx] of cases) {
      const recomputed = contentToDiffLinesWithCtx(oldC, newC, centres, ctx)
      const reused = contentToDiffLinesWithCtx(oldC, newC, centres, ctx, diffContentLines(oldC, newC))
      expect(reused, `${oldC.slice(0, 12)}… / centres ${centres}`).toEqual(recomputed)
    }
  })
})

describe('diffContentLines', () => {
  it('diffs whole documents at line level (shared single-pass helper)', () => {
    const lines = diffContentLines('a\nb\nc', 'a\nb2\nc')
    expect(lines.map(l => l.type)).toEqual(['ctx', 'del', 'add', 'ctx'])
    expect(lines[1].content).toBe('b')
    expect(lines[2].content).toBe('b2')
    expect(diffContentLines('', '')).toEqual([])
  })
})

describe('isDiffBlock', () => {
  it('recognizes standard block tags', () => {
    const el = htmlToElement('<h1>Title</h1>').firstElementChild!
    expect(isDiffBlock(el)).toBe(true)
  })

  it('recognizes P as a block tag', () => {
    const el = htmlToElement('<p>text</p>').firstElementChild!
    expect(isDiffBlock(el)).toBe(true)
  })

  it('recognizes div.table-wrap as a block', () => {
    const el = htmlToElement('<div class="table-wrap"><table></table></div>').firstElementChild!
    expect(isDiffBlock(el)).toBe(true)
  })

  it('recognizes div.mermaid as a block', () => {
    const el = htmlToElement('<div class="mermaid">svg</div>').firstElementChild!
    expect(isDiffBlock(el)).toBe(true)
  })

  it('rejects generic divs', () => {
    const el = htmlToElement('<div>content</div>').firstElementChild!
    expect(isDiffBlock(el)).toBe(false)
  })

  it('rejects inline elements like span', () => {
    const el = htmlToElement('<span>text</span>').firstElementChild!
    expect(isDiffBlock(el)).toBe(false)
  })
})

describe('ownText (nested-block exclusion)', () => {
  // Containers (LI/BLOCKQUOTE) are pushed AND recursed into, so their
  // textContent is a superset of every nested block's text. The comparison key
  // must use ownText, otherwise one edit produces two overlapping markers.
  it('a container LI excludes its nested LI text', () => {
    const blocks = extractBlocks(htmlToElement('<ul><li>item one<ul><li>nested a</li></ul></li></ul>'))
    const container = blocks.find(b => b.textContent.includes('item one') && b.textContent.includes('nested a'))!
    expect(container.ownText).toContain('item one')
    expect(container.ownText).not.toContain('nested a')
    // textContent still carries the full union (used for the drawer display).
    expect(container.textContent).toContain('nested a')
  })

  it('a BLOCKQUOTE excludes the P text inside it', () => {
    const blocks = extractBlocks(htmlToElement('<blockquote><p>quoted</p></blockquote>'))
    const bq = blocks.find(b => b.tag === 'BLOCKQUOTE')!
    expect(bq.ownText.trim()).toBe('')
    expect(bq.textContent).toContain('quoted')
  })

  it('leaf blocks keep ownText === textContent', () => {
    const blocks = extractBlocks(htmlToElement('<p>plain paragraph</p>'))
    expect(blocks[0].ownText).toBe(blocks[0].textContent)
  })
})

describe('computeMarkdownDiff — nested blocks produce one marker, not two', () => {
  // Regression: editing a nested block used to emit a marker for the child AND
  // for the container that merely contains it (its textContent changed too),
  // so the same edit showed as two overlapping markers with the same content.
  function diffHtml(oldHtml: string, newHtml: string) {
    return computeMarkdownDiff(extractBlocks(htmlToElement(oldHtml)), extractBlocks(htmlToElement(newHtml)))
  }

  it('editing a blockquote body yields a single marker', () => {
    const r = diffHtml('<blockquote><p>quoted text here</p></blockquote>', '<blockquote><p>quoted text CHANGED</p></blockquote>')
    expect(r.markers).toHaveLength(1)
    expect(r.markers[0].type).toBe('modified')
    expect(r.markers[0].blockSelector).toBeTruthy()
  })

  it('editing a nested list item yields a single marker (the child, not the container)', () => {
    const oldHtml = '<ul><li>item one<ul><li>nested a</li><li>nested b</li></ul></li></ul>'
    const newHtml = '<ul><li>item one<ul><li>nested A</li><li>nested b</li></ul></li></ul>'
    const r = diffHtml(oldHtml, newHtml)
    expect(r.markers).toHaveLength(1)
    expect(r.markers[0].charDiff?.oldText).toContain('nested a')
    expect(r.markers[0].charDiff?.newText).toContain('nested A')
    // The container's full union must NOT appear as a second marker.
    expect(r.markers.every(m => !m.charDiff?.oldText?.includes('nested b'))).toBe(true)
  })

  it('editing a container\'s own text still yields a single marker', () => {
    const oldHtml = '<ul><li>item one<ul><li>nested a</li></ul></li></ul>'
    const newHtml = '<ul><li>item ONE<ul><li>nested a</li></ul></li></ul>'
    const r = diffHtml(oldHtml, newHtml)
    expect(r.markers).toHaveLength(1)
    expect(r.markers[0].charDiff?.oldText).toContain('item one')
  })

  it('changing nothing still reports no changes', () => {
    const html = '<ul><li>item one<ul><li>nested a</li></ul></li></ul>'
    const r = diffHtml(html, html)
    expect(r.hasChanges).toBe(false)
  })
})

describe('computeMarkdownDiff — nested changed blocks merge into one marker', () => {
  // When BOTH a container and a block nested inside it change, two markers used
  // to be emitted whose rails nest (the child's rail is drawn inside the
  // container's span). They now collapse into a single marker on the outermost
  // block carrying the union of every member's diff lines, so one click shows
  // all the changes together.
  function diffHtml(oldHtml: string, newHtml: string) {
    return computeMarkdownDiff(extractBlocks(htmlToElement(oldHtml)), extractBlocks(htmlToElement(newHtml)))
  }

  it('container + nested child both changed → one marker with both diffs', () => {
    const oldHtml = '<ul><li>item one<ul><li>nested a</li><li>nested b</li></ul></li></ul>'
    const newHtml = '<ul><li>item ONE<ul><li>nested A</li><li>nested b</li></ul></li></ul>'
    const r = diffHtml(oldHtml, newHtml)
    expect(r.markers).toHaveLength(1)
    const lines = (r.markers[0].diffLines ?? []).map(l => l.content).join('\n')
    // Both the container's own change and the nested child's change are present.
    expect(lines).toContain('item one')
    expect(lines).toContain('item ONE')
    expect(lines).toContain('nested a')
    expect(lines).toContain('nested A')
  })

  it('merged marker is anchored on the outermost block', () => {
    const oldHtml = '<ul><li>item one<ul><li>nested a</li></ul></li></ul>'
    const newHtml = '<ul><li>item ONE<ul><li>nested A</li></ul></li></ul>'
    const r = diffHtml(oldHtml, newHtml)
    expect(r.markers).toHaveLength(1)
    // The outer LI path is `:scope > :nth-child(1) > :nth-child(1)`; the nested
    // LI is one level deeper. The survivor must be the shallower one.
    expect(r.markers[0].blockSelector).toBe(':scope > :nth-child(1) > :nth-child(1)')
  })

  it('sibling changes are NOT merged (they do not overlap)', () => {
    const oldHtml = '<ul><li>one</li><li>two</li></ul>'
    const newHtml = '<ul><li>ONE</li><li>TWO</li></ul>'
    const r = diffHtml(oldHtml, newHtml)
    expect(r.markers).toHaveLength(2)
  })

  it('blockquote + nested P both changed → one marker', () => {
    const oldHtml = '<blockquote><p>alpha</p></blockquote>'
    const newHtml = '<blockquote><p>ALPHA</p></blockquote>'
    const r = diffHtml(oldHtml, newHtml)
    // The container's ownText is empty, so only the P is a real change — still
    // exactly one marker, never two.
    expect(r.markers).toHaveLength(1)
  })

  it('all-added nested list merges the nested child into its parent', () => {
    const r = computeMarkdownDiff([], extractBlocks(htmlToElement('<ul><li>a<ul><li>b</li></ul></li><li>c</li></ul>')))
    // `a` (with nested `b`) is one marker; `c` is a separate sibling.
    expect(r.markers).toHaveLength(2)
    const parent = r.markers.find(m => m.blockSelector === ':scope > :nth-child(1) > :nth-child(1)')!
    const lines = (parent.diffLines ?? []).map(l => l.content).join('\n')
    expect(lines).toContain('a')
    expect(lines).toContain('b')
  })

  it('does not merge siblings whose paths share a numeric prefix (nth-child(1) vs (11))', () => {
    // Guards against a naive prefix match: `:scope > :nth-child(1)` must not be
    // treated as an ancestor of `:scope > :nth-child(11)`. (The `)` in the
    // selector already prevents the collision; this pins the intent so a future
    // selector-format change cannot silently reintroduce it.)
    const blocks = (n: number) => Array.from({ length: n }, (_, i) => ({ tag: 'P', textContent: `para ${i + 1}`, ownText: `para ${i + 1}`, innerHTML: `para ${i + 1}`, selector: `:scope > :nth-child(${i + 1})` }))
    const oldBlocks = blocks(11)
    const newBlocks = blocks(11)
    newBlocks[0] = { ...newBlocks[0], textContent: 'para ONE', ownText: 'para ONE' }
    newBlocks[10] = { ...newBlocks[10], textContent: 'para ELEVEN', ownText: 'para ELEVEN' }
    const r = computeMarkdownDiff(oldBlocks, newBlocks)
    expect(r.markers).toHaveLength(2)
    expect(r.markers.map(m => m.blockSelector).sort()).toEqual([':scope > :nth-child(1)', ':scope > :nth-child(11)'])
  })
})

describe('extractBlockElements', () => {
  it('returns block elements with el references', () => {
    const el = htmlToElement('<h1>Title</h1><p>Para</p>')
    const blocks = extractBlockElements(el)
    expect(blocks).toHaveLength(2)
    expect(blocks[0].tag).toBe('H1')
    expect(blocks[0].el).toBeTruthy()
    expect(blocks[1].tag).toBe('P')
    expect(blocks[1].el).toBeTruthy()
  })

  it('generates CSS selectors for each block', () => {
    const el = htmlToElement('<h1>Title</h1><p>Para</p>')
    const blocks = extractBlockElements(el)
    expect(blocks[0].selector).toContain(':scope')
    expect(blocks[1].selector).toContain(':scope')
  })

  it('recurses into LI elements', () => {
    const el = htmlToElement('<ul><li>Item 1</li><li>Item 2</li></ul>')
    const blocks = extractBlockElements(el)
    expect(blocks).toHaveLength(2)
    expect(blocks[0].tag).toBe('LI')
  })

  it('includes katex-display elements', () => {
    const el = htmlToElement('<div class="katex-display">formula</div>')
    const blocks = extractBlockElements(el)
    expect(blocks).toHaveLength(1)
    expect(blocks[0].tag).toBe('DIV')
  })
})

describe('computeCodeDiffMarkers', () => {
  it('creates modified markers for changed lines', () => {
    const lineDiff: import('@/utils/diffUtils.ts').LineDiff = {
      deletedInOld: [],
      addedInNew: [],
      deletedChars: new Map([[1, [{ start: 6, end: 11 }]]]),
      addedChars: new Map([[1, [{ start: 6, end: 14 }]]]),
      modifiedPairs: [[1, 1]],
    }
    const markers = computeCodeDiffMarkers(lineDiff, 'hello world', 'hello universe')
    expect(markers.length).toBeGreaterThan(0)
    const mod = markers.find(m => m.type === 'modified')
    expect(mod).toBeTruthy()
    expect(mod!.lineNumbers).toContain(1)
    expect(mod!.charDiff).toBeTruthy()
  })

  it('creates modified markers even when only deletedChars exists (no addedChars)', () => {
    // This was the bug: pure deletion within a modified line would not
    // produce a marker because addedChars was empty, causing pairCount=0.
    const lineDiff: import('@/utils/diffUtils.ts').LineDiff = {
      deletedInOld: [],
      addedInNew: [],
      deletedChars: new Map([[1, [{ start: 5, end: 11 }]]]),
      addedChars: new Map(),  // empty — no char-level additions
      modifiedPairs: [[1, 1]],
    }
    const markers = computeCodeDiffMarkers(lineDiff, 'hello world', 'hello')
    const mod = markers.find(m => m.type === 'modified')
    expect(mod).toBeTruthy()
    expect(mod!.lineNumbers).toContain(1)
  })

  it('creates modified markers when only addedChars exists (no deletedChars)', () => {
    const lineDiff: import('@/utils/diffUtils.ts').LineDiff = {
      deletedInOld: [],
      addedInNew: [],
      deletedChars: new Map(),  // empty — no char-level deletions
      addedChars: new Map([[1, [{ start: 5, end: 12 }]]]),
      modifiedPairs: [[1, 1]],
    }
    const markers = computeCodeDiffMarkers(lineDiff, 'hello', 'hello world')
    const mod = markers.find(m => m.type === 'modified')
    expect(mod).toBeTruthy()
    expect(mod!.lineNumbers).toContain(1)
  })

  it('creates added markers for new lines', () => {
    const lineDiff: import('@/utils/diffUtils.ts').LineDiff = {
      deletedInOld: [],
      addedInNew: [3],
      deletedChars: new Map(),
      addedChars: new Map(),
      modifiedPairs: [],
    }
    const markers = computeCodeDiffMarkers(lineDiff, 'a\nb', 'a\nb\nc')
    const add = markers.find(m => m.type === 'added')
    expect(add).toBeTruthy()
    expect(add!.lineNumbers).toContain(3)
  })

  it('creates deleted markers for removed lines', () => {
    const lineDiff: import('@/utils/diffUtils.ts').LineDiff = {
      deletedInOld: [2],
      addedInNew: [],
      deletedChars: new Map(),
      addedChars: new Map(),
      modifiedPairs: [],
    }
    const markers = computeCodeDiffMarkers(lineDiff, 'a\nb', 'a')
    const del = markers.find(m => m.type === 'deleted')
    expect(del).toBeTruthy()
  })

  it('groups consecutive modified lines', () => {
    const lineDiff: import('@/utils/diffUtils.ts').LineDiff = {
      deletedInOld: [],
      addedInNew: [],
      deletedChars: new Map([[1, [{ start: 0, end: 1 }]], [2, [{ start: 0, end: 1 }]]]),
      addedChars: new Map([[1, [{ start: 0, end: 1 }]], [2, [{ start: 0, end: 1 }]]]),
      modifiedPairs: [[1, 1], [2, 2]],
    }
    const markers = computeCodeDiffMarkers(lineDiff, 'a\nb', 'x\ny')
    const mod = markers.find(m => m.type === 'modified')
    expect(mod).toBeTruthy()
    expect(mod!.lineNumbers).toEqual([1, 2])
  })

  it('returns empty array for no changes', () => {
    const lineDiff: import('@/utils/diffUtils.ts').LineDiff = {
      deletedInOld: [],
      addedInNew: [],
      deletedChars: new Map(),
      addedChars: new Map(),
      modifiedPairs: [],
    }
    const markers = computeCodeDiffMarkers(lineDiff, 'same', 'same')
    expect(markers).toHaveLength(0)
  })

  it('diffs the whole file once, not once per marker', () => {
    // Regression for the 7-second main-thread freeze: a rewritten file has one
    // marker per change block, and each marker used to re-run a full Myers diff
    // of both whole files just to slice ~10 lines around itself. On a 905-line
    // file that was ~36 ms × hundreds of blocks.
    //
    // The observable contract is that marker count does NOT drive the amount of
    // full-file diffing. A 600-line file where every third line changed yields
    // ~200 markers; the old code did 200 full diffs, the fixed code does one.
    // The call count is the contract — a wall-clock bound just measures the
    // machine (and flakes on a loaded CI runner).
    const n = 600
    const oldLines = Array.from({ length: n }, (_, i) => `line ${i + 1} original content`)
    const newLines = oldLines.map((l, i) => (i % 3 === 0 ? `NEW ${i} ${l}` : l))
    const oldContent = oldLines.join('\n')
    const newContent = newLines.join('\n')
    const lineDiff: import('@/utils/diffUtils.ts').LineDiff = {
      deletedInOld: [],
      addedInNew: [],
      deletedChars: new Map(),
      addedChars: new Map(),
      modifiedPairs: oldLines
        .map((l, i) => (newLines[i] !== l ? [i + 1, i + 1] as [number, number] : null))
        .filter((p): p is [number, number] => p !== null),
    }

    // Count real whole-file diffs: a diffArrays call over the full line arrays
    // (the per-marker path would call it once per marker with a small slice).
    diffCalls.fullFile = 0
    const markers = computeCodeDiffMarkers(lineDiff, oldContent, newContent)

    // ~200 markers each carry a context window, i.e. a diffLines slice of the
    // one shared full-file diff; none of them may trigger another full diff.
    expect(markers.length).toBe(200)
    expect(diffCalls.fullFile).toBe(1)
  })

  it('reuses one whole-file diff, so marker diffLines are still correct', () => {
    // The perf fix must not change what a marker shows: each marker still gets
    // its own context window sliced out of the shared full-file diff.
    const lineDiff: import('@/utils/diffUtils.ts').LineDiff = {
      deletedInOld: [],
      addedInNew: [],
      deletedChars: new Map(),
      addedChars: new Map(),
      modifiedPairs: [[2, 2]],
    }
    const markers = computeCodeDiffMarkers(lineDiff, 'a\nb\nc\nd\ne', 'a\nB\nc\nd\ne')
    const mod = markers.find(m => m.type === 'modified')
    expect(mod).toBeTruthy()
    expect(mod!.lineNumbers).toEqual([2])
    const contents = (mod!.diffLines || []).map(l => l.content)
    expect(contents).toContain('B')
    expect(contents).toContain('b')
    // Context neighbours come from the shared diff, with line numbers intact.
    const ctxA = (mod!.diffLines || []).find(l => l.content === 'a')
    expect(ctxA).toBeTruthy()
    expect(ctxA!.type).toBe('ctx')
    expect(ctxA!.oldLine).toBe(1)
    expect(ctxA!.newLine).toBe(1)
  })
})

describe('diff drawer state', () => {
  afterEach(() => {
    clearDiffMarkers()
    resetTabDrawerState()
    resetWideScreenState()
  })

  it('openDiffDrawer sets marker and opens drawer', () => {
    const marker = {
      id: 'test-marker',
      type: 'modified' as const,
      label: 'M',
      blockSelector: ':scope',
      charDiff: null,
      ariaLabel: 'Modified: P',
    }
    openDiffDrawer(marker)

    expect(diffDrawerMarker.value).toBe(marker)
    expect(diffDrawerVisible.value).toBe(true)
  })

  it('closeDiffDrawer clears marker and closes drawer', () => {
    const marker = {
      id: 'test-marker',
      type: 'added' as const,
      label: '+',
      blockSelector: ':scope',
      charDiff: null,
      ariaLabel: 'Added: P',
    }
    openDiffDrawer(marker)
    closeDiffDrawer()

    expect(diffDrawerMarker.value).toBeNull()
    expect(diffDrawerVisible.value).toBe(false)
  })

  it('diff drawer is effectively open when the file-view tab (view) is active', () => {
    // FileViewer (which renders DiffDrawer) lives in the 'view' tab. The
    // drawer must open on marker click there — it must NOT be gated to another
    // tab (e.g. 'browse'), otherwise effectiveOpen stays false and clicking a
    // diff marker appears to do nothing.
    _setWideScreenForTest(false) // force narrow (single-pane) mode determinism
    const marker = {
      id: 'view-tab-marker',
      type: 'modified' as const,
      label: 'M',
      blockSelector: ':scope',
      charDiff: null,
      ariaLabel: 'Modified: P',
    }
    onTabSwitch('view')
    openDiffDrawer(marker)

    expect(diffDrawer.effectiveOpen.value).toBe(true)
  })

  it('clearDiffMarkers resets all diff state', () => {
    diffMarkers.value = [{ id: 'm1', type: 'modified', label: 'M', blockSelector: ':scope', charDiff: null, ariaLabel: 'M: P' }]
    diffOldContent.value = 'old content'
    diffOldFilePath.value = '/path/to/file'

    clearDiffMarkers()

    expect(diffMarkers.value).toEqual([])
    expect(diffOldContent.value).toBeNull()
    expect(diffOldFilePath.value).toBeNull()
    expect(diffDrawerMarker.value).toBeNull()
    expect(diffDrawerVisible.value).toBe(false)
  })
})
