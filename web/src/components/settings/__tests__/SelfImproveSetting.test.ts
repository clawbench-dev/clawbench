import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

const serverConfig = ref<Record<string, unknown>>({
  self_improve: {
    enabled: true,
    interval: '24h',
    at: '03:00',
    max_duration: '30m',
    catch_up: true,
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
    delete_retention_days: 7,
  },
})

const loadConfig = vi.fn().mockResolvedValue(undefined)
const patchConfig = vi.fn().mockResolvedValue(undefined)

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({ serverConfig, loadConfig, patchConfig }),
}))
const { toastShow } = vi.hoisted(() => ({ toastShow: vi.fn() }))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))
vi.mock('@/utils/api', () => ({
  apiGet: vi.fn().mockResolvedValue({ providers: [] }),
  apiPatch: vi.fn().mockResolvedValue({}),
}))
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
// The picker is exercised by its own test; here it only has to report a choice.
vi.mock('../HelperModelPicker.vue', () => ({
  default: {
    name: 'HelperModelPicker',
    props: ['open', 'scene', 'sceneLabel'],
    emits: ['update:open', 'picked'],
    template: '<div class="picker-stub" />',
  },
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
    ]) {
      expect(all).toContain(k)
    }
  })

  it('自我提升模型是辅助模型的一个场景，不再有 self_improve 自己的模型字段', async () => {
    const w = await mountPage()
    const all = keys(w)
    expect(all).toContain('helperTask:self_improve')
    // 两行旧字段合并成了一个场景条目：留着它们会让人以为要配两遍。
    expect(all).not.toContain('self_improve.provider_id')
    expect(all).not.toContain('self_improve.model')
  })

  it('没单独配时模型行显示「跟随通用辅助模型」', async () => {
    serverConfig.value = { self_improve: {}, helper_model: { provider_id: 1, model: 'general' } }
    const w = await mountPage()
    const row = w.find('[data-setting-key="helperTask:self_improve"]')
    expect(row.attributes('data-value')).toBe('跟随通用辅助模型')
  })

  it('选好的模型写进 helper_model.tasks.self_improve，不是 self_improve 块', async () => {
    const { apiPatch } = await import('@/utils/api')
    const w = await mountPage()
    await w.find('[data-setting-key="helperTask:self_improve"]').trigger('click')
    w.findComponent({ name: 'HelperModelPicker' }).vm.$emit('picked', { providerId: 5, model: 'cheap-model' })
    await flushPromises()
    expect(apiPatch).toHaveBeenCalledWith('/api/config', {
      helper_model: { tasks: { self_improve: { provider_id: 5, model: 'cheap-model' } } },
    })
  })

  it('选「跟随通用辅助模型」清掉这个场景的配置', async () => {
    const { apiPatch } = await import('@/utils/api')
    const w = await mountPage()
    await w.find('[data-setting-key="helperTask:self_improve"]').trigger('click')
    w.findComponent({ name: 'HelperModelPicker' }).vm.$emit('picked', { providerId: null, model: '' })
    await flushPromises()
    expect(apiPatch).toHaveBeenCalledWith('/api/config', {
      helper_model: { tasks: { self_improve: null } },
    })
  })

  it('新增项的默认值与后端一致', async () => {
    serverConfig.value = { self_improve: {} }
    const w = await mountPage()
    const val = (k: string) => w.find(`[data-setting-key="${k}"]`).attributes('data-value')
    expect(val('self_improve.max_sessions_per_run')).toBe('20')
    expect(val('self_improve.memory_inject_enabled')).toBe('true')
    expect(val('self_improve.memory_inject_limit')).toBe('1500')
    expect(val('self_improve.memory_max_entries')).toBe('100')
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

  it('整理用的提示词两行已随内置智能体改版下线（不再出现在页面上）', async () => {
    const w = await mountPage()
    const all = keys(w)
    // 这两个字段是「一次模型调用吐 JSON」那个流程的产物，改成内置智能体之后
    // 概念就不存在了（见设计 §11）。留着行只会让人填了没反应。
    expect(all).not.toContain('self_improve.analyze_prompt')
    expect(all).not.toContain('self_improve.write_prompt')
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
