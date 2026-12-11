import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick, ref } from 'vue'
import FileTreeView from '@/components/file/FileTreeView.vue'
import { buildFilePathTree } from '@/utils/fileTree'
import { readPanelState, writePanelState } from '@/utils/panelState'

// Expansion state persists to localStorage; clear it so each case starts from
// the default folded policy.
beforeEach(() => localStorage.clear())

vi.mock('lucide-vue-next', () => ({
  ChevronRight: { template: '<svg class="chevron" />' },
  Folder: { template: '<svg class="folder" />' },
}))

const roots = buildFilePathTree([
  { path: 'web/src/main.ts', size: 10 },
  { path: 'web/src/components/App.vue', size: 20 },
  { path: 'README.md', size: 5 },
])

describe('FileTreeView — shared tree skeleton for the file manager', () => {
  function mountTree(props: Record<string, unknown> = {}) {
    return mount(FileTreeView, {
      props: { nodes: roots, rootDir: '', ...props },
      slots: {
        leaf: `<template #leaf="{ node, path }"><div class="test-leaf" :data-path="path">{{ node.name }}</div></template>`,
      },
    })
  }

  it('renders top-level directories open and deeper ones folded', async () => {
    const wrapper = mountTree()
    // `web` (top level) is open, so its `src` directory row is visible; `src`
    // (depth 1) is folded, so its file leaves stay hidden. The top-level
    // README.md leaf is visible regardless.
    expect(wrapper.findAll('.file-tree-dir-row').length).toBeGreaterThanOrEqual(1)
    const paths = wrapper.findAll('.test-leaf').map(l => l.attributes('data-path'))
    expect(paths).toEqual(['README.md'])
    wrapper.unmount()
  })

  it('expands a directory row in place (no navigation emit)', async () => {
    const wrapper = mountTree()
    const srcRow = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes('src'))
    expect(srcRow).toBeTruthy()
    expect(srcRow!.attributes('aria-expanded')).toBe('false')
    await srcRow!.trigger('click')
    expect(srcRow!.attributes('aria-expanded')).toBe('true')
    // Directory rows are not file rows; clicking one must not select a file.
    expect(wrapper.find('.test-leaf').exists()).toBe(true) // only README.md
    wrapper.unmount()
  })

  it('emits toggle only for the first click of a double-click', async () => {
    const wrapper = mountTree()
    const srcRow = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes('src'))
    expect(srcRow!.attributes('aria-expanded')).toBe('false')
    srcRow!.element.dispatchEvent(new MouseEvent('click', { detail: 1, bubbles: true }))
    await nextTick()
    const rowOpen = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes('src'))
    expect(rowOpen!.attributes('aria-expanded')).toBe('true')
    // Native second click of a double-click (detail=2) must be ignored.
    rowOpen!.element.dispatchEvent(new MouseEvent('click', { detail: 2, bubbles: true }))
    await nextTick()
    const rowAfter = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes('src'))
    expect(rowAfter!.attributes('aria-expanded')).toBe('true') // still open
    wrapper.unmount()
  })

  it('renders leaf slots with a path prefixed by rootDir', async () => {
    const wrapper = mountTree({ rootDir: 'project' })
    // `web` is already open at the top level; `src` (depth 1) is folded, so
    // expand just `src` to reveal the file leaves.
    const src = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes('src'))
    await src!.trigger('click')
    const paths = wrapper.findAll('.test-leaf').map(l => l.attributes('data-path'))
    expect(paths).toContain('project/web/src/main.ts')
    wrapper.unmount()
  })

  it('re-folds to defaults when the nodes prop is swapped', async () => {
    const wrapper = mountTree()
    const web = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes('web'))
    expect(web!.attributes('aria-expanded')).toBe('true')
    await web!.trigger('click') // collapse the top-level folder
    expect(wrapper.findAll('.file-tree-dir-row').some(r => r.text().includes('src'))).toBe(false)

    await wrapper.setProps({ nodes: buildFilePathTree([{ path: 'other/a.ts', size: 1 }]) })
    const names = wrapper.findAll('.file-tree-dir-row').map(r => r.text())
    // Defaults are re-applied: the new top-level folder is open again.
    expect(names.some(n => n.includes('web'))).toBe(false)
    expect(names.some(n => n.includes('other'))).toBe(true)
    wrapper.unmount()
  })

  it('reveal command expands ancestor directories so a deep leaf becomes visible', async () => {
    const command = ref(null)
    const wrapper = mount(FileTreeView, {
      props: { nodes: roots, rootDir: '' },
      slots: {
        leaf: `<template #leaf="{ node, path }"><div class="test-leaf" :data-path="path">{{ node.name }}</div></template>`,
      },
      global: { provide: { fileTreeCommand: command } },
    })
    // src (depth 1) is folded by default, so the deep leaves are hidden.
    expect(wrapper.findAll('.test-leaf').map(l => l.attributes('data-path'))).toEqual(['README.md'])

    command.value = { type: 'reveal', paths: ['web', 'web/src'], seq: 1 }
    await nextTick()

    const paths = wrapper.findAll('.test-leaf').map(l => l.attributes('data-path'))
    expect(paths).toContain('web/src/main.ts')
    // Deeper siblings (web/src/components) stay folded — reveal opens only the
    // ancestor chain of the requested path, not the whole subtree.
    expect(paths).not.toContain('web/src/components/App.vue')
    wrapper.unmount()
  })

  it('publishes the focused directory path for the breadcrumb', async () => {
    const wrapper = mountTree({ rootDir: 'project' })
    const src = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes('src'))
    await src!.trigger('click')
    expect(wrapper.emitted('dir-focus')?.[0]).toEqual(['project/web/src'])
    wrapper.unmount()
  })

  it('scopes persisted expansion to the current rootDir', async () => {
    writePanelState('fileTreeExpanded', ['project/web/src'])
    const wrapper = mountTree({ rootDir: 'project' })
    await wrapper.setProps({ rootDir: 'other' })
    const src = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes('src'))
    await src!.trigger('click')
    const stored = readPanelState('fileTreeExpanded')
    expect(stored).toContain('project/web/src')
    expect(stored).toContain('other/web/src')
    wrapper.unmount()
  })

  it('keeps search-tree expansion separate from browsed directories', async () => {
    writePanelState('fileTreeExpanded', ['web/src'])
    const wrapper = mountTree({ searchMode: true })
    const src = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes('src'))
    await src!.trigger('click')
    const stored = readPanelState('fileTreeExpanded')
    expect(stored).toContain('web/src')
    expect(stored).toContain('__search__/web/src')
    wrapper.unmount()
  })

  it('persists expand-all/collapse-all commands and reports button state', async () => {
    const command = ref(null)
    const wrapper = mount(FileTreeView, {
      props: { nodes: roots },
      global: { provide: { fileTreeCommand: command } },
    })
    command.value = { type: 'expand', seq: 1 }
    await nextTick()
    expect(readPanelState('fileTreeExpanded')).toContain('web/src/components')
    expect(wrapper.emitted('expansion-change')?.at(-1)).toEqual([true])

    command.value = { type: 'collapse', seq: 2 }
    await nextTick()
    expect(readPanelState('fileTreeExpanded')).toEqual([])
    expect(wrapper.emitted('expansion-change')?.at(-1)).toEqual([false])
    wrapper.unmount()
  })
})
