import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { getServerFieldToLabelKey, categoryItems, categoryHasPanels, isPanelOnlyCategory, getCategoryPanels, isSubPageRoute, getSubPagePanel, getSubPageTitleKey, subPagePanelMap, buildFontFamilyOptions, isDependsOnMet, formatAnchorForDisplay } from '@/components/settings/settingsFieldMap'
import { UI_SCALE_STEP, UI_SCALE_MANUAL_MIN, UI_SCALE_MANUAL_MAX } from '@/utils/uiScale'
import { SETTINGS_KEY_PREFIX } from '@/utils/settingsStorage'
import { localConfig } from '@/composables/useSettingsConfig'
import { readLiveQuality } from '@/utils/liveQualityPrefs'
import i18n from '@/i18n'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

describe('settingsFieldMap', () => {
  it('maps all server-side dot-path keys to i18n label keys', () => {
    const map = getServerFieldToLabelKey()

    // Key server fields that can appear in changed_cold_fields. The three
    // master switches moved to the Dock feature manager, but they are still
    // server keys, so the restart dialog can still name them.
    expect(map['terminal.enabled']).toBe('settings.items.terminalEnabled')
    expect(map['terminal.buffer_lines']).toBeTruthy()
    expect(map['tts.engine']).toBeTruthy()
    expect(map['rag.base_url']).toBeTruthy()
    // port_forward.enabled is deliberately absent: the listener is always on
    // (pinned server-side), so it is no longer a settable field.
    expect(map['port_forward.enabled']).toBeUndefined()
    expect(map['port_forward.port']).toBeTruthy()

    // Hot-reload fields
    expect(map['chat.page_size']).toBeTruthy()
    expect(map['upload.max_size_mb']).toBeTruthy()

    // All mapped values should be i18n keys (settings.items.* or settings.categories.* for headers)
    for (const labelKey of Object.values(map)) {
      expect(labelKey).toMatch(/^settings\.(items|categories)\./)
    }
  })

  // The user's identity is a first-class settings category, not a row under
  // 群聊: the nickname is also the meeting display name and the profile is
  // injected into every agent prompt. Guard both halves of the extraction so a
  // later refactor cannot silently put the nickname back under chat.
  // Remote images in a mail body load by default; the row exists so a cautious
  // reader can turn that off. Pin both halves — the panel entry and the value
  // the reader actually consults — or the switch could render while changing
  // nothing.
  it('offers the mail image default as a local switch that is on', () => {
    const row = categoryItems['mail'].find(
      e => e.type === 'item' && (e as { spec: { key: string } }).spec.key === 'mailLoadRemoteImages',
    )
    expect(row).toBeDefined()
    if (row!.type !== 'item') throw new Error('expected an item entry for mailLoadRemoteImages')
    expect(row!.spec.type).toBe('switch')
    expect(row!.spec.source).toBe('local')
    expect(localConfig.mailLoadRemoteImages).toBe(true)
  })

  it('identity category owns the user nickname and profile', () => {
    const identity = categoryItems['identity']
    expect(identity).toBeDefined()

    const nick = identity.find(e => e.type === 'item' && e.spec.key === 'user.nickname')
    expect(nick).toBeDefined()
    if (nick!.type !== 'item') throw new Error('expected item entry for user.nickname')
    expect(nick!.spec.type).toBe('text')
    expect(nick!.spec.source).toBe('server')

    const profile = identity.find(e => e.type === 'item' && e.spec.key === 'user.profile')
    expect(profile).toBeDefined()
    if (profile!.type !== 'item') throw new Error('expected item entry for user.profile')
    expect(profile!.spec.type).toBe('textarea')
    expect(profile!.spec.source).toBe('server')

    const chatKeys = categoryItems['chat']
      .filter(e => e.type === 'item')
      .map(e => (e as { spec: { key: string } }).spec.key)
    expect(chatKeys).not.toContain('chat.user_nickname')
  })

  // The meeting panel is the first place the shared summary model is described
  // as a MEETING setting. Keep the row list explicit: dropping one silently
  // removes a documented knob, and reusing the generic description would hide
  // that changing it also changes voice summary / recommendations.
  it('meeting category owns the AI minutes defaults (no model row)', () => {
    const meeting = categoryItems['meeting']
    expect(meeting).toBeDefined()
    const keys = meeting
      .filter(e => e.type === 'item')
      .map(e => (e as { spec: { key: string } }).spec.key)

    expect(keys).toEqual([
      // 参会称呼 leads the page: it is the meeting's OWN name for the user, not
      // the chat nickname in 设置 → 身份.
      'meeting.attendee_name',
      // 只剩一行模型选择：会议纪要（校对和纪要共用同一个模型）。
      // 会议标题不在这页：它归「自动命名」，和会话标题共用。
      'helperTask:meeting_minutes',
      'meeting.auto_minutes',
      'meeting.proofread',
      'meeting.language',
      'meeting.file_excerpts',
      'meeting.minutes_max_tokens',
      'meeting.agent_minutes',
      'meeting.agent_minutes_max_rounds',
      'meetingDefaultNotes',
      'meetingDefaultShots',
      'meetingDefaultAllowTalk',
      'meetingDefaultAllowMemberScreen',
      'meetingDefaultTransport',
      'meetingDefaultPriority',
      'liveScreenResolution',
      'liveScreenFps',
      'liveScreenBitrate',
      'liveCameraResolution',
      'liveCameraFps',
      'liveCameraBitrate',
      'liveAutoDowngrade',
      'live.tcp_port',
      'meetingRelay',
    ])

    // 会议这一页只有一行模型行：会议纪要 —— 校对（先给逐字稿除错）和写纪要
    // 共用它。会议标题在「自动命名」那一项，跟会话标题共用一个模型。
    const modelRows = meeting
      .filter(e => e.type === 'item' && e.spec.key?.startsWith('helperTask:'))
      .map(e => (e as { spec: { key: string } }).spec.key)
    expect(modelRows).toEqual(['helperTask:meeting_minutes'])
  })

  /**
   * The 画面质量 rows and the capture path are one contract expressed twice:
   * the panel lists the choices, `liveQualityPrefs` whitelists them. If either
   * side gains a value the other does not know, the setting silently does
   * nothing — the capture falls back to its default and the panel still shows
   * the choice the user picked.
   */
  it('picture-quality options are exactly the values liveQualityPrefs honours', () => {
    const meeting = categoryItems['meeting']
    const fields: Array<{ key: string; read: () => string }> = [
      { key: 'liveScreenResolution', read: () => { const q = readLiveQuality(); return `${q.screenWidth}x${q.screenHeight}` } },
      { key: 'liveScreenFps', read: () => String(readLiveQuality().screenFps) },
      { key: 'liveScreenBitrate', read: () => String(readLiveQuality().screenBitrate) },
      { key: 'liveCameraResolution', read: () => { const q = readLiveQuality(); return `${q.cameraWidth}x${q.cameraHeight}` } },
      { key: 'liveCameraFps', read: () => String(readLiveQuality().cameraFps) },
      { key: 'liveCameraBitrate', read: () => String(readLiveQuality().cameraBitrate) },
    ]
    try {
      for (const field of fields) {
        const row = meeting.find(e => e.type === 'item' && e.spec.key === field.key)
        if (row?.type !== 'item') throw new Error(`missing picture-quality row: ${field.key}`)
        expect(row.spec.source).toBe('local')
        expect(row.spec.type).toBe('select')
        const options = row.spec.options
        expect(options?.length).toBeGreaterThan(1)
        for (const opt of options!) {
          localStorage.setItem(SETTINGS_KEY_PREFIX + field.key, JSON.stringify(opt.value))
          expect(field.read(), `${field.key} = ${String(opt.value)}`).toBe(String(opt.value))
        }
      }
    } finally {
      localStorage.clear()
    }
  })

  /**
   * A settings row looks its text up through a VARIABLE (`t(item.labelKey)`),
   * so the literal-key guard in `i18n/__tests__` cannot see it. A typo or a key
   * added to only one locale therefore renders the raw key in the panel — the
   * exact failure that guard exists for, one layer out.
   */
  it('every settings row resolves its label, description and option text', () => {
    const lookup = (messages: unknown, path: string): unknown =>
      path.split('.').reduce<unknown>((acc, part) => (acc as Record<string, unknown> | undefined)?.[part], messages)
    const missing: string[] = []
    for (const [category, entries] of Object.entries(categoryItems)) {
      for (const entry of entries) {
        if (entry.type !== 'item') continue
        const spec = entry.spec
        const keys = [spec.labelKey, spec.descriptionKey, spec.sectionHeader, ...(spec.options ?? []).map(o => o.labelKey)]
        for (const key of keys) {
          if (!key) continue
          if (lookup(zh, key) === undefined) missing.push(`${category} ${key} zh`)
          if (lookup(en, key) === undefined) missing.push(`${category} ${key} en`)
        }
      }
    }
    expect(missing).toEqual([])
  })

  it('does not map local-only settings', () => {
    const map = getServerFieldToLabelKey()

    expect(map['theme']).toBeUndefined()
    expect(map['locale']).toBeUndefined()
    expect(map['autoSpeech']).toBeUndefined()
    expect(map['swipeSession']).toBeUndefined()
    expect(map['pushPersistentNotification']).toBeUndefined()
    expect(map['fontMono']).toBeUndefined()
    expect(map['fontUi']).toBeUndefined()
  })

  it('appearance category has local font select items pointing at settings.items.fonts.* labels', () => {
    const appearanceEntries = categoryItems['appearance']
    for (const key of ['fontMono', 'fontMonoFallback', 'fontUi', 'fontUiFallback']) {
      const entry = appearanceEntries.find(e => e.type === 'item' && e.spec.key === key)
      expect(entry).toBeDefined()
      if (entry!.type !== 'item') throw new Error(`expected item entry for ${key}`)
      expect(entry!.spec.source).toBe('local')
      expect(entry!.spec.type).toBe('select')
      expect(entry!.spec.defaultValue).toBe('default')
      // First option is the sentinel default; every option has an i18n key
      expect(entry!.spec.options).toBeDefined()
      const opts = entry!.spec.options!
      expect(opts.length).toBeGreaterThan(1)
      expect(opts[0].value).toBe('default')
      for (const o of opts) {
        expect(o.labelKey).toMatch(/^settings\.items\.fonts\./)
        // Group key maps to fontsGroup.* headings; bundled options also carry a badge.
        expect(o.groupKey).toMatch(/^settings\.items\.fontsGroup\./)
        if (o.badgeKey) expect(o.badgeKey).toMatch(/^settings\.items\.fontsBadge\./)
        // Concrete font options carry a previewFont CSS stack; 'default' does not.
        if (o.value === 'default') expect(o.previewFont).toBeUndefined()
        else expect(typeof o.previewFont).toBe('string')
      }
      // At least one bundled option carries the badge key.
      const anyBundled = opts.some(o => o.groupKey === 'settings.items.fontsGroup.bundled' && o.badgeKey === 'settings.items.fontsBadge.bundled')
      expect(anyBundled).toBe(true)
    }
  })

  it('buildFontFamilyOptions returns grouped options with badges/previews', () => {
    const mono = buildFontFamilyOptions(true)
    const ui = buildFontFamilyOptions(false)
    for (const opts of [mono, ui]) {
      expect(opts[0].value).toBe('default')
      expect(opts[0].groupKey).toBe('settings.items.fontsGroup.default')
      expect(opts[0].previewFont).toBeUndefined()
      for (const o of opts) {
        expect(o.labelKey).toMatch(/^settings\.items\.fonts\./)
        expect(o.groupKey).toMatch(/^settings\.items\.fontsGroup\./)
        if (o.value !== 'default') expect(typeof o.previewFont).toBe('string')
      }
      const bundled = opts.some(o => o.groupKey === 'settings.items.fontsGroup.bundled' && o.badgeKey === 'settings.items.fontsBadge.bundled')
      expect(bundled).toBe(true)
    }
    // UI mono distinct: bundled ui includes Inter but mono doesn't.
    const uiIds = ui.map(o => o.value)
    expect(uiIds).toContain('Inter')
    expect(mono.map(o => o.value)).not.toContain('Inter')
  })

  it('includes TTS sub-config keys', () => {
    const map = getServerFieldToLabelKey()

    expect(map['tts.openai.base_url']).toBeTruthy()
    expect(map['tts.openai.model']).toBeTruthy()
    expect(map['tts.openai.voice']).toBeTruthy()
  })

  it('includes previously missing rag.search_pool_size', () => {
    const map = getServerFieldToLabelKey()
    expect(map['rag.search_pool_size']).toBeTruthy()
  })

  it('exposes rag.batch_size as a server number field under 会话管理', () => {
    // Batch size decides how many messages the indexer reads per pass — session
    // retrieval behaviour, so it moved to 会话管理 with the other search knobs.
    const map = getServerFieldToLabelKey()
    expect(map['rag.batch_size']).toBeTruthy()

    const field = categoryItems.sessions
      .filter(e => e.type === 'item')
      .map(e => (e as { type: 'item'; spec: ItemSpec }).spec)
      .find(f => f.key === 'rag.batch_size')
    expect(field?.type).toBe('number')
    expect(field?.source).toBe('server')
    expect(field?.sectionHeader).toBe('settings.items.sessionSearchSection')

    // …and it is NOT on the RAG page any more.
    const panel = categoryItems['rag'].find(
      e => e.type === 'panel' && e.config.panelId === 'rag',
    )
    const stillThere = panel?.type === 'panel'
      ? panel.config.commonFields.find(f => f.key === 'rag.batch_size')
      : undefined
    expect(stillThere).toBeUndefined()
  })

  it('includes tls.cert_dir as a server text field with restart', () => {
    const map = getServerFieldToLabelKey()
    expect(map['tls.cert_dir']).toBeTruthy()

    const securityEntries = categoryItems['security']
    const entry = securityEntries.find(e => e.type === 'item' && e.spec.key === 'tls.cert_dir')
    expect(entry).toBeDefined()
    if (entry!.type === 'item') {
      expect(entry!.spec.source).toBe('server')
      expect(entry!.spec.type).toBe('text')
      expect(entry!.spec.needsRestart).toBe(true)
    }
  })

  it('fonts.dir is a hot-reload server text field in the appearance font section', () => {
    const map = getServerFieldToLabelKey()
    expect(map['fonts.dir']).toBe('settings.items.fontDir')

    const appearanceEntries = categoryItems['appearance']
    const entry = appearanceEntries.find(e => e.type === 'item' && e.spec.key === 'fonts.dir')
    expect(entry).toBeDefined()
    if (entry!.type !== 'item') throw new Error('expected item entry for fonts.dir')
    expect(entry!.spec.source).toBe('server')
    expect(entry!.spec.type).toBe('text')
    expect(entry!.spec.needsRestart).toBeFalsy() // backend hot-reloads fonts.dir
    expect(entry!.spec.sectionHeader).toBe('settings.items.fontSection')
  })

  it('panel opacity is a local slider, not a server field', () => {
    // Panel opacity is a per-device display tweak stored in localStorage
    // (alongside blur / edge fade / wave speed). It must NOT appear in the
    // server-field map, or the restart dialog would claim it needs a server
    // round-trip — and the PATCH would be rejected by the backend whitelist.
    const map = getServerFieldToLabelKey()
    expect(map['panelOpacity']).toBeUndefined()

    const appearanceEntries = categoryItems['appearance']
    const entry = appearanceEntries.find(e => e.type === 'item' && e.spec.key === 'panelOpacity')
    expect(entry).toBeDefined()
    if (entry!.type !== 'item') throw new Error('expected item entry for panelOpacity')
    expect(entry.spec.source).toBe('local')
    expect(entry.spec.type).toBe('slider')
    expect(entry.spec.min).toBe(0)
    expect(entry.spec.max).toBe(1)
    expect(entry.spec.step).toBe(0.01)
    expect(entry.spec.defaultValue).toBe(0.7)
    expect(entry.spec.displayFormat).toBe('percent')
    expect(entry.spec.sectionHeader).toBe('settings.items.wallpaperSection')
  })

  it('includes recent_projects.max_count', () => {
    const map = getServerFieldToLabelKey()
    expect(map['recent_projects.max_count']).toBeTruthy()
  })

  it('appearance exposes an auto-fit action ahead of the manual scale slider', () => {
    const entries = categoryItems['appearance']
    const autoEntry = entries.find(e => e.type === 'item' && e.spec.key === 'uiScaleAutoFit')
    expect(autoEntry).toBeDefined()
    if (autoEntry!.type !== 'item') throw new Error('expected item entry for uiScaleAutoFit')
    // Must be a one-shot action, NOT a switch: a switch re-derived the factor
    // on every applier call, which made the UI jump.
    expect(autoEntry.spec.type).toBe('action')
    expect(autoEntry.spec.source).toBe('local')
    // Android layouts are already density-adapted, so the button is hidden.
    expect(autoEntry.spec.hideInAndroidApp).toBe(true)
    expect(autoEntry.spec.sectionHeader).toBe('settings.items.appearanceDisplaySection')

    const autoIdx = entries.findIndex(e => e.type === 'item' && e.spec.key === 'uiScaleAutoFit')
    const sliderIdx = entries.findIndex(e => e.type === 'item' && e.spec.key === 'uiScale')
    expect(autoIdx).toBeGreaterThanOrEqual(0)
    expect(sliderIdx).toBeGreaterThan(autoIdx)
  })

  it('keeps the manual scale slider always enabled', () => {
    const entries = categoryItems['appearance']
    const slider = entries.find(e => e.type === 'item' && e.spec.key === 'uiScale')
    expect(slider).toBeDefined()
    if (slider!.type !== 'item') throw new Error('expected item entry for uiScale')
    // The slider used to be disabled while the auto switch was on. The auto-fit
    // button writes into the slider, so it must never be gated on a key that no
    // longer exists (disableUnless would read `undefined` and disable it
    // permanently).
    expect(slider.spec.disableUnless).toBeUndefined()
    // The range matches the applier's own bounds (0.5–2) so a value the applier
    // accepts is always reachable with the slider, and vice versa. It used to
    // be 0.8–1.5 while the applier clamped 0.5–2, so auto-fit could park a
    // factor the slider could not represent.
    expect(slider.spec.min).toBe(UI_SCALE_MANUAL_MIN)
    expect(slider.spec.max).toBe(UI_SCALE_MANUAL_MAX)
    expect(slider.spec.min).toBe(0.5)
    expect(slider.spec.max).toBe(2)
    expect(slider.spec.defaultValue).toBe(1)
  })

  it('has no uiScaleAuto switch left anywhere', () => {
    const all = Object.values(categoryItems).flat()
    const stale = all.find(e => e.type === 'item' && e.spec.key === 'uiScaleAuto')
    expect(stale).toBeUndefined()
  })

  it('the scale slider step grid matches UI_SCALE_STEP and is anchored at min', () => {
    // The auto factor is snapped to UI_SCALE_STEP so the slider can represent
    // it exactly. That only holds while the slider's own `step` is the same
    // value AND its `min` sits on the grid — snapping is done relative to 0, so
    // a min of 0.83 would shift the grid and reintroduce the thumb/label drift.
    const slider = categoryItems['appearance']
      .find(e => e.type === 'item' && e.spec.key === 'uiScale')
    if (slider!.type !== 'item') throw new Error('expected item entry for uiScale')
    expect(slider.spec.step).toBe(UI_SCALE_STEP)

    const stepsFromZero = slider.spec.min! / UI_SCALE_STEP
    expect(Math.abs(stepsFromZero - Math.round(stepsFromZero))).toBeLessThan(1e-9)
  })

  it('recent_projects.max_count is in the project category items', () => {
    const projectEntries = categoryItems['project']
    const rpEntry = projectEntries.find(e => e.type === 'item' && e.spec.key === 'recent_projects.max_count')
    expect(rpEntry).toBeDefined()
    expect(rpEntry!.type).toBe('item')
    if (rpEntry!.type === 'item') {
      expect(rpEntry!.spec.source).toBe('server')
      expect(rpEntry!.spec.type).toBe('number')
      expect(rpEntry!.spec.min).toBe(1)
    }
  })

  it('project category has an all-projects card placeholder', () => {
    const projectEntries = categoryItems['project']
    const placeholder = projectEntries.find(e => e.type === 'item' && e.spec.key === 'allProjectsList')
    expect(placeholder).toBeDefined()
    if (placeholder!.type === 'item') {
      expect(placeholder!.spec.sectionHeader).toBe('settings.items.allProjectsSection')
    }
  })

  it('does not map orphaned ssh.* keys (renamed to port_forward)', () => {
    const map = getServerFieldToLabelKey()
    expect(map['ssh.enabled']).toBeUndefined()
    expect(map['ssh.port']).toBeUndefined()
  })

  it('categoryItems covers all expected categories', () => {
    const expectedCategories = [
      'appearance', 'agents', 'project', 'files', 'fileView', 'chat', 'debug', 'security', 'about',
      'notification', 'notifications',
      'terminal', 'tts', 'tts_engine', 'rag', 'kb', 'portForward',
    ]
    for (const cat of expectedCategories) {
      expect(categoryItems[cat]).toBeDefined()
    }
    // dingtalk category was merged into notification
    expect(categoryItems['dingtalk']).toBeUndefined()
  })

  it('chat category has a local switch for folding tool calls', () => {
    // Local, not server: folding a run of tool calls is purely how this screen
    // draws a transcript, and a phone may reasonably want it while a desktop
    // does not.
    const chatEntries = categoryItems['chat']
    const entry = chatEntries.find(e => e.type === 'item' && e.spec.key === 'compactToolCalls')
    expect(entry).toBeDefined()
    if (entry!.type !== 'item') throw new Error('expected item')
    expect(entry.spec.source).toBe('local')
    expect(entry.spec.type).toBe('switch')
    expect(entry.spec.sectionHeader).toBe('settings.items.chatMessageSection')
  })

  it('chat category has a local switch for mobile Enter-to-send behavior', () => {
    const chatEntries = categoryItems['chat']
    const entry = chatEntries.find(e => e.type === 'item' && e.spec.key === 'mobileEnterToSend')
    expect(entry).toBeDefined()
    if (entry!.type !== 'item') throw new Error('expected item')
    expect(entry.spec.source).toBe('local')
    expect(entry.spec.type).toBe('switch')
    expect(entry.spec.sectionHeader).toBe('settings.items.chatMessageSection')
  })

  it('sessions category has a server switch for recent-activity session ordering', () => {
    // Ordering is a property of the session LIST, so it lives in 会话管理 with
    // the rest of the list options — not in 聊天 with the message display rows.
    const entries = categoryItems['sessions']
    const entry = entries.find(e => e.type === 'item' && e.spec.key === 'chat.session_sort_recent')
    expect(entry).toBeDefined()
    if (entry!.type !== 'item') throw new Error('expected item')
    expect(entry.spec.source).toBe('server')
    expect(entry.spec.type).toBe('switch')
    expect(entry.spec.sectionHeader).toBe('settings.items.sessionListSection')
  })

  it('puts the other-project card settings in a card of their own', () => {
    // The two values are one feature (how many cards, how far back counts), so
    // they belong together — and NOT inside 消息与历史, where they read as yet
    // another row about session counts.
    const sessionEntries = categoryItems['sessions']
    const keys = ['chat.recent_project_cards_max_count', 'chat.recent_project_cards_window_hours']
    const rows = sessionEntries.filter(e => e.type === 'item' && keys.includes(e.spec.key as string))
    expect(rows.length).toBe(2)
    for (const row of rows) {
      if (row.type !== 'item') continue
      expect(row.spec.sectionHeader).toBe('settings.items.recentProjectCardsSectionHeader')
      // A number row without a floor would let the user enter 0, which the
      // server rejects with a 400 the form cannot explain.
      expect(row.spec.type).toBe('number')
      expect(row.spec.min).toBe(1)
    }

    // Adjacent on purpose: the renderer groups by RUNS of the same header, so
    // anything inserted between these two rows would split them into two
    // one-row cards.
    const indices = rows.map(r => sessionEntries.indexOf(r))
    expect(Math.abs(indices[1] - indices[0])).toBe(1)
  })

  it('every server item in categoryItems has a corresponding field map entry', () => {
    const map = getServerFieldToLabelKey()
    for (const entries of Object.values(categoryItems)) {
      for (const entry of entries) {
        if (entry.type === 'item') {
          if (entry.spec.source === 'server' && entry.spec.key !== 'serverVersion' && entry.spec.key !== 'restart') {
            expect(map[entry.spec.key]).toBeDefined()
          }
        }
      }
    }
  })

  // ── Panel categories ──

  it('categoryHasPanels identifies panel categories', () => {
    expect(categoryHasPanels('terminal')).toBe(true)
    expect(categoryHasPanels('tts')).toBe(false)
    expect(categoryHasPanels('rag')).toBe(true)
    expect(categoryHasPanels('portForward')).toBe(true)

    expect(categoryHasPanels('notification')).toBe(true)
    expect(categoryHasPanels('appearance')).toBe(false)
    expect(categoryHasPanels('chat')).toBe(false)
    expect(categoryHasPanels('about')).toBe(false)
  })

  it('isPanelOnlyCategory identifies panel-only categories', () => {
    // terminal is no longer panel-only: its master switch became a read-only
    // status row (FeatureStatusRow) above the panel.
    expect(isPanelOnlyCategory('terminal')).toBe(false)
    expect(isPanelOnlyCategory('tts')).toBe(false)
    expect(isPanelOnlyCategory('rag')).toBe(true)
    expect(isPanelOnlyCategory('portForward')).toBe(true)

    // notification has both an item (notificationSound) and a panel (push)
    expect(isPanelOnlyCategory('notification')).toBe(false)
    expect(isPanelOnlyCategory('appearance')).toBe(false)
  })

  // ── Terminal panel ──

  it('terminal panel has no enable switch — the feature manager owns it', () => {
    const panels = getCategoryPanels('terminal')
    expect(panels.length).toBe(1)
    const cfg = panels[0]
    // One switch controls both the dock tab and the feature, so it lives in the
    // manager. A second switch here would be a second source of truth.
    expect(cfg.enableKey).toBeUndefined()
    expect(cfg.enableLabelKey).toBeUndefined()
    expect(cfg.commonFields.length).toBe(7)
    expect(cfg.commonFields[0].key).toBe('terminalTheme')
    expect(cfg.commonFields[0].source).toBe('local')
    expect(cfg.commonFields[1].key).toBe('terminalFontSize')
    expect(cfg.commonFields[1].source).toBe('local')
    // Command recording is a local switch in the middle of the list (added
    // with the shell-history feature); name it so a reorder cannot silently
    // change what the panel shows.
    expect(cfg.commonFields.map((f) => f.key)).toContain('terminalHistoryEnabled')

    const status = categoryItems.terminal.find(
      e => e.type === 'item' && (e as { spec: ItemSpec }).spec.statusFeature === 'terminal.enabled',
    )
    expect(status).toBeDefined()
    expect((status as { type: 'item'; spec: ItemSpec }).spec.type).toBe('info')
  })

  it('terminal panel exposes copy-on-select as a local switch', () => {
    const cfg = getCategoryPanels('terminal')[0]
    const item = cfg.commonFields.find(f => f.key === 'terminalCopyOnSelect')

    expect(item).toBeDefined()
    expect(item!.type).toBe('switch')
    // Local-only: it is a pure frontend behaviour, so it must not appear in the
    // server field map (a server source would require a backend whitelist entry).
    expect(item!.source).toBe('local')
    expect(item!.labelKey).toBe('settings.items.terminalCopyOnSelect')
    expect(item!.descriptionKey).toBe('settings.items.terminalCopyOnSelectDesc')
    expect(getServerFieldToLabelKey()['terminalCopyOnSelect']).toBeUndefined()
  })

  // ── TTS panel ──

  it('tts_engine panel has entrySelector and optionSubFields', () => {
    const panels = getCategoryPanels('tts_engine')
    expect(panels.length).toBe(1)
    const cfg = panels[0]
    expect(cfg.entrySelector).toBeDefined()
    expect(cfg.entrySelector!.key).toBe('tts.engine')
    expect(cfg.entrySelector!.type).toBe('select')
    // `system` (the phone's own voice) sits in the same list on purpose: it is
    // another voice to the user, even though it is stored per device.
    expect(cfg.entrySelector!.options!.length).toBe(7)
    expect(cfg.entrySelector!.options!.map(o => o.value)).toEqual(['edge', 'openai', 'alibaba', 'tencent', 'volcano', 'minimax', 'system'])
    expect(cfg.commonFields.length).toBe(3)
    expect(cfg.optionSubFields!.length).toBe(5)

    const openaiSub = cfg.optionSubFields!.find(osf => osf.when === 'openai')
    expect(openaiSub).toBeDefined()
    expect(openaiSub!.fields.map(f => f.key)).toEqual([
      'tts.openai.base_url',
      'tts.openai.api_key',
      'tts.openai.model',
      'tts.openai.voice',
      'tts.openai.stream_mode',
    ])
    // The API key must be masked like every other credential row.
    expect(openaiSub!.fields.find(f => f.key === 'tts.openai.api_key')!.type).toBe('password')
    // Model and voice are free text — a compatible server may accept values
    // outside OpenAI's documented list (custom voices are referenced by id).
    expect(openaiSub!.fields.find(f => f.key === 'tts.openai.model')!.type).toBe('text')
    expect(openaiSub!.fields.find(f => f.key === 'tts.openai.voice')!.type).toBe('text')
    // Stream mode is a fixed select: auto / sse / audio.
    const streamField = openaiSub!.fields.find(f => f.key === 'tts.openai.stream_mode')!
    expect(streamField.type).toBe('select')
    expect(streamField.options!.map(o => o.value)).toEqual(['auto', 'sse', 'audio'])

    expect(cfg.requiredFields).toEqual([
      'tts.openai.base_url',
      'tts.openai.model',
      'tts.openai.voice',
      'tts.alibaba.api_key',
      'tts.tencent.secret_id',
      'tts.tencent.secret_key',
      'tts.volcano.api_key',
      'tts.minimax.api_key',
    ])
    // There is no engine-switch voice reset: tts.voice belongs to Edge, so
    // switching engines must leave it alone.
    expect(cfg.needsVoiceReset).toBeUndefined()
    expect(cfg.hasConnectivityTest).toBe(true)
  })

  // The three Chinese cloud engines each keep their own credentials in their
  // own section: switching engines must never show (or overwrite) another
  // engine's key.
  it('tts_engine vendor panels expose per-engine credential fields', () => {
    const cfg = getCategoryPanels('tts_engine')[0]
    const keysOf = (when: string) => cfg.optionSubFields!.find(o => o.when === when)!.fields.map(f => f.key)

    expect(keysOf('alibaba')).toEqual([
      'tts.alibaba.api_key',
      'tts.alibaba.base_url',
      'tts.alibaba.model',
      'tts.alibaba.voice',
    ])
    expect(keysOf('tencent')).toEqual([
      'tts.tencent.secret_id',
      'tts.tencent.secret_key',
      'tts.tencent.voice_type',
    ])
    expect(keysOf('volcano')).toEqual([
      'tts.volcano.api_key',
      'tts.volcano.resource_id',
      'tts.volcano.voice',
    ])
    expect(keysOf('minimax')).toEqual([
      'tts.minimax.api_key',
      'tts.minimax.group_id',
      'tts.minimax.base_url',
      'tts.minimax.model',
      'tts.minimax.voice',
    ])

    // Every secret is masked.
    for (const key of ['tts.alibaba.api_key', 'tts.tencent.secret_key', 'tts.volcano.api_key', 'tts.minimax.api_key']) {
      const field = cfg.optionSubFields!.flatMap(o => o.fields).find(f => f.key === key)!
      expect(field.type).toBe('password')
    }
    // The Tencent voice is a numeric catalog id, not free text.
    const voiceType = cfg.optionSubFields!.flatMap(o => o.fields).find(f => f.key === 'tts.tencent.voice_type')!
    expect(voiceType.type).toBe('number')
  })

  // The shared tts.voice row is a fixed per-engine dropdown. For "openai" it
  // must be hidden (that engine uses its own free-text tts.openai.voice) — and
  // it must stay visible for every other engine.
  it('tts shared voice row is hidden only for the openai engine', () => {
    const cfg = getCategoryPanels('tts_engine')[0]
    const voiceField = cfg.commonFields.find(f => f.key === 'tts.voice')!

    expect(voiceField.dependsOn).toEqual({
      key: 'tts.engine',
      value: 'edge',
    })

    const getValue = (engine: string) => (key: string) => (key === 'tts.engine' ? engine : undefined)
    expect(isDependsOnMet(voiceField.dependsOn, getValue('edge'))).toBe(true)
    expect(isDependsOnMet(voiceField.dependsOn, getValue('openai'))).toBe(false)
  })

  // ── Auto rename (自动命名) ──

  it('sessions category exposes the auto-rename toggle with an AI-summary jump', () => {
    // Auto-naming is a lifecycle concern, so the toggle moved to 会话管理.
    const items = categoryItems.sessions
    const toggle = items.find(e => e.type === 'item' && e.spec.key === 'chat.auto_rename_enabled')
    expect(toggle).toBeDefined()
    const toggleSpec = (toggle as { type: 'item'; spec: ItemSpec }).spec
    expect(toggleSpec.type).toBe('switch')
    expect(toggleSpec.source).toBe('server')

    // The model picker is offered only when the toggle is on — the feature has
    // nothing to call without that model. It selects in place instead of
    // navigating to a separate page.
    const picker = items.find(
      e => e.type === 'item' && e.spec.key === 'helperTask:auto_rename'
        && (e.spec.disableUnless as { key?: string } | undefined)?.key === 'chat.auto_rename_enabled',
    )
    expect(picker).toBeDefined()
    const pickerSpec = (picker as { type: 'item'; spec: ItemSpec }).spec
    expect(pickerSpec.type).toBe('helperTask')
    expect(pickerSpec.navigateTo).toBeUndefined()
    expect(pickerSpec.disableUnless).toEqual({ key: 'chat.auto_rename_enabled', value: true })
  })

  // ── Summarization (语音摘要) ──
  it('tts category exposes voice summary type as an immediate item', () => {
    const items = categoryItems.tts
    const ttsBackend = items.find(e => e.type === 'item' && e.spec.key === 'summarize.tts_backend')
    expect(ttsBackend).toBeDefined()
    expect(ttsBackend!.type).toBe('item')
    const spec = (ttsBackend as { type: 'item'; spec: ItemSpec }).spec
    expect(spec.type).toBe('select')
    expect(spec.source).toBe('server')
    // Three options: simple (extract conclusion), api (LLM), auto (route by
    // content). No "off".
    const values = (spec.options ?? []).map(o => o.value)
    expect(values).toEqual(['simple', 'api', 'auto'])

    // 这个场景自己的模型：就地选，不跳页
    const picker = items.find(e => e.type === 'item' && e.spec.key === 'helperTask:tts_summary')
    expect(picker).toBeDefined()
    const pickerSpec = (picker as { type: 'item'; spec: ItemSpec }).spec
    expect(pickerSpec.type).toBe('helperTask')
    expect(pickerSpec.navigateTo).toBeUndefined()
  })

  it('auto_junk_ratio is a server slider shown only when the backend is auto', () => {
    const items = categoryItems.tts
    const ratio = items.find(e => e.type === 'item' && e.spec.key === 'summarize.auto_junk_ratio')
    expect(ratio).toBeDefined()
    if (ratio!.type !== 'item') throw new Error('expected item entry for auto_junk_ratio')
    expect(ratio.spec.type).toBe('slider')
    expect(ratio.spec.source).toBe('server')
    // The row is meaningful only in "auto" mode.
    expect(ratio.spec.dependsOn).toEqual({ key: 'summarize.tts_backend', value: 'auto' })
    expect(ratio.spec.min).toBe(0.1)
    expect(ratio.spec.max).toBe(0.9)
  })

  // ── RAG panel ──

  it('stt panel keeps each engine\'s fields separate', () => {
    const cfg = getCategoryPanels('stt')[0]
    const keys = cfg.commonFields.map(f => f.key)

    // No credential or engine option is shared: a shared key would be
    // overwritten the moment the user switched engines.
    for (const shared of ['stt.api_key', 'stt.base_url', 'stt.model', 'stt.language', 'stt.streaming',
      'stt.chunk_ms', 'stt.enable_itn', 'stt.enable_punc', 'stt.enable_ddc', 'stt.end_window_size',
      'stt.resource_id', 'stt.final_recheck', 'stt.output_zh_variant']) {
      expect(keys).not.toContain(shared)
    }

    // Each engine has its own api_key, and only that engine's row shows it.
    // Tencent's credential is a SecretId/SecretKey pair, so it is checked
    // separately below rather than through this api_key loop.
    for (const [engine, key] of [['vllm', 'stt.vllm.api_key'], ['doubao', 'stt.doubao.api_key'], ['alibaba', 'stt.alibaba.api_key']]) {
      const field = cfg.commonFields.find(f => f.key === key)
      expect(field, key).toBeDefined()
      expect(field!.dependsOn).toEqual({ key: 'stt.provider', value: engine })
    }

    // Tencent signs with SecretId/SecretKey and needs the numeric AppID for
    // realtime; all of its rows must be gated on its own engine.
    for (const key of ['stt.tencent.secret_id', 'stt.tencent.secret_key', 'stt.tencent.app_id',
      'stt.tencent.model', 'stt.tencent.streaming', 'stt.tencent.end_window_size']) {
      const field = cfg.commonFields.find(f => f.key === key)
      expect(field, key).toBeDefined()
      expect(field!.dependsOn, key).toEqual({ key: 'stt.provider', value: 'tencent' })
    }
    // The provider list must offer it, otherwise the rows can never render.
    const provider = cfg.commonFields.find(f => f.key === 'stt.provider')
    expect(provider!.options!.map(o => o.value)).toContain('tencent')
    // "Not configured" is the default and comes first: an unset install must
    // read as "nothing chosen", not as a localhost engine nobody set up.
    expect(provider!.options![0]).toEqual({ labelKey: 'settings.items.sttProviderNone', value: '' })

    // The streaming switch exists only for the engines that can decode live
    // PCM, each gated on its own engine. vLLM gets no row at all: its value was
    // never read by any code path (dictation always uploads one recording), so
    // the row was a switch that did nothing.
    expect(keys).not.toContain('stt.vllm.streaming')
    for (const engine of ['doubao', 'alibaba', 'tencent']) {
      const field = cfg.commonFields.find(f => f.key === `stt.${engine}.streaming`)
      expect(field, engine).toBeDefined()
      expect(field!.dependsOn).toEqual({ key: 'stt.provider', value: engine })
    }

    // Global choices stay at the top level.
    expect(keys).toContain('stt.provider')
    expect(keys).toContain('stt.shortcut_key')
  })

  it('splits the session index from the shared embedding service', () => {
    const panels = getCategoryPanels('rag')
    expect(panels.length).toBe(1)
    const cfg = panels[0]
    // Status only. The endpoint, model, key and chunking moved to 文本嵌入 so
    // the shared service is not buried inside one of its two consumers.
    expect(cfg.commonFields.map(f => f.key)).toEqual([
      'rag.status.mode',
      'rag.status.index_progress',
      'rag.status.fts_size',
      'rag.status.embed_progress',
      'rag.status.vec_size',
    ])
    expect(cfg.requiredFields).toBeUndefined()
    expect(cfg.hasConnectivityTest).toBeUndefined()

    // The session-retrieval knobs moved to 会话管理. Leaving a copy here
    // would give the same server key two edit surfaces.
    const keys = cfg.commonFields.map(f => f.key)
    for (const moved of ['rag.search_limit', 'rag.search_pool_size', 'rag.batch_size']) {
      expect(keys, `${moved} must not stay on the session-index page`).not.toContain(moved)
    }
  })

  it('embedding page owns the shared endpoint, credentials and chunking', () => {
    const panels = getCategoryPanels('embedding')
    expect(panels.length).toBe(1)
    const cfg = panels[0]
    expect(cfg.panelId).toBe('embedding')
    expect(cfg.commonFields.map(f => f.key)).toEqual([
      'rag.vector_enabled',
      'rag.status.embedder_healthy',
      'rag.base_url',
      'rag.model',
      'rag.api_key',
      'rag.chunk_size',
      'rag.chunk_overlap',
    ])
    // The switch says who shares the service, because that is the thing a user
    // needs to know before turning it off.
    expect(cfg.commonFields.find(f => f.key === 'rag.vector_enabled')!.descriptionKey)
      .toBe('settings.items.embeddingEnabledDesc')
    // Connectivity test travels with the credentials it exercises.
    expect(cfg.requiredFields).toEqual(['rag.base_url'])
    expect(typeof cfg.hasConnectivityTest).toBe('function')
    expect(cfg.getTestCategories!({})).toEqual([{ category: 'rag', values: {} }])
  })

  // ── Port Forward panel ──

  it('portForward panel has NO enable switch — the transport row is the switch', () => {
    // The enable switch was removed with the server-side pin (see ApplyDefaults):
    // the feature is always available, and `port_forward.transport` below is the
    // real server-side switch (ssh listener vs h2 endpoints).
    const panels = getCategoryPanels('portForward')
    expect(panels.length).toBe(1)
    const cfg = panels[0]
    expect(cfg.enableKey).toBeUndefined()
    expect(cfg.enableLabelKey).toBeUndefined()
    expect(cfg.commonFields.map(f => f.key)).toEqual([
      'port_forward.transport',
      'port_forward.port',
    ])
    for (const field of cfg.commonFields) expect(field.needsRestart).toBeFalsy()
  })

  it('portForward transport is a SERVER field with exactly ssh/h2', () => {
    // It used to be a host-local picker (Electron store / Android
    // SharedPreferences), which is why the web panel could not show it at all.
    // Now the server decides and every client follows, so it is an ordinary
    // server field and the retired "both" must not reappear as an option.
    const field = getCategoryPanels('portForward')[0].commonFields
      .find(f => f.key === 'port_forward.transport')
    expect(field, 'port_forward.transport must exist').toBeTruthy()
    expect(field!.type).toBe('select')
    expect(field!.source).toBe('server')
    expect((field!.options ?? []).map(o => o.value).sort()).toEqual(['h2', 'ssh'])
  })

  it('portForward panel has NO connectivity test button — the status row replaces it', () => {
    // The panel used to render both a "Test Connection" button and a tunnel
    // status row, and they answered overlapping questions. The button could
    // only ever report the server-side listener (it dials loopback from inside
    // the server, so it cannot see a client), while the status row reports that
    // plus the client tunnel and per-port liveness. The row won.
    const cfg = getCategoryPanels('portForward')[0]
    expect(cfg.hasConnectivityTest).toBeFalsy()
    expect(cfg.getTestCategories).toBeUndefined()
  })

  it('portForward port shows a localized "auto" for 0, never a raw sentinel', () => {
    // 0 means "auto-assign" to the server, so the row must not render a bare
    // "0". It used to transform to the literal '__auto__', which reached the
    // user verbatim: SettingsItem stringifies whatever displayTransform returns
    // and never looks it up in i18n (SettingsItem.vue displayValue).
    const cfg = getCategoryPanels('portForward')[0]
    const portField = cfg.commonFields.find(f => f.key === 'port_forward.port')
    expect(portField, 'port_forward.port must exist').toBeTruthy()
    const transform = portField!.displayTransform
    expect(transform, 'port_forward.port must keep a displayTransform').toBeTruthy()

    const auto = String(transform!(0))
    expect(auto).not.toContain('__')
    expect(auto).not.toBe('0')
    // Resolves to a real message rather than echoing the key back. The locale
    // the module captured is whatever detectLocale() picked (jsdom reports
    // en-US), so assert against the active locale instead of hardcoding one.
    expect(auto).toBe(i18n.global.t('settings.items.portForwardPortAuto'))
    expect(auto).not.toContain('portForwardPortAuto')
    // And it is genuinely localized: the two locales disagree.
    const zh = i18n.global.t('settings.items.portForwardPortAuto', {}, { locale: 'zh' })
    const en = i18n.global.t('settings.items.portForwardPortAuto', {}, { locale: 'en' })
    expect(zh).not.toBe(en)

    // A concrete port is shown as-is.
    expect(transform!(20001)).toBe(20001)
  })


  // ── Panel server fields in field map ──

  it('panel server fields appear in serverFieldToLabelKey', () => {
    const map = getServerFieldToLabelKey()
    // terminal.enabled is not a settings row any more (the switch is in the
    // feature manager) but keeps its label for the restart dialog; the panel's
    // own server fields resolve as before.
    expect(map['terminal.enabled']).toBe('settings.items.terminalEnabled')
    expect(map['terminal.buffer_lines']).toBe('settings.items.terminalBufferLines')
    expect(map['tts.engine']).toBe('settings.items.ttsEngine')
    expect(map['rag.base_url']).toBe('settings.items.ragBaseUrl')
    expect(map['port_forward.port']).toBe('settings.items.portForwardPort')



  })

  // ── Notification (push) panel ──

  it('notification items are split into in-app and desktop notification sections', () => {
    const items = categoryItems['notification'].filter(e => e.type === 'item').map(e => e.spec)

    const inApp = items.filter(i => i.sectionHeader === 'settings.items.inAppNotifySection')
    expect(inApp.map(i => i.key)).toEqual(['inAppNotification', 'notificationSound'])

    const desktopNotify = items.filter(i => i.sectionHeader === 'settings.items.desktopNotifySection')
    expect(desktopNotify.map(i => i.key)).toEqual(['desktopNotification'])

    // Every item must carry one of the two section headers, so no row can fall
    // into the header-less "其他" card at the bottom of the page.
    const known = new Set([
      'settings.items.inAppNotifySection',
      'settings.items.desktopNotifySection',
    ])
    expect(items.every(i => known.has(i.sectionHeader!))).toBe(true)
  })

  it('keeps client surfaces on their own page, not under message push', () => {
    const items = categoryItems['client'].filter(e => e.type === 'item').map(e => e.spec)
    expect(items.map(i => i.key)).toEqual([
      'floatingStatusWindow',
      'closeAction',
      'liveUpdate',
    ])
    expect(items.every(i => i.sectionHeader === 'settings.items.desktopSystemSection')).toBe(true)

    // The push page must not carry any of them any more: that was the IA bug
    // this move fixes.
    const pushKeys = categoryItems['notification'].filter(e => e.type === 'item').map(e => e.spec.key)
    for (const key of items.map(i => i.key)) expect(pushKeys).not.toContain(key)
  })

  it('inAppNotification is a local switch defaulting on', () => {
    const item = categoryItems['notification']
      .filter(e => e.type === 'item')
      .map(e => e.spec)
      .find(i => i.key === 'inAppNotification')

    expect(item).toBeDefined()
    expect(item!.type).toBe('switch')
    expect(item!.source).toBe('local')
    // Not app-only: the completion card exists in browser mode too.
    expect(item!.appOnly).toBeFalsy()
  })

  it('forge master switch is a read-only status row pointing at the feature manager', () => {
    // Issue #590, then the Dock refactor: the switch itself moved to the feature
    // manager, because one toggle there has to control BOTH the tab and the
    // background feature. A second switch here would be a second source of
    // truth, and the two would drift apart.
    const item = categoryItems['forgeIntegration']
      .filter(e => e.type === 'item')
      .map(e => e.spec)
      .find(i => i.statusFeature === 'forge.enabled')

    expect(item).toBeDefined()
    expect(item!.type).toBe('info')
    expect(item!.source).toBe('server')
    // Its own card, and the FIRST entry of the category: the state decides
    // whether the rest of the page applies at all.
    expect(item!.sectionHeader).toBe('settings.items.featureStatusSection')
    const first = categoryItems['forgeIntegration'][0]
    expect(first.type === 'item' && first.spec.statusFeature).toBe('forge.enabled')
    // No switch left on this page — neither a server one nor a local one.
    expect(categoryItems['forgeIntegration']
      .filter(e => e.type === 'item')
      .map(e => e.spec)
      .find(i => i.key === 'forge.enabled')).toBeUndefined()
    const credentials = categoryItems['forgeIntegration']
      .filter(e => e.type === 'item')
      .map(e => e.spec)
      .find(i => i.key === 'forgeCredentials')
    expect(credentials!.sectionHeader).toBe('settings.items.forgeSection')

    // No per-device leftover: a local `showForgeTab` would let the dock disagree
    // with the server, which is exactly what this design avoids.
    const localForge = categoryItems['forgeIntegration']
      .filter(e => e.type === 'item')
      .map(e => e.spec)
      .find(i => i.key === 'showForgeTab')
    expect(localForge).toBeUndefined()
  })

  it('mail master switch is a read-only status row in its own card', () => {
    // Same shape as forge: turning mail off stops the server's background IMAP
    // sync (and the email-triggered tasks riding on it), so the choice belongs
    // to the server — and the switch itself lives in the feature manager.
    const items = categoryItems['mail'].filter(e => e.type === 'item').map(e => e.spec)
    const item = items.find(i => i.statusFeature === 'mail.enabled')

    expect(item).toBeDefined()
    expect(item!.type).toBe('info')
    expect(item!.source).toBe('server')
    expect(item!.sectionHeader).toBe('settings.items.featureStatusSection')
    // First entry: it decides whether the rest of the page applies at all, so
    // it must not be folded into the accounts card.
    const first = categoryItems['mail'][0]
    expect(first.type === 'item' && first.spec.statusFeature).toBe('mail.enabled')
    expect(items.find(i => i.key === 'mailAccounts')!.sectionHeader)
      .toBe('settings.items.mailAccountsSection')
    expect(items.find(i => i.key === 'mail.enabled')).toBeUndefined()
  })

  it('the mail master switch has copy in both locales', () => {
    for (const [name, loc] of [['en', en], ['zh', zh]] as const) {
      const items = loc.settings.items as unknown as Record<string, string>
      for (const key of ['mailEnabledSection', 'mailEnabled', 'mailEnabledDesc']) {
        expect(items[key], `${name} is missing settings.items.${key}`).toBeTruthy()
        expect(items[key], `${name}.${key} must not echo its key`).not.toBe(`settings.items.${key}`)
      }
    }
  })

  it('the forge master switch has copy and a confirmation dialog in both locales', () => {
    // A missing key renders the raw path ("settings.items.forgeEnabled") in the
    // row, and nothing else fails.
    for (const [name, loc] of [['en', en], ['zh', zh]] as const) {
      const items = loc.settings.items as unknown as Record<string, string>
      for (const key of [
        'forgeEnabledSection',
        'forgeEnabled',
        'forgeEnabledDesc',
        'forgeDisableConfirmTitle',
        'forgeDisableConfirm',
        'forgeDisableConfirmAction',
      ]) {
        expect(items[key], `${name} is missing settings.items.${key}`).toBeTruthy()
        expect(items[key], `${name}.${key} must not echo its key`).not.toBe(`settings.items.${key}`)
      }
    }
  })

  it('the floating-window row is app-only (both hosts implement it), the Live Updates chip is Android-only', () => {
    // These two rows live in the same card but are NOT the same platform:
    //
    // - 桌面悬浮状态窗 is implemented by BOTH hosts. Android draws a bubble over
    //   the launcher; the Electron shell draws an always-on-top capsule plus a
    //   tray icon (`desktop/src/main/floating.ts`). Marking it `androidOnly` hid
    //   the only switch that can turn the desktop feature on, and the tray's
    //   own "turn off" then had no way back.
    // - 灵动岛 is genuinely Android-only: `setLiveUpdateEnabled` /
    //   `canPostPromotedNotifications` exist only on the Android bridge and the
    //   copy names Android 16 permissions. `appOnly` is `!isAppMode`, which the
    //   Electron shell also satisfies, so that row would be a dead switch there.
    const items = categoryItems['client'].filter(e => e.type === 'item').map(e => e.spec)
    const desktop = items.filter(i => i.sectionHeader === 'settings.items.desktopSystemSection')
    expect(desktop.length).toBeGreaterThan(0)

    const floating = desktop.find(i => i.key === 'floatingStatusWindow')
    expect(floating, 'floatingStatusWindow must be in the desktop/system section').toBeDefined()
    expect(floating!.appOnly, 'the floating window must render in the Electron shell').toBe(true)
    expect(floating!.androidOnly, 'the floating window is not Android-only').toBeFalsy()

    const liveUpdate = desktop.find(i => i.key === 'liveUpdate')
    expect(liveUpdate, 'liveUpdate must be in the desktop/system section').toBeDefined()
    expect(liveUpdate!.androidOnly, 'Live Updates is Android-only').toBe(true)
    expect(liveUpdate!.appOnly).toBeFalsy()

    // The close-behaviour row is the third kind: a desktop-only row whose
    // native half (dialog + tray + bridge) exists only in the Electron shell.
    // `hideInAndroidApp` is what expresses that — `appOnly` alone would render
    // it in the Android WebView, where `setCloseAction` does not exist.
    const closeAction = desktop.find(i => i.key === 'closeAction')
    expect(closeAction, 'closeAction must be in the desktop/system section').toBeDefined()
    expect(closeAction!.type, 'a three-way choice needs a select').toBe('select')
    expect(closeAction!.source).toBe('local')
    expect(closeAction!.appOnly, 'must stay out of browser mode').toBe(true)
    expect(closeAction!.hideInAndroidApp, 'the dialog exists only on desktop').toBe(true)
    expect((closeAction!.options ?? []).map(o => o.value)).toEqual(['ask', 'tray', 'exit'])
  })

  it('the screenshot rows live on the tools page, not the client page', () => {
    // 截图是工具（对这个应用做的动作），客户端页管的是应用自身的行为。两条
    // 截图行随「工具」页一起走了。
    const clientKeys = categoryItems['client'].filter(e => e.type === 'item').map(e => e.spec.key)
    expect(clientKeys).not.toContain('screenshotHotkeyEnabled')
    expect(clientKeys).not.toContain('screenshotHotkey')
    const toolsCards = categoryItems['tools'].filter(e => e.type === 'item').map(e => e.spec.key)
    expect(toolsCards).toContain('toolsScreenshot')
  })

  // 截图两行现在由「工具」页的卡片自己渲染（它们要一个开关 + 一个快捷键录制
  // 框，通用行渲染器表达不了），所以这里断言的是卡片被挂在了工具页上。
  it('the screenshot card is mounted on the tools page', () => {
    const toolsItems = categoryItems['tools'].filter(e => e.type === 'item').map(e => e.spec)
    const card = toolsItems.find(i => i.key === 'toolsScreenshot')
    expect(card, 'the tools page must have a screenshot card').toBeDefined()
    expect(card!.type).toBe('info')
    expect(card!.cardBody, 'the card body is the screenshot component').toBeDefined()
  })

  it('desktopNotification is a local switch that is NOT app-only', () => {
    const item = categoryItems['notification']
      .filter(e => e.type === 'item')
      .map(e => e.spec)
      .find(i => i.key === 'desktopNotification')

    expect(item).toBeDefined()
    expect(item!.type).toBe('switch')
    expect(item!.source).toBe('local')
    // Must stay out of the app-only "桌面与系统" card: browser mode is exactly
    // where this switch is needed, and that card is filtered out there.
    expect(item!.appOnly).toBeFalsy()
    expect(item!.sectionHeader).not.toBe('settings.items.desktopSystemSection')
  })

  it('notification panel has entrySelector with push_mode, dingtalk optionSubFields, and connectivityTest', () => {
    const panels = getCategoryPanels('notification')
    // Two panels now: the push-channel panel asserted here, and the usage-meter
    // rule (a notification feature, so it lives in this category). Select by id
    // rather than by position so adding another panel does not silently shift
    // which one this test is describing.
    const cfg = panels.find(p => p.panelId === 'push')
    expect(cfg).toBeDefined()
    // The panel now carries a section title ("移动端通知") so it renders as its
    // own headed card rather than a bare card next to the flat items.
    expect(cfg!.titleKey).toBe('settings.items.mobileNotifySection')
    expect(cfg.entrySelector).toBeDefined()
    expect(cfg.entrySelector!.key).toBe('push_mode')
    expect(cfg.entrySelector!.type).toBe('select')
    expect(cfg.entrySelector!.options!.length).toBe(6)
    expect(cfg.entrySelector!.options!.map(o => o.value)).toEqual(['native', 'dingtalk', 'feishu', 'wechat', 'webhook', 'disabled'])
    expect(cfg.commonFields.length).toBe(0)

    const dingtalkSub = cfg.optionSubFields!.find(osf => osf.when === 'dingtalk')
    expect(dingtalkSub).toBeDefined()
    expect(dingtalkSub!.fields.length).toBe(3)
    expect(dingtalkSub!.fields.map(f => f.key)).toEqual(['dingtalk.app_key', 'dingtalk.app_secret', 'dingtalk.agent_id'])

    const feishuSub = cfg.optionSubFields!.find(osf => osf.when === 'feishu')
    expect(feishuSub).toBeDefined()
    expect(feishuSub!.fields.length).toBe(2)
    expect(feishuSub!.fields.map(f => f.key)).toEqual(['feishu.app_id', 'feishu.app_secret'])

    const webhookSub = cfg.optionSubFields!.find(osf => osf.when === 'webhook')
    expect(webhookSub).toBeDefined()
    expect(webhookSub!.fields.map(f => f.key)).toEqual([
      'webhook.url', 'webhook.method', 'webhook.format',
      'webhook.body', 'webhook.headers',
      'webhook.timeout_seconds', 'webhook.retry_count',
    ])
    // The template row is rendered by a dedicated component (highlighted
    // editor + preview), not by the normal textarea control.
    expect(webhookSub!.fields.find(f => f.key === 'webhook.body')!.custom).toBe('webhookTemplate')

    expect(cfg.requiredFields).toEqual(['dingtalk.app_key', 'dingtalk.app_secret', 'dingtalk.agent_id', 'feishu.app_id', 'feishu.app_secret', 'webhook.url'])
    expect(typeof cfg.hasConnectivityTest).toBe('function')
    expect((cfg.hasConnectivityTest as Function)({ push_mode: 'dingtalk' })).toBe(true)
    expect((cfg.hasConnectivityTest as Function)({ push_mode: 'feishu' })).toBe(true)
    expect((cfg.hasConnectivityTest as Function)({ push_mode: 'webhook' })).toBe(true)
    expect((cfg.hasConnectivityTest as Function)({ push_mode: 'native' })).toBe(false)
    expect((cfg.hasConnectivityTest as Function)({ push_mode: 'disabled' })).toBe(false)
    // WeChat has no connectivity test: its QR login panel IS the check, and a
    // test button next to it would probe a credential that may not exist yet.
    expect((cfg.hasConnectivityTest as Function)({ push_mode: 'wechat' })).toBe(false)
    expect((cfg.getTestCategories as Function)({ push_mode: 'wechat' })).toEqual([])
    expect((cfg.getTestCategories as Function)({ push_mode: 'webhook' })).toEqual([{ category: 'webhook', values: { push_mode: 'webhook' } }])
    expect(cfg.getTestCategories).toBeDefined()
    expect(cfg.afterSave).toBeDefined()

    // WeChat is configured by scanning, not by typing: it must have no
    // optionSubFields entry (that would render empty credential rows) and must
    // not appear in requiredFields (nothing to validate before Save).
    expect(cfg.optionSubFields!.find(osf => osf.when === 'wechat')).toBeUndefined()
    expect(cfg.requiredFields!.some(k => k.startsWith('wechat.'))).toBe(false)
  })

  // ── Sub-page route helpers (data-driven) ──

  it('isSubPageRoute identifies colon-separated IDs except agents', () => {
    expect(isSubPageRoute('tts:tts_engine')).toBe(true)
    expect(isSubPageRoute('agents:codebuddy')).toBe(false)
    expect(isSubPageRoute('agents')).toBe(false)
    expect(isSubPageRoute('terminal')).toBe(false)
    expect(isSubPageRoute('chat')).toBe(false)
  })

  it('getSubPagePanel returns panel config for valid sub-routes', () => {
    const ttsPanel = getSubPagePanel('tts:tts_engine')
    expect(ttsPanel).toBeDefined()
    expect(ttsPanel!.panelId).toBe('tts')
  })

  it('getSubPagePanel returns undefined for unknown sub-routes', () => {
    expect(getSubPagePanel('chat:unknown')).toBeUndefined()
    expect(getSubPagePanel('nonexistent:panel')).toBeUndefined()
  })

  it('getSubPageTitleKey returns title i18n key for valid sub-routes', () => {
    expect(getSubPageTitleKey('tts:tts_engine')).toBe('settings.items.ttsEngine')
  })

  it('subPagePanelMap has entry for every navigateTo action item', () => {
    // Verify that all colon-separated navigateTo action items have a
    // corresponding subPagePanelMap entry. Top-level category jumps (no colon)
    // target categoryItems directly and are excluded here.
    for (const entries of Object.values(categoryItems)) {
      for (const entry of entries) {
        if (entry.type === 'item' && entry.spec.navigateTo) {
          const nav = entry.spec.navigateTo
          if (!nav.includes(':')) continue
          expect(subPagePanelMap[nav]).toBeDefined()
          expect(subPagePanelMap[nav].panelConfig).toBeDefined()
          expect(subPagePanelMap[nav].titleKey).toBeTruthy()
        }
      }
    }
  })

  it('embedding panel hasConnectivityTest is conditional', () => {
    const panels = getCategoryPanels('embedding')
    expect(panels.length).toBe(1)
    const cfg = panels[0]
    expect(typeof cfg.hasConnectivityTest === 'function').toBe(true)
    expect((cfg.hasConnectivityTest as Function)({ 'rag.base_url': 'http://localhost:11434', 'rag.vector_enabled': true })).toBe(true)
    expect((cfg.hasConnectivityTest as Function)({ 'rag.base_url': 'http://localhost:11434', 'rag.vector_enabled': false })).toBe(false)
    expect((cfg.hasConnectivityTest as Function)({ 'rag.base_url': '', 'rag.vector_enabled': true })).toBe(false)
    expect((cfg.hasConnectivityTest as Function)({})).toBe(false)
  })

  it('fileView category contains markdownCodeLinkPreview local switch', () => {
    const filesEntries = categoryItems['fileView']
    const entry = filesEntries.find(e => e.type === 'item' && e.spec.key === 'markdownCodeLinkPreview')
    expect(entry).toBeDefined()
    if (entry!.type !== 'item') throw new Error('expected item entry')
    expect(entry!.spec.source).toBe('local')
    expect(entry!.spec.type).toBe('switch')
    expect(entry!.spec.labelKey).toBe('settings.items.markdownCodeLinkPreview')
    expect(entry!.spec.descriptionKey).toBe('settings.items.markdownCodeLinkPreviewDesc')
  })

  it('fileView category contains filePreviewMode local switch', () => {
    const filesEntries = categoryItems['fileView']
    const entry = filesEntries.find(e => e.type === 'item' && e.spec.key === 'filePreviewMode')
    expect(entry).toBeDefined()
    if (entry!.type !== 'item') throw new Error('expected item entry')
    expect(entry!.spec.source).toBe('local')
    expect(entry!.spec.type).toBe('switch')
    expect(entry!.spec.labelKey).toBe('settings.items.filePreviewMode')
    expect(entry!.spec.descriptionKey).toBe('settings.items.filePreviewModeDesc')
  })
})

