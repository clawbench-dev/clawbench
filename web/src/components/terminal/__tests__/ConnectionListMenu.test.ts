import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

const apiGet = vi.fn()
const apiPost = vi.fn()

vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => apiGet(...args),
  apiPost: (...args: unknown[]) => apiPost(...args),
}))

import ConnectionListMenu from '../ConnectionListMenu.vue'
import realI18n from '@/i18n'

const zhTerminal: Record<string, string> = {
  connListTitle: '服务器列表',
  connListSshSection: 'SSH 连接',
  connListSshEmpty: '还没有保存的 SSH 连接',
  connListSerialSection: '串口',
  connListSerialEmpty: '还没有登记过串口服务',
  sshMenuLabel: 'SSH 连接…',
  serialMenuLabel: '串口…',
  serialDialogTitle: '打开串口',
  sshManageMenuLabel: '管理 SSH 连接…',
  sshSessionFailed: '无法创建 SSH 会话',
  sshAuthFailed: '登录被拒绝',
  serialRefused: '串口打不开',
  serialDeviceOffline: '这台设备不在线，串口打不开',
}

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: { zh: { terminal: zhTerminal, common: { loading: '加载中…' } } },
})

// PopupMenu teleports and needs geometry; stub it to a plain slot renderer.
const PopupMenuStub = {
  props: ['show', 'targetElement'],
  template: '<div v-if="show" class="menu-stub"><slot /></div>',
}

const sshList = [
  { id: 'c1', name: '开发机', host: '192.168.1.20', port: 22, username: 'dev', auth: 'password', has_secret: true },
]
const serialList = [
  { id: 'svc-1', device_id: 'dev-1', name: 'uart0', protocol: 'serial', target: '/dev/ttyUSB0', enabled: true },
]

beforeEach(() => {
  apiGet.mockReset()
  apiPost.mockReset()
  apiGet.mockImplementation(async (url: string) => {
    if (url === '/api/ssh-connections') return { items: sshList }
    if (url === '/api/connections/devices') return { devices: [{ id: 'dev-1', name: '手机', capabilities: ['serial'], online: true }] }
    if (url.startsWith('/api/connections/services')) return { services: serialList }
    return {}
  })
})

function mountMenu() {
  return mount(ConnectionListMenu, {
    props: { show: true, targetElement: null },
    global: { plugins: [i18n], stubs: { PopupMenu: PopupMenuStub } },
  })
}

