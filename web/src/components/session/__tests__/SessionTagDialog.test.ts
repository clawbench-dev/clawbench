import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { nextTick } from 'vue'
import SessionTagDialog from '@/components/session/SessionTagDialog.vue'
import { readWebFile } from '@/testUtils/readWebFile'

const { mockStore, mockGet, mockDelete, mockPatch } = vi.hoisted(() => ({
  mockStore: { state: { sessionListVersion: 0 } },
  mockGet: vi.fn(),
  mockDelete: vi.fn(),
  mockPatch: vi.fn(),
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    // Include params so assertions can verify interpolation reached the key.
    useI18n: () => ({ t: (key: string, params?: any) => (params ? `${key}:${JSON.stringify(params)}` : key) }),
  }
})
vi.mock('@/stores/app', () => ({ store: mockStore }))
vi.mock('@/utils/appLog', () => ({ appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() } }))
vi.mock('@/utils/api', () => ({
  apiGet: mockGet,
  apiDelete: mockDelete,
  apiPatch: mockPatch,
}))
// BottomSheet teleports to body; stub it to a plain wrapper that forwards the
// header + default + footer slots so the body is inspectable in-place.
vi.mock('@/components/common/BottomSheet.vue', () => ({
  default: {
    name: 'BottomSheet',
    props: ['open', 'title', 'auto'],
    template: '<div class="bs-stub" v-if="open"><slot name="header" /><slot /><slot name="footer" /></div>',
  },
}))
vi.mock('@/components/common/PanelSkeleton.vue', () => ({
  default: { name: 'PanelSkeleton', props: ['variant', 'rows', 'label'], template: '<div class="skeleton-stub" />' },
}))

function tagFixtures() {
  return {
    tags: [
      { name: 'bug', scope: 'project', count: 2 },
      { name: 'shared', scope: 'global', count: 1 },
    ],
  }
}