describe('auto-continue settings', () => {
  // Auto-continue is a session LIFECYCLE setting, so the rows live in 会话管理.
  const chatItems = () => categoryItems['sessions'].filter(e => e.type === 'item').map(e => e.spec)

  it('exposes the enable switch and the retry count as server fields', () => {
    const enabled = chatItems().find(i => i.key === 'chat.auto_continue_enabled')
    expect(enabled).toBeDefined()
    expect(enabled!.type).toBe('switch')
    expect(enabled!.source).toBe('server')

    const retries = chatItems().find(i => i.key === 'chat.auto_continue_max_retries')
    expect(retries).toBeDefined()
    expect(retries!.type).toBe('number')
    expect(retries!.source).toBe('server')
    // -1 is the "unlimited" sentinel, so the floor must not clamp it away.
    expect(retries!.min).toBe(-1)
  })

  it('disables the retry count until auto-continue is on', () => {
    const retries = chatItems().find(i => i.key === 'chat.auto_continue_max_retries')
    expect(retries!.disableUnless).toEqual({ key: 'chat.auto_continue_enabled', value: true })
  })

  it('groups both items under the session recovery section', () => {
    for (const key of ['chat.auto_continue_enabled', 'chat.auto_continue_max_retries', 'chat.restart_resume_window_minutes']) {
      const item = chatItems().find(i => i.key === key)
      expect(item!.sectionHeader).toBe('settings.items.autoContinueSectionHeader')
    }
  })

  it('maps both fields to i18n label keys', () => {
    const map = getServerFieldToLabelKey()
    expect(map['chat.auto_continue_enabled']).toBe('settings.items.chatAutoContinueEnabled')
    expect(map['chat.auto_continue_max_retries']).toBe('settings.items.chatAutoContinueMaxRetries')
  })
})

