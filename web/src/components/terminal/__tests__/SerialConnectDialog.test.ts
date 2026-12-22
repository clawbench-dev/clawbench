import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import zh from '@/i18n/locales/zh'

/**
 * Serial connect dialog — now fed by `protocol === 'serial'` mappings from
 * /api/proxy/ports, posting `{ local_port }` to /api/terminal/serial/connect.
 */

const apiGet = vi.fn()
const apiPost = vi.fn()
vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => apiGet(...args),
  apiPost: (...args: unknown[]) => apiPost(...args),
}))

import SerialConnectDialog from '@/components/terminal/SerialConnectDialog.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: { zh },
  missingWarn: false,
  fallbackWarn: false,
})

const ports = [
  {
    localPort: 8081, name: 'Arduino 串口', protocol: 'serial', enabled: true, targetKind: 'bridge', deviceId: 'br-1',
    serial: { port: '/dev/ttyUSB0', baud: 115200, dataBits: 8, parity: 'none', stopBits: 1, flow: 'none', keepSecs: 60 },
  },
  { localPort: 5173, name: 'Vite', protocol: 'http', enabled: true },
  { localPort: 8082, name: '停用的串口', protocol: 'serial', enabled: false },
]

function mountDialog() {
  return mount(SerialConnectDialog, {
    props: { open: true },
    global: {
      plugins: [i18n],
      stubs: {
        ModalDialog: { props: ['open'], template: '<div v-if="open" class="modal-stub"><slot name="header" /><slot /><slot name="footer" /></div>' },
        LoadingIndicator: true,
      },
    },
  })
}

describe('SerialConnectDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    apiGet.mockResolvedValue({ ports })
    apiPost.mockResolvedValue({ ok: true, sessionId: 'sess-serial' })
  })

  it('lists only enabled serial mappings', async () => {
    const w = mountDialog()
    await flushPromises()
    expect(apiGet).toHaveBeenCalledWith('/api/proxy/ports')
    const options = w.findAll('[data-role="serial-mapping"] option')
    // placeholder + one serial mapping
    expect(options).toHaveLength(2)
    expect(w.text()).toContain('Arduino 串口')
    expect(w.text()).toContain('8081')
    expect(w.text()).not.toContain('Vite')
    expect(w.text()).not.toContain('停用的串口')
  })

  it('posts local_port and emits the connected payload', async () => {
    const w = mountDialog()
    await flushPromises()
    await w.find('[data-role="serial-mapping"]').setValue(8081)
    await w.find('[data-action="serial-connect"]').trigger('click')
    await flushPromises()

    expect(apiPost).toHaveBeenCalledWith('/api/terminal/serial/connect', { local_port: 8081 })
    const payload = w.emitted('connected')![0][0] as Record<string, any>
    expect(payload).toMatchObject({
      sessionId: 'sess-serial',
      title: 'Arduino 串口',
      recent: { kind: 'serial', mappingLocalPort: 8081 },
    })
  })

  it('shows the localized error when the server refuses (serial busy)', async () => {
    apiPost.mockResolvedValue({ ok: false, errcode: 'serial_busy' })
    const w = mountDialog()
    await flushPromises()
    await w.find('[data-role="serial-mapping"]').setValue(8081)
    await w.find('[data-action="serial-connect"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-role="error"]').text()).toContain('串口被占用')
    expect(w.emitted('connected')).toBeUndefined()
  })

  it('shows the empty hint when there is no serial mapping', async () => {
    apiGet.mockResolvedValue({ ports: [] })
    const w = mountDialog()
    await flushPromises()
    expect(w.find('[data-role="serial-none"]').exists()).toBe(true)
  })
})
