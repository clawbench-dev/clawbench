import { describe, expect, it, beforeEach, afterEach, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick } from 'vue'

// The dialog posts to /api/terminal/ssh/connect. Mock the api helper so each
// test controls the server's answer without a network.
const apiPostMock = vi.fn()
const apiGetMock = vi.fn()
const apiDeleteMock = vi.fn()
vi.mock('@/utils/api', () => ({
  apiPost: (...args: unknown[]) => apiPostMock(...args),
  apiGet: (...args: unknown[]) => apiGetMock(...args),
  apiDelete: (...args: unknown[]) => apiDeleteMock(...args),
}))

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
  sshSavedLabel: '已保存的连接',
  sshSavedNone: '连到别的机器…',
  sshSavedManage: '管理连接…',
  sshSavedEmpty: '还没有保存的 SSH 连接。',
  sshHostKeyWarn: '这台机器的主机指纹变了，可能重装过系统，也可能有人冒充它。',
  sshHostKeyRecorded: '上次记下的',
  sshHostKeySeen: '这次看到的',
  sshHostKeyAccept: '接受新指纹',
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
  apiGetMock.mockReset()
  apiDeleteMock.mockReset()
  apiGetMock.mockResolvedValue({ items: [] })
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
    expect(emitted?.[0]?.[0]).toMatchObject({ sessionId: 'sess-1', title: 'dev@192.168.1.20' })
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

// ── P2: saved connections + host-key mismatch ────────────────────────────

async function selectSaved(id: string) {
  // The saved list is a list of rows now, not a <select>: click the row's pick
  // button (data-id identifies the row).
  const row = $(`.ssh-saved-row[data-id="${id}"] .ssh-saved-pick`) as HTMLElement
  row.click()
  await nextTick()
}

