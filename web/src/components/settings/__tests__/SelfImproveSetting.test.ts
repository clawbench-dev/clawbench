import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

const serverConfig = ref<Record<string, unknown>>({
  self_improve: {
    enabled: true,
    provider_id: '',
    interval: '24h',
    at: '03:00',
    max_duration: '30m',
    catch_up: true,
    model: '',
    max_input_tokens: 0,
    max_skill_writes: 5,
    max_sessions_per_run: 20,
    project_context: true,
    allow_create_skill: false,
    allow_cross_project: false,
    allow_promote_global: false,
    promote_min_projects: 2,
    inject_managed_only: true,
    inject_pinned: true,
    log_reads: true,
    apply_on_timer: true,
    history_keep_versions: 20,
    history_keep_days: 30,
    rejected_keep: 200,
    memory_inject_enabled: true,
    memory_inject_limit: 1500,
    memory_max_entries: 100,
    memory_checkup_days: 7,
    delete_retention_days: 7,
    analyze_prompt: '',
    write_prompt: '',
  },
})

const loadConfig = vi.fn().mockResolvedValue(undefined)
const patchConfig = vi.fn().mockResolvedValue(undefined)

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({ serverConfig, loadConfig, patchConfig }),
}))
const { toastShow } = vi.hoisted(() => ({ toastShow: vi.fn() }))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))
vi.mock('@/utils/api', () => ({ apiGet: vi.fn().mockResolvedValue({ providers: [] }) }))
vi.mock('@/plugins/selfimprove/store', () => ({ refreshStatus: vi.fn() }))

// SettingsItem renders its own inline editor; the settings page's job here is
// which rows exist and which block they write, so it is stubbed to a plain row
// that exposes the props the page binds (`setting-key`, `model-value`).
vi.mock('../SettingsItem.vue', () => ({
  default: {
    name: 'SettingsItem',
    props: ['label', 'settingKey', 'type', 'modelValue', 'description'],
    template: '<div class="row" :data-setting-key="settingKey" :data-value="String(modelValue)" :data-type="type">{{ label }}</div>',
  },
}))
vi.mock('../SettingsCard.vue', () => ({
  default: { name: 'SettingsCard', props: ['title'], template: '<section class="card"><slot /></section>' },
}))

import SelfImproveSetting from '../SelfImproveSetting.vue'

const i18n = createI18n({ legacy: false, locale: 'zh', messages: { zh, en } })

async function mountPage() {
  const w = mount(SelfImproveSetting, { global: { plugins: [i18n] } })
  await flushPromises()
  return w
}

function keys(w: Awaited<ReturnType<typeof mountPage>>): string[] {
  return w.findAll('[data-setting-key]').map((r) => r.attributes('data-setting-key') as string)
}

beforeEach(() => {
  vi.clearAllMocks()
  // vue-i18n's install calls setupDevtoolsPlugin when a devtools hook exists;
  // in a shared worker a hook left by an earlier file makes the second install
  // throw CANNOT_SETUP_VUE_DEVTOOLS_PLUGIN. test-setup.ts removes it once at
  // startup; this file mounts several times, so remove it per test.
  delete (globalThis as { __VUE_DEVTOOLS_GLOBAL_HOOK__?: unknown }).__VUE_DEVTOOLS_GLOBAL_HOOK__
})

