import { describe, expect, it, beforeEach, afterEach, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick } from 'vue'

// The dialog posts to /api/terminal/ssh/connect. Mock the api helper so each
// test controls the server's answer without a network.
const apiPostMock = vi.fn()
vi.mock('@/utils/api', () => ({ apiPost: (...args: unknown[]) => apiPostMock(...args) }))

import SshConnectDialog from '@/components/terminal/SshConnectDialog.vue'

const zhTerminal: Record<string, string> = {
  sshDialogTitle: '新建 SSH 连接',
  sshHost: '主机',
  sshHostPlaceholder: '192.168.1.20',
  sshPort: '端口',
  sshUser: '用户名',
  sshAuth: '认证方式',
  sshAuthPassword: '密码',
  sshAuthKey: '私钥',
  sshPassword: '密码',
  sshPrivateKey: '私钥',
  sshPrivateKeyPlaceholder: '-----BEGIN OPENSSH PRIVATE KEY-----',
  sshCredentialsHint: '只用于这一次连接，不保存。',
  sshConnect: '连接',
  sshMissingHost: '请填写主机地址（IP 或域名）',
  sshMissingUser: '请填写用户名',
  sshMissingPassword: '请填写密码',
  sshMissingKey: '请粘贴私钥',
  sshBadPort: '端口要在 1–65535 之间',
  sshSessionFailed: '无法创建 SSH 会话',
  sshAuthFailed: '登录被拒绝：用户名或密码不对',
  sshUnreachable: '连不上那台机器',
  sshSessionLimit: '终端会话数量已达上限',
  sshKeyInvalid: '私钥无法使用',
  sshHandshakeFailed: 'SSH 握手失败',
  sshSessionEnded: '这个 SSH 会话已经结束',
  close: '关闭',
  cancel: '取消',
}

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: { zh: { terminal: zhTerminal, common: { close: '关闭', cancel: '取消' } } },
})

let wrapper: VueWrapper<unknown> | null = null
let container: HTMLDivElement

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  apiPostMock.mockReset()
})

afterEach(() => {
  vi.useRealTimers()
  if (wrapper) {
    wrapper.unmount()
    wrapper = null
  }
  document.body.querySelectorAll('.modal-overlay').forEach(el => el.remove())
  if (container.parentNode) document.body.removeChild(container)
})

function $(sel: string) {
  return document.body.querySelector(sel) as HTMLElement | null
}

async function mountDialog(props = {}) {
  wrapper = mount(SshConnectDialog, {
    props: { open: true, ...props },
    global: { plugins: [i18n] },
    attachTo: container,
  })
  await nextTick()
  await nextTick()
  return wrapper
}

async function setValue(sel: string, value: string) {
  const el = $(sel) as HTMLInputElement | HTMLTextAreaElement
  el.value = value
  el.dispatchEvent(new Event('input'))
  await nextTick()
}

async function clickAuth(kind: 'password' | 'key') {
  ;($(`[data-auth="${kind}"]`) as HTMLElement).click()
  await nextTick()
}

async function clickConnect() {
  ;($('[data-action="ssh-connect"]') as HTMLElement).click()
  await nextTick()
  await nextTick()
}

