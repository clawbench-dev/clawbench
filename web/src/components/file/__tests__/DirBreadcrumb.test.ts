import { describe, expect, it, vi, afterEach, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import DirBreadcrumb from '@/components/file/DirBreadcrumb.vue'
import { _setWideScreenForTest, _resetForTest } from '@/composables/useWideScreenLayout.ts'

vi.mock('@/stores/app', () => ({
  store: { state: { projectRoot: '/project' } },
}))
// The real module, so a test can temporarily blank projectRoot (the same
// reactive object the component reads).
import { store } from '@/stores/app'

const mockCopyText = vi.hoisted(() => vi.fn())
vi.mock('@/utils/clipboard', () => ({
  copyText: mockCopyText,
}))

const LucideStub = { template: '<span class="lucide-stub" />' }

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      jump: { copyPath: 'Copy path' },
      common: { copied: 'Copied' },
    },
  },
})

const mockToast = { show: vi.fn() }

function mountBreadcrumb(props: Record<string, any> = {}) {
  return mount(DirBreadcrumb, {
    props: { path: '', ...props },
    global: {
      stubs: { 'lucide-vue-next': LucideStub },
      plugins: [i18n],
      provide: { toast: mockToast },
    },
  })
}

/**
 * Mount as ProjectDialog does: no project concept, so "" already means the
 * filesystem top level. Its breadcrumbs therefore have NO extra filesystem-root
 * crumb and Home keeps the plain "up to the top" meaning.
 */
function mountPicker(props: Record<string, any> = {}) {
  return mountBreadcrumb({ projectScoped: false, ...props })
}

