import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import GitFileRow from '@/components/git/GitFileRow.vue'

vi.mock('lucide-vue-next', () => ({
  Plus: { template: '<svg class="plus" />' },
  Minus: { template: '<svg class="minus" />' },
}))

vi.mock('@/components/common/FileIcon.vue', () => ({
  default: { template: '<svg class="file-icon" />' },
}))

const fileTypeLabel = (type: string) => `label-${type}`
const badgeClass = (f: { type: string }) => `badge-${f.type}`

describe('GitFileRow — one row shared by tree and flat modes', () => {
  function mountRow(props: Record<string, unknown> = {}) {
    return mount(GitFileRow, {
      props: {
        file: { path: 'web/src/foo.ts', type: 'M', staged: false },
        fileTypeLabel,
        badgeClass,
        ...props,
      },
    })
  }

  it('renders the icon, badge and name with the shared classes', () => {
    const wrapper = mountRow()
    // Both modes consume this single component, so the icon/badge/name
    // selectors and their sizing classes are identical by construction.
    expect(wrapper.find('.gfr-icon').exists()).toBe(true)
    expect(wrapper.find('.gfr-icon .file-icon').exists()).toBe(true)
    expect(wrapper.find('.git-file-type-badge').classes()).toContain('badge-M')
    expect(wrapper.find('.git-file-name').text()).toBe('foo.ts')
    wrapper.unmount()
  })

  it('uses the pre-split leaf name in tree mode and hides the dir line', () => {
    const wrapper = mountRow({ displayName: 'foo.ts', showDir: false })
    expect(wrapper.find('.git-file-name').text()).toBe('foo.ts')
    expect(wrapper.find('.git-file-dir').exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows the directory as a second line in flat mode', () => {
    const wrapper = mountRow()
    expect(wrapper.find('.git-file-name').text()).toBe('foo.ts')
    expect(wrapper.find('.git-file-dir').text()).toBe('web/src')
    wrapper.unmount()
  })

  it('renders an untracked file with a text badge, as before the color-dot change', () => {
    const wrapper = mountRow({ file: { path: 'scratch.txt', type: '?', staged: false } })
    expect(wrapper.find('.git-file-type-badge').exists()).toBe(true)
    expect(wrapper.find('.git-file-type-badge').text()).toBe('label-?')
    expect(wrapper.find('.gft-untracked-dot').exists()).toBe(false)
    wrapper.unmount()
  })

  it('highlights the selected path', async () => {
    const wrapper = mountRow({ selectedPath: 'web/src/foo.ts' })
    expect(wrapper.classes()).toContain('is-selected')
    await wrapper.setProps({ selectedPath: 'other.ts' })
    await nextTick()
    expect(wrapper.classes()).not.toContain('is-selected')
    wrapper.unmount()
  })

  it('emits the file on click', () => {
    const wrapper = mountRow()
    wrapper.trigger('click')
    expect(wrapper.emitted('select')?.[0][0]).toEqual({
      path: 'web/src/foo.ts', type: 'M', staged: false,
    })
    wrapper.unmount()
  })
})
