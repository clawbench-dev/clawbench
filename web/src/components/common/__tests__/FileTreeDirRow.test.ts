import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import FileTreeDirRow from '@/components/common/FileTreeDirRow.vue'

vi.mock('lucide-vue-next', () => ({
  ChevronRight: { template: '<svg class="chevron" />' },
}))

// The folder glyph is now the shared material-icon FileIcon (same as the
// list/grid views). It loads its <img> asynchronously, so stub it here.
vi.mock('@/components/common/FileIcon.vue', () => ({
  default: {
    props: ['path', 'isDir', 'isDirOpen', 'size'],
    template: '<img class="file-icon-stub" :data-size="size" :data-dir="isDir" :data-path="path" />',
  },
}))

const node = { path: 'web/src', name: 'src', isDir: true, count: 3, children: [] }

describe('FileTreeDirRow — shared directory chrome', () => {
  function mountRow(props: Record<string, unknown> = {}) {
    return mount(FileTreeDirRow, { props: { node, depth: 0, expanded: false, ...props } })
  }

  it('renders the name, count and folder icon', () => {
    const wrapper = mountRow()
    expect(wrapper.find('.ftdr-dir-name').text()).toBe('src')
    expect(wrapper.find('.ftdr-dir-count').text()).toBe('3')
    expect(wrapper.find('.ftdr-dir-icon').exists()).toBe(true)
    wrapper.unmount()
  })

  it('uses the shared material folder icon at the host-requested size', () => {
    // The folder glyph must be the SAME FileIcon the list/grid views use,
    // sized to match the host's file rows — otherwise a folder looks
    // different (and a different size) inside a tree.
    const wrapper = mountRow({ iconSize: 28 })
    const icon = wrapper.find('.ftdr-dir-icon')
    expect(icon.exists()).toBe(true)
    expect(icon.attributes('data-dir')).toBe('true')
    expect(icon.attributes('data-size')).toBe('28')
    // Looked up by the folder NAME (basename), not the full path: the
    // material-icon manifest keys bespoke folder glyphs by name, so a nested
    // folder (`web/src`) must resolve as `src` to keep its own icon.
    expect(icon.attributes('data-path')).toBe('src')
    wrapper.unmount()
  })

  it('hides the count badge when the count is unknown (lazy directories)', () => {
    // Lazy trees can't know a folder's recursive file count before loading it;
    // an empty badge would otherwise render as a stray pill.
    const wrapper = mountRow({ node: { path: 'a', name: 'a', isDir: true, children: [] } })
    expect(wrapper.find('.ftdr-dir-count').exists()).toBe(false)
    wrapper.unmount()
  })

  it('rotates the chevron and reflects aria-expanded when expanded', () => {
    const wrapper = mountRow({ expanded: true })
    expect(wrapper.find('.ftdr-chevron').classes()).toContain('expanded')
    expect(wrapper.attributes('aria-expanded')).toBe('true')
    wrapper.unmount()
  })

  it('indents by depth using --dp', () => {
    const wrapper = mountRow({ depth: 2 })
    expect(wrapper.attributes('style')).toContain('calc(42 * var(--dp))')
    wrapper.unmount()
  })

  it('emits toggle on the first click but not the second click of a double-click', async () => {
    const wrapper = mountRow()
    wrapper.element.dispatchEvent(new MouseEvent('click', { detail: 1, bubbles: true }))
    await nextTick()
    expect(wrapper.emitted('toggle')).toHaveLength(1)
    // jsdom's MouseEvent.detail is read-only, so dispatch a native event with
    // detail=2 to emulate the second click of a real double-click.
    wrapper.element.dispatchEvent(new MouseEvent('click', { detail: 2, bubbles: true }))
    await nextTick()
    expect(wrapper.emitted('toggle')).toHaveLength(1) // second click ignored
    wrapper.unmount()
  })

  it('exposes host alias classes so existing selectors keep working', () => {
    const wrapper = mountRow({ prefix: 'gft' })
    expect(wrapper.classes()).toContain('gft-dir-row')
    expect(wrapper.find('.ftdr-dir-name').classes()).toContain('gft-dir-name')
    expect(wrapper.find('.ftdr-chevron').classes()).toContain('gft-chevron')
    wrapper.unmount()
  })

  it('drops border and min-height in the compact variant', () => {
    const wrapper = mountRow({ variant: 'compact' })
    expect(wrapper.classes()).toContain('file-tree-dir-row--compact')
    expect(wrapper.classes()).not.toContain('file-tree-dir-row--default')
    wrapper.unmount()
  })

  it('renders host content in the trailing slot, after the count badge', () => {
    const wrapper = mount(FileTreeDirRow, {
      props: { node, depth: 0, expanded: false },
      slots: { trailing: '<span class="host-trailing">03/04</span>' },
    })
    const trailing = wrapper.find('.host-trailing')
    expect(trailing.exists()).toBe(true)
    expect(trailing.element.previousElementSibling?.className).toContain('ftdr-dir-count')
    wrapper.unmount()
  })

  it('stays keyboard-operable: Enter and Space toggle the folder', async () => {
    const wrapper = mountRow()
    expect(wrapper.attributes('role')).toBe('button')
    expect(wrapper.attributes('tabindex')).toBe('0')
    await wrapper.trigger('keydown', { key: 'Enter' })
    await wrapper.trigger('keydown', { key: ' ' })
    expect(wrapper.emitted('toggle')).toHaveLength(2)
    wrapper.unmount()
  })
})