describe('DirBreadcrumb', () => {
  // ── reconstructPath (exposed via navigate emission) ──
  // Absolute paths here are the ProjectDialog picker shape (projectScoped=false),
  // which has no project concept: its crumbs keep the absolute form and Home
  // means the filesystem top level.

  describe('reconstructPath via navigate emission', () => {
    it('reconstructs Unix path from segments, preserving the absolute form', async () => {
      const wrapper = mountPicker({ path: '/home/user/docs' })
      const crumbs = wrapper.findAll('.crumb')
      // crumbs[0] = Home, crumbs[1] = "home", crumbs[2] = "user", crumbs[3] = "docs"
      // The input path is absolute, so the crumb must stay absolute — a
      // rootless "home" would be re-read as relative to the browse root.
      await crumbs[1].trigger('click')
      const emitted = wrapper.emitted('navigate')
      expect(emitted).toBeTruthy()
      expect(emitted![emitted!.length - 1][0]).toBe('/home')
    })

    it('reconstructs Windows path from segments', async () => {
      const wrapper = mountPicker({ path: 'C:\\Users\\admin\\docs' })
      const crumbs = wrapper.findAll('.crumb')
      // parts: ["C:\", "Users", "admin", "docs"]
      // crumbs[0] = Home, crumbs[1] = "C:\", crumbs[2] = "Users", …
      // Click "Users" (not last) => "C:\Users" (already absolute — the drive
      // root carries its own separator, so no "/" is prepended)
      await crumbs[2].trigger('click')
      const emitted = wrapper.emitted('navigate')
      expect(emitted).toBeTruthy()
      expect(emitted![emitted!.length - 1][0]).toBe('C:\\Users')
    })

    it('reconstructs Windows path to drive root', async () => {
      const wrapper = mountPicker({ path: 'C:\\Users\\admin' })
      const crumbs = wrapper.findAll('.crumb')
      // Click "C:\" (not last) => navigate with "C:\"
      await crumbs[1].trigger('click')
      const emitted = wrapper.emitted('navigate')
      expect(emitted).toBeTruthy()
      expect(emitted![emitted!.length - 1][0]).toBe('C:\\')
    })
  })

  // ── parts computed ──

  describe('parts computed', () => {
    it('splits Unix path into segments', () => {
      const wrapper = mountPicker({ path: '/home/user/docs' })
      // crumbs: [Home, "home", "user", "docs"]
      const crumbs = wrapper.findAll('.crumb')
      expect(crumbs.length).toBe(4) // home + 3 segments
      expect(crumbs[1].text()).toBe('home')
      expect(crumbs[2].text()).toBe('user')
      expect(crumbs[3].text()).toBe('docs')
    })

    it('merges bare drive letter C: into C:\\', () => {
      const wrapper = mountPicker({ path: 'C:\\Users\\admin' })
      const crumbs = wrapper.findAll('.crumb')
      // splitPath("C:\Users\admin") => ["C:", "Users", "admin"]
      // parts merges "C:" => "C:\", so parts = ["C:\", "Users", "admin"]
      // crumbs: [Home, "C:\", "Users", "admin"]
      expect(crumbs[1].text()).toBe('C:\\')
    })

    it('merges bare drive letter D: into D:\\', () => {
      const wrapper = mountPicker({ path: 'D:\\Projects\\app' })
      const crumbs = wrapper.findAll('.crumb')
      expect(crumbs[1].text()).toBe('D:\\')
    })

    it('returns empty for an empty path in the picker (no project concept)', () => {
      // The file manager keeps the bar at its project root (see below); the
      // picker has no root to name, so "" is genuinely nothing to show.
      const wrapper = mountPicker({ path: '' })
      expect(wrapper.find('.dir-breadcrumb').exists()).toBe(false)
    })

    it('returns empty for dot path in the picker', () => {
      // "." carries no segments, so the picker (no project root to name) has
      // nothing to render. In the file manager "." IS the project root, which
      // now keeps the bar — covered below.
      const wrapper = mountPicker({ path: '.' })
      expect(wrapper.find('.dir-breadcrumb').exists()).toBe(false)
    })

    it('marks last crumb as current', () => {
      const wrapper = mountBreadcrumb({ path: '/home/user' })
      const crumbs = wrapper.findAll('.crumb')
      // Last crumb should have .current class
      expect(crumbs[crumbs.length - 1].classes()).toContain('current')
    })

    it('does not navigate on last crumb click (current)', async () => {
      const wrapper = mountBreadcrumb({ path: '/home/user' })
      const crumbs = wrapper.findAll('.crumb')
      // Last crumb is "current" — clicking should not emit navigate
      await crumbs[crumbs.length - 1].trigger('click')
      // The template: i < parts.length - 1 condition prevents emission
      expect(wrapper.emitted('navigate')).toBeUndefined()
    })
  })

  // ── Two roots: Home = project root, extra crumb = filesystem root ──

  describe('project vs filesystem root', () => {
    it('Home always targets the project root while browsing an external dir', async () => {
      // The whole point of Plan A: Home is a predictable "get me out of here"
      // exit no matter how deep into the filesystem the user wandered.
      const wrapper = mountBreadcrumb({ path: '/var/log' })
      const home = wrapper.find('.crumb-home')
      expect(home.exists()).toBe(true)
      await home.trigger('click')
      expect(wrapper.emitted('navigate')![0][0]).toBe('')
    })

    it('Home targets the project root for a project-relative browse too', async () => {
      const wrapper = mountBreadcrumb({ path: 'web/src' })
      await wrapper.find('.crumb-home').trigger('click')
      expect(wrapper.emitted('navigate')![0][0]).toBe('')
    })

    it('renders a filesystem-root crumb only while browsing externally', () => {
      // Without it there would be no way back up to "/" once Home means
      // "project root" — Back alone walks up and strands the user at the root.
      expect(mountBreadcrumb({ path: '/var/log' }).find('.crumb-fs-root').exists()).toBe(true)
      expect(mountBreadcrumb({ path: 'web/src' }).find('.crumb-fs-root').exists()).toBe(false)
    })

    it('the filesystem-root crumb navigates to "/"', async () => {
      const wrapper = mountBreadcrumb({ path: '/var/log' })
      await wrapper.find('.crumb-fs-root').trigger('click')
      expect(wrapper.emitted('navigate')![0][0]).toBe('/')
    })

    it('the filesystem-root crumb targets the drive root on Windows', async () => {
      const wrapper = mountBreadcrumb({ path: 'C:\\Users\\admin' })
      await wrapper.find('.crumb-fs-root').trigger('click')
      expect(wrapper.emitted('navigate')![0][0]).toBe('C:/')
    })

    it('marks the Home crumb as external while browsing outside the project', () => {
      expect(mountBreadcrumb({ path: '/var/log' }).find('.crumb-home').classes()).toContain('external')
      expect(mountBreadcrumb({ path: 'web/src' }).find('.crumb-home').classes()).not.toContain('external')
    })

    it('the picker (no project concept) gets no filesystem-root crumb', () => {
      // Its "" already means the filesystem top level, so Home covers it.
      expect(mountPicker({ path: '/home/user' }).find('.crumb-fs-root').exists()).toBe(false)
    })

    it('the picker Home still goes to the filesystem top level', async () => {
      const wrapper = mountPicker({ path: '/home/user' })
      await wrapper.find('.crumb-home').trigger('click')
      expect(wrapper.emitted('navigate')![0][0]).toBe('')
    })
  })

  // ── The project root itself ──

  describe('at the project root', () => {
    it('keeps the breadcrumb visible with an empty (project-relative) path', () => {
      // The file manager passes "" at the project root. Hiding the bar there
      // removed the only place that names the current location and offers the
      // copy-path button.
      const wrapper = mountBreadcrumb({ path: '' })
      expect(wrapper.find('.dir-breadcrumb').exists()).toBe(true)
      expect(wrapper.find('.crumb-home').exists()).toBe(true)
    })

    it('marks Home as current and does not navigate on click', async () => {
      const wrapper = mountBreadcrumb({ path: '' })
      const home = wrapper.find('.crumb-home')
      expect(home.classes()).toContain('current')
      await home.trigger('click')
      expect(wrapper.emitted('navigate')).toBeUndefined()
    })

    it('treats "." as the project root too', () => {
      const wrapper = mountBreadcrumb({ path: '.' })
      expect(wrapper.find('.dir-breadcrumb').exists()).toBe(true)
      expect(wrapper.find('.crumb-home').classes()).toContain('current')
    })

    it('offers the copy button and copies the absolute project root', async () => {
      mockCopyText.mockReset()
      mockCopyText.mockImplementation((_text: string, onSuccess?: () => void) => onSuccess?.())
      const wrapper = mountBreadcrumb({ path: '' })
      const copyBtn = wrapper.find('.crumb-copy-btn')
      expect(copyBtn.exists()).toBe(true)
      await copyBtn.trigger('click')
      expect(mockCopyText).toHaveBeenCalledWith('/project', expect.any(Function))
    })

    it('hides the bar when no project is loaded', () => {
      // Without a project root there is no location to name and nothing to
      // copy — an empty bar with a dead copy button would be worse than none.
      const saved = store.state.projectRoot
      store.state.projectRoot = ''
      try {
        expect(mountBreadcrumb({ path: '' }).find('.dir-breadcrumb').exists()).toBe(false)
      } finally {
        store.state.projectRoot = saved
      }
    })
  })

  // ── reconstructPath edge cases ──

  describe('reconstructPath edge cases', () => {
    it('keeps the breadcrumb visible at the POSIX filesystem root', () => {
      // Regression: splitPath("/") yields NO segments, so a `parts.length > 0`
      // guard hid the entire bar at "/". The up-one-level button is a no-op
      // there (dirName("/") === "/"), which made the Home crumb — the only way
      // back to the project — unreachable. The user was stranded.
      const wrapper = mountBreadcrumb({ path: '/' })
      expect(wrapper.find('.dir-breadcrumb').exists()).toBe(true)
      expect(wrapper.find('.crumb-home').exists()).toBe(true)
    })

    it('marks the filesystem-root crumb as current at "/" and does not navigate', async () => {
      const wrapper = mountBreadcrumb({ path: '/' })
      const fsRoot = wrapper.find('.crumb-fs-root')
      expect(fsRoot.classes()).toContain('current')
      await fsRoot.trigger('click')
      expect(wrapper.emitted('navigate')).toBeUndefined()
    })

    it('still offers Home as the way back to the project from "/"', async () => {
      const wrapper = mountBreadcrumb({ path: '/' })
      await wrapper.find('.crumb-home').trigger('click')
      expect(wrapper.emitted('navigate')![0][0]).toBe('')
    })

    it('marks the drive root as current at "C:/" and does not navigate', async () => {
      // The Windows analogue of "/": fsRootPath("C:/") === "C:/", so the drive
      // crumb is where the user already is. Windows never hit the *hidden bar*
      // bug (a "C:" segment keeps `parts` non-empty), but the self-navigation
      // and the enabled up-button were the same dead affordances there.
      const wrapper = mountBreadcrumb({ path: 'C:/' })
      const fsRoot = wrapper.find('.crumb-fs-root')
      expect(fsRoot.exists()).toBe(true)
      expect(fsRoot.classes()).toContain('current')
      await fsRoot.trigger('click')
      expect(wrapper.emitted('navigate')).toBeUndefined()
    })

    it('does NOT mark the drive crumb as current while below the drive root', () => {
      // Guards the comparison against a loose prefix match: "C:/Users" starts
      // with "C:/" but is not the root itself.
      const wrapper = mountBreadcrumb({ path: 'C:/Users/admin' })
      expect(wrapper.find('.crumb-fs-root').classes()).not.toContain('current')
    })

    it('does not treat a backslash drive root as a different path', () => {
      // props.path arrives in either separator style depending on the producer
      // (the Go backend returns platform-native form). Both must resolve to the
      // same root, or the crumb would offer a pointless "go to C:/" at C:\.
      const wrapper = mountBreadcrumb({ path: 'C:\\' })
      expect(wrapper.find('.crumb-fs-root').classes()).toContain('current')
    })

    it('the picker at "/" still hides nothing it needs', () => {
      // projectScoped=false has no filesystem-root crumb and Home already means
      // the top level, so an empty `parts` legitimately means "nothing to show".
      expect(mountPicker({ path: '/' }).find('.dir-breadcrumb').exists()).toBe(false)
    })

    it('handles single Windows drive root', async () => {
      // Path "C:\" => splitPath("C:\") = ["C:", ""] => filter empty => ["C:"]
      // parts merges "C:" => "C:\", so parts = ["C:\"]
      // projectScoped=false (picker shape): no extra filesystem-root crumb,
      // since Home already means "the top level".
      const wrapper = mountPicker({ path: 'C:\\' })
      const crumbs = wrapper.findAll('.crumb')
      // Only Home + "C:\" (which is current/last, not clickable for navigate)
      expect(crumbs.length).toBe(2) // home + "C:\"
      expect(crumbs[1].text()).toBe('C:\\')
    })
  })

  // ── UNC shares ──
  // A share plays the role a drive plays: "//nas/media" is one root crumb, not
  // two segments ("nas", "media"). Without that, clicking "media" would
  // navigate to "/nas/media" — a POSIX path, not the share.
  describe('UNC share paths', () => {
    it('renders the share as a single root crumb', () => {
      const wrapper = mountPicker({ path: '//nas/media/photos' })
      const crumbs = wrapper.findAll('.crumb')
      // crumbs[0] = Home, crumbs[1] = "//nas/media", crumbs[2] = "photos"
      expect(crumbs.length).toBe(3)
      expect(crumbs[1].text()).toBe('//nas/media')
      expect(crumbs[2].text()).toBe('photos')
    })

    it('navigates to the share root, not a POSIX path', async () => {
      const wrapper = mountPicker({ path: '//nas/media/photos' })
      await wrapper.findAll('.crumb')[1].trigger('click')
      const emitted = wrapper.emitted('navigate')
      expect(emitted![emitted!.length - 1][0]).toBe('//nas/media')
    })

    it('keeps the backslash spelling when that is what arrived', () => {
      const wrapper = mountPicker({ path: '\\\\nas\\media\\photos' })
      const crumbs = wrapper.findAll('.crumb')
      expect(crumbs[1].text()).toBe('//nas/media')
      expect(crumbs[2].text()).toBe('photos')
    })

    it('uses the share root as the filesystem root crumb', async () => {
      const wrapper = mountBreadcrumb({ path: '//nas/media/photos' })
      const fsRoot = wrapper.find('.crumb-fs-root')
      expect(fsRoot.exists()).toBe(true)
      await fsRoot.trigger('click')
      expect(wrapper.emitted('navigate')![0][0]).toBe('//nas/media')
    })

    it('marks the share root as current and does not navigate', async () => {
      const wrapper = mountBreadcrumb({ path: '//nas/media' })
      const fsRoot = wrapper.find('.crumb-fs-root')
      expect(fsRoot.classes()).toContain('current')
      await fsRoot.trigger('click')
      expect(wrapper.emitted('navigate')).toBeUndefined()
    })

    it('does not treat a share child as the share root', () => {
      const wrapper = mountBreadcrumb({ path: '//nas/media/photos' })
      expect(wrapper.find('.crumb-fs-root').classes()).not.toContain('current')
    })
  })
})

