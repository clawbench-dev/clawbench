import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'
import { localConfig } from '@/composables/useSettingsConfig'
import MailReader from '../MailReader.vue'

const apiGet = vi.fn()
const apiPost = vi.fn()

vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => apiGet(...args),
  apiPost: (...args: unknown[]) => apiPost(...args),
}))
vi.mock('@/composables/useMailUnread', () => ({
  refreshMailUnread: vi.fn(),
}))

// Handing an email to the chat goes through the shared quote bar and the shared
// upload pipeline; both are stubbed so the test asserts WHAT was handed over.
const composer = vi.hoisted(() => ({
  openComposer: vi.fn(),
  showBar: vi.fn(),
  hideBar: vi.fn(),
}))
vi.mock('@/composables/useQuoteQuestion', () => ({
  useQuoteQuestion: () => composer,
  makeIframeQuoteShowHandler: (showBar: (...args: unknown[]) => void, source?: string) =>
    (data: unknown, anchor: unknown) =>
      showBar(data, { delay: 0, anchor, suppressBar: false, source }),
}))
const bridgeState = vi.hoisted(() => ({ opts: null as Record<string, any> | null }))
vi.mock('@/utils/iframeSelectionQuote.ts', () => ({
  resolveIframeWindow: async (liveIframe: () => HTMLIFrameElement | null) =>
    liveIframe()?.contentWindow ?? null,
  attachIframeSelectionQuoteBridge: (opts: Record<string, any>) => {
    bridgeState.opts = opts
    return () => {}
  },
}))
const uploader = vi.hoisted(() => ({ uploadAndAttach: vi.fn(async () => {}) }))
vi.mock('@/composables/useFileUpload', () => ({ useFileUpload: () => uploader }))
const toastShow = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))
vi.mock('lucide-vue-next', async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
}))

const detail = {
  id: 5,
  accountId: 1,
  folderId: 1,
  uid: 9,
  messageId: 'm5@example.com',
  subject: '接口变更说明',
  fromName: '李四',
  fromAddr: 'li@example.com',
  to: [{ name: '', addr: 'me@example.com' }],
  cc: [],
  replyTo: '',
  inReplyTo: '',
  references: '',
  sentAt: Math.floor(Date.now() / 1000),
  size: 2048,
  seen: true,
  flagged: false,
  answered: false,
  hasAttachments: true,
  snippet: '',
  bodyFetched: true,
  bodyText: '正文第一行\n正文第二行',
  bodyHtml: '',
  attachments: [
    { id: 11, messageId: 5, filename: 'report.pdf', contentType: 'application/pdf', size: 2048, contentId: '', inline: false },
    { id: 12, messageId: 5, filename: 'logo.png', contentType: 'image/png', size: 100, contentId: 'logo', inline: true },
  ],
}

function mountReader() {
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  return mount(MailReader, {
    props: { messageId: 5 },
    // PopupMenu teleports to <body>; render it in place so its options are
    // queryable from the wrapper (same trick as MailFolderBar's test).
    global: { plugins: [i18n], stubs: { Teleport: { template: '<div><slot /></div>' } } },
  })
}

