import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import VoiceprintSetting from '@/components/settings/VoiceprintSetting.vue'
import zh from '@/i18n/locales/zh'
import en from '@/i18n/locales/en'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 声纹设置页的两件事：第二张卡片的标题必须真的能翻译出来，卡片里的控件必须
 * 用设置页统一的形状（iOS 开关 + 与 `.settings-item` 一致的行内边距）。
 *
 * 标题那次是字典缺项：页面引用 `settings.items.voiceprintSettings`，字典里没有
 * 这一项，vue-i18n 直接把键名原样渲染，卡片头上顶着一串英文点号。
 */

const status = {
  helper: true,
  helperState: 'ready',
  campplus: true,
  pyannote: true,
  downloading: false,
  bytes: 0,
  total: 0,
}

vi.mock('@/utils/api', () => ({
  apiGet: vi.fn(async () => ({
    status,
    // No samples: the enrolment block is not the subject here, and an enrolled
    // voice is what enables the switch.
    settings: { enabled: false, sensitivity: 'standard' },
    samples: [],
  })),
  apiPost: vi.fn(async () => ({})),
  apiPatch: vi.fn(async () => ({ settings: { enabled: false, sensitivity: 'standard' } })),
  apiDelete: vi.fn(async () => ({})),
}))

function i18nWith(messages: Record<string, unknown>) {
  return createI18n({ legacy: false, locale: 'zh', messages: { zh: messages } })
}

async function mountPage(messages: Record<string, unknown> = zh as Record<string, unknown>) {
  const w = mount(VoiceprintSetting, {
    global: { plugins: [i18nWith(messages)], stubs: { teleport: true } },
  })
  await flushPromises()
  return w
}

function itemsOf(dict: unknown): Record<string, string> {
  return (dict as { settings: { items: Record<string, string> } }).settings.items
}

describe('VoiceprintSetting', () => {
  it('translates every key on the page instead of printing the key', async () => {
    // The REAL dictionary: a stub would have made the missing keys look fine.
    const w = await mountPage()
    // Both the ready and the not-ready branch render: this page has two states,
    // and the missing keys were in the one that only shows when the helper is
    // installed (which is exactly the state nobody tests by hand).
    expect(w.text()).not.toContain('settings.items.')
    expect(w.text()).toContain(itemsOf(zh).voiceprintSettings)
    expect(w.text()).toContain(itemsOf(zh).voiceprintSection)
  })

  it('defines every key the template asks for in BOTH dictionaries', async () => {
    // Walks the template instead of a hand-kept list: that list is what let
    // voiceprintSettings, voiceprintReady / Reinstall / Manual / ManualStep1-3
    // ship as raw keys.
    const src = readWebFile('src/components/settings/VoiceprintSetting.vue')
    const template = src.slice(src.indexOf('<template>'), src.indexOf('</template>'))
    const keys = new Set(
      [...template.matchAll(/t\('(settings\.items\.[A-Za-z0-9_]+)'\)/g)].map((m) => m[1]),
    )
    // Sentence keys are built from a loop index; name them explicitly.
    for (const n of [1, 2, 3]) keys.add(`settings.items.voiceprintSentence${n}`)
    expect(keys.size).toBeGreaterThan(20)
    for (const key of keys) {
      const leaf = key.split('.').pop()!
      expect(itemsOf(zh)[leaf], `zh.${leaf}`).toBeTruthy()
      expect(itemsOf(en)[leaf], `en.${leaf}`).toBeTruthy()
    }
  })

  // Removed: the page used to assert it rendered the shared settings switch
  // (`settings-item__switch-*`). Voiceprint is switched per meeting now — the
  // page has no switch at all — so that assertion only proved the page still
  // matched a layout it no longer has.

  it('gives the sensitivity dropdown its own class instead of bare OS chrome', async () => {
    const w = await mountPage()
    const select = w.find('select')
    expect(select.exists()).toBe(true)
    expect(select.classes()).toContain('vp-select')
  })

  it('gives the first card the same row structure as the second', () => {
    // Both cards used to have different insets: the slot list used a full-bleed
    // 1px rule and its own body padding, so its horizontal rhythm did not match
    // the settings rows below.
    const src = readWebFile('src/components/settings/VoiceprintSetting.vue')
    expect(src).not.toContain('vp-body')
    expect(src).not.toContain('.vp-btn')
    // Every block in the first card carries the shared row class.
    const slots = src.match(/class="vp-item vp-slot"/g) ?? []
    expect(slots.length).toBe(1)
    // Buttons use the shared pill button, not a one-off copy.
    expect(src).toMatch(/class="fbtn"/)
  })

  it('sizes every control on the page from the shared pill spec', () => {
    // The buttons looked mismatched because this page rendered `.fbtn` without
    // loading modal-footer-btn.css: the class carried no geometry, so each
    // button was as tall as its own label. The dropdown beside them was a
    // third size again. Pin the import and the dropdown's spec so both stay on
    // the 30dp / --space-7 / --font-size-md line the pills use.
    const src = readWebFile('src/components/settings/VoiceprintSetting.vue')
    expect(src).toContain("import '@/assets/modal-footer-btn.css'")
    const select = src.match(/(?:^|\n)\.vp-select\s*\{([^}]*)\}/)
    expect(select, '.vp-select rule must exist').not.toBeNull()
    const body = select![1]
    expect(body).toMatch(/height:\s*calc\(30\s*\*\s*var\(--dp\)\)/)
    expect(body).toMatch(/border-radius:\s*calc\(15\s*\*\s*var\(--dp\)\)/)
    expect(body).toMatch(/padding:\s*0\s+var\(--space-7\)/)
    expect(body).toMatch(/font-size:\s*var\(--font-size-md\)/)
    // No local height/padding override on any button: the pill governs them.
    expect(src).not.toMatch(/\.fbtn\s*\{/)
  })

  it('pads rows like the chat settings rows, measured from the real page', () => {
    // Values taken from a running instance: `.settings-item` in 聊天设置 has
    // padding 8px 16px inside a card, with the description wrapping beneath at
    // the same left edge (x=72 for both label and description).
    const css = readWebFile('src/components/settings/VoiceprintSetting.vue')
    const rule = css.match(/(?:^|\n)\.vp-item\s*\{([^}]*)\}/)
    expect(rule, '.vp-item rule must exist').not.toBeNull()
    expect(rule![1]).toMatch(/padding:\s*8px\s+16px/)
    // The description must be INSIDE the same padded block as the row, not a
    // sibling with its own padding — that is what put it out of line.
    const src = readWebFile('src/components/settings/VoiceprintSetting.vue')
    expect(src).toContain('vp-item__desc')
  })
})