describe('DirBreadcrumb — drag to attach', () => {
  afterEach(() => _resetForTest())

  function mountBreadcrumbWide(props: Record<string, any> = {}) {
    _setWideScreenForTest(true)
    return mount(DirBreadcrumb, {
      props: { path: '', ...props },
      global: {
        stubs: { 'lucide-vue-next': LucideStub },
        plugins: [i18n],
        provide: { toast: mockToast },
      },
    })
  }

  /** Wide-screen picker mount — absolute paths with no extra root crumb. */
  function mountPickerWide(props: Record<string, any> = {}) {
    return mountBreadcrumbWide({ projectScoped: false, ...props })
  }

  it('crumb segments are draggable on wide screen', () => {
    const wrapper = mountPickerWide({ path: '/home/user/docs' })
    const crumbs = wrapper.findAll('.crumb')
    // All crumbs (including home) should be draggable
    for (const crumb of crumbs) {
      expect(crumb.attributes('draggable')).toBe('true')
    }
  })

  it('crumb segments are not draggable on narrow screen', async () => {
    _setWideScreenForTest(false)
    const wrapper = mount(DirBreadcrumb, {
      props: { path: '/home/user/docs' },
      global: {
        stubs: { 'lucide-vue-next': LucideStub },
        plugins: [i18n],
        provide: { toast: mockToast },
      },
    })
    // initWideScreen runs on mount and may reset isWideScreen based on jsdom viewport,
    // so force narrow again after mount to ensure the component reflects the state.
    _setWideScreenForTest(false)
    await nextTick()
    const crumbs = wrapper.findAll('.crumb')
    for (const crumb of crumbs) {
      expect(crumb.attributes('draggable')).toBe('false')
    }
  })

  it('crumb home has crumb-home class', () => {
    const wrapper = mountBreadcrumbWide({ path: '/home/user' })
    expect(wrapper.find('.crumb-home').exists()).toBe(true)
  })

  it('dragstart on a crumb sets attach drag data', async () => {
    const setDataMock = vi.fn()
    const setDragImageSpy = vi.fn()
    const wrapper = mountPickerWide({ path: '/home/user/docs' })
    const crumbs = wrapper.findAll('.crumb')
    const userCrumb = crumbs[2] // "user"
    await userCrumb.trigger('dragstart', {
      dataTransfer: {
        setData: setDataMock,
        effectAllowed: '',
        setDragImage: setDragImageSpy,
      },
    })
    // setAttachDragData writes the custom MIME and text/plain. The dragged path
    // stays absolute because the browsed path is absolute.
    expect(setDataMock).toHaveBeenCalledWith(
      'application/x-clawbench-attach',
      expect.stringContaining('"path":"/home/user"'),
    )
    expect(setDataMock).toHaveBeenCalledWith('text/plain', '/home/user')
    expect(setDragImageSpy).toHaveBeenCalled()
  })

  it('dragstart on a crumb keeps a project-relative path rootless', async () => {
    const setDataMock = vi.fn()
    const wrapper = mountBreadcrumbWide({ path: 'web/src/components' })
    // crumbs[1] = "src" (home, "web", "src", …)
    await wrapper.findAll('.crumb')[2].trigger('dragstart', {
      dataTransfer: { setData: setDataMock, effectAllowed: '', setDragImage: vi.fn() },
    })
    expect(setDataMock).toHaveBeenCalledWith(
      'application/x-clawbench-attach',
      expect.stringContaining('"path":"web/src"'),
    )
  })

  it('dragstart on home crumb attaches the project root path', async () => {
    // The click target is "" (project root, a backend notion) but the attach
    // flow needs a real filesystem path — so the drag carries the project root.
    const setDataMock = vi.fn()
    const setDragImageSpy = vi.fn()
    const wrapper = mountBreadcrumbWide({ path: 'web/src' })
    await wrapper.find('.crumb-home').trigger('dragstart', {
      dataTransfer: {
        setData: setDataMock,
        effectAllowed: '',
        setDragImage: setDragImageSpy,
      },
    })
    expect(setDataMock).toHaveBeenCalledWith(
      'application/x-clawbench-attach',
      expect.stringContaining('"path":"/project"'),
    )
  })

  it('the filesystem-root crumb drags the real filesystem root', async () => {
    const setDataMock = vi.fn()
    const wrapper = mountBreadcrumbWide({ path: '/var/log' })
    await wrapper.find('.crumb-fs-root').trigger('dragstart', {
      dataTransfer: { setData: setDataMock, effectAllowed: '', setDragImage: vi.fn() },
    })
    expect(setDataMock).toHaveBeenCalledWith(
      'application/x-clawbench-attach',
      expect.stringContaining('"path":"/"'),
    )
  })

  it('dragstart on narrow screen does not set attach drag data', async () => {
    _setWideScreenForTest(false)
    const setDataMock = vi.fn()
    const wrapper = mount(DirBreadcrumb, {
      props: { path: '/home/user/docs' },
      global: {
        stubs: { 'lucide-vue-next': LucideStub },
        plugins: [i18n],
        provide: { toast: mockToast },
      },
    })
    _setWideScreenForTest(false)
    await nextTick()
    const crumbs = wrapper.findAll('.crumb')
    await crumbs[1].trigger('dragstart', {
      dataTransfer: { setData: setDataMock, effectAllowed: '', setDragImage: vi.fn() },
    })
    expect(setDataMock).not.toHaveBeenCalled()
  })
})