describe('MailReader', () => {
  it('renders the subject, body and non-inline attachments', async () => {
    apiGet.mockResolvedValue({ message: detail })
    const wrapper = mountReader()
    await flushPromises()

    expect(wrapper.text()).toContain('接口变更说明')
    expect(wrapper.find('.mail-reader__text').text()).toContain('正文第一行')
    const links = wrapper.findAll('a.mail-attachment')
    expect(links).toHaveLength(1)
    expect(links[0].text()).toContain('report.pdf')
    expect(links[0].attributes('href')).toBe('/api/mail/messages/5/attachments/11')
    // Attachments are typed, not all paperclips: the icon carries the kind as
    // a class, which is what the type colour keys off.
    const icon = links[0].find('.mail-attachment__icon')
    expect(icon.classes()).toContain('is-pdf')
    // The sender keeps the colour it had in the list row.
    const avatar = wrapper.find('.mail-reader__avatar')
    expect(avatar.exists()).toBe(true)
    expect(avatar.text()).toBe('李')
    expect(avatar.attributes('style') || '').toContain('--mail-hue')
  })

  it('lets remote images through by default, per the mail setting', async () => {
    apiGet.mockResolvedValue({
      message: { ...detail, bodyText: '', bodyHtml: '<p>rich</p><img src="https://track.test/p.png">' },
    })
    const wrapper = mountReader()
    await flushPromises()

    const frame = wrapper.find('iframe.mail-reader__frame')
    expect(frame.exists()).toBe(true)
    const sandbox = frame.attributes('sandbox') ?? ''
    expect(sandbox).toContain('allow-same-origin')
    expect(sandbox).not.toContain('allow-scripts')
    // The CSP is what decides whether the picture loads; "on by default" has to
    // be visible there, not merely implied by the absent bar.
    expect(frame.attributes('srcdoc')).toContain('img-src \'self\' data: https: http:')
    expect(wrapper.text()).not.toContain('Remote images are blocked')
  })

  it('blocks remote images and offers "Show images" when the setting is off', async () => {
    apiGet.mockResolvedValue({
      message: { ...detail, bodyText: '', bodyHtml: '<p>rich</p><img src="https://track.test/p.png">' },
    })
    localConfig.mailLoadRemoteImages = false
    try {
      const wrapper = mountReader()
      await flushPromises()

      const frame = wrapper.find('iframe.mail-reader__frame')
      expect(frame.attributes('srcdoc')).not.toContain('img-src \'self\' data: https: http:')
      expect(wrapper.text()).toContain('Remote images are blocked')

      await wrapper.findAll('button').find((b) => b.text() === 'Show images')!.trigger('click')
      await nextTick()
      expect(wrapper.find('iframe.mail-reader__frame').attributes('srcdoc'))
        .toContain('img-src \'self\' data: https: http:')
      expect(wrapper.text()).not.toContain('Remote images are blocked')
    } finally {
      localConfig.mailLoadRemoteImages = true
    }
  })

  it('emits reply modes and back', async () => {
    apiGet.mockResolvedValue({ message: detail })
    const wrapper = mountReader()
    await flushPromises()

    // The action row is icons only, so the label lives in the tooltip.
    const button = (title: string) => wrapper.findAll('button').find((b) => b.attributes('title') === title)!
    await button('Reply').trigger('click')
    await button('Reply all').trigger('click')
    await button('Forward').trigger('click')

    expect(wrapper.emitted('reply')).toEqual([['reply'], ['replyAll'], ['forward']])

    await wrapper.find('.mail-icon-btn').trigger('click')
    expect(wrapper.emitted('back')).toHaveLength(1)
  })

  it('names every action, since the icon is all there is', async () => {
    // The buttons carry no visible text at all: the icon must still be
    // identifiable to the mouse (tooltip) and to a screen reader.
    apiGet.mockResolvedValue({ message: detail })
    const wrapper = mountReader()
    await flushPromises()

    const buttons = wrapper.find('.mail-reader__actions').findAll('button')
    expect(buttons.length).toBe(8)
    for (const b of buttons) {
      expect(b.attributes('title'), 'every icon needs a tooltip').toBeTruthy()
      expect(b.attributes('aria-label'), 'every icon needs an accessible name').toBeTruthy()
      expect(
        b.find('.action-label').exists(),
        'labels were removed from the action bars',
      ).toBe(false)
    }
  })

  it('keeps the actions in one scrolling row', async () => {
    // The width decisions live in ActionBar (its own test covers them). This
    // pins the wiring: the actions are one scroll-mode row.
    apiGet.mockResolvedValue({ message: detail })
    const wrapper = mountReader()
    await flushPromises()

    const row = wrapper.find('.mail-reader__actions')
    expect(row.classes()).toContain('ab--scroll')
    expect(row.findAll('.action-label').length).toBe(0)
  })

  it('shows the read toggle as a checkmark, not an opened envelope', async () => {
    // An opened envelope says "this mail has been read"; it does not say what
    // the button does. Both states now carry the envelope plus a check or a
    // strike, so the icon reads as a switch rather than as a state label.
    apiGet.mockResolvedValue({ message: { ...detail, seen: true } })
    const read = mountReader()
    await flushPromises()
    const readBtn = read.findAll('.mail-reader__actions button')[5]
    expect(readBtn.find('svg.lucide-mail-check').exists()).toBe(true)
    expect(readBtn.find('svg.lucide-mail-open').exists()).toBe(false)

    apiGet.mockResolvedValue({ message: { ...detail, seen: false } })
    const unread = mountReader()
    await flushPromises()
    const unreadBtn = unread.findAll('.mail-reader__actions button')[5]
    expect(unreadBtn.find('svg.lucide-mail-x').exists()).toBe(true)
    expect(unreadBtn.find('svg.lucide-mail-open').exists()).toBe(false)
  })

  it('toggles the star through the flags endpoint', async () => {
    apiGet.mockResolvedValue({ message: detail })
    apiPost.mockResolvedValue({ message: { ...detail, flagged: true } })
    const wrapper = mountReader()
    await flushPromises()

    // The star sits in the tool row, right after mark read/unread.
    const star = wrapper.findAll('.mail-reader__actions button')[6]
    await star.trigger('click')
    await flushPromises()

    expect(apiPost).toHaveBeenCalledWith('/api/mail/messages/5/flags', { flagged: true })
    // The load itself reports the opened row, so the flag change is the LAST
    // update — assert on that one rather than the first.
    expect(wrapper.emitted('updated')?.at(-1)?.[0]).toMatchObject({ flagged: true })
  })

  it('reports the opened message so the list can drop its unread styling', async () => {
    // Opening marks the mail read on the server; the row on screen next to the
    // reader only loses its unread look if the reader hands the new state back.
    apiGet.mockResolvedValue({ message: detail })
    const wrapper = mountReader()
    await flushPromises()

    const updates = wrapper.emitted('updated') ?? []
    expect(updates).toHaveLength(1)
    expect(updates[0][0]).toMatchObject({ id: 5, seen: true })
  })

  it('deletes through the delete endpoint and reports it', async () => {
    apiGet.mockResolvedValue({ message: detail })
    apiPost.mockResolvedValue({ ok: true })
    const wrapper = mountReader()
    await flushPromises()

    const del = wrapper.findAll('button').find((b) => b.attributes('title') === 'Delete')!
    await del.trigger('click')
    await flushPromises()

    expect(apiPost).toHaveBeenCalledWith('/api/mail/messages/5/delete', {})
    expect(wrapper.emitted('deleted')).toHaveLength(1)
  })

  it('shows the error state when the message cannot be loaded', async () => {
    apiGet.mockRejectedValue({ msgKey: 'MailServerError', message: 'nope' })
    const wrapper = mountReader()
    await flushPromises()
    expect(wrapper.text()).toContain('Could not open the message')
  })

  // ── Handing the email to the chat ──
  it('quotes the email through the shared composer, with its locator', async () => {
    apiGet.mockResolvedValue({ message: detail })
    composer.openComposer.mockClear()
    const wrapper = mountReader()
    await flushPromises()

    const quoteBtn = wrapper.findAll('button').find((b) => b.attributes('title') === 'Quote in chat')!
    expect(quoteBtn, 'the reader must offer a quote action').toBeTruthy()
    await quoteBtn.trigger('click')

    expect(composer.openComposer).toHaveBeenCalledTimes(1)
    const ctx = composer.openComposer.mock.calls[0][0] as { quote: Record<string, unknown>; label: string }
    // The body is inlined: the AI cannot fetch an email from `mail: <id>`.
    expect(ctx.quote.text).toBe('正文第一行\n正文第二行')
    expect(ctx.quote).toMatchObject({ sourceKind: 'mail', language: 'mail', locators: { mail: '5' } })
    // The label is what the card shows: subject + sender.
    expect(ctx.quote.filePath).toContain('接口变更说明')
    expect(ctx.quote.filePath).toContain('李四')
    expect(ctx.label).toBe(ctx.quote.filePath)
  })

  it('tags rich-body frame quotes as mail-source and scopes hide to mail', async () => {
    apiGet.mockResolvedValue({ message: { ...detail, bodyText: '', bodyHtml: '<p>rich body</p>' } })
    composer.showBar.mockClear()
    composer.hideBar.mockClear()
    bridgeState.opts = null
    const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
    const wrapper = mount(MailReader, {
      props: { messageId: 5 },
      attachTo: document.body,
      global: { plugins: [i18n], stubs: { Teleport: { template: '<div><slot /></div>' } } },
    })
    await flushPromises()

    const frame = wrapper.find('iframe.mail-reader__frame')
    expect(frame.exists()).toBe(true)
    await frame.trigger('load')
    await flushPromises()
    const opts = bridgeState.opts
    expect(opts).toBeTruthy()

    opts!.show(
      { text: 'rich selection', filePath: 'x', language: '', startLine: 0, endLine: 0 },
      new DOMRect(0, 0, 10, 10),
      null,
    )
    expect(composer.showBar).toHaveBeenCalledTimes(1)
    expect(composer.showBar.mock.calls[0][0]).toMatchObject({ text: 'rich selection' })
    expect(composer.showBar.mock.calls[0][1]).toMatchObject({ delay: 0, source: 'mail' })

    opts!.hide()
    expect(composer.hideBar).toHaveBeenCalledWith('mail')
    wrapper.unmount()
  })

  it('adds an attachment to the chat by re-uploading its bytes', async () => {
    apiGet.mockResolvedValue({ message: detail })
    uploader.uploadAndAttach.mockClear()
    const fetchMock = vi.fn(async () => ({
      ok: true,
      blob: async () => new Blob(['%PDF-1.4'], { type: 'application/pdf' }),
    }))
    vi.stubGlobal('fetch', fetchMock)

    const wrapper = mountReader()
    await flushPromises()

    await wrapper.find('.mail-attachment__chat').trigger('click')
    await flushPromises()

    expect(fetchMock).toHaveBeenCalledWith('/api/mail/messages/5/attachments/11')
    expect(uploader.uploadAndAttach).toHaveBeenCalledTimes(1)
    const files = uploader.uploadAndAttach.mock.calls[0][0] as File[]
    expect(files).toHaveLength(1)
    expect(files[0].name).toBe('report.pdf')
    vi.unstubAllGlobals()
  })

  it('reports a failed attachment copy instead of silently doing nothing', async () => {
    apiGet.mockResolvedValue({ message: detail })
    uploader.uploadAndAttach.mockClear()
    toastShow.mockClear()
    vi.stubGlobal('fetch', vi.fn(async () => ({ ok: false, status: 500 })))

    const wrapper = mountReader()
    await flushPromises()
    await wrapper.find('.mail-attachment__chat').trigger('click')
    await flushPromises()

    expect(uploader.uploadAndAttach).not.toHaveBeenCalled()
    expect(toastShow).toHaveBeenCalled()
    vi.unstubAllGlobals()
  })

  it('translates the body and switches back to the original', async () => {
    apiGet.mockResolvedValue({ message: detail })
    apiPost.mockClear()
    apiPost.mockResolvedValue({
      translation: { messageId: 5, targetLang: 'zh', body: '第一行译文\n第二行译文', model: 'm', createdAt: 1 },
    })

    const wrapper = mountReader()
    await flushPromises()

    const translateBtn = wrapper.findAll('.mail-icon-btn').find((b) => b.attributes('title') === 'Translate')
    expect(translateBtn).toBeTruthy()
    await translateBtn!.trigger('click')
    await nextTick()

    const languages = wrapper.findAll('.mail-lang-item')
    // Only the languages the UI ships with are offered.
    expect(languages.map((l) => l.text())).toEqual(['简体中文', 'English'])
    await languages[0].trigger('click')
    await flushPromises()

    expect(apiPost).toHaveBeenCalledWith('/api/mail/messages/5/translate', { targetLang: 'zh', refresh: false }, { timeoutMs: 1_800_000 })
    expect(wrapper.find('.mail-reader__text').text()).toContain('第一行译文')

    // The bar says which language is on screen and can go back to the source.
    expect(wrapper.find('.mail-reader__translate-bar').text()).toContain('简体中文')
    const chips = wrapper.findAll('.mail-reader__translate-bar .mail-chip')
    await chips[0].trigger('click')
    expect(wrapper.find('.mail-reader__text').text()).toContain('正文第一行')
  })

  it('shows the server message when translation fails', async () => {
    apiGet.mockResolvedValue({ message: detail })
    apiPost.mockClear()
    toastShow.mockClear()
    apiPost.mockRejectedValue({ msgKey: 'MailTranslateNoModel', message: 'raw' })

    const wrapper = mountReader()
    await flushPromises()
    const translateBtn = wrapper.findAll('.mail-icon-btn').find((b) => b.attributes('title') === 'Translate')
    await translateBtn!.trigger('click')
    await nextTick()
    await wrapper.findAll('.mail-lang-item')[0].trigger('click')
    await flushPromises()

    expect(toastShow).toHaveBeenCalledWith(
      'No summary model is configured yet. Set one up in Settings.',
      { type: 'error', icon: 'warning' },
    )
    // Nothing was rendered: the body stays the original.
    expect(wrapper.find('.mail-reader__translate-bar').exists()).toBe(false)
    expect(wrapper.find('.mail-reader__text').text()).toContain('正文第一行')
  })

  it('restores a cached translation when the mail is reopened', async () => {
    const cached = { messageId: 5, targetLang: 'en', body: 'Translated body', model: 'm', createdAt: 1 }
    apiGet.mockImplementation(async (url: string) =>
      url.endsWith('/translate') ? { translation: cached } : { message: detail })
    apiPost.mockClear()

    const wrapper = mountReader()
    await flushPromises()

    // No click, no model call: the bar is there and the translation is shown.
    expect(apiPost).not.toHaveBeenCalled()
    expect(wrapper.find('.mail-reader__translate-bar').exists()).toBe(true)
    expect(wrapper.find('.mail-reader__translate-bar').text()).toContain('English')
    expect(wrapper.find('.mail-reader__text').text()).toContain('Translated body')

    // The original is still one click away.
    await wrapper.findAll('.mail-reader__translate-bar .mail-chip')[0].trigger('click')
    expect(wrapper.find('.mail-reader__text').text()).toContain('正文第一行')
  })

  it('renders a translation that kept the mail markup', async () => {
    const cached = {
      messageId: 5,
      targetLang: 'zh',
      body: '你好 世界',
      bodyHtml: '<p>你好 <b>世界</b></p>',
      model: 'm',
      createdAt: 1,
    }
    apiGet.mockImplementation(async (url: string) =>
      url.endsWith('/translate') ? { translation: cached } : { message: detail })

    const wrapper = mountReader()
    await flushPromises()

    // Markup translation renders in the same framed view as the original, so
    // images, links and layout survive.
    const frame = wrapper.find('iframe.mail-reader__frame')
    expect(frame.exists()).toBe(true)
    expect(frame.attributes('srcdoc')).toContain('你好')
    expect(wrapper.find('pre.mail-reader__text').exists()).toBe(false)
  })

  it('drops a translation when another mail is opened', async () => {
    apiGet.mockResolvedValue({ message: detail })
    apiPost.mockResolvedValue({
      translation: { messageId: 5, targetLang: 'zh', body: '译文', model: 'm', createdAt: 1 },
    })
    const wrapper = mountReader()
    await flushPromises()

    const translateBtn = wrapper.findAll('.mail-icon-btn').find((b) => b.attributes('title') === 'Translate')
    await translateBtn!.trigger('click')
    await nextTick()
    await wrapper.findAll('.mail-lang-item')[0].trigger('click')
    await flushPromises()
    expect(wrapper.find('.mail-reader__translate-bar').exists()).toBe(true)

    apiGet.mockResolvedValue({ message: { ...detail, id: 6, subject: '另一封' } })
    await wrapper.setProps({ messageId: 6 })
    await flushPromises()

    expect(wrapper.find('.mail-reader__translate-bar').exists()).toBe(false)
  })
})