describe('SshConnectDialog', () => {
  it('validates the host before posting anything', async () => {
    await mountDialog()
    await clickConnect()
    expect(apiPostMock).not.toHaveBeenCalled()
    expect($('[data-role="error"]')?.textContent).toBe(zhTerminal.sshMissingHost)
  })

  it('validates the port range', async () => {
    await mountDialog()
    await setValue('[data-role="host"]', '192.168.1.20')
    await setValue('[data-role="port"]', '70000')
    await setValue('[data-role="user"]', 'dev')
    await setValue('[data-role="password"]', 'x')
    await clickConnect()
    expect(apiPostMock).not.toHaveBeenCalled()
    expect($('[data-role="error"]')?.textContent).toBe(zhTerminal.sshBadPort)
  })

  it('requires a password in password mode', async () => {
    await mountDialog()
    await setValue('[data-role="host"]', '192.168.1.20')
    await setValue('[data-role="user"]', 'dev')
    await clickConnect()
    expect(apiPostMock).not.toHaveBeenCalled()
    expect($('[data-role="error"]')?.textContent).toBe(zhTerminal.sshMissingPassword)
  })

  it('switches to the private key field and requires it', async () => {
    await mountDialog()
    await setValue('[data-role="host"]', '192.168.1.20')
    await setValue('[data-role="user"]', 'dev')
    await clickAuth('key')
    expect($('[data-role="private-key"]')).not.toBeNull()
    expect($('[data-role="password"]')).toBeNull()
    await clickConnect()
    expect(apiPostMock).not.toHaveBeenCalled()
    expect($('[data-role="error"]')?.textContent).toBe(zhTerminal.sshMissingKey)
  })

  it('posts credentials in the body (never the URL) and emits the session id', async () => {
    apiPostMock.mockResolvedValue({ ok: true, sessionId: 'sess-1', kind: 'ssh' })
    await mountDialog({ cols: 120, rows: 40 })

    await setValue('[data-role="host"]', '192.168.1.20')
    await setValue('[data-role="user"]', 'dev')
    await setValue('[data-role="password"]', 'secret')
    await clickConnect()

    expect(apiPostMock).toHaveBeenCalledTimes(1)
    const [url, body] = apiPostMock.mock.calls[0] as [string, Record<string, unknown>]
    expect(url).toBe('/api/terminal/ssh/connect')
    expect(url).not.toContain('secret')
    expect(body).toMatchObject({
      host: '192.168.1.20', port: 22, user: 'dev', auth: 'password', password: 'secret',
      cols: 120, rows: 40,
    })

    const emitted = wrapper!.emitted('connected') as Array<[{ sessionId: string; title: string }]>
    expect(emitted?.[0]?.[0]).toEqual({ sessionId: 'sess-1', title: 'dev@192.168.1.20' })
  })

  it('sends private_key (not password) in key mode', async () => {
    apiPostMock.mockResolvedValue({ ok: true, sessionId: 'sess-2' })
    await mountDialog()

    await setValue('[data-role="host"]', '10.0.0.5')
    await setValue('[data-role="user"]', 'root')
    await clickAuth('key')
    await setValue('[data-role="private-key"]', '-----BEGIN OPENSSH PRIVATE KEY-----')
    await clickConnect()

    const body = apiPostMock.mock.calls[0][1] as Record<string, unknown>
    expect(body.auth).toBe('key')
    expect(body.private_key).toBe('-----BEGIN OPENSSH PRIVATE KEY-----')
    expect(body.password).toBeUndefined()
  })

  it('shows the localized sentence for a server errcode instead of the Go error', async () => {
    apiPostMock.mockResolvedValue({ ok: false, errcode: 'ssh_auth_failed', error: 'ssh: handshake failed: unable to authenticate' })
    await mountDialog()
    await setValue('[data-role="host"]', '192.168.1.20')
    await setValue('[data-role="user"]', 'dev')
    await setValue('[data-role="password"]', 'wrong')
    await clickConnect()

    expect($('[data-role="error"]')?.textContent).toBe(zhTerminal.sshAuthFailed)
    expect(wrapper!.emitted('connected')).toBeUndefined()
  })

  it('maps session_limit to its own message', async () => {
    apiPostMock.mockResolvedValue({ ok: false, errcode: 'session_limit' })
    await mountDialog()
    await setValue('[data-role="host"]', 'h')
    await setValue('[data-role="user"]', 'u')
    await setValue('[data-role="password"]', 'p')
    await clickConnect()
    expect($('[data-role="error"]')?.textContent).toBe(zhTerminal.sshSessionLimit)
  })

  it('shows the request-level message when the POST itself rejects', async () => {
    apiPostMock.mockRejectedValue(new Error('终端功能已关闭'))
    await mountDialog()
    await setValue('[data-role="host"]', 'h')
    await setValue('[data-role="user"]', 'u')
    await setValue('[data-role="password"]', 'p')
    await clickConnect()
    expect($('[data-role="error"]')?.textContent).toBe('终端功能已关闭')
  })

  it('clears the form when reopened, so a previous password never leaks', async () => {
    await mountDialog()
    await setValue('[data-role="host"]', '192.168.1.20')
    await setValue('[data-role="user"]', 'dev')
    await setValue('[data-role="password"]', 'secret')

    await wrapper!.setProps({ open: false })
    await nextTick()
    await wrapper!.setProps({ open: true })
    await nextTick()

    expect(($('[data-role="host"]') as HTMLInputElement).value).toBe('')
    expect(($('[data-role="password"]') as HTMLInputElement).value).toBe('')
  })

  it('does not close while a connect is in flight', async () => {
    vi.useFakeTimers()
    let resolvePost: (v: unknown) => void = () => {}
    apiPostMock.mockReturnValue(new Promise((r) => { resolvePost = r }))
    await mountDialog()
    await setValue('[data-role="host"]', 'h')
    await setValue('[data-role="user"]', 'u')
    await setValue('[data-role="password"]', 'p')
    await clickConnect()

    // ModalDialog plays a leave animation (a timer) before it emits close, so
    // advance timers to let that settle; the dialog's own `busy` guard is what
    // must swallow the close.
    ;($('.modal-close-btn') as HTMLElement | null)?.click()
    vi.advanceTimersByTime(500)
    await nextTick()
    expect(wrapper!.emitted('close')).toBeUndefined()

    resolvePost({ ok: true, sessionId: 's' })
    await nextTick()
    vi.advanceTimersByTime(500)
  })
})