describe('ConnectionListMenu', () => {
  it('lists both saved SSH connections and registered serial services', async () => {
    const w = mountMenu()
    await flushPromises()
    const rows = w.findAll('.conn-menu-row')
    expect(rows).toHaveLength(2)
    expect(w.text()).toContain('开发机')
    expect(w.text()).toContain('dev@192.168.1.20:22')
    expect(w.text()).toContain('uart0')
    expect(w.text()).toContain('/dev/ttyUSB0')
  })

  it('shows empty hints for both sections when nothing is saved', async () => {
    apiGet.mockImplementation(async (url: string) => {
      if (url === '/api/ssh-connections') return { items: [] }
      if (url === '/api/connections/devices') return { devices: [] }
      return {}
    })
    const w = mountMenu()
    await flushPromises()
    expect(w.text()).toContain(zhTerminal.connListSshEmpty)
    expect(w.text()).toContain(zhTerminal.connListSerialEmpty)
  })

  it('connects an SSH connection with one click and emits connected + recent', async () => {
    apiPost.mockResolvedValue({ ok: true, sessionId: 'sess-1' })
    const w = mountMenu()
    await flushPromises()
    await w.find('[data-action="conn-ssh"]').trigger('click')
    await flushPromises()

    expect(apiPost).toHaveBeenCalledWith('/api/terminal/ssh/connect', { connection_id: 'c1' })
    const emitted = w.emitted('connected')!
    expect(emitted[0][0]).toMatchObject({
      kind: 'ssh',
      sessionId: 'sess-1',
      title: 'dev@192.168.1.20',
      recent: { kind: 'ssh', id: 'c1', name: '开发机' },
    })
    // The menu closes itself after a successful connect.
    expect(w.emitted('update:show')!.at(-1)).toEqual([false])
  })

  it('connects a serial service with one click', async () => {
    apiPost.mockResolvedValue({ ok: true, sessionId: 'sess-2' })
    const w = mountMenu()
    await flushPromises()
    await w.find('[data-action="conn-serial"]').trigger('click')
    await flushPromises()

    expect(apiPost).toHaveBeenCalledWith('/api/terminal/serial/connect', { device_id: 'dev-1', service_id: 'svc-1' })
    expect(w.emitted('connected')![0][0]).toMatchObject({
      kind: 'serial',
      sessionId: 'sess-2',
      recent: { kind: 'serial', id: 'dev-1:svc-1', deviceId: 'dev-1', serviceId: 'svc-1' },
    })
  })

  it('surfaces the localized failure and does not emit connected when the server refuses', async () => {
    apiPost.mockResolvedValue({ ok: false, errcode: 'ssh_auth_failed' })
    const w = mountMenu()
    await flushPromises()
    await w.find('[data-action="conn-ssh"]').trigger('click')
    await flushPromises()

    expect(w.emitted('connected')).toBeUndefined()
    // The message comes from the app-wide i18n (terminalConnect uses the global
    // instance, not the test's stub locale), so resolve the same key here.
    expect(w.text()).toContain(realI18n.global.t('terminal.sshAuthFailed'))
  })

  it('offers the three actions at the bottom: new SSH, new serial, manage SSH', async () => {
    const w = mountMenu()
    await flushPromises()
    await w.find('[data-action="conn-new-ssh"]').trigger('click')
    await w.find('[data-action="conn-new-serial"]').trigger('click')
    await w.find('[data-action="conn-manage-ssh"]').trigger('click')
    expect(w.emitted('new-ssh')).toBeTruthy()
    expect(w.emitted('new-serial')).toBeTruthy()
    expect(w.emitted('manage-ssh')).toBeTruthy()
  })
})

describe('connection list — terminal panel wiring', () => {
  const vue = readFileSync(resolve(__dirname, '../TerminalPanelContent.vue'), 'utf8')

  it('puts the server-list button right of the "+" in the tab bar', () => {
    const addAt = vue.indexOf('class="terminal-tab-add"')
    const connAt = vue.indexOf('class="terminal-tab-conn"')
    expect(addAt).toBeGreaterThan(-1)
    expect(connAt).toBeGreaterThan(addAt)
    const bar = vue.slice(vue.indexOf('class="terminal-tab-bar"'), vue.indexOf('<!-- New-tab menu'))
    expect(bar).toContain('data-action="conn-list"')
    expect(bar).toContain('@click="openConnList($event)"')
  })

  it('mounts the connection-list menu and wires its events', () => {
    expect(vue).toContain('<ConnectionListMenu')
    expect(vue).toContain('@connected="onConnectionListConnected"')
    expect(vue).toContain('@manage-ssh="openSshManage"')
    expect(vue).toContain("import ConnectionListMenu from '@/components/terminal/ConnectionListMenu.vue'")
  })

  it('no longer has "manage SSH connections" in the "+" menu', () => {
    const menu = vue.slice(vue.indexOf('<!-- New-tab menu'), vue.indexOf('<!-- Connection-list menu'))
    expect(menu).not.toContain('manage-ssh-connections')
  })

  it('the empty state shows recent connections and quick actions', () => {
    expect(vue).toContain('data-role="empty-extras"')
    expect(vue).toContain('data-action="recent-connect"')
    expect(vue).toContain('data-action="quick-new-ssh"')
    expect(vue).toContain('data-action="quick-manage-ssh"')
    expect(vue).toContain('connectRecent(r)')
  })

  it('the dialogs are mounted outside the tab-open branch so the empty state can open them', () => {
    const tabOpenStart = vue.indexOf('<template v-else>')
    const dialogsAt = vue.indexOf('<SshConnectDialog')
    expect(dialogsAt).toBeGreaterThan(tabOpenStart)
    // After the v-else block closes (the toolbar's closing </template>).
    const vElseEnd = vue.indexOf('    </template>', vue.indexOf('class="terminal-toolbar"'))
    expect(dialogsAt).toBeGreaterThan(vElseEnd)
  })
})