describe('section grouping invariant', () => {
  /**
   * SettingsCategory renders one card per *contiguous run* of items sharing a
   * sectionHeader. Two non-adjacent runs with the same header therefore render
   * as two separate cards with the same title — e.g. the AI-summary jump
   * (navigateAiSummary) ended up in its own one-row 推荐回复 card after later
   * commits inserted other sections between it and the recommend rows.
   *
   * A header may repeat only when the runs are genuinely separated by a panel
   * entry (which flushes the current card). Items without a header all merge
   * into the single "其他" card, so they are exempt.
   */
  it('never emits two separate cards with the same section header', () => {
    for (const [category, entries] of Object.entries(categoryItems)) {
      const seenHeaders = new Set<string>()
      let currentHeader: string | null = null
      let flushedByPanel = false

      for (const entry of entries) {
        if (entry.type === 'panel') {
          currentHeader = null
          flushedByPanel = true
          continue
        }
        const header = entry.spec.sectionHeader ?? null
        if (header === null) continue
        if (header !== currentHeader) {
          // Starting a new run: it must not repeat an earlier run's header,
          // unless a panel entry legitimately split the category in two.
          if (seenHeaders.has(header) && !flushedByPanel) {
            throw new Error(
              `${category}: section header "${header}" starts a second card. ` +
              `Keep rows sharing a header contiguous, or move the stray row to its own section.`,
            )
          }
          seenHeaders.add(header)
          currentHeader = header
          flushedByPanel = false
        }
      }
    }
  })

  it('keeps the AI-summary jump inside the 推荐回复 card', () => {
    const items = categoryItems.chat.filter(e => e.type === 'item').map(e => e.spec)
    const recommendKeys = items
      .filter(i => i.sectionHeader === 'settings.items.recommendSectionHeader')
      .map(i => i.key)
    expect(recommendKeys).toContain('helperTask:next_step')
    // The recommend block must be one contiguous run, so its rows are adjacent
    // members of the same card rather than scattered across two.
    const indices = items
      .map((item, idx) => (item.sectionHeader === 'settings.items.recommendSectionHeader' ? idx : -1))
      .filter(idx => idx >= 0)
    expect(indices[indices.length - 1] - indices[0] + 1).toBe(indices.length)
  })
})