describe('DirBreadcrumb — copy path', () => {
  beforeEach(() => {
    mockCopyText.mockReset()
    mockCopyText.mockImplementation((_text: string, onSuccess?: () => void) => onSuccess?.())
    mockToast.show.mockReset()
  })

  it('copies the absolute Unix path on copy button click', async () => {
    const wrapper = mountBreadcrumb({ path: 'home/user/docs' })
    const copyBtn = wrapper.find('.crumb-copy-btn')
    expect(copyBtn.exists()).toBe(true)
    await copyBtn.trigger('click')
    expect(mockCopyText).toHaveBeenCalledWith('/project/home/user/docs', expect.any(Function))
  })

  it('copies the absolute Windows-style root path', async () => {
    const wrapper = mountBreadcrumb({ path: 'src/utils' })
    await wrapper.find('.crumb-copy-btn').trigger('click')
    expect(mockCopyText).toHaveBeenCalledWith('/project/src/utils', expect.any(Function))
  })

  it('copies an already-absolute path as-is (ProjectDialog)', async () => {
    const wrapper = mountBreadcrumb({ path: '/home/user/other' })
    await wrapper.find('.crumb-copy-btn').trigger('click')
    expect(mockCopyText).toHaveBeenCalledWith('/home/user/other', expect.any(Function))
  })

  it('copies an already-absolute Windows path as-is (ProjectDialog)', async () => {
    const wrapper = mountBreadcrumb({ path: 'D:\\other\\dir' })
    await wrapper.find('.crumb-copy-btn').trigger('click')
    expect(mockCopyText).toHaveBeenCalledWith('D:/other/dir', expect.any(Function))
  })

  it('normalizes a leading-slash project-relative path against the root', async () => {
    // Leading slash alone is ambiguous; for ProjectDialog-style absolute input
    // the value is preserved, while relative values combine with the root.
    const wrapper = mountBreadcrumb({ path: 'photos' })
    await wrapper.find('.crumb-copy-btn').trigger('click')
    expect(mockCopyText).toHaveBeenCalledWith('/project/photos', expect.any(Function))
  })

  it('flashes the shared check state after copy and reverts', async () => {
    vi.useFakeTimers()
    try {
      const wrapper = mountBreadcrumb({ path: 'home/user' })
      const btn = wrapper.find('.crumb-copy-btn')
      await btn.trigger('click')
      expect(btn.classes()).toContain('is-copied')
      expect(btn.find('.lucide-check').exists()).toBe(true)
      // Reverts after the shared 1500ms window.
      vi.advanceTimersByTime(1500)
      await nextTick()
      expect(btn.classes()).not.toContain('is-copied')
      expect(btn.find('.lucide-copy').exists()).toBe(true)
    } finally {
      vi.useRealTimers()
    }
  })

  it('does not toast — the check is the feedback', async () => {
    // The copy-button unification removed the success toast: the glyph swap
    // already says "copied", and a toast said it a second time.
    const wrapper = mountBreadcrumb({ path: 'home/user' })
    await wrapper.find('.crumb-copy-btn').trigger('click')
    expect(mockToast.show).not.toHaveBeenCalled()
  })

  it('shows no feedback when copyText fails', async () => {
    mockCopyText.mockImplementation(() => {})
    const wrapper = mountBreadcrumb({ path: 'home/user' })
    const btn = wrapper.find('.crumb-copy-btn')
    await btn.trigger('click')
    expect(btn.classes()).not.toContain('is-copied')
  })

  // ── Mouse wheel → horizontal scroll ──
  // Both consumers (the file manager and ProjectDialog's directory picker) hide
  // the scrollbar, and the browser only maps a wheel to the nearest VERTICALLY
  // scrollable ancestor — so on a plain mouse the tail of a long path is
  // unreachable. The strip must claim the wheel while it can still move.

  function setScrollGeometry(el: HTMLElement, initial: number, scrollWidth: number, clientWidth: number) {
    let scrollLeft = initial
    Object.defineProperty(el, 'scrollLeft', {
      configurable: true,
      get: () => scrollLeft,
      set: (v: number) => { scrollLeft = v },
    })
    Object.defineProperty(el, 'scrollWidth', { configurable: true, value: scrollWidth })
    Object.defineProperty(el, 'clientWidth', { configurable: true, value: clientWidth })
    return () => scrollLeft
  }

  it('turns a vertical wheel into horizontal scroll while the strip can move', () => {
    const wrapper = mountPicker({ path: '/home/user/docs' })
    const el = wrapper.find('.dir-breadcrumb').element as HTMLElement
    const readScrollLeft = setScrollGeometry(el, 0, 900, 300)

    const event = new WheelEvent('wheel', { deltaY: 120, bubbles: true, cancelable: true })
    el.dispatchEvent(event)

    expect(event.defaultPrevented).toBe(true)
    expect(readScrollLeft()).toBe(120)
  })

  it('lets the page keep the wheel once the strip is at its end', () => {
    const wrapper = mountPicker({ path: '/home/user/docs' })
    const el = wrapper.find('.dir-breadcrumb').element as HTMLElement
    // maxScrollLeft = 900 - 300 = 600, i.e. already flush right.
    const readScrollLeft = setScrollGeometry(el, 600, 900, 300)

    const event = new WheelEvent('wheel', { deltaY: 120, bubbles: true, cancelable: true })
    el.dispatchEvent(event)

    expect(event.defaultPrevented).toBe(false)
    expect(readScrollLeft()).toBe(600)
  })
})

