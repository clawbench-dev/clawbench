import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import zh from '@/i18n/locales/zh'
import ProxyMapFormModal from '@/components/proxy/ProxyMapFormModal.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: { zh },
  missingWarn: false,
  fallbackWarn: false,
})

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, template: '<span />' })
  return {
    AlertTriangle: stub('AlertTriangle'),
    Bot: stub('Bot'),
    Cpu: stub('Cpu'),
    HardDrive: stub('HardDrive'),
    Info: stub('Info'),
    Lightbulb: stub('Lightbulb'),
    MonitorSmartphone: stub('MonitorSmartphone'),
    Router: stub('Router'),
    Server: stub('Server'),
  }
})

vi.mock('@/components/common/ModalDialog.vue', () => ({
  default: {
    name: 'ModalDialog',
    props: ['open'],
    template: '<div v-if="open"><slot name="header" /><slot /><slot name="footer" /></div>',
  },
}))

function mountForm() {
  return mount(ProxyMapFormModal, {
    props: { open: true },
    global: { plugins: [i18n] },
  })
}

describe('ProxyMapFormModal direction / peer copy', () => {
  it('names the two directions by what they do, without jargon', () => {
    const w = mountForm()
    const opts = w.findAll('#map-direction option').map(o => o.text())
    expect(opts).toEqual(['让外部网络访问服务端', '让服务端访问外部网络'])
    for (const o of opts) {
      expect(o).not.toContain('ssh')
      expect(o).not.toContain('反向')
      expect(o).not.toContain('对端')
    }
  })

  it('explains the chosen direction in a banner below the select and switches with it', async () => {
    const w = mountForm()
    const banner = w.find('[data-role="direction-banner"]')
    expect(banner.exists()).toBe(true)
    expect(banner.text()).toContain('ClawBench 客户端与服务端之间建好隧道')

    await w.find('#map-direction').setValue('reverse')
    const after = w.find('[data-role="direction-banner"]').text()
    expect(after).toContain('在外部网络里放一台桥接器')
    expect(after).not.toContain('ssh')
  })

  it('keeps the peer picker available in both directions — a bridge works either way round', async () => {
    const w = mountForm()
    expect(w.find('#map-peer').exists()).toBe(true)
    expect(w.findAll('#map-peer option').map(o => o.text())).toEqual(['本机（这台设备）', '一台桥接器'])

    await w.find('#map-direction').setValue('reverse')
    expect(w.find('#map-peer').exists()).toBe(true)
  })

  it('explains what the peer picker means, without ssh jargon', () => {
    const w = mountForm()
    const peerBanner = w.find('[data-role="peer-banner"]')
    expect(peerBanner.exists()).toBe(true)
    expect(peerBanner.text()).toContain('这条映射的另一端是谁')
    expect(peerBanner.text()).not.toContain('ssh')
  })

  it('opens the two direction examples from the button beside the direction select', async () => {
    const w = mountForm()
    expect(w.text()).not.toContain('两个方向是什么样')

    await w.find('[data-action="proxy-direction-examples"]').trigger('click')
    const body = w.text()
    expect(body).toContain('两个方向是什么样')
    expect(body).toContain('让外部网络访问服务端')
    expect(body).toContain('让服务端访问外部网络')
    expect(body).toContain('路由器后台')
    expect(body).toContain('机房里的设备')

    await w.find('[data-action="proxy-examples-close"]').trigger('click')
    expect(w.text()).not.toContain('两个方向是什么样')
  })

  it('keeps jargon out of the other direction hints', () => {
    const zhMsgs = zh as any
    for (const key of ['directionForwardHint', 'directionReverseHint']) {
      expect(zhMsgs.proxy[key]).not.toContain('ssh')
    }
  })
})