describe('辅助模型场景行（helperTask）', () => {
  /**
   * 每个场景各有一行，就地选模型，不跳页。它们以前是三行共用一行
   * `summaryModel`（同一个模型），现在一个场景一行 —— 所以这里的固定契约是
   * “场景 id 各不相同、都带自己的文案键、都不跳页”。
   */
  const SCENE_ROWS: Array<[category: string, scene: string]> = [
    ['chat', 'next_step'], // 推荐回复
    ['sessions', 'auto_rename'], // 自动命名
    ['tts', 'tts_summary'], // 语音摘要
  ]

  function sceneSpecs(category: string, scene: string): ItemSpec[] {
    return categoryItems[category]
      .filter(e => e.type === 'item' && e.spec.key === `helperTask:${scene}`)
      .map(e => (e as { type: 'item'; spec: ItemSpec }).spec)
  }

  it('renders one in-place picker per scene, with no navigation', () => {
    for (const [category, scene] of SCENE_ROWS) {
      const specs = sceneSpecs(category, scene)
      expect(specs.length, `${category}/${scene}`).toBeGreaterThan(0)
      for (const spec of specs) {
        expect(spec.type, `${category}/${scene}`).toBe('helperTask')
        expect(spec.navigateTo, `${category}/${scene}`).toBeUndefined()
      }
    }
  })

  it('each scene row names its own label and description', () => {
    for (const [category, scene] of SCENE_ROWS) {
      for (const spec of sceneSpecs(category, scene)) {
        expect(spec.labelKey).toContain('helperScene')
        expect(spec.descriptionKey).toContain('helperScene')
      }
    }
    // 场景之间不能共用同一组文案键，否则两行会显示成一模一样的名字。
    const labels = SCENE_ROWS.flatMap(([c, sc]) => sceneSpecs(c, sc).map(sp => sp.labelKey))
    expect(new Set(labels).size).toBe(labels.length)
  })

  it('all opt into the shared-model config status pill', () => {
    for (const [category, scene] of SCENE_ROWS) {
      for (const spec of sceneSpecs(category, scene)) {
        expect(spec.showSummaryModelStatus).toBe(true)
      }
    }
  })
})

