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
    Info: stub('Info'),
    Server: stub('Server'),
  }
})

vi.mock('@/components/common/ModalDialog.vue', () => ({
  default: {
    name: 'ModalDialog',
    template: '<div><slot /><slot name="footer" /></div>',
  },
}))

function mountForm() {
  return mount(ProxyMapFormModal, {
    props: { open: true },
    global: { plugins: [i18n] },
  })
}

describe('ProxyMapFormModal direction / peer copy', () => {
  it('labels the direction options with arrows only — no jargon in the option text', () => {
    const w = mountForm()
    const opts = w.findAll('#map-direction option').map(o => o.text())
    expect(opts).toEqual(['服务端 → 客户端', '客户端 → 服务端'])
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
    expect(banner.text()).toContain('服务端那台机器上的服务')

    await w.find('#map-direction').setValue('reverse')
    const after = w.find('[data-role="direction-banner"]').text()
    expect(after).toContain('反过来')
    expect(after).not.toContain('ssh')
  })

  it('puts the peer explanation in a banner too, without ssh jargon', async () => {
    const w = mountForm()
    await w.find('#map-direction').setValue('reverse')
    const peerBanner = w.find('[data-role="peer-banner"]')
    expect(peerBanner.exists()).toBe(true)
    expect(peerBanner.text()).toContain('由谁去访问目标')
    expect(peerBanner.text()).not.toContain('ssh')
  })

  it('keeps jargon out of the other direction hints', () => {
    const zhMsgs = zh as any
    for (const key of ['directionForwardHint', 'directionReverseHint']) {
      expect(zhMsgs.proxy[key]).not.toContain('ssh')
    }
  })
})
