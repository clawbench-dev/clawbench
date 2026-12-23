import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import ServerSwitchDialog from '@/components/common/ServerSwitchDialog.vue'
import { useToast } from '@/composables/useToast'

const copyTextMock = vi.hoisted(() => vi.fn((_text: string, done?: () => void) => done?.()))
vi.mock('@/utils/clipboard', () => ({ copyText: copyTextMock }))

const confirmMock = vi.hoisted(() => vi.fn(async () => true))
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm: confirmMock }) }))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      common: { loading: 'Loading...', cancel: 'Cancel', copied: 'Copied', edit: 'Edit', delete: 'Delete' },
      login: {
        logout: 'Logout',
        passwordPlaceholder: 'Password',
        switchServer: 'Switch server',
        serverNamePlaceholder: 'Name (optional)',
        serverUrlPlaceholder: 'Enter server URL',
        serverPasswordPlaceholder: 'Enter password',
        duplicateServerName: 'That name is already used',
        invalidServerAddress: 'Enter a valid address',
      },
      serverSwitch: {
        title: 'Switch server',
        lead: 'Pick a server',
        empty: 'No saved servers',
        current: 'Current',
        connect: 'Connect',
        passwordFor: 'Password for {name}',
        loadFailed: 'Failed to load the server list',
        switchFailed: 'Failed to switch server',
        saveFailed: 'Failed to save the server password',
        thisDeviceSection: 'Built-in server',
        savedServers: 'Saved servers',
        thisDevice: 'This device',
        running: 'Running',
        stopped: 'Not running',
        configure: 'Server setup',
        addServer: 'Add server',
        keepPassword: 'Leave blank to keep the current password',
        deleteConfirm: 'Delete the server "{name}"?',
        deleteFailed: 'Failed to delete the server',
        addressExists: 'That address is already in the list',
        copyAddress: 'Copy address',
        copyFailed: 'Failed to copy the address',
        embeddedBadge: 'Built-in',
        online: 'Online',
        offline: 'Offline',
        start: 'Start',
        restart: 'Restart',
        startFailed: 'Failed to start the built-in server',
      },
    },
  },
})

const currentUrl = window.location.origin
const otherUrl = 'https://other.example:20000'

function mountDialog() {
  return mount(ServerSwitchDialog, {
    props: { open: true },
    global: {
      plugins: [i18n],
      stubs: {
        Copy: true, LogOut: true, MonitorSmartphone: true, Pencil: true, Play: true,
        Plus: true, RotateCw: true, Server: true, Trash2: true,
      },
    },
  })
}

function installNative(overrides: Record<string, unknown> = {}) {
  const native = {
    getServerList: () => JSON.stringify([
      { url: currentUrl, password: 'current-pass' },
      { url: otherUrl, password: 'other-pass', name: 'Other' },
    ]),
    connectToServer: vi.fn(),
    saveServerNamed: vi.fn(),
    removeServer: vi.fn(),
    showServerDialog: vi.fn(),
    probeServerOnline: vi.fn(async () => true),
    ...overrides,
  }
  ;(window as unknown as { ClawBenchNative: unknown }).ClawBenchNative = native
  return native
}