describe('placeholder items (section openers)', () => {
  // A section header may exist only to open a card that a dedicated component
  // fills. Such an entry must carry NO rendered row: SettingsCategory renders
  // the generic rows AFTER the body component, so a leftover placeholder shows
  // up at the bottom of the card with no control and a second copy of the
  // description paragraph.
  //
  // The contract is `cardBody`: the settings module skips any item that
  // declares one. Which component fills which card is NOT in SettingsCategory
  // any more — it is declared next to the fields, so adding a card body to a
  // plugin never edits the settings module.
  it('declares the skills card bodies with no rendered row', () => {
    const entries = categoryItems['skills'].filter((e) => e.type === 'item')
    const keys = entries.map((e) => (e.type === 'item' ? e.spec.key : ''))
    // The three remaining cards: directories, repositories, discovered list.
    // The old cross-agent/master-switch card is gone — injection is per agent.
    expect(keys).not.toContain('skillsCard')
    expect(keys).toContain('skillsDiscovered')
    // Each must declare its body instead of rendering a row.
    for (const key of ['skillsDirs', 'skillsRepos', 'skillsDiscovered']) {
      const entry = categoryItems['skills'].find((e) => e.type === 'item' && e.spec.key === key)
      expect(entry, key).toBeDefined()
      expect(entry!.type === 'item' && typeof entry!.spec.cardBody?.load, `${key} must declare a cardBody`).toBe('function')
    }
  })

  it('the settings renderer knows no card body by name', async () => {
    // Regression guard for the hand-written if-chain that used to compare
    // `card.title === t('settings.items.…')` for a dozen components. Any such
    // comparison means a plugin's card body is back inside the settings module.
    // cwd differs between a bare `vitest` run (web/) and scripts/vitest-run.sh
    // (repo root), so probe both roots (same convention as the CSS guards).
    let src = ''
    for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
      try {
        src = readFileSync(join(base, 'src/components/settings/SettingsCategory.vue'), 'utf8')
        break
      } catch { /* try the next root */ }
    }
    expect(src, 'SettingsCategory.vue must be readable').not.toBe('')
    expect(src).not.toMatch(/card\.title === t\(/)
    expect(src).not.toContain('PLACEHOLDER_ITEMS')
  })

  it('every cardBody item renders in a category without the settings module importing it', () => {
    // A card body lives where its fields live. SettingsCategory must reach it
    // only through the loader, so no card-body component is statically
    // imported there.
    const cardBodyItems: { category: string; key: string }[] = []
    for (const [category, entries] of Object.entries(categoryItems)) {
      for (const entry of entries) {
        if (entry.type !== 'item' || !entry.spec.cardBody) continue
        // Placement sanity: the body needs a section header to open a card.
        expect(entry.spec.sectionHeader, `${category}/${entry.spec.key}`).toBeTruthy()
        cardBodyItems.push({ category, key: entry.spec.key })
      }
    }
    expect(cardBodyItems.length).toBeGreaterThan(5)
  })
})