describe('SelfImproveSetting', () => {
  it('草稿数（min_drafts）与 AGENTS.md 权限不再出现在页面上', async () => {
    const w = await mountPage()
    const all = keys(w)
    expect(all).not.toContain('self_improve.min_drafts')
    expect(all).not.toContain('self_improve.allow_edit_agents_md')
  })

  it('新增的整理与记忆配置项都在页面上', async () => {
    const w = await mountPage()
    const all = keys(w)
    for (const k of [
      'self_improve.max_sessions_per_run',
      'self_improve.memory_inject_enabled',
      'self_improve.memory_inject_limit',
      'self_improve.memory_max_entries',
      'self_improve.memory_checkup_days',
    ]) {
      expect(all).toContain(k)
    }
  })

  it('新增项的默认值与后端一致', async () => {
    serverConfig.value = { self_improve: {} }
    const w = await mountPage()
    const val = (k: string) => w.find(`[data-setting-key="${k}"]`).attributes('data-value')
    expect(val('self_improve.max_sessions_per_run')).toBe('20')
    expect(val('self_improve.memory_inject_enabled')).toBe('true')
    expect(val('self_improve.memory_inject_limit')).toBe('1500')
    expect(val('self_improve.memory_max_entries')).toBe('100')
    expect(val('self_improve.memory_checkup_days')).toBe('7')
  })

  it('改一个记忆开关会把整块 self_improve 带回去', async () => {
    const w = await mountPage()
    const row = w.findAllComponents({ name: 'SettingsItem' }).find((c) => c.props('settingKey') === 'self_improve.memory_inject_enabled')
    expect(row).toBeTruthy()
    row!.vm.$emit('update:modelValue', false)
    await flushPromises()
    expect(patchConfig).toHaveBeenCalledTimes(1)
    const block = (patchConfig.mock.calls[0][0] as { self_improve: Record<string, unknown> }).self_improve
    expect(block.memory_inject_enabled).toBe(false)
    // Untouched keys ride along so PATCH merges instead of dropping them.
    expect(block.memory_inject_limit).toBe(1500)
    // The success toast says "saved", not the OK button label "确定".
    expect(toastShow).toHaveBeenCalledWith('已保存', expect.anything())
    expect(toastShow).not.toHaveBeenCalledWith('确定', expect.anything())
  })

  it('两个提示词行都以多行输入呈现，默认留空（＝用内置提示词）', async () => {
    serverConfig.value = { self_improve: {} }
    const w = await mountPage()
    for (const k of ['self_improve.analyze_prompt', 'self_improve.write_prompt']) {
      const row = w.find(`[data-setting-key="${k}"]`)
      expect(row.exists(), k).toBe(true)
      expect(row.attributes('data-type'), k).toBe('textarea')
      expect(row.attributes('data-value'), k).toBe('')
    }
  })

  it('改读对话的提示词会把整块 self_improve 带回去，且保留其它值', async () => {
    serverConfig.value = { self_improve: { memory_inject_limit: 1500 } }
    const w = await mountPage()
    const row = w.findAllComponents({ name: 'SettingsItem' }).find((c) => c.props('settingKey') === 'self_improve.analyze_prompt')
    expect(row).toBeTruthy()
    row!.vm.$emit('update:modelValue', '只看用户说过的话。')
    await flushPromises()
    const block = (patchConfig.mock.calls[0][0] as { self_improve: Record<string, unknown> }).self_improve
    expect(block.analyze_prompt).toBe('只看用户说过的话。')
    expect(block.memory_inject_limit).toBe(1500)
  })

  it('改技能文件的提示词走另一个字段（analyze_prompt 不受影响）', async () => {
    serverConfig.value = { self_improve: { analyze_prompt: '读对话的话。', write_prompt: '' } }
    const w = await mountPage()
    const row = w.findAllComponents({ name: 'SettingsItem' }).find((c) => c.props('settingKey') === 'self_improve.write_prompt')
    expect(row).toBeTruthy()
    row!.vm.$emit('update:modelValue', '改技能时少动别的段落。')
    await flushPromises()
    const block = (patchConfig.mock.calls[0][0] as { self_improve: Record<string, unknown> }).self_improve
    expect(block.write_prompt).toBe('改技能时少动别的段落。')
    expect(block.analyze_prompt).toBe('读对话的话。')
  })
})

describe('SelfImproveSetting · 项目说明开关', () => {
  it('开关在页面上，服务端没写时按默认开启显示', async () => {
    serverConfig.value = { self_improve: {} }
    const w = await mountPage()
    const row = w.find('[data-setting-key="self_improve.project_context"]')
    expect(row.exists()).toBe(true)
    expect(row.attributes('data-type')).toBe('switch')
    // Default ON matches the backend default (config.defaultSelfImprove).
    expect(row.attributes('data-value')).toBe('true')
  })

  it('关掉开关会把 project_context=false 存回去', async () => {
    serverConfig.value = { self_improve: { project_context: true } }
    const w = await mountPage()
    const row = w.findAllComponents({ name: 'SettingsItem' }).find((c) => c.props('settingKey') === 'self_improve.project_context')
    expect(row).toBeTruthy()
    row!.vm.$emit('update:modelValue', false)
    await flushPromises()
    const block = (patchConfig.mock.calls[0][0] as { self_improve: Record<string, unknown> }).self_improve
    expect(block.project_context).toBe(false)
  })
})
