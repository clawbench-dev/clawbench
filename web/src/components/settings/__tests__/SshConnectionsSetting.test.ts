import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

interface Conn {
  id: string
  name: string
  host: string
  port: number
  username: string
  auth: 'password' | 'key'
  has_secret: boolean
  identity_file?: string
  host_key?: string
  last_connected_at?: string
}

let list: Conn[] = []

// The device list / services for the "exit" picker (P3).
const devicesList = [{ id: 'dev-1', name: '办公室连接器', online: true }]
const servicesOn = [{ id: 'svc-1', name: 'SSH', host: '10.0.0.5', port: 22, enabled: true }]

const apiGet = vi.fn(async (url: string) => {
  if (url === '/api/ssh-connections/import-preview') {
    return { items: [{ host: 'devbox', hostname: '10.0.0.5', port: 2200, user: 'dev', identity_file: '/home/dev/.ssh/id_ed25519' }], path: '/home/dev/.ssh/config' }
  }
  if (url === '/api/connections/devices') return { devices: devicesList }
  if (url.startsWith('/api/connections/services')) return { services: servicesOn }
  return { items: list.map((c) => ({ ...c })) }
})
const apiPost = vi.fn(async (url: string, body: any) => {
  if (url === '/api/ssh-connections') {
    const c: Conn = {
      id: 'new-' + (list.length + 1),
      name: body.name, host: body.host, port: body.port, username: body.username,
      auth: body.auth, has_secret: Boolean(body.password || body.private_key),
    }
    list.push(c)
    return { ok: true, connection: c }
  }
  if (url.endsWith('/test')) {
    return { ok: true, seen_host_key: 'SHA256:x' }
  }
  if (url === '/api/ssh-connections/import') {
    return { ok: true, imported: body.items?.length ?? 0, skipped: 0 }
  }
  return { ok: true }
})
const apiPatch = vi.fn(async () => ({ ok: true }))
const apiDelete = vi.fn(async (url: string) => {
  const id = url.split('/').pop()!
  list = list.filter((c) => c.id !== id)
  return { ok: true }
})

vi.mock('@/utils/api', () => ({
  apiGet: (...args: any[]) => apiGet(...args),
  apiPost: (...args: any[]) => apiPost(...args),
  apiPatch: (...args: any[]) => apiPatch(...args),
  apiDelete: (...args: any[]) => apiDelete(...args),
}))

const toastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))

// Deleting asks through the shared confirm dialog (never window.confirm).
const dialogConfirm = vi.fn(async () => true)
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: (...args: unknown[]) => dialogConfirm(...args) }),
}))

// Real locale keys the page renders (a stub locale would make t() return
// the key, and an assertion on the text would test nothing).
const en = {
  settings: {
    items: {
      sshConnHasCredential: 'Credential stored',
      sshConnTestOk: 'Connection succeeded',
      sshConnTest: 'Test connection',
      sshConnImportConfirm: 'Import {n}',
      sshConnDeleted: 'Deleted',
      sshConnSaved: 'Saved',
      sshConnImported: 'Imported {imported}, skipped {skipped}',
      sshConnErrName: 'Enter a name',
      sshConnErrHost: 'Enter a host',
      sshConnErrPort: 'Port must be between 1 and 65535',
      sshConnErrUser: 'Enter a user name',
      sshConnErrCredential: 'Enter a password or private key',
      sshConnImportTitle: 'Import from ~/.ssh/config',
      sshConnImportHint: 'Reading {path} on the server.',
      sshConnImportEmpty: 'No importable hosts found.',
      sshConnImportLoading: 'Reading…',
      sshConnDeleteConfirm: 'Delete “{name}”?',
    },
  },
  terminal: {
    sshUnreachable: 'Cannot reach the host',
    sshAuthFailed: 'Login rejected',
    sshKeyInvalid: 'The private key cannot be used',
    sshHandshakeFailed: 'SSH handshake failed',
    sshHostKeyChanged: 'Host fingerprint changed',
    sshSessionFailed: 'Could not create the SSH session',
  },
  common: { edit: 'Edit', delete: 'Delete', cancel: 'Cancel', save: 'Save' },
}
const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })

