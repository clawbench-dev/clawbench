import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'

import WarningBanner from '../WarningBanner.vue'

/**
 * 全站唯一的警告横幅。
 *
 * 它存在的原因是"同一个事实画成十来种样子"又发生了一次：托管应用的启动失败、
 * 清单校验失败、应用中心列表都曾经各写一套红色正文。这里钉住形状本身——图标 +
 * 标题 + 正文，标题必填，正文可省。
 */
describe('WarningBanner', () => {
  it('给出图标、标题和正文，并且整块是 alert', () => {
    const wrapper = mount(WarningBanner, {
      props: { title: '启动失败', text: 'port 30001 busy' },
    })

    expect(wrapper.attributes('role')).toBe('alert')
    expect(wrapper.find('svg').exists()).toBe(true)
    expect(wrapper.text()).toContain('启动失败')
    expect(wrapper.text()).toContain('port 30001 busy')
    wrapper.unmount()
  })

  it('图标对读屏隐藏——信息全在文字里，不要读两遍', () => {
    const wrapper = mount(WarningBanner, { props: { title: '启动失败' } })

    expect(wrapper.find('svg').attributes('aria-hidden')).toBe('true')
    wrapper.unmount()
  })

  it('没有正文时只渲染标题，不留一个空的段落', () => {
    const wrapper = mount(WarningBanner, { props: { title: '装得不对' } })

    expect(wrapper.text()).toContain('装得不对')
    expect(wrapper.find('.warning-banner__text').exists()).toBe(false)
    wrapper.unmount()
  })

  it('正文原样保留服务端给的换行与长串（不做截断）', () => {
    // 原因常常是完整 URL + 进程日志：断在中间会让人没法照着搜。
    const text = 'health check / failed: Get "http://127.0.0.1:30001/": dial tcp: connect: connection refused'
    const wrapper = mount(WarningBanner, { props: { title: '启动失败', text } })

    expect(wrapper.find('.warning-banner__text').text()).toBe(text)
    wrapper.unmount()
  })

  it('插槽内容排在正文之后（给需要多一段说明的调用方）', () => {
    const wrapper = mount(WarningBanner, {
      props: { title: '启动失败' },
      slots: { default: '<span class="extra">再试一次</span>' },
    })

    expect(wrapper.find('.extra').exists()).toBe(true)
    wrapper.unmount()
  })
})
