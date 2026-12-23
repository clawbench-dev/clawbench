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
      common: { loading: 'Loading...', cancel: 'Cancel', copied: 'Copied' },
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
        manageLead: 'Add, rename or remove server addresses here.',
        addServer: 'Add server',
        keepPassword: 'Leave blank to keep the current password',
        deleteConfirm: 'Delete the server "{name}"?',
        deleteFailed: 'Failed to delete the server',
        addressExists: 'That address is already in the list',
        copyAddress: 'Copy address',
        copyFailed: 'Failed to copy the address',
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
      stubs: { ChevronRight: true, Copy: true, LogOut: true, Pencil: true, Plus: true, Server: true, Settings: true, Trash2: true },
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

  it('asks for a password only when the entry has none, then saves and connects', async () => {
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
    expect(native.connectToServer).not.toHaveBeenCalled()

    input.value = 'typed-pass'
    input.dispatchEvent(new Event('input'))
    await flushPromises()
    ;(document.body.querySelector('.server-switch__password button') as HTMLButtonElement).click()
    await flushPromises()

    expect(native.saveServerNamed).toHaveBeenCalledWith(otherUrl, 'typed-pass', 'Other')
    expect(native.connectToServer).toHaveBeenCalledWith(otherUrl, 'typed-pass')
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

    it('does not switch when the click merely ends a text selection', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      const urlEl = document.body.querySelectorAll('.server-switch__url')[1]
      const range = document.createRange()
      range.selectNodeContents(urlEl)
      const selection = window.getSelection()!
      selection.removeAllRanges()
      selection.addRange(range)

      const row = document.body.querySelectorAll('.server-switch__row')[1] as HTMLElement
      row.click()
      await flushPromises()

      expect(native.connectToServer).not.toHaveBeenCalled()
      selection.removeAllRanges()
      wrapper.unmount()
    })

    it('does not switch when the address itself is clicked', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      window.getSelection()?.removeAllRanges()
      ;(document.body.querySelectorAll('.server-switch__url')[1] as HTMLElement).click()
      await flushPromises()

      expect(native.connectToServer).not.toHaveBeenCalled()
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

  describe('managing servers in the dialog', () => {
    beforeEach(() => {
      confirmMock.mockClear()
      confirmMock.mockResolvedValue(true)
    })

    async function openManage() {
      ;(document.body.querySelector('.server-switch__configure') as HTMLElement).click()
      await flushPromises()
    }

    async function typeInto(selector: string, index: number, value: string) {
      const input = document.body.querySelectorAll(selector)[index] as HTMLInputElement
      input.value = value
      input.dispatchEvent(new Event('input'))
      await flushPromises()
    }

    // 设置 › 关于 › 服务器配置 进来时直接在管理屏：用户来的是「配置」，
    // 不是「切换」，先让他多点一次「配置」按钮是多余的一步。
    it('opens straight on the manage screen when manageOnOpen is set', async () => {
      installNative()
      const wrapper = mount(ServerSwitchDialog, {
        props: { open: true, manageOnOpen: true },
        global: {
          plugins: [i18n],
          stubs: { ChevronRight: true, Copy: true, LogOut: true, Pencil: true, Plus: true, Server: true, Settings: true, Trash2: true },
        },
      })
      await flushPromises()

      expect(document.body.querySelector('.server-switch__manage')).toBeTruthy()
      expect(document.body.querySelectorAll('.server-switch__row--manage')).toHaveLength(2)
      expect(document.body.querySelector('.server-switch__configure')).toBeNull()
      wrapper.unmount()
    })

    it('switches to the editor without leaving the app, and back', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      await openManage()

      expect(document.body.querySelector('.server-switch__manage')).toBeTruthy()
      expect(document.body.querySelectorAll('.server-switch__row--manage')).toHaveLength(2)
      // No native page is asked for: the editing happens right here.
      expect(native.showServerDialog).not.toHaveBeenCalled()

      ;(document.body.querySelector('.server-switch__done') as HTMLElement).click()
      await flushPromises()

      expect(document.body.querySelector('.server-switch__manage')).toBeNull()
      expect(document.body.querySelectorAll('.server-switch__row')).toHaveLength(2)
      wrapper.unmount()
    })

    it('expands the row being edited instead of drawing a second card', async () => {
      installNative()
      const wrapper = mountDialog()
      await flushPromises()

      await openManage()
      expect(document.body.querySelectorAll('.server-switch__row--manage')).toHaveLength(2)

      ;(document.body.querySelectorAll('.server-switch__row--manage')[1].querySelector('.server-switch__action') as HTMLElement).click()
      await flushPromises()

      // Still two cards: the second one IS the editor, not an extra panel below it.
      const rows = document.body.querySelectorAll('.server-switch__row--manage')
      expect(rows).toHaveLength(2)
      expect(rows[1].classList.contains('is-editing')).toBe(true)
      expect(rows[1].querySelectorAll('.server-switch__input')).toHaveLength(3)
      // The row being edited keeps showing which server it is: its address is
      // the field's own value.
      expect((rows[1].querySelectorAll('.server-switch__input')[1] as HTMLInputElement).value).toBe(otherUrl)
      // The untouched row stays read-only and keeps its buttons.
      expect(rows[0].classList.contains('is-editing')).toBe(false)
      expect(rows[0].querySelectorAll('.server-switch__action')).toHaveLength(2)
      expect(rows[1].querySelectorAll('.server-switch__action')).toHaveLength(0)
      wrapper.unmount()
    })

    it('renames a server and keeps its password when the field is left blank', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      await openManage()
      ;(document.body.querySelectorAll('.server-switch__row--manage')[1].querySelector('.server-switch__action') as HTMLElement).click()
      await flushPromises()

      await typeInto('.server-switch__row--manage.is-editing .server-switch__input', 0, 'Renamed')
      ;(document.body.querySelector('.server-switch__row--manage.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      expect(native.saveServerNamed).toHaveBeenCalledWith(otherUrl, 'other-pass', 'Renamed')
      wrapper.unmount()
    })

    it('replaces the password when a new one is typed', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      await openManage()
      ;(document.body.querySelectorAll('.server-switch__row--manage')[1].querySelector('.server-switch__action') as HTMLElement).click()
      await flushPromises()

      await typeInto('.server-switch__row--manage.is-editing .server-switch__input', 2, 'new-pass')
      ;(document.body.querySelector('.server-switch__row--manage.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      expect(native.saveServerNamed).toHaveBeenCalledWith(otherUrl, 'new-pass', 'Other')
      wrapper.unmount()
    })

    it('re-keys another server when its address is edited', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      await openManage()
      ;(document.body.querySelectorAll('.server-switch__row--manage')[1].querySelector('.server-switch__action') as HTMLElement).click()
      await flushPromises()

      const moved = 'https://192.168.1.50:20000'
      await typeInto('.server-switch__row--manage.is-editing .server-switch__input', 1, moved)
      ;(document.body.querySelector('.server-switch__row--manage.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      // Written at the new address (name and credential carried over), old
      // address dropped — and no navigation, since this is not the server we
      // are connected to.
      expect(native.saveServerNamed).toHaveBeenCalledWith(moved, 'other-pass', 'Other')
      expect(native.removeServer).toHaveBeenCalledWith(otherUrl)
      expect(native.connectToServer).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('follows the new address when the server being used is moved', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      await openManage()
      // Row 0 is the server this window is served from.
      ;(document.body.querySelectorAll('.server-switch__row--manage')[0].querySelector('.server-switch__action') as HTMLElement).click()
      await flushPromises()

      const moved = 'https://192.168.1.60:20000'
      await typeInto('.server-switch__row--manage.is-editing .server-switch__input', 1, moved)
      ;(document.body.querySelector('.server-switch__row--manage.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      expect(native.saveServerNamed).toHaveBeenCalledWith(moved, 'current-pass', '')
      expect(native.removeServer).toHaveBeenCalledWith(currentUrl)
      // The shell's active pointer has to move too, or every later launch dials
      // the abandoned address.
      expect(native.connectToServer).toHaveBeenCalledWith(moved, 'current-pass')
      wrapper.unmount()
    })

    it('refuses an address that is already saved on another row', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      await openManage()
      ;(document.body.querySelectorAll('.server-switch__row--manage')[1].querySelector('.server-switch__action') as HTMLElement).click()
      await flushPromises()

      await typeInto('.server-switch__row--manage.is-editing .server-switch__input', 1, currentUrl)
      ;(document.body.querySelector('.server-switch__row--manage.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      expect(native.saveServerNamed).not.toHaveBeenCalled()
      expect(document.body.querySelector('.server-switch__error')?.textContent).toContain('already in the list')
      wrapper.unmount()
    })

    it('refuses an address it cannot parse when editing', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      await openManage()
      ;(document.body.querySelectorAll('.server-switch__row--manage')[1].querySelector('.server-switch__action') as HTMLElement).click()
      await flushPromises()

      await typeInto('.server-switch__row--manage.is-editing .server-switch__input', 1, 'not a url')
      ;(document.body.querySelector('.server-switch__row--manage.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      expect(native.saveServerNamed).not.toHaveBeenCalled()
      expect(document.body.querySelector('.server-switch__error')?.textContent).toContain('Enter a valid address')
      wrapper.unmount()
    })

    it('adds a server from the dialog', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      await openManage()
      ;(document.body.querySelector('.server-switch__add') as HTMLElement).click()
      await flushPromises()

      const url = 'http://192.168.1.9:20000'
      await typeInto('.server-switch__row--manage.is-editing .server-switch__input', 0, 'Office')
      await typeInto('.server-switch__row--manage.is-editing .server-switch__input', 1, url)
      await typeInto('.server-switch__row--manage.is-editing .server-switch__input', 2, 'office-pass')
      ;(document.body.querySelector('.server-switch__row--manage.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      expect(native.saveServerNamed).toHaveBeenCalledWith(url, 'office-pass', 'Office')
      wrapper.unmount()
    })

    it('rejects an address it cannot make sense of', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      await openManage()
      ;(document.body.querySelector('.server-switch__add') as HTMLElement).click()
      await flushPromises()

      // A bare IPv6 literal has nowhere to attach a port, so it is refused
      // rather than saved as an address the shell could never open.
      await typeInto('.server-switch__row--manage.is-editing .server-switch__input', 1, '240e:390:1234:5678::123')
      ;(document.body.querySelector('.server-switch__row--manage.is-editing') as HTMLFormElement).dispatchEvent(new Event('submit'))
      await flushPromises()

      expect(native.saveServerNamed).not.toHaveBeenCalled()
      expect(document.body.querySelector('.server-switch__error')?.textContent).toContain('Enter a valid address')
      wrapper.unmount()
    })

    it('asks before deleting, and deletes once confirmed', async () => {
      const native = installNative()
      const wrapper = mountDialog()
      await flushPromises()

      await openManage()
      ;(document.body.querySelectorAll('.server-switch__row--manage')[1].querySelectorAll('.server-switch__action')[1] as HTMLElement).click()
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

      await openManage()
      ;(document.body.querySelectorAll('.server-switch__row--manage')[1].querySelectorAll('.server-switch__action')[1] as HTMLElement).click()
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
      expect(rows[0].textContent).toContain('Running')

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

      // The saved rows stay in the ordinary list; the built-in one is not there.
      const savedList = document.body.querySelector('.server-switch__list')!
      expect(savedList.querySelectorAll('.server-switch__row')).toHaveLength(2)
      expect(savedList.textContent).not.toContain('This device')
      expect(document.body.querySelector('.server-switch__section-title')).toBeTruthy()
      expect(document.body.querySelector('.server-switch__divider')).toBeTruthy()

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
      expect(rows[0].textContent).toContain('Not running')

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
      expect(document.body.querySelector('.server-switch__status')).toBeNull()
      wrapper.unmount()
    })
  })
})
