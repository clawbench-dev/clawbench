import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { markRaw } from 'vue'
import PanelTitleBar from '@/components/common/PanelTitleBar.vue'
import {
  _resetForTest,
  useWideScreenLayout,
} from '@/composables/useWideScreenLayout'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
  useI18n: () => ({ t: (key: string) => key }),
  }
})

let wrapper: VueWrapper | null = null

function mountBar(props: Record<string, unknown> = {}) {
  wrapper = mount(PanelTitleBar, {
    props: { title: '文件', ...props },
    attachTo: document.body,
  })
  return wrapper
}

beforeEach(() => {
  _resetForTest()
  localStorage.clear()
  // initWideScreen() reads window.innerWidth once; jsdom is 1024, which is a
  // wide screen. Tests that need the narrow case flip the ref afterwards.
  useWideScreenLayout()
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  _resetForTest()
})

describe('PanelTitleBar', () => {
  it('renders nothing on a narrow screen (there is no second pane to manage)', () => {
    useWideScreenLayout().isWideScreen.value = false
    mountBar()
    expect(wrapper!.find('.panel-title-bar').exists()).toBe(false)
  })

  it('draws the tab glyph, its name and the two window controls', () => {
    const Glyph = markRaw({ render: () => null })
    mountBar({ title: '邮件', icon: Glyph })

    expect(wrapper!.find('.panel-title-bar').exists()).toBe(true)
    expect(wrapper!.find('.panel-title-bar__title').text()).toBe('邮件')
    expect(wrapper!.find('.panel-title-bar__icon').exists()).toBe(true)
    expect(wrapper!.findAll('.panel-control')).toHaveLength(2)
  })

  it('keeps the full name in a title attribute (the row is short)', () => {
    mountBar({ title: '一个很长很长的页签名称' })
    expect(wrapper!.find('.panel-title-bar__title').attributes('title')).toBe(
      '一个很长很长的页签名称',
    )
  })

  it('uses the app image icon instead of a glyph when given one', () => {
    const Glyph = markRaw({ render: () => null })
    mountBar({ icon: Glyph, image: 'data:image/svg+xml;base64,AAAA' })

    const img = wrapper!.find('.panel-title-bar__image')
    expect(img.exists()).toBe(true)
    expect(img.attributes('src')).toBe('data:image/svg+xml;base64,AAAA')
  })
})