// The usage meter is its own settings category, sitting beside 消息推送 in the
// 功能 group — not a card nested inside the push-channel category. It is
// a notification feature, but "cycle / metric / budget" is a separate subject;
// nesting it under push made it read as one more push channel.
describe('usage meter is a sibling of push notifications', () => {
  it('has its own category with exactly one panel', () => {
    const panels = getCategoryPanels('usageMeter')
    expect(panels.length).toBe(1)
    expect(panels[0].panelId).toBe('usageMeter')
    // Panel-only, so the category title is not repeated inside the card.
    expect(isPanelOnlyCategory('usageMeter')).toBe(true)
  })

  it('is no longer inside the push-notification category', () => {
    const ids = getCategoryPanels('notification').map(p => p.panelId)
    expect(ids).toEqual(['push'])
  })

  it('the cycle start uses a picker, not free text', () => {
    const cfg = getCategoryPanels('usageMeter')[0]
    const anchor = cfg.commonFields.find(f => f.key === 'usage_meter.anchor_date')
    expect(anchor).toBeDefined()
    // `datetime` (date + time inputs), not `text`: the point of this assertion
    // is that the value comes from native pickers rather than a free-text box
    // the user can mistype. The anchor accepts an optional time of day, so it
    // is no longer the date-only editor.
    expect(anchor!.type).toBe('datetime')
    expect(anchor!.type).not.toBe('text')
  })

  // The stored form is "YYYY-MM-DD" or "YYYY-MM-DDTHH:MM:SS"; a raw ISO "T" in
  // a settings row reads as machine output. Midnight is stored date-only, so
  // the transform only has to swap the separator.
  it('formats a stored anchor without the ISO T separator', () => {
    expect(formatAnchorForDisplay('2026-10-05')).toBe('2026-10-05')
    expect(formatAnchorForDisplay('2026-10-05T14:30:00')).toBe('2026-10-05 14:30:00')
    expect(formatAnchorForDisplay('')).toBe('')
    expect(formatAnchorForDisplay(undefined)).toBe('')
  })

  // The entry row selects WHAT is counted, so it must be labelled "usage type"
  // rather than reusing the category title ("Usage"). Sharing the title made the
  // row read as a repeat of the page heading, with no hint about its value.
  it('labels the entry row as the usage type, not the category title', () => {
    const cfg = getCategoryPanels('usageMeter')[0]
    const sel = cfg.entrySelector!
    expect(sel.key).toBe('usage_meter.metric')
    expect(sel.labelKey).toBe('settings.items.usageMeterMetric')
    expect(sel.labelKey).not.toBe(cfg.titleKey)
  })

  // The description carries the "switching clears the quota" warning — the only
  // notice a user gets before losing their stored quota. It must be wired up,
  // not merely present in the locale table.
  it('the entry row carries the quota-clearing warning as its description', () => {
    const cfg = getCategoryPanels('usageMeter')[0]
    expect(cfg.entrySelector!.descriptionKey).toBe('settings.items.usageMeterMetricDesc')
  })
})

