import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import FileTreeDirRow from '@/components/common/FileTreeDirRow.vue'

vi.mock('lucide-vue-next', () => ({
  ChevronRight: { template: '<svg class="chevron" />' },
  Folder: { template: '<svg class="folder" />' },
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
})