describe('SshConnectDialog — saved connections', () => {
  it('offers saved connections as a list and hides the manual form when one is picked', async () => {
    apiGetMock.mockResolvedValue({
      items: [{ id: 'c1', name: '开发机', host: '192.168.1.20', port: 22, username: 'dev', auth: 'password', has_secret: true }],
    })
    await mountDialog()
    await nextTick()
    await nextTick()

    // A visible list (not a hidden <select>).
    const list = $('[data-role="saved"]')
    expect(list).not.toBeNull()
    expect(list!.textContent).toContain('开发机')
    expect(list!.textContent).toContain('dev@192.168.1.20:22')

    await selectSaved('c1')
    // The manual form fields are gone while a saved connection is picked.
    expect($('[data-role="host"]')).toBeNull()
    expect($('[data-role="password"]')).toBeNull()
  })

  it('shows an empty-state hint (not a hidden block) when nothing is saved yet', async () => {
    await mountDialog()
    await nextTick()
    await nextTick()

    // The saved block is ALWAYS rendered: an empty list is a state with a hint,
    // not a reason to hide the whole section (that was the old bug).
    expect($('[data-role="saved-empty"]')).not.toBeNull()
    expect($('[data-role="saved"]')).toBeNull()
    // The manual form is still right there.
    expect($('[data-role="host"]')).not.toBeNull()
  })

  it('emits manage when the user clicks 管理连接', async () => {
    await mountDialog()
    await nextTick()
    ;($('[data-action="ssh-manage"]') as HTMLElement).click()
    await nextTick()
    expect(wrapper!.emitted('manage')).toBeTruthy()
  })

  it('deletes a saved connection from the list and re-reads it', async () => {
    apiGetMock.mockResolvedValue({
      items: [{ id: 'c1', name: '开发机', host: '192.168.1.20', port: 22, username: 'dev', auth: 'password', has_secret: true }],
    })
    apiDeleteMock.mockResolvedValue({ ok: true })
    await mountDialog()
    await nextTick()
    await nextTick()

    ;($('.ssh-saved-row[data-id="c1"] [data-action="ssh-saved-delete"]') as HTMLElement).click()
    await nextTick()
    await nextTick()
    expect(apiDeleteMock).toHaveBeenCalledWith('/api/ssh-connections/c1')
  })

  it('posts connection_id (not credentials) for a saved connection', async () => {
    apiGetMock.mockResolvedValue({
      items: [{ id: 'c1', name: '开发机', host: '192.168.1.20', port: 22, username: 'dev', auth: 'password', has_secret: true }],
    })
    apiPostMock.mockResolvedValue({ ok: true, sessionId: 'sess-saved' })
    await mountDialog()
    await nextTick()
    await nextTick()
    await selectSaved('c1')
    await clickConnect()

    expect(apiPostMock).toHaveBeenCalledTimes(1)
    const body = apiPostMock.mock.calls[0][1] as Record<string, unknown>
    expect(body).toEqual({ connection_id: 'c1' })
    expect(body.password).toBeUndefined()

    const emitted = wrapper!.emitted('connected') as Array<[{ sessionId: string; title: string }]>
    expect(emitted?.[0]?.[0]).toMatchObject({ sessionId: 'sess-saved', title: 'dev@192.168.1.20' })
    expect((emitted?.[0]?.[0] as { recent?: { kind: string; id: string } }).recent)
      .toMatchObject({ kind: 'ssh', id: 'c1', name: '开发机' })
  })

  it('still connects manually when no saved connection is picked', async () => {
    apiGetMock.mockResolvedValue({
      items: [{ id: 'c1', name: '开发机', host: '192.168.1.20', port: 22, username: 'dev', auth: 'password', has_secret: true }],
    })
    apiPostMock.mockResolvedValue({ ok: true, sessionId: 'sess-adhoc' })
    await mountDialog()
    await nextTick()
    await nextTick()

    await setValue('[data-role="host"]', '10.0.0.5')
    await setValue('[data-role="user"]', 'root')
    await setValue('[data-role="password"]', 'pw')
    await clickConnect()

    const body = apiPostMock.mock.calls[0][1] as Record<string, unknown>
    expect(body.host).toBe('10.0.0.5')
    expect(body.connection_id).toBeUndefined()
  })

  it('shows both fingerprints and an accept button on ssh_host_key_changed', async () => {
    apiGetMock.mockResolvedValue({
      items: [{ id: 'c1', name: '开发机', host: 'h', port: 22, username: 'dev', auth: 'password', has_secret: true }],
    })
    apiPostMock.mockResolvedValue({
      ok: false,
      errcode: 'ssh_host_key_changed',
      seen_host_key: 'SHA256:new',
      recorded_host_key: 'SHA256:old',
    })
    await mountDialog()
    await nextTick()
    await nextTick()
    await selectSaved('c1')
    await clickConnect()

    const warn = $('[data-role="host-key-warn"]')
    expect(warn).not.toBeNull()
    expect(warn!.textContent).toContain('SHA256:old')
    expect(warn!.textContent).toContain('SHA256:new')
    // The footer's primary action is now the accept button.
    expect($('[data-action="ssh-accept-host-key"]')).not.toBeNull()
    expect($('[data-action="ssh-connect"]')).toBeNull()
  })

  it('accepting the new fingerprint re-sends with the confirmed value', async () => {
    apiGetMock.mockResolvedValue({
      items: [{ id: 'c1', name: '开发机', host: 'h', port: 22, username: 'dev', auth: 'password', has_secret: true }],
    })
    apiPostMock
      .mockResolvedValueOnce({ ok: false, errcode: 'ssh_host_key_changed', seen_host_key: 'SHA256:new', recorded_host_key: 'SHA256:old' })
      .mockResolvedValueOnce({ ok: true, sessionId: 'sess-accepted' })

    await mountDialog()
    await nextTick()
    await nextTick()
    await selectSaved('c1')
    await clickConnect()

    ;($('[data-action="ssh-accept-host-key"]') as HTMLElement).click()
    await nextTick()
    await nextTick()

    expect(apiPostMock).toHaveBeenCalledTimes(2)
    const body = apiPostMock.mock.calls[1][1] as Record<string, unknown>
    expect(body.connection_id).toBe('c1')
    expect(body.accept_new_host_key).toBe(true)
    expect(body.accept_host_key_fingerprint).toBe('SHA256:new')

    const emitted = wrapper!.emitted('connected') as Array<[{ sessionId: string; title: string }]>
    expect(emitted?.[0]?.[0].sessionId).toBe('sess-accepted')
  })
})