// The cycle can be a calendar month or a fixed number of days. The mode selector
// decides which; a hard-coded day count would make "calendar month" impossible to
// express, and a visible-but-ignored day field would let the user set a value
// that does nothing.
describe('usage meter cycle type', () => {
  const cfg = () => getCategoryPanels('usageMeter')[0]

  it('offers calendar month and fixed length', () => {
    const mode = cfg().commonFields.find(f => f.key === 'usage_meter.cycle_mode')
    expect(mode).toBeDefined()
    expect(mode!.type).toBe('select')
    expect(mode!.source).toBe('server')
    expect((mode!.options ?? []).map(o => o.value)).toEqual(['monthly', 'fixed'])
    // Fixed is the historical behaviour, so it must be what an unconfigured or
    // pre-existing rule shows before the server responds.
    expect(mode!.defaultValue).toBe('fixed')
  })

  // The day count only governs fixed cycles. Leaving it visible in monthly mode
  // would present an editable number that the server ignores — the user would
  // change it, see it saved, and get a 28-31 day cycle anyway.
  it('hides the day count in monthly mode and shows it for fixed', () => {
    const period = cfg().commonFields.find(f => f.key === 'usage_meter.period_days')
    expect(period).toBeDefined()
    expect(period!.dependsOn).toEqual({ key: 'usage_meter.cycle_mode', value: 'fixed' })

    const getValue = (mode: unknown) => (key: string) =>
      key === 'usage_meter.cycle_mode' ? mode : undefined
    expect(isDependsOnMet(period!.dependsOn, getValue('monthly'))).toBe(false)
    expect(isDependsOnMet(period!.dependsOn, getValue('fixed'))).toBe(true)
  })

  // The monitored set is part of the rule, not a per-request filter: the
  // capsule and the alerts read the same value, so it has to be saved.
  it('scopes the meter to agents and treats an empty selection as every agent', () => {
    const scope = cfg().commonFields.find(f => f.key === 'usage_meter.agent_ids')
    expect(scope).toBeDefined()
    expect(scope!.type).toBe('multi-select')
    expect(scope!.source).toBe('server')
    // An empty list is a valid value ("every agent"), so the picker needs a
    // one-click 全部 row instead of making the user untick every agent.
    expect(scope!.allOptionKey).toBe('settings.items.usageMeterAgentsAll')
    expect(cfg().requiredFields ?? []).not.toContain('usage_meter.agent_ids')
  })

  // Reading the panel top-down must answer "what does the number below mean?"
  // before showing the number.
  it('puts the cycle type above the start time and the day count', () => {
    const keys = cfg().commonFields.map(f => f.key)
    const modeAt = keys.indexOf('usage_meter.cycle_mode')
    expect(modeAt).toBe(0)
    expect(keys.indexOf('usage_meter.anchor_date')).toBeGreaterThan(modeAt)
    expect(keys.indexOf('usage_meter.period_days')).toBeGreaterThan(modeAt)
  })
})


// The session list's "other projects" placement is a LOCAL setting read directly
// by two components (`SessionList` for the panes, `SessionListTabs` for the bar).
// Pin the panel row to the values those components compare against, so a rename
// in one place cannot silently turn the tab bar into a no-op.
describe('session list other-project placement', () => {
  function spec() {
    const items = categoryItems['sessions'] ?? []
    const found = items
      .map(entry => (entry as any).spec)
      .find(s => s?.key === 'sessionOtherProjectMode')
    expect(found, 'the row must exist in 设置 → 会话管理').toBeTruthy()
    return found
  }

  it('is a local select with exactly the two values the components understand', () => {
    const row = spec()
    expect(row.source).toBe('local')
    expect(row.type).toBe('select')
    expect(row.options.map(o => o.value)).toEqual(['strip', 'tabs'])
  })

  it('defaults to the strip, so an untouched device keeps the current layout', () => {
    expect(localConfig.sessionOtherProjectMode).toBe('strip')
  })

  it('has both locales for the row and its options', () => {
    const row = spec()
    for (const locale of [zh, en]) {
      const items = (locale as any).settings.items
      expect(items.sessionOtherProjectMode).toBeTruthy()
      expect(items.sessionOtherProjectModeDesc).toBeTruthy()
      for (const opt of row.options) expect(items[opt.labelKey.split('.').pop()]).toBeTruthy()
    }
  })
})

// Every field of the usage-meter rule is optional; the enable switch is the only
// on/off. These pin the panel wiring that makes that visible: the switch must be
// part of the snapshot/save contract, and the numeric fields must accept 0
// rather than treating it as "unset" (0 means "no cycle" / "no budget").
describe('usage meter enable switch and optional fields', () => {
  const cfg = () => getCategoryPanels('usageMeter')[0]

  it('exposes the enable switch as the panel enable key', () => {
    expect(cfg().enableKey).toBe('usage_meter.enabled')
    // The label must exist and name the action, or the switch renders blank.
    expect(cfg().enableLabelKey).toBe('settings.items.usageMeterEnabled')
  })

  // The enable key must be in the server-side field→label map, otherwise the
  // restart dialog (and the panel's own save) cannot name it.
  it('maps the enable key to its label', () => {
    expect(getServerFieldToLabelKey()['usage_meter.enabled']).toBe('settings.items.usageMeterEnabled')
  })

  it('accepts 0 for the period and the quota', () => {
    const period = cfg().commonFields.find(f => f.key === 'usage_meter.period_days')
    const quota = cfg().commonFields.find(f => f.key === 'usage_meter.quota')
    expect(period!.min).toBe(0)
    expect(quota!.min).toBe(0)
    // Neither is required: a rule with only an anchor is valid.
    expect(cfg().requiredFields).toEqual([])
  })
})