const ModalDialogStub = {
  name: 'ModalDialog',
  props: ['open', 'title'],
  emits: ['close'],
  template: '<div v-if="open" class="modal-stub"><div class="modal-title">{{ title }}</div><slot /><slot name="footer" /></div>',
}

import SshConnectionsSetting from '../SshConnectionsSetting.vue'

function mountSetting() {
  return mount(SshConnectionsSetting, {
    global: {
      plugins: [i18n],
      stubs: { ModalDialog: ModalDialogStub, LoadingIndicator: true },
    },
  })
}

beforeEach(() => {
  list = []
  apiGet.mockClear()
  apiPost.mockClear()
  apiPatch.mockClear()
  apiDelete.mockClear()
  toastShow.mockClear()
})

describe('SshConnectionsSetting', () => {
  it('shows the empty state when there are no saved connections', async () => {
    const w = mountSetting()
    await flushPromises()
    expect(w.find('[data-role="empty"]').exists()).toBe(true)
  })

  it('lists saved connections with target and credential badges', async () => {
    list = [{ id: 'c1', name: '开发机', host: '192.168.1.20', port: 22, username: 'dev', auth: 'password', has_secret: true }]
    const w = mountSetting()
    await flushPromises()
    const row = w.find('.sshconn-row')
    expect(row.exists()).toBe(true)
    expect(row.text()).toContain('开发机')
    expect(row.text()).toContain('dev@192.168.1.20:22')
    expect(row.text()).toContain('Credential stored')
  })

  it('creates a connection from the form', async () => {
    const w = mountSetting()
    await flushPromises()
    await w.find('[data-action="sshconn-add"]').trigger('click')

    await w.find('[data-role="name"]').setValue('新机器')
    await w.find('[data-role="host"]').setValue('10.0.0.9')
    await w.find('[data-role="username"]').setValue('root')
    await w.find('[data-role="password"]').setValue('pw')
    await w.find('[data-action="sshconn-save"]').trigger('click')
    await flushPromises()

    expect(apiPost).toHaveBeenCalledWith('/api/ssh-connections', expect.objectContaining({
      name: '新机器', host: '10.0.0.9', port: 22, username: 'root', auth: 'password', password: 'pw',
    }))
  })

  it('validates before saving: no host → error, no request', async () => {
    const w = mountSetting()
    await flushPromises()
    await w.find('[data-action="sshconn-add"]').trigger('click')
    await w.find('[data-action="sshconn-save"]').trigger('click')
    expect(apiPost).not.toHaveBeenCalled()
    expect(w.find('[data-role="form-error"]').exists()).toBe(true)
  })

  it('a new connection needs a credential or an identity file', async () => {
    const w = mountSetting()
    await flushPromises()
    await w.find('[data-action="sshconn-add"]').trigger('click')
    await w.find('[data-role="name"]').setValue('n')
    await w.find('[data-role="host"]').setValue('h')
    await w.find('[data-role="username"]').setValue('u')
    // no password, no identity file
    await w.find('[data-action="sshconn-save"]').trigger('click')
    expect(apiPost).not.toHaveBeenCalled()

    // an identity file satisfies it
    await w.find('[data-role="identity-file"]').setValue('/home/u/.ssh/id_ed25519')
    await w.find('[data-action="sshconn-save"]').trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalled()
  })

  it('tests a connection through the server endpoint', async () => {
    list = [{ id: 'c1', name: 'x', host: 'h', port: 22, username: 'u', auth: 'password', has_secret: true }]
    const w = mountSetting()
    await flushPromises()
    await w.find('[data-action="sshconn-test"]').trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalledWith('/api/ssh-connections/c1/test', {})
    expect(w.find('.sshconn-row-result').text()).toContain('Connection succeeded')
  })

  it('shows a failure result with the localized sentence', async () => {
    list = [{ id: 'c1', name: 'x', host: 'h', port: 22, username: 'u', auth: 'password', has_secret: true }]
    apiPost.mockResolvedValueOnce({ ok: false, errcode: 'ssh_auth_failed' } as any)
    const w = mountSetting()
    await flushPromises()
    await w.find('[data-action="sshconn-test"]').trigger('click')
    await flushPromises()
    expect(w.find('.sshconn-row-result--err').exists()).toBe(true)
  })

  it('deletes a connection after confirmation', async () => {
    list = [{ id: 'c1', name: 'x', host: 'h', port: 22, username: 'u', auth: 'password', has_secret: true }]
    dialogConfirm.mockClear()
    dialogConfirm.mockResolvedValueOnce(true)
    const w = mountSetting()
    await flushPromises()
    await w.find('[data-action="sshconn-delete"]').trigger('click')
    await flushPromises()
    expect(dialogConfirm).toHaveBeenCalled()
    expect(apiDelete).toHaveBeenCalledWith('/api/ssh-connections/c1')
  })

  it('does not delete when the confirmation is declined', async () => {
    list = [{ id: 'c1', name: 'x', host: 'h', port: 22, username: 'u', auth: 'password', has_secret: true }]
    dialogConfirm.mockClear()
    dialogConfirm.mockResolvedValueOnce(false)
    const w = mountSetting()
    await flushPromises()
    await w.find('[data-action="sshconn-delete"]').trigger('click')
    await flushPromises()
    expect(apiDelete).not.toHaveBeenCalled()
  })

  it('previews ~/.ssh/config entries and imports only the ticked ones', async () => {
    const w = mountSetting()
    await flushPromises()
    await w.find('[data-action="sshconn-import"]').trigger('click')
    await flushPromises()

    expect(w.find('[data-import="devbox"]').exists()).toBe(true)
    await w.find('[data-import="devbox"]').setValue(true)
    await w.find('[data-action="sshconn-import-confirm"]').trigger('click')
    await flushPromises()

    expect(apiPost).toHaveBeenCalledWith('/api/ssh-connections/import', {
      items: [{ host: 'devbox', hostname: '10.0.0.5', port: 2200, user: 'dev', identity_file: '/home/dev/.ssh/id_ed25519' }],
    })
  })

  it('disables import-confirm until something is ticked', async () => {
    const w = mountSetting()
    await flushPromises()
    await w.find('[data-action="sshconn-import"]').trigger('click')
    await flushPromises()
    const btn = w.find('[data-action="sshconn-import-confirm"]')
    expect((btn.element as HTMLButtonElement).disabled).toBe(true)
  })

  // ── P3: device exit (via) ────────────────────────────────────────────

  it('offers a device exit picker and requires a service once a device is picked', async () => {
    const w = mountSetting()
    await flushPromises()
    await w.find('[data-action="sshconn-add"]').trigger('click')
    await flushPromises()

    const via = w.find('[data-role="via"]')
    expect(via.exists()).toBe(true)
    // The device list is loaded when the form opens.
    expect(via.text()).toContain('办公室连接器')

    // No via → no service picker.
    expect(w.find('[data-role="via-service"]').exists()).toBe(false)

    // Picking a device reveals the service picker and blocks saving until one
    // is chosen (a device only dials registered endpoints).
    await via.setValue('dev-1')
    await flushPromises()
    expect(w.find('[data-role="via-service"]').exists()).toBe(true)

    await w.find('[data-role="name"]').setValue('via-conn')
    await w.find('[data-role="host"]').setValue('10.0.0.5')
    await w.find('[data-role="username"]').setValue('dev')
    await w.find('[data-role="password"]').setValue('pw')
    await w.find('[data-action="sshconn-save"]').trigger('click')
    expect(apiPost).not.toHaveBeenCalled()

    await w.find('[data-role="via-service"]').setValue('svc-1')
    await w.find('[data-action="sshconn-save"]').trigger('click')
    await flushPromises()

    expect(apiPost).toHaveBeenCalledWith('/api/ssh-connections', expect.objectContaining({
      via: 'dev-1', via_service_id: 'svc-1',
    }))
  })

  it('sends empty via fields for a direct connection', async () => {
    const w = mountSetting()
    await flushPromises()
    await w.find('[data-action="sshconn-add"]').trigger('click')
    await flushPromises()

    await w.find('[data-role="name"]').setValue('direct')
    await w.find('[data-role="host"]').setValue('10.0.0.9')
    await w.find('[data-role="username"]').setValue('root')
    await w.find('[data-role="password"]').setValue('pw')
    await w.find('[data-action="sshconn-save"]').trigger('click')
    await flushPromises()

    const body = apiPost.mock.calls[apiPost.mock.calls.length - 1][1] as Record<string, unknown>
    expect(body.via).toBe('')
    expect(body.via_service_id).toBe('')
  })
})