describe('DirBreadcrumb — 长路径自动滚到末尾', () => {
  // 复现：ProjectDialog 是固定宽度的窄弹框，路径一层层点深后总宽超过弹框，
  // 而这条 strip 的横向滚动条被隐藏、视口又永远停在最左边，结果路径尾部
  // （当前所在目录 + 复制按钮）落在框外看不见。光靠「滚轮能横着滚」不够——
  // 用户根本想不到去滚。期望：每次 path 变化后视口自动推到最右。

  /** 伪造一个可横向滚动的容器几何（jsdom 不做布局，宽度恒为 0）。 */
  function setScrollGeometry(el: HTMLElement, initial: number, scrollWidth: number, clientWidth: number) {
    let scrollLeft = initial
    Object.defineProperty(el, 'scrollLeft', {
      configurable: true,
      get: () => scrollLeft,
      set: (v: number) => { scrollLeft = v },
    })
    Object.defineProperty(el, 'scrollWidth', { configurable: true, value: scrollWidth })
    Object.defineProperty(el, 'clientWidth', { configurable: true, value: clientWidth })
    return () => scrollLeft
  }

  it('打开时路径已超出弹框，一挂载就滚到最右', async () => {
    const wrapper = mountPicker({ path: '/home/user/projects/deep/nested/dir' })
    const el = wrapper.find('.dir-breadcrumb').element as HTMLElement
    // mount 同步返回时 onMounted 里的滚动还排在微任务里，此刻伪造几何最稳妥。
    const readScrollLeft = setScrollGeometry(el, 0, 900, 300)
    await nextTick()
    // 900 - 300 = 600，视口右缘正好贴住路径末尾。
    expect(readScrollLeft()).toBe(600)
  })

  it('进入更深的子目录后，视口跟到新的末尾', async () => {
    const wrapper = mountPicker({ path: '/home/user' })
    await flushPromises()
    const el = wrapper.find('.dir-breadcrumb').element as HTMLElement
    const readScrollLeft = setScrollGeometry(el, 0, 900, 300)
    await wrapper.setProps({ path: '/home/user/projects/deep/nested/dir' })
    await flushPromises()
    expect(readScrollLeft()).toBe(600)
  })

  it('路径没超出弹框时不乱滚（保持在最左）', async () => {
    const wrapper = mountPicker({ path: '/home/user' })
    await flushPromises()
    const el = wrapper.find('.dir-breadcrumb').element as HTMLElement
    // 内容宽度不超过可视宽度，没有可滚动的空间。
    const readScrollLeft = setScrollGeometry(el, 0, 300, 300)
    await wrapper.setProps({ path: '/home/user/docs' })
    await flushPromises()
    expect(readScrollLeft()).toBe(0)
  })

  it('用户先把视口停在中间，路径再变深时仍跟到新的末尾', async () => {
    const wrapper = mountPicker({ path: '/home/user' })
    await flushPromises()
    const el = wrapper.find('.dir-breadcrumb').element as HTMLElement
    // 初始停在中间（100），证明不是「本来就是 0」才碰巧通过。
    const readScrollLeft = setScrollGeometry(el, 100, 900, 300)
    await wrapper.setProps({ path: '/home/user/projects/deep/nested/dir' })
    await flushPromises()
    expect(readScrollLeft()).toBe(600)
  })

  it('路径变浅、不再溢出时，视口回到最左', async () => {
    const wrapper = mountPicker({ path: '/home/user/projects/deep' })
    await flushPromises()
    const el = wrapper.find('.dir-breadcrumb').element as HTMLElement
    // 伪造「变浅后宽度不再超出可视区」——固定几何即可模拟。
    const readScrollLeft = setScrollGeometry(el, 600, 300, 300)
    await wrapper.setProps({ path: '/home/user' })
    await flushPromises()
    expect(readScrollLeft()).toBe(0)
  })

  it('路径值没变时不打扰用户已手动滚到的位置', async () => {
    const wrapper = mountPicker({ path: '/home/user/projects/deep' })
    await flushPromises()
    const el = wrapper.find('.dir-breadcrumb').element as HTMLElement
    // 用户手动滚到左边，想回头看前面的层级。
    const readScrollLeft = setScrollGeometry(el, 50, 900, 300)
    // 父组件重渲染但 path 值没变：不该把视口抢回最右。
    await wrapper.setProps({ path: '/home/user/projects/deep' })
    await flushPromises()
    expect(readScrollLeft()).toBe(50)
  })
})