// ── Chat / sessions split ────────────────────────────────────────────────
// 聊天 used to answer two unrelated questions: what a turn looks like, and how
// sessions are listed and retired. The second half now lives in 会话管理, and
// the split only holds if the rows do not creep back.
describe('chat and session management are separate pages', () => {
  const specs = (category: string) =>
    (categoryItems[category] ?? [])
      .filter(e => e.type === 'item')
      .map(e => (e as { type: 'item'; spec: ItemSpec }).spec)

  it('keeps the conversation behaviour in 聊天', () => {
    const keys = specs('chat').map(s => s.key)
    expect(keys).toEqual(expect.arrayContaining([
      'speechMode',
      'preventScreenLock',
      'compactToolCalls',
      'mobileEnterToSend',
      'chat.initial_messages',
      'chat.page_size',
      'chat.system_prompt_interval',
      'chat.fork_context_budget',
      'chat.recommend_enabled',
      'chat.recommend_context_messages',
      'chat.group_max_speeches',
    ]))
  })

  // 「朗读时机」是面板里唯一一行朗读设置，而且必须始终可改：自动朗读那个开关
  // 是输入栏上的临时状态，不在配置面板里，面板里也就没有可以依赖的开关。
  it('exposes the read-aloud timing row without depending on the transient auto-speech toggle', () => {
    const row = specs('chat').find(s => s.key === 'speechMode')
    expect(row, '朗读时机 row must exist in 聊天会话').toBeTruthy()
    expect(row!.type).toBe('select')
    expect(row!.source).toBe('local')
    expect(row!.options?.map(o => o.value)).toEqual(['after', 'during'])
    expect(row!.dependsOn, '不能用 dependsOn 隐藏整行').toBeUndefined()
    expect(row!.disableUnless, '面板里已没有自动朗读开关，不能据此灰掉').toBeUndefined()
  })

  // 自动朗读是输入栏上的临时状态（本轮想不想听），不是配置，不该出现在面板里。
  it('does not offer the transient auto-speech toggle in the settings panel', () => {
    expect(specs('chat').some(s => s.key === 'autoSpeech')).toBe(false)
  })

  it('moves the session list and lifecycle to 会话管理', () => {
    const keys = specs('sessions').map(s => s.key)
    expect(keys).toEqual(expect.arrayContaining([
      // list
      'session.max_count',
      'chat.session_sort_recent',
      'swipeSession',
      'chat.recent_project_cards_max_count',
      'chat.recent_project_cards_window_hours',
      'sessionOtherProjectMode',
      // lifecycle
      'chat.auto_continue_enabled',
      'chat.auto_continue_max_retries',
      'chat.restart_resume_window_minutes',
      'chat.auto_rename_enabled',
      'session.deleted_retention_enabled',
      'session.deleted_retention_days',
      // search & indexing
      'rag.search_limit',
      'rag.search_pool_size',
      'rag.batch_size',
    ]))
  })

  it('does not leave a session row behind in 聊天', () => {
    const chatKeys = specs('chat').map(s => s.key)
    for (const moved of ['session.max_count', 'swipeSession', 'chat.auto_continue_enabled', 'rag.search_limit']) {
      expect(chatKeys).not.toContain(moved)
    }
  })

  it('gives every session row a section header, so nothing lands in 其他', () => {
    for (const spec of specs('sessions')) {
      expect(spec.sectionHeader, `${spec.key} has no section header`).toBeTruthy()
    }
  })

  // 每个场景的模型行跟着它自己的功能开关一起灰：会话标题跟自动命名，下一步
  // 建议跟推荐回复。
  it('puts the auto-rename scene row in 会话管理 and the recommend one in 聊天', () => {
    const sessionModel = specs('sessions').find(s => s.key === 'helperTask:auto_rename')
    const chatModel = specs('chat').find(s => s.key === 'helperTask:next_step')
    expect(sessionModel!.disableUnless).toEqual({ key: 'chat.auto_rename_enabled', value: true })
    expect(chatModel!.disableUnless).toEqual({ key: 'chat.recommend_enabled', value: true })
  })
})

// ── RAG split (design §6) ────────────────────────────────────────────────
describe('RAG split', () => {
  const ragFields = () => getCategoryPanels('rag')[0].commonFields

  it('leaves the index status on the RAG page', () => {
    const keys = ragFields().map(f => f.key)
    for (const status of ['rag.status.mode', 'rag.status.index_progress', 'rag.status.fts_size', 'rag.status.embed_progress', 'rag.status.vec_size']) {
      expect(keys).toContain(status)
    }
  })

  it('keeps the embedding block on the 文本嵌入 page, not on the index page', () => {
    const embKeys = getCategoryPanels('embedding')[0].commonFields.map(f => f.key)
    for (const shared of ['rag.vector_enabled', 'rag.base_url', 'rag.model', 'rag.api_key', 'rag.chunk_size', 'rag.chunk_overlap']) {
      expect(embKeys).toContain(shared)
      expect(ragFields().map(f => f.key), `${shared} must not stay on the index page`).not.toContain(shared)
    }
  })

  it('sends the session-retrieval knobs to 会话管理', () => {
    const sessionKeys = categoryItems.sessions
      .filter(e => e.type === 'item')
      .map(e => (e as { type: 'item'; spec: ItemSpec }).spec.key)
    for (const moved of ['rag.search_limit', 'rag.search_pool_size', 'rag.batch_size']) {
      expect(sessionKeys).toContain(moved)
    }
  })
})

// ── Knowledge base configuration ─────────────────────────────────────────
describe('knowledge base settings', () => {
  const kbSpecs = () => categoryItems.kb
    .filter(e => e.type === 'item')
    .map(e => (e as { type: 'item'; spec: ItemSpec }).spec)

  it('exposes every kb.* config key the server accepts', () => {
    const keys = kbSpecs().map(s => s.key)
    for (const key of [
      'kb.auto_inject',
      'kb.inject_top_n',
      'kb.inject_max_chars',
      'kb.inject_min_similarity',
      'kb.max_file_mb',
      'kb.max_text_mb',
      'kb.poll_interval',
      'kb.embed_batch_size',
    ]) {
      expect(keys, `${key} must be configurable`).toContain(key)
    }
  })

  it('reports the master switch but does not own it', () => {
    // kb.enabled stops the indexer and closes the database — a Dock feature
    // switch, owned by the manager. The page reports its state and links there;
    // a second switch here would let the page and the manager disagree.
    const keys = kbSpecs().map(s => s.key)
    expect(keys).not.toContain('kb.enabled')
    const status = kbSpecs().find(s => s.statusFeature === 'kb.enabled')
    expect(status).toBeDefined()
    expect(status!.type).toBe('info')
  })

  it('opens the status card with a placeholder the component fills', () => {
    const status = kbSpecs().find(s => s.key === 'kbStatus')
    expect(status).toBeDefined()
    expect(status!.type).toBe('info')
  })

  it('disables the injection knobs while auto-inject is off', () => {
    for (const key of ['kb.inject_top_n', 'kb.inject_max_chars', 'kb.inject_min_similarity']) {
      expect(kbSpecs().find(s => s.key === key)!.disableUnless)
        .toEqual({ key: 'kb.auto_inject', value: true })
    }
  })
})

// ── Four new pages (design §5.3) ─────────────────────────────────────────
describe('new configuration pages', () => {
  const specs = (category: string) =>
    (categoryItems[category] ?? [])
      .filter(e => e.type === 'item')
      .map(e => (e as { type: 'item'; spec: ItemSpec }).spec)

  it('Git 历史 owns the list length and the three display choices', () => {
    const byKey = new Map(specs('gitHistory').map(s => [s.key, s]))
    // Server-side: the page size is the `git log -N` argument.
    expect(byKey.get('git_history.page_size')!.source).toBe('server')
    expect(byKey.get('git_history.page_size')!.type).toBe('number')
    // Local: pure display preferences.
    expect(byKey.get('gitHistoryHideMerges')!.source).toBe('local')
    expect(byKey.get('gitHistoryShowGraph')!.source).toBe('local')
    expect(byKey.get('gitHistoryTimeFormat')!.source).toBe('local')
    expect((byKey.get('gitHistoryTimeFormat')!.options ?? []).map(o => o.value))
      .toEqual(['relative', 'absolute'])
  })

  it('任务 reports the scheduler state and configures the scheduler', () => {
    const byKey = new Map(specs('tasks').map(s => [s.key, s]))
    expect(byKey.get('tasksStatus')!.statusFeature).toBe('tasks.enabled')
    expect(byKey.get('tasks.retention_enabled')!.source).toBe('server')
    expect(byKey.get('tasks.retention_days')!.disableUnless)
      .toEqual({ key: 'tasks.retention_enabled', value: true })
    // The server clamps above MaxTaskRetentionDays (3650) SILENTLY, so the row
    // must refuse the value instead of letting a save come back different.
    expect(byKey.get('tasks.retention_days')!.max).toBe(3650)
    expect(byKey.get('tasks.notify_on_success')!.source).toBe('server')
    expect(byKey.get('tasks.notify_on_failure')!.source).toBe('server')
    expect(byKey.get('tasks.timezone')!.source).toBe('server')
    // The list filter is a per-device view preference.
    expect(byKey.get('tasksDefaultFilter')!.source).toBe('local')
    expect((byKey.get('tasksDefaultFilter')!.options ?? []).map(o => o.value))
      .toEqual(['all', 'enabled', 'paused'])
  })

  it('统计 holds only local defaults', () => {
    const rows = specs('stats')
    expect(rows.map(r => r.key)).toEqual(['statsDefaultTab', 'statsDefaultRange', 'statsRememberLast'])
    expect(rows.every(r => r.source === 'local')).toBe(true)
    // The option values must match what the panel actually understands.
    expect((rows[0].options ?? []).map(o => o.value)).toEqual(['usage', 'cloc', 'git'])
    expect((rows[1].options ?? []).map(o => o.value)).toEqual(['24h', '7d', '30d'])
  })

  it('分享中心 reports the global switch and owns the sharing rules', () => {
    const byKey = new Map(specs('share').map(s => [s.key, s]))
    expect(byKey.get('shareStatus')!.statusFeature).toBe('share.enabled')
    for (const key of ['share.allow_files', 'share.allow_sessions', 'share.allow_meetings', 'share.allow_download', 'share.link_ttl_days', 'share.show_project_name']) {
      expect(byKey.get(key)!.source, `${key} must be server-side`).toBe('server')
    }
    // Download only applies to file shares.
    expect(byKey.get('share.allow_download')!.disableUnless)
      .toEqual({ key: 'share.allow_files', value: true })
    // 0 days means "never expires", so the floor must allow it; the ceiling is
    // the server's MaxShareLinkTTLDays (3650), which it clamps silently.
    expect(byKey.get('share.link_ttl_days')!.min).toBe(0)
    expect(byKey.get('share.link_ttl_days')!.max).toBe(3650)
  })

  it('every module page with a master switch shows a status row instead', () => {
    const modules = ['mail', 'forgeIntegration', 'terminal', 'tasks', 'share', 'kb', 'webdav']
    for (const category of modules) {
      const status = specs(category).find(s => !!s.statusFeature)
      expect(status, `${category} must have a status row`).toBeDefined()
      expect(status!.type).toBe('info')
      expect(status!.sectionHeader).toBe('settings.items.featureStatusSection')
      // …and no switch for the same key.
      expect(specs(category).some(s => s.key === status!.statusFeature && s.type === 'switch')).toBe(false)
    }
  })
})