describe('ServerSwitchDialog', () => {
  beforeEach(() => {
    localStorage.clear()
  })

  afterEach(() => {
    // The copy confirmation is a timed toast; leaving it armed outlives the test.
    useToast().dismiss()
    delete (window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative
    document.body.querySelectorAll('.modal-overlay').forEach(el => el.remove())
  })

  it('renders the saved servers and marks the current one', async () => {
    installNative()
    const wrapper = mountDialog()
    await flushPromises()

    const rows = document.body.querySelectorAll('.server-switch__row')
    expect(rows).toHaveLength(2)
    expect(rows[0].classList.contains('is-current')).toBe(true)
    expect(rows[1].classList.contains('is-current')).toBe(false)

    wrapper.unmount()
  })

  it('switches immediately when the server has a saved password', async () => {
    const native = installNative()
    const wrapper = mountDialog()
    await flushPromises()

    ;(document.body.querySelectorAll('.server-switch__row')[1] as HTMLButtonElement).click()
    await flushPromises()

    expect(native.connectToServer).toHaveBeenCalledWith(otherUrl, 'other-pass')
    wrapper.unmount()
  })

  it('does nothing when clicking the current server', async () => {
    const native = installNative()
    const wrapper = mountDialog()
    await flushPromises()

    ;(document.body.querySelectorAll('.server-switch__row')[0] as HTMLButtonElement).click()
    await flushPromises()

    expect(native.connectToServer).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('asks for a password inside the row when the entry has none, then saves and connects', async () => {
    const native = installNative({
      getServerList: () => JSON.stringify([
        { url: currentUrl, password: 'current-pass' },
        { url: otherUrl, password: '', name: 'Other' },
      ]),
    })
    const wrapper = mountDialog()
    await flushPromises()

    ;(document.body.querySelectorAll('.server-switch__row')[1] as HTMLButtonElement).click()
    await flushPromises()

    const input = document.body.querySelector('.server-switch__password-input') as HTMLInputElement
    expect(input).toBeTruthy()
    // The ask lives inside the row itself, not in a form at the bottom.
    expect(input.closest('.server-switch__row')).toBeTruthy()
    expect(native.connectToServer).not.toHaveBeenCalled()

    input.value = 'typed-pass'
    input.dispatchEvent(new Event('input'))
    await flushPromises()
    ;(document.body.querySelector('.server-switch__row--auth .server-switch__connect') as HTMLButtonElement).click()
    await flushPromises()

    expect(native.saveServerNamed).toHaveBeenCalledWith(otherUrl, 'typed-pass', 'Other')
    expect(native.connectToServer).toHaveBeenCalledWith(otherUrl, 'typed-pass')
    wrapper.unmount()
  })

  it('can cancel the in-row password prompt', async () => {
    const native = installNative({
      getServerList: () => JSON.stringify([
        { url: currentUrl, password: 'current-pass' },
        { url: otherUrl, password: '', name: 'Other' },
      ]),
    })
    const wrapper = mountDialog()
    await flushPromises()

    ;(document.body.querySelectorAll('.server-switch__row')[1] as HTMLButtonElement).click()
    await flushPromises()
    expect(document.body.querySelector('.server-switch__password-input')).toBeTruthy()

    ;(document.body.querySelector('.server-switch__row--auth .fbtn') as HTMLButtonElement).click()
    await flushPromises()

    expect(document.body.querySelector('.server-switch__password-input')).toBeNull()
    expect(native.connectToServer).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('emits logout when the logout button is clicked', async () => {
    installNative()
    const wrapper = mountDialog()
    await flushPromises()

    ;(document.body.querySelector('.server-switch__logout') as HTMLButtonElement).click()
    await flushPromises()

    expect(wrapper.emitted('logout')).toBeTruthy()
    wrapper.unmount()
  })

  describe('address copy', () => {
    beforeEach(() => {
      copyTextMock.mockClear()
    })

    it('shows the address of an unnamed server so it can be copied', async () => {
      installNative()
      const wrapper = mountDialog()
      await flushPromises()

      const urls = Array.from(document.body.querySelectorAll('.server-switch__url'))
      expect(urls.map(el => el.textContent)).toEqual([currentUrl, otherUrl])
      wrapper.unmount()
    })

    it('copies the address from its button without switching servers', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      const copyBtn = document.body.querySelectorAll('.server-switch__copy')[1] as HTMLElement
      copyBtn.click()
      await flushPromises()

      expect(copyTextMock).toHaveBeenCalledWith(otherUrl, expect.any(Function), expect.any(Function))
      expect(native.connectToServer).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('puts the copy button beside the edit button, not at the address', async () => {
      installNative()
      const wrapper = mountDialog()
      await flushPromises()

      const row = document.body.querySelectorAll('.server-switch__row')[1]
      // The address line holds only the text — no button inside it.
      const address = row.querySelector('.server-switch__address')!
      expect(address.querySelectorAll('button')).toHaveLength(0)
      // Copy is the first of the three row actions (before copy/edit? order:
      // copy, edit, delete).
      const actions = row.querySelectorAll('.server-switch__action')
      expect(actions).toHaveLength(3)
      expect(actions[0].classList.contains('server-switch__copy')).toBe(true)
      wrapper.unmount()
    })

    it('switches when the address text itself is clicked', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      ;(document.body.querySelectorAll('.server-switch__url')[1] as HTMLElement).click()
      await flushPromises()

      expect(native.connectToServer).toHaveBeenCalledWith(otherUrl, 'other-pass')
      wrapper.unmount()
    })

    it('switches when the row is clicked with nothing selected', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      window.getSelection()?.removeAllRanges()
      ;(document.body.querySelectorAll('.server-switch__row')[1] as HTMLElement).click()
      await flushPromises()

      expect(native.connectToServer).toHaveBeenCalledWith(otherUrl, 'other-pass')
      wrapper.unmount()
    })
  })

  describe('online status dot', () => {
    it('shows a green dot for answers and an amber one for no answer, with the wording on hover', async () => {
      installNative({
        probeServerOnline: vi.fn(async (url: string) => url !== otherUrl),
      })
      const wrapper = mountDialog()
      await flushPromises()

      const dots = document.body.querySelectorAll('.server-switch__online')
      expect(dots).toHaveLength(2)
      expect(dots[0].classList.contains('is-online')).toBe(true)
      expect(dots[0].getAttribute('title')).toBe('Online')
      expect(dots[1].classList.contains('is-offline')).toBe(true)
      expect(dots[1].getAttribute('title')).toBe('Offline')
      wrapper.unmount()
    })

    it('sits right in front of the row text, not among the row actions', async () => {
      installNative()
      const wrapper = mountDialog()
      await flushPromises()

      const rows = document.body.querySelectorAll('.server-switch__row')
      // Named entry: dot leads the name line.
      const name = rows[1].querySelector('.server-switch__name')!
      expect(name.firstElementChild!.classList.contains('server-switch__online')).toBe(true)
      // Unnamed entry: dot leads the address line instead.
      const address = rows[0].querySelector('.server-switch__address')!
      expect(address.firstElementChild!.classList.contains('server-switch__online')).toBe(true)
      // Nothing beside the buttons any more.
      expect(rows[1].querySelector(':scope > .server-switch__online')).toBeNull()
      expect(rows[0].querySelector(':scope > .server-switch__online')).toBeNull()
      wrapper.unmount()
    })

    it('leads the built-in row name too, before the 内嵌 badge', async () => {
      installNative({
        getEmbeddedServer: () => JSON.stringify({
          url: 'http://127.0.0.1:20000',
          password: 'built-in-pass',
          running: true,
        }),
      })
      const wrapper = mountDialog()
      await flushPromises()

      const row = document.body.querySelector('.server-switch__row--embedded')!
      const name = row.querySelector('.server-switch__name')!
      expect(name.firstElementChild!.classList.contains('server-switch__online')).toBe(true)
      expect(name.querySelector('.server-switch__name-text')).toBeTruthy()
      expect(row.querySelector(':scope > .server-switch__online')).toBeNull()
      wrapper.unmount()
    })

    it('uses the own probe in the main process when the host provides one', async () => {
      const probe = vi.fn(async () => true)
      installNative({ probeServerOnline: probe })
      const wrapper = mountDialog()
      await flushPromises()

      expect(probe).toHaveBeenCalledWith(currentUrl)
      expect(probe).toHaveBeenCalledWith(otherUrl)
      wrapper.unmount()
    })
  })

  describe('row editing without a separate manage screen', () => {
    beforeEach(() => {
      confirmMock.mockClear()
      confirmMock.mockResolvedValue(true)
    })

    async function typeInto(selector: string, index: number, value: string) {
      const input = document.body.querySelectorAll(selector)[index] as HTMLInputElement
      input.value = value
      input.dispatchEvent(new Event('input'))
      await flushPromises()
    }

    function editRow(index: number) {
      const row = document.body.querySelectorAll('.server-switch__row')[index]
      ;(row.querySelector('.server-switch__action--edit') as HTMLElement).click()
    }

    it('has no separate configure screen: the edit pencil is on each row', async () => {
      installNative()
      const wrapper = mountDialog()
      await flushPromises()

      expect(document.body.querySelector('.server-switch__configure')).toBeNull()
      expect(document.body.querySelector('.server-switch__manage')).toBeNull()
      const rows = document.body.querySelectorAll('.server-switch__row')
      // copy + edit + delete
      expect(rows[1].querySelectorAll('.server-switch__action')).toHaveLength(3)
      wrapper.unmount()
    })

    it('expands the row being edited in place', async () => {
      installNative()
      const wrapper = mountDialog()
      await flushPromises()

      editRow(1)
      await flushPromises()

      const rows = document.body.querySelectorAll('.server-switch__row')
      expect(rows).toHaveLength(2)
      expect(rows[1].classList.contains('is-editing')).toBe(true)
      expect(rows[1].querySelectorAll('.server-switch__input')).toHaveLength(3)
      expect((rows[1].querySelectorAll('.server-switch__input')[1] as HTMLInputElement).value).toBe(otherUrl)
      expect(rows[0].classList.contains('is-editing')).toBe(false)
      wrapper.unmount()
    })

    it('clicking the pencil does not switch servers', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      editRow(1)
      await flushPromises()

      expect(native.connectToServer).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('renames a server and keeps its password when the field is left blank', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      editRow(1)
      await flushPromises()

      await typeInto('.server-switch__row.is-editing .server-switch__input', 0, 'Renamed')
      ;(document.body.querySelector('.server-switch__row.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      expect(native.saveServerNamed).toHaveBeenCalledWith(otherUrl, 'other-pass', 'Renamed')
      wrapper.unmount()
    })

    it('replaces the password when a new one is typed', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      editRow(1)
      await flushPromises()

      await typeInto('.server-switch__row.is-editing .server-switch__input', 2, 'new-pass')
      ;(document.body.querySelector('.server-switch__row.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      expect(native.saveServerNamed).toHaveBeenCalledWith(otherUrl, 'new-pass', 'Other')
      wrapper.unmount()
    })

    it('re-keys another server when its address is edited', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      editRow(1)
      await flushPromises()

      const moved = 'https://192.168.1.50:20000'
      await typeInto('.server-switch__row.is-editing .server-switch__input', 1, moved)
      ;(document.body.querySelector('.server-switch__row.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      expect(native.saveServerNamed).toHaveBeenCalledWith(moved, 'other-pass', 'Other')
      expect(native.removeServer).toHaveBeenCalledWith(otherUrl)
      expect(native.connectToServer).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('follows the new address when the server being used is moved', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      // Row 0 is the server this window is served from.
      editRow(0)
      await flushPromises()

      const moved = 'https://192.168.1.60:20000'
      await typeInto('.server-switch__row.is-editing .server-switch__input', 1, moved)
      ;(document.body.querySelector('.server-switch__row.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      expect(native.saveServerNamed).toHaveBeenCalledWith(moved, 'current-pass', '')
      expect(native.removeServer).toHaveBeenCalledWith(currentUrl)
      expect(native.connectToServer).toHaveBeenCalledWith(moved, 'current-pass')
      wrapper.unmount()
    })

    it('connects to the edited server from inside the editor', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      editRow(1)
      await flushPromises()

      const moved = 'https://192.168.1.70:20000'
      await typeInto('.server-switch__row.is-editing .server-switch__input', 1, moved)
      const actions = Array.from(document.body.querySelectorAll('.server-switch__row.is-editing .server-switch__editor-actions button')) as HTMLButtonElement[]
      actions.find(b => b.textContent?.includes('Connect'))!.click()
      await flushPromises()

      expect(native.saveServerNamed).toHaveBeenCalledWith(moved, 'other-pass', 'Other')
      expect(native.connectToServer).toHaveBeenCalledWith(moved, 'other-pass')
      wrapper.unmount()
    })

    it('refuses an address that is already saved on another row', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      editRow(1)
      await flushPromises()

      await typeInto('.server-switch__row.is-editing .server-switch__input', 1, currentUrl)
      ;(document.body.querySelector('.server-switch__row.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      expect(native.saveServerNamed).not.toHaveBeenCalled()
      expect(document.body.querySelector('.server-switch__error')?.textContent).toContain('already in the list')
      wrapper.unmount()
    })

    it('refuses an address it cannot parse when editing', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      editRow(1)
      await flushPromises()

      await typeInto('.server-switch__row.is-editing .server-switch__input', 1, 'not a url')
      ;(document.body.querySelector('.server-switch__row.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      expect(native.saveServerNamed).not.toHaveBeenCalled()
      expect(document.body.querySelector('.server-switch__error')?.textContent).toContain('Enter a valid address')
      wrapper.unmount()
    })

    it('adds a server from the dialog', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      ;(document.body.querySelector('.server-switch__add') as HTMLElement).click()
      await flushPromises()

      const url = 'http://192.168.1.9:20000'
      await typeInto('.server-switch__row.is-editing .server-switch__input', 0, 'Office')
      await typeInto('.server-switch__row.is-editing .server-switch__input', 1, url)
      await typeInto('.server-switch__row.is-editing .server-switch__input', 2, 'office-pass')
      ;(document.body.querySelector('.server-switch__row.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      expect(native.saveServerNamed).toHaveBeenCalledWith(url, 'office-pass', 'Office')
      wrapper.unmount()
    })

    it('rejects an address it cannot make sense of', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      ;(document.body.querySelector('.server-switch__add') as HTMLElement).click()
      await flushPromises()

      await typeInto('.server-switch__row.is-editing .server-switch__input', 1, '240e:390:1234:5678::123')
      ;(document.body.querySelector('.server-switch__row.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      expect(native.saveServerNamed).not.toHaveBeenCalled()
      expect(document.body.querySelector('.server-switch__error')?.textContent).toContain('Enter a valid address')
      wrapper.unmount()
    })

    it('asks before deleting, and deletes once confirmed', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      const row = document.body.querySelectorAll('.server-switch__row')[1]
      ;(row.querySelector('.server-switch__action--delete') as HTMLElement).click()
      await flushPromises()

      expect(confirmMock).toHaveBeenCalledWith('Delete the server "Other"?', { dangerous: true })
      expect(native.removeServer).toHaveBeenCalledWith(otherUrl)
      wrapper.unmount()
    })

    it('keeps the server when the confirmation is declined', async () => {
      confirmMock.mockResolvedValue(false)
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      const row = document.body.querySelectorAll('.server-switch__row')[1]
      ;(row.querySelector('.server-switch__action--delete') as HTMLElement).click()
      await flushPromises()

      expect(native.removeServer).not.toHaveBeenCalled()
      wrapper.unmount()
    })
  })

  describe('built-in server', () => {
    const builtInUrl = 'http://127.0.0.1:20000'

    it('lists it above the saved servers and connects in one click', async () => {
      const native = installNative({
        getEmbeddedServer: () => JSON.stringify({
          url: builtInUrl,
          password: 'built-in-pass',
          running: true,
        }),
      })
      const wrapper = mountDialog()
      await flushPromises()

      const rows = document.body.querySelectorAll('.server-switch__row')
      expect(rows).toHaveLength(3)
      expect(rows[0].textContent).toContain('This device')

      ;(rows[0] as HTMLButtonElement).click()
      await flushPromises()

      expect(native.connectToServer).toHaveBeenCalledWith(builtInUrl, 'built-in-pass')
      wrapper.unmount()
    })

    it('gives it a section of its own, apart from the saved list', async () => {
      installNative({
        getEmbeddedServer: () => JSON.stringify({
          url: builtInUrl,
          password: 'built-in-pass',
          running: true,
        }),
      })
      const wrapper = mountDialog()
      await flushPromises()

      const sections = document.body.querySelectorAll('.server-switch__section')
      expect(sections).toHaveLength(2)

      const builtInSection = document.body.querySelector('.server-switch__section--embedded')!
      expect(builtInSection.textContent).toContain('Built-in server')
      const builtInRows = builtInSection.querySelectorAll('.server-switch__row')
      expect(builtInRows).toHaveLength(1)
      expect(builtInRows[0].classList.contains('server-switch__row--embedded')).toBe(true)
      // The badge marks it as the server the app ships with.
      expect(builtInRows[0].textContent).toContain('Built-in')

      const savedList = document.body.querySelector('.server-switch__list')!
      expect(savedList.querySelectorAll('.server-switch__row')).toHaveLength(2)
      expect(savedList.textContent).not.toContain('This device')
      expect(document.body.querySelector('.server-switch__section-title')).toBeTruthy()
      expect(document.body.querySelector('.server-switch__divider')).toBeTruthy()

      wrapper.unmount()
    })

    it('offers restart only on the built-in server row', async () => {
      installNative({
        getEmbeddedServer: () => JSON.stringify({
          url: builtInUrl,
          password: 'built-in-pass',
          running: true,
        }),
      })
      const wrapper = mountDialog()
      await flushPromises()

      const rows = document.body.querySelectorAll('.server-switch__row')
      expect(rows[0].querySelector('.server-switch__power')?.textContent).toContain('Restart')
      expect(rows[1].querySelector('.server-switch__power')).toBeNull()
      expect(rows[2].querySelector('.server-switch__power')).toBeNull()
      // No pencil/trash on the built-in row either — only its copy button.
      expect(rows[0].querySelector('.server-switch__action--edit')).toBeNull()
      expect(rows[0].querySelector('.server-switch__action--delete')).toBeNull()
      expect(rows[0].querySelectorAll('.server-switch__action')).toHaveLength(1)
      wrapper.unmount()
    })

    it('offers start when the built-in server is stopped, and starts it', async () => {
      let running = false
      const native = installNative({
        getEmbeddedServer: () => JSON.stringify({
          url: builtInUrl,
          password: 'built-in-pass',
          running,
        }),
        startEmbeddedServer: vi.fn(async () => {
          running = true
          return JSON.stringify({ ok: true, url: builtInUrl })
        }),
        restartEmbeddedServer: vi.fn(),
      })
      const wrapper = mountDialog()
      await flushPromises()

      const powerBtn = document.body.querySelector('.server-switch__row .server-switch__power') as HTMLButtonElement
      expect(powerBtn.textContent).toContain('Start')
      powerBtn.click()
      await flushPromises()

      expect(native.startEmbeddedServer).toHaveBeenCalled()
      expect(native.restartEmbeddedServer).not.toHaveBeenCalled()

      const after = document.body.querySelector('.server-switch__row .server-switch__power') as HTMLButtonElement
      expect(after.textContent).toContain('Restart')
      wrapper.unmount()
    })

    it('restarts the built-in server when it is running', async () => {
      const native = installNative({
        getEmbeddedServer: () => JSON.stringify({
          url: builtInUrl,
          password: 'built-in-pass',
          running: true,
        }),
        startEmbeddedServer: vi.fn(),
        restartEmbeddedServer: vi.fn(async () => JSON.stringify({ ok: true, url: builtInUrl })),
      })
      const wrapper = mountDialog()
      await flushPromises()

      ;(document.body.querySelector('.server-switch__row .server-switch__power') as HTMLElement).click()
      await flushPromises()

      expect(native.restartEmbeddedServer).toHaveBeenCalled()
      expect(native.startEmbeddedServer).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('talks the failure message when the start is refused', async () => {
      installNative({
        getEmbeddedServer: () => JSON.stringify({
          url: builtInUrl,
          password: 'built-in-pass',
          running: false,
        }),
        startEmbeddedServer: vi.fn(async () => JSON.stringify({ ok: false, error: 'nope' })),
      })
      const wrapper = mountDialog()
      await flushPromises()

      ;(document.body.querySelector('.server-switch__row .server-switch__power') as HTMLElement).click()
      await flushPromises()

      expect(document.body.querySelector('.server-switch__error')?.textContent).toBe('nope')
      wrapper.unmount()
    })

    it('connects without a password prompt so a stopped server can be started', async () => {
      // The shell starts it on demand and supplies the credential; asking the
      // user for a password they have never seen would be a dead end.
      const native = installNative({
        getEmbeddedServer: () => JSON.stringify({
          url: builtInUrl,
          password: '',
          running: false,
        }),
      })
      const wrapper = mountDialog()
      await flushPromises()

      const rows = document.body.querySelectorAll('.server-switch__row')

      ;(rows[0] as HTMLButtonElement).click()
      await flushPromises()

      expect(document.body.querySelector('.server-switch__password-input')).toBeNull()
      expect(native.connectToServer).toHaveBeenCalledWith(builtInUrl, '')
      wrapper.unmount()
    })

    it('stays hidden in a shell that has no built-in server', async () => {
      installNative({ getEmbeddedServer: () => 'null' })
      const wrapper = mountDialog()
      await flushPromises()

      const rows = document.body.querySelectorAll('.server-switch__row')
      expect(rows).toHaveLength(2)
      expect(document.body.querySelector('.server-switch__section--embedded')).toBeNull()
      wrapper.unmount()
    })
  })
})