describe('SessionTagDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockGet.mockResolvedValue(tagFixtures())
    mockDelete.mockResolvedValue({ ok: true })
    mockPatch.mockResolvedValue({ ok: true })
    mockStore.state.sessionListVersion = 0
  })

  const mounted: Array<{ unmount: () => void }> = []
  afterEach(() => {
    while (mounted.length) mounted.pop()!.unmount()
    vi.restoreAllMocks()
  })

  async function mountDialog(props = {}) {
    const wrapper = mount(SessionTagDialog, {
      props: { open: true, sessionId: 's1', initialTags: [], ...props },
    })
    mounted.push(wrapper)
    return wrapper
  }

  it('renders as a drawer (BottomSheet), not a modal dialog', async () => {
    const wrapper = await mountDialog()
    await flushPromises()
    expect(wrapper.findComponent({ name: 'BottomSheet' }).exists()).toBe(true)
    expect(wrapper.find('.bs-stub').exists()).toBe(true)
  })

  it('shows the conversation title under the header title', async () => {
    const wrapper = await mountDialog({ sessionTitle: 'my conversation' })
    await flushPromises()
    expect(wrapper.find('.st-header-sub').text()).toBe('my conversation')
  })

  it('loads candidates on open', async () => {
    const wrapper = await mountDialog()
    await flushPromises()
    expect(mockGet).toHaveBeenCalledWith('/api/ai/session/tags')
    expect(wrapper.vm.candidates.length).toBe(2)
  })

  it('seeds selection from initialTags', async () => {
    const wrapper = await mountDialog({ initialTags: ['bug'] })
    await flushPromises()
    expect(wrapper.vm.isSelected('bug')).toBe(true)
    expect(wrapper.vm.isSelected('shared')).toBe(false)
  })

  it('toggles a candidate on and off', async () => {
    const wrapper = await mountDialog()
    await flushPromises()

    wrapper.vm.toggleTag('bug')
    expect(wrapper.vm.selected).toEqual(['bug'])
    wrapper.vm.toggleTag('bug')
    expect(wrapper.vm.selected).toEqual([])
  })

  it('the whole row is the toggle and reports its checked state', async () => {
    const wrapper = await mountDialog()
    await flushPromises()

    const row = () => wrapper.find('.st-row-main')
    expect(row().attributes('aria-checked')).toBe('false')

    await row().trigger('click')
    expect(wrapper.vm.selected).toEqual(['bug'])
    expect(wrapper.find('.st-row-main').attributes('aria-checked')).toBe('true')
    expect(wrapper.find('.st-row').classes()).toContain('selected')

    await wrapper.find('.st-row-main').trigger('click')
    expect(wrapper.vm.selected).toEqual([])
  })

  it('keeps the delete button a sibling of the row toggle, never a child', async () => {
    // Nested <button> is invalid HTML and the parser would break the nesting.
    const wrapper = await mountDialog()
    await flushPromises()

    const row = wrapper.find('.st-row')
    expect(row.find('.st-row-main').exists()).toBe(true)
    expect(row.find('.st-del').exists()).toBe(true)
    expect(row.find('.st-row-main .st-del').exists()).toBe(false)
  })

  it('marks global tags with the shared scope pill (no mark on project tags)', async () => {
    const wrapper = await mountDialog()
    await flushPromises()
    await nextTick()

    const marks = wrapper.findAll('.st-scope')
    expect(marks.length).toBe(1)
    expect(marks[0].text()).toContain('common.scopeGlobal')
  })

  it('shows the session count for tags that are in use', async () => {
    const wrapper = await mountDialog()
    await flushPromises()
    const counts = wrapper.findAll('.st-count').map(c => c.text())
    expect(counts.length).toBe(2)
    expect(counts[0]).toContain('sessionTags.sessionCount')
  })

  // ── Immediate save ─────────────────────────────────────────────────────────

  it('saves as name+scope pairs as soon as a tag is toggled', async () => {
    const wrapper = await mountDialog({ initialTags: ['bug'] })
    await flushPromises()

    await wrapper.findAll('.st-row-main')[1].trigger('click')
    await flushPromises()

    expect(mockPatch).toHaveBeenCalledWith(
      '/api/ai/session/update?session_id=s1',
      { tags: [{ name: 'bug', scope: 'project' }, { name: 'shared', scope: 'global' }] }
    )
    // No confirm button to press — the sheet stays open for further edits.
    expect(wrapper.emitted('close')).toBeUndefined()
  })

  it('bumps sessionListVersion so other rows refresh', async () => {
    const wrapper = await mountDialog()
    await flushPromises()
    await wrapper.findAll('.st-row-main')[0].trigger('click')
    await flushPromises()
    expect(mockStore.state.sessionListVersion).toBe(1)
  })

  it('serialises rapid toggles: one request in flight, then one with the latest set', async () => {
    let resolveFirst: (v: unknown) => void = () => {}
    mockPatch.mockImplementationOnce(() => new Promise(r => { resolveFirst = r }))
    const wrapper = await mountDialog()
    await flushPromises()

    const rows = () => wrapper.findAll('.st-row-main')
    await rows()[0].trigger('click')   // starts the first PATCH
    await rows()[1].trigger('click')   // queued while it is in flight
    expect(mockPatch).toHaveBeenCalledTimes(1)

    resolveFirst({ ok: true })
    await flushPromises()

    expect(mockPatch).toHaveBeenCalledTimes(2)
    expect(mockPatch.mock.calls[1][1]).toEqual({
      tags: [{ name: 'bug', scope: 'project' }, { name: 'shared', scope: 'global' }],
    })
  })

  it('does not save when the session id is missing', async () => {
    const wrapper = await mountDialog({ sessionId: '' })
    await flushPromises()
    wrapper.vm.toggleTag('bug')
    await flushPromises()
    expect(mockPatch).not.toHaveBeenCalled()
  })

  it('keeps the sheet open and shows an error when saving fails', async () => {
    mockPatch.mockRejectedValue(new Error('boom'))
    const wrapper = await mountDialog()
    await flushPromises()
    await wrapper.findAll('.st-row-main')[0].trigger('click')
    await flushPromises()

    // A failed save must not look successful: no close, no refresh.
    expect(wrapper.emitted('close')).toBeFalsy()
    expect(mockStore.state.sessionListVersion).toBe(0)
    expect(wrapper.find('.st-error').text()).toBe('sessionTags.saveFailed')
    expect(wrapper.vm.saving).toBe(false)
  })

  it('clears the error row once a later save succeeds', async () => {
    mockPatch.mockRejectedValueOnce(new Error('boom'))
    const wrapper = await mountDialog()
    await flushPromises()
    await wrapper.findAll('.st-row-main')[0].trigger('click')
    await flushPromises()
    expect(wrapper.find('.st-error').exists()).toBe(true)

    mockPatch.mockResolvedValue({})
    await wrapper.findAll('.st-row-main')[1].trigger('click')
    await flushPromises()
    expect(wrapper.find('.st-error').exists()).toBe(false)
  })

  it('the footer shows how many tags are selected, and flashes 已保存 after a save', async () => {
    const wrapper = await mountDialog({ initialTags: ['bug'] })
    await flushPromises()
    const status = () => wrapper.find('[data-role="tag-save-status"]').text()
    expect(status()).toContain('sessionTags.selectedCount')

    await wrapper.findAll('.st-row-main')[1].trigger('click')
    await flushPromises()
    expect(status()).toBe('sessionTags.saved')
  })

  it('the footer 完成 button just closes (nothing to confirm)', async () => {
    const wrapper = await mountDialog()
    await flushPromises()
    await wrapper.find('[data-action="tag-done"]').trigger('click')
    expect(wrapper.emitted('close')).toBeTruthy()
    expect(mockPatch).not.toHaveBeenCalled()
  })

  // ── Creating a tag ─────────────────────────────────────────────────────────

  it('the create button sits next to the input and is disabled while it is empty', async () => {
    const wrapper = await mountDialog()
    await flushPromises()

    const btn = () => wrapper.find('[data-action="tag-add"]')
    expect(btn().exists()).toBe(true)
    expect(btn().attributes('disabled')).toBeDefined()

    await wrapper.find('.st-input').setValue('fresh')
    expect(btn().attributes('disabled')).toBeUndefined()

    // 手机上回车不在手边，这个按钮是主要入口。
    await btn().trigger('click')
    await flushPromises()
    expect(wrapper.vm.selected).toEqual(['fresh'])
    expect(wrapper.find('.st-input').element.value).toBe('')
    expect(mockPatch).toHaveBeenCalledWith(
      '/api/ai/session/update?session_id=s1',
      { tags: [{ name: 'fresh', scope: 'project' }] }
    )
  })

  it('the create button uses the shared footer-button class, not a bespoke style', async () => {
    const wrapper = await mountDialog()
    await flushPromises()
    expect(wrapper.find('[data-action="tag-add"]').classes()).toEqual(
      expect.arrayContaining(['fbtn', 'fbtn-primary'])
    )
  })

  it('creates a tag with Enter, selects it and saves immediately', async () => {
    const wrapper = await mountDialog()
    await flushPromises()

    const input = wrapper.find('.st-input')
    await input.setValue('fresh')
    await input.trigger('keydown.enter')
    await flushPromises()

    expect(wrapper.find('.st-input').element.value).toBe('')
    expect(wrapper.vm.selected).toEqual(['fresh'])
    const created = wrapper.vm.candidates.find((c: any) => c.name === 'fresh')
    expect(created.scope).toBe('project')
    expect(mockPatch).toHaveBeenCalledWith(
      '/api/ai/session/update?session_id=s1',
      { tags: [{ name: 'fresh', scope: 'project' }] }
    )
  })

  it('the scope picker only appears while a name is being typed', async () => {
    const wrapper = await mountDialog()
    await flushPromises()
    expect(wrapper.find('.st-add-opts').exists()).toBe(false)

    await wrapper.find('.st-input').setValue('x')
    expect(wrapper.find('.st-add-opts').exists()).toBe(true)
    await wrapper.find('[data-role="tag-scope-global"]').trigger('click')
    expect(wrapper.vm.newTagScope).toBe('global')
    expect(wrapper.find('[data-role="tag-scope-global"]').classes()).toContain('active')

    await wrapper.find('.st-input').setValue('')
    expect(wrapper.find('.st-add-opts').exists()).toBe(false)
  })

  it('creates a tag in the global scope when picked', async () => {
    const wrapper = await mountDialog()
    await flushPromises()
    wrapper.vm.newTagName = '  fresh  '
    wrapper.vm.newTagScope = 'global'
    wrapper.vm.addNewTag()
    await flushPromises()

    const created = wrapper.vm.candidates.find((c: any) => c.name === 'fresh')
    expect(created.scope).toBe('global')
    expect(wrapper.vm.selected).toEqual(['fresh'])
  })

  it('addNewTag selects an existing candidate instead of duplicating it', async () => {
    const wrapper = await mountDialog()
    await flushPromises()
    const before = wrapper.vm.candidates.length

    wrapper.vm.newTagName = 'bug'
    wrapper.vm.addNewTag()

    expect(wrapper.vm.candidates.length).toBe(before)
    expect(wrapper.vm.selected).toEqual(['bug'])
  })

  it('addNewTag collapses internal whitespace like the backend', async () => {
    const wrapper = await mountDialog()
    await flushPromises()

    // The backend normalizes with strings.Fields + join, so "needs   review"
    // and "needs review" are the SAME tag. If the dialog kept the raw spacing,
    // the row would silently change text after saving.
    wrapper.vm.newTagName = '  needs   review  '
    wrapper.vm.addNewTag()

    expect(wrapper.vm.selected).toEqual(['needs review'])
    expect(wrapper.vm.candidates.some((c: any) => c.name === 'needs review')).toBe(true)
  })

  it('addNewTag folds case like the backend', async () => {
    const wrapper = await mountDialog()
    await flushPromises()

    // The backend folds tag names to lowercase, so "Bug" IS "bug".
    wrapper.vm.newTagName = 'Bug'
    wrapper.vm.addNewTag()

    expect(wrapper.vm.selected).toEqual(['bug'])
    expect(wrapper.vm.candidates.some((c: any) => c.name === 'bug')).toBe(true)
    expect(wrapper.vm.candidates.some((c: any) => c.name === 'Bug')).toBe(false)
  })

  it('addNewTag does not duplicate an existing tag via a case variant', async () => {
    const wrapper = await mountDialog()
    await flushPromises()
    const before = wrapper.vm.candidates.length

    wrapper.vm.newTagName = 'BUG'
    wrapper.vm.addNewTag()

    expect(wrapper.vm.candidates.length).toBe(before)
    expect(wrapper.vm.selected).toEqual(['bug'])
  })

  it('addNewTag ignores a blank name', async () => {
    const wrapper = await mountDialog()
    await flushPromises()
    wrapper.vm.newTagName = '   '
    wrapper.vm.addNewTag()
    expect(wrapper.vm.selected).toEqual([])
    expect(mockPatch).not.toHaveBeenCalled()
  })

  it('an existing tag keeps its own scope on save', async () => {
    const wrapper = await mountDialog()
    await flushPromises()
    // Picker set to global, but 'bug' already exists as a project tag — the
    // backend would refuse the re-scope anyway, so the payload must not ask.
    wrapper.vm.newTagScope = 'global'
    wrapper.vm.toggleTag('bug')
    await flushPromises()

    expect(mockPatch).toHaveBeenCalledWith(
      '/api/ai/session/update?session_id=s1',
      { tags: [{ name: 'bug', scope: 'project' }] }
    )
  })

  // ── Deleting a tag definition ──────────────────────────────────────────────

  it('a fresh tag is marked pending until its save lands', async () => {
    mockGet.mockResolvedValue({ tags: [] })
    let resolvePatch: (v: unknown) => void = () => {}
    mockPatch.mockImplementationOnce(() => new Promise(r => { resolvePatch = r }))
    const wrapper = await mountDialog()
    await flushPromises()

    await wrapper.find('.st-input').setValue('fresh')
    await wrapper.find('.st-input').trigger('keydown.enter')
    await nextTick()

    // Dashed border tells the user it has not been saved yet — and why deleting
    // it skips the server call.
    expect(wrapper.find('.st-row').classes()).toContain('pending')

    resolvePatch({ ok: true })
    await flushPromises()
    expect(wrapper.find('.st-row').classes()).not.toContain('pending')
  })

  it('the trash button turns the row into an inline confirmation', async () => {
    const wrapper = await mountDialog({ initialTags: ['bug'] })
    await flushPromises()

    await wrapper.find('.st-del').trigger('click')
    expect(wrapper.find('.st-confirm').exists()).toBe(true)
    expect(wrapper.find('.st-confirm').text()).toContain('sessionTags.deleteConfirm')
    // No second dialog and no request yet.
    expect(mockDelete).not.toHaveBeenCalled()

    await wrapper.find('[data-action="tag-delete-cancel"]').trigger('click')
    expect(wrapper.find('.st-confirm').exists()).toBe(false)
    expect(wrapper.vm.candidates.some((c: any) => c.name === 'bug')).toBe(true)
  })

  it('confirming the inline delete removes the definition everywhere', async () => {
    const wrapper = await mountDialog({ initialTags: ['bug'] })
    await flushPromises()

    await wrapper.find('.st-del').trigger('click')
    await wrapper.find('[data-action="tag-delete-confirm"]').trigger('click')
    await flushPromises()

    expect(mockDelete).toHaveBeenCalledWith('/api/ai/session/tags?name=bug&scope=project')
    expect(wrapper.vm.candidates.some((c: any) => c.name === 'bug')).toBe(false)
    expect(wrapper.vm.selected).toEqual([])
    // Deleting affects every session carrying the label, not just this one.
    expect(mockStore.state.sessionListVersion).toBe(1)
    expect(wrapper.find('.st-confirm').exists()).toBe(false)
  })

  it('URL-encodes the tag name on delete', async () => {
    const wrapper = await mountDialog()
    await flushPromises()
    await wrapper.vm.confirmDelete({ name: 'needs review', scope: 'project' })
    await flushPromises()
    expect(mockDelete).toHaveBeenCalledWith('/api/ai/session/tags?name=needs%20review&scope=project')
  })

  it('keeps the tag and shows an error when deletion fails', async () => {
    mockDelete.mockRejectedValue(new Error('nope'))
    const wrapper = await mountDialog({ initialTags: ['bug'] })
    await flushPromises()

    await wrapper.find('.st-del').trigger('click')
    await wrapper.find('[data-action="tag-delete-confirm"]').trigger('click')
    await flushPromises()

    expect(wrapper.vm.candidates.some((c: any) => c.name === 'bug')).toBe(true)
    expect(mockStore.state.sessionListVersion).toBe(0)
    expect(wrapper.find('.st-error').text()).toBe('sessionTags.deleteFailed')
  })

  // Regression: a tag created in the sheet had no server-side definition, so
  // issuing a DELETE always failed and the row looked undeletable.
  it('removing a not-yet-saved tag drops it locally without calling the server', async () => {
    mockGet.mockResolvedValue({ tags: [] })
    mockPatch.mockRejectedValue(new Error('offline'))
    const wrapper = await mountDialog()
    await flushPromises()

    await wrapper.find('.st-input').setValue('brandnew')
    await wrapper.find('.st-input').trigger('keydown.enter')
    await flushPromises()
    expect(wrapper.findAll('.st-row').length).toBe(1)

    await wrapper.find('.st-del').trigger('click')
    await wrapper.find('[data-action="tag-delete-confirm"]').trigger('click')
    await flushPromises()

    expect(mockDelete).not.toHaveBeenCalled()
    expect(wrapper.findAll('.st-row').length).toBe(0)
    expect(wrapper.vm.selected).toEqual([])
  })

  // ── Lifecycle ──────────────────────────────────────────────────────────────

  it('resets transient input each time it reopens', async () => {
    const wrapper = await mountDialog()
    await flushPromises()
    wrapper.vm.newTagName = 'leftover'
    wrapper.vm.newTagScope = 'global'

    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    await flushPromises()

    expect(wrapper.vm.newTagName).toBe('')
    expect(wrapper.vm.newTagScope).toBe('project')
    expect(wrapper.find('.st-confirm').exists()).toBe(false)
  })

  it('re-seeds the selection from initialTags on reopen', async () => {
    const wrapper = await mountDialog({ initialTags: [] })
    await flushPromises()
    wrapper.vm.toggleTag('bug')

    await wrapper.setProps({ open: false })
    await wrapper.setProps({ initialTags: ['shared'], open: true })
    await flushPromises()

    // Stale selection from the previous session must not leak into the new one.
    expect(wrapper.vm.selected).toEqual(['shared'])
  })

  it('surfaces a load failure without crashing', async () => {
    mockGet.mockRejectedValue(new Error('offline'))
    const wrapper = await mountDialog()
    await flushPromises()
    expect(wrapper.vm.candidates).toEqual([])
    expect(wrapper.vm.loading).toBe(false)
    expect(wrapper.find('.st-error').text()).toBe('sessionTags.loadFailed')
  })

  it('does not leave a stale error row after a later reopen', async () => {
    mockGet.mockRejectedValueOnce(new Error('offline'))
    const wrapper = await mountDialog()
    await flushPromises()
    expect(wrapper.find('.st-error').exists()).toBe(true)

    await wrapper.setProps({ open: false })
    mockGet.mockResolvedValue({ tags: [{ name: 'bug', scope: 'project', count: 1 }] })
    await wrapper.setProps({ open: true })
    await flushPromises()

    expect(wrapper.find('.st-error').exists()).toBe(false)
  })

  // The global reset zeroes padding/margin on every element (web/css/base.css),
  // so a control that declares only layout (flex/min-width) renders as bare UA
  // chrome — no border, no background, no hit area. jsdom does not cascade CSS,
  // so assert on the declared source rules.
  describe('form controls declare their own surface', () => {
    const src = readWebFile('src/components/session/SessionTagDialog.vue')
    const ruleFor = (selector: string) => {
      // Match ".selector { ... }" and take the declaration block.
      const m = new RegExp(`\\${selector}\\s*\\{([^}]*)\\}`).exec(src)
      return m ? m[1] : ''
    }

    it('.st-input wears the shared .form-input', () => {
      // 外观归一到了共享的 .form-input（assets/form-controls.css）：私有类只留
      // 布局，所以这里改钉「模板挂上了共享类 + 共享表里确实声明了表面」。
      expect(src, '.st-input must wear the shared .form-input').toMatch(
        /class="form-input st-input"/,
      )
      const shared = readWebFile('src/assets/form-controls.css')
      const sharedRule = /\.form-input,\s*\.form-select\s*\{([^}]*)\}/.exec(shared)?.[1] ?? ''
      expect(sharedRule, 'the shared .form-input rule must exist').not.toBe('')
      expect(sharedRule).toMatch(/border:/)
      expect(sharedRule).toMatch(/background:/)
      expect(sharedRule).toMatch(/padding:/)
      expect(ruleFor('.st-input'), '.st-input must not re-declare its surface').not.toMatch(
        /(?:border|background|padding):/,
      )
    })

    it('.st-del declares a button surface', () => {
      const rule = ruleFor('.st-del')
      expect(rule).not.toBe('')
      expect(rule).toMatch(/border:/)
      expect(rule).toMatch(/background:/)
      expect(rule).toMatch(/padding:/)
    })

    it('.st-row-main resets the UA button chrome', () => {
      // It is a <button> spanning the row; without an explicit reset it paints
      // the browser's own grey button box over the row surface.
      const rule = ruleFor('.st-row-main')
      expect(rule).not.toBe('')
      expect(rule).toMatch(/border:\s*none/)
      expect(rule).toMatch(/background:\s*transparent/)
    })

    it('.st-body insets its content from the panel edge', () => {
      // The shared .bs-body / .modal-body are deliberately padding-free
      // (modal-card.css) — only they supply the scroll container.
      const rule = ruleFor('.st-body')
      expect(rule).not.toBe('')
      expect(rule).toMatch(/padding:/)
    })
  })

  describe('row layout guards', () => {
    const src = readWebFile('src/components/session/SessionTagDialog.vue')
    const decls = src.replace(/\/\*[\s\S]*?\*\//g, '')
    const ruleFor = (selector: string) => {
      const m = new RegExp(`\\${selector}\\s*\\{([^}]*)\\}`).exec(decls)
      return m ? m[1] : ''
    }

    it('keeps the delete button permanently visible', () => {
      // A hover-only control is undiscoverable, and touch has no hover at all.
      const rule = ruleFor('.st-del')
      expect(rule).not.toMatch(/opacity:\s*0/)
      expect(rule).not.toMatch(/display:\s*none/)
      expect(rule).not.toMatch(/visibility:\s*hidden/)
    })

    it('lays the rows out in a column with a small gap', () => {
      const list = ruleFor('.st-list')
      expect(list).toMatch(/flex-direction:\s*column/)
      expect(list).toMatch(/gap:/)
    })

    it('caps a very long tag name at the row width', () => {
      const name = ruleFor('.st-name')
      expect(name).toMatch(/text-overflow:\s*ellipsis/)
      expect(name).toMatch(/overflow:\s*hidden/)
      expect(name).toMatch(/min-width:\s*0/)
    })
  })
})
