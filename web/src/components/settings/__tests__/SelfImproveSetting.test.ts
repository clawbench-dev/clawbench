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
    props: ['label', 'settingKey', 'type', 'modelValue', 'description', 'warning', 'disabled', 'min', 'max'],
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

describe('SelfImproveSetting · 保存串行与回滚（审查回归）', () => {
  function item(w: Awaited<ReturnType<typeof mountPage>>, key: string) {
    const row = w.findAllComponents({ name: 'SettingsItem' }).find((c) => c.props('settingKey') === key)
    expect(row, key).toBeTruthy()
    return row!
  }

  it('前一个 PATCH 还没回来时第二次修改排队，等第一次回来再发（串行）', async () => {
    let releaseFirst: () => void = () => {}
    patchConfig.mockReset()
    patchConfig.mockImplementationOnce(() => new Promise<void>((r) => { releaseFirst = r }))
    patchConfig.mockResolvedValue(undefined)
    serverConfig.value = { self_improve: { enabled: true, memory_inject_enabled: true, project_context: true } }
    const w = await mountPage()

    // Two changes in quick succession: the second arrives while the first PATCH is in flight.
    item(w, 'self_improve.memory_inject_enabled').vm.$emit('update:modelValue', false)
    await flushPromises()
    expect(patchConfig).toHaveBeenCalledTimes(1)
    item(w, 'self_improve.project_context').vm.$emit('update:modelValue', false)
    await flushPromises()
    // Still only the first request on the wire: the second is queued, not raced.
    expect(patchConfig).toHaveBeenCalledTimes(1)

    // First finishes: the second goes only now, built on the refreshed block
    // (first change kept, second change applied).
    serverConfig.value = { self_improve: { enabled: true, memory_inject_enabled: false, project_context: true } }
    releaseFirst()
    await flushPromises()
    expect(patchConfig).toHaveBeenCalledTimes(2)
    const second = (patchConfig.mock.calls[1][0] as { self_improve: Record<string, unknown> }).self_improve
    expect(second.memory_inject_enabled).toBe(false)
    expect(second.project_context).toBe(false)
    w.unmount()
  })

  it('失败只回滚本次那个 key，回到服务端当前值（不会把另一个 key 带走）', async () => {
    patchConfig.mockReset()
    patchConfig.mockRejectedValueOnce(new Error('self_improve.max_skill_writes must be between 1 and 50'))
    // The server-confirmed value differs from the built-in default on purpose:
    // a rollback to the defaults would show `true` here and still pass by luck.
    serverConfig.value = { self_improve: { project_context: false, max_skill_writes: 5 } }
    const w = await mountPage()

    item(w, 'self_improve.project_context').vm.$emit('update:modelValue', true)
    await flushPromises()
    // The optimistic value was applied locally, the PATCH went out…
    expect(patchConfig).toHaveBeenCalledTimes(1)
    // …failed, and only this key was rolled back to the server's value (not
    // the default `true`, not the neighbour key's value).
    expect(item(w, 'self_improve.project_context').props('modelValue')).toBe(false)
    expect(item(w, 'self_improve.max_skill_writes').props('modelValue')).toBe(5)
    // The server's reason is shown, not just the generic sentence.
    const shown = toastShow.mock.calls.map((c) => String(c[0])).join('\n')
    expect(shown).toContain('保存失败')
    expect(shown).toContain('must be between 1 and 50')
    w.unmount()
  })

  it('排队的第二项不会把第一项失败的乐观值重新写回服务端', async () => {
    let releaseFirst: () => void = () => {}
    patchConfig.mockReset()
    patchConfig.mockImplementationOnce(() => new Promise<void>((_r, rej) => { releaseFirst = () => rej(new Error('boom')) }))
    patchConfig.mockResolvedValue(undefined)
    serverConfig.value = { self_improve: { memory_inject_enabled: true, project_context: true } }
    const w = await mountPage()

    item(w, 'self_improve.memory_inject_enabled').vm.$emit('update:modelValue', false)
    await flushPromises()
    item(w, 'self_improve.project_context').vm.$emit('update:modelValue', false)
    await flushPromises()
    expect(patchConfig).toHaveBeenCalledTimes(1)

    releaseFirst()
    await flushPromises()
    expect(patchConfig).toHaveBeenCalledTimes(2)
    const second = (patchConfig.mock.calls[1][0] as { self_improve: Record<string, unknown> }).self_improve
    // First key failed and was rolled back: the second PATCH carries true.
    expect(second.memory_inject_enabled).toBe(true)
    expect(second.project_context).toBe(false)
    w.unmount()
  })

  it('超出行的 min/max 的整数不发请求，并给出范围提示；范围内的正常保存', async () => {
    patchConfig.mockReset()
    patchConfig.mockResolvedValue(undefined)
    serverConfig.value = { self_improve: { max_skill_writes: 5 } }
    const w = await mountPage()
    const row = item(w, 'self_improve.max_skill_writes')
    // The row declares its own bounds and the guard uses them.
    expect(row.props('min')).toBe(1)
    expect(row.props('max')).toBe(50)
    // 0 and 51 are ints, so only the range guard (not the NaN guard) can stop them.
    row.vm.$emit('update:modelValue', 0)
    await flushPromises()
    expect(patchConfig).not.toHaveBeenCalled()
    row.vm.$emit('update:modelValue', 51)
    await flushPromises()
    expect(patchConfig).not.toHaveBeenCalled()
    expect(toastShow).toHaveBeenCalledWith(expect.stringContaining('50'), expect.anything())
    row.vm.$emit('update:modelValue', 7)
    await flushPromises()
    expect(patchConfig).toHaveBeenCalledTimes(1)
    w.unmount()
  })

  it('at 格式不对时不发请求，保留输入并给出行内告警', async () => {
    patchConfig.mockReset()
    patchConfig.mockResolvedValue(undefined)
    serverConfig.value = { self_improve: { at: '03:00' } }
    const w = await mountPage()

    item(w, 'self_improve.at').vm.$emit('update:modelValue', '25:99')
    await flushPromises()
    expect(patchConfig).not.toHaveBeenCalled()
    // The typed text stays so it can be corrected, and the row shows the warning.
    expect(item(w, 'self_improve.at').props('modelValue')).toBe('25:99')
    expect(item(w, 'self_improve.at').props('warning')).toBeTruthy()
    expect(toastShow).toHaveBeenCalledWith(expect.stringContaining('HH:MM'), expect.anything())
    w.unmount()
  })

  it('数字框清空或填了非数字不发请求（不会把空串变成 0）', async () => {
    patchConfig.mockReset()
    patchConfig.mockResolvedValue(undefined)
    serverConfig.value = { self_improve: { max_skill_writes: 5 } }
    const w = await mountPage()
    patchConfig.mockClear()

    // First with ints (0 and 51 prove the range guard, not a NaN check).
    item(w, 'self_improve.max_skill_writes').vm.$emit('update:modelValue', 0)
    await flushPromises()
    if (patchConfig.mock.calls.length === 0) {
      item(w, 'self_improve.max_skill_writes').vm.$emit('update:modelValue', 51)
      await flushPromises()
    }
    expect((patchConfig.mock.calls[0]?.[0] as { self_improve?: Record<string, unknown> } | undefined)?.self_improve?.max_skill_writes).toBeUndefined()

    item(w, 'self_improve.max_skill_writes').vm.$emit('update:modelValue', '')
    await flushPromises()
    item(w, 'self_improve.max_skill_writes').vm.$emit('update:modelValue', 'abc')
    await flushPromises()
    expect(patchConfig).not.toHaveBeenCalled()
    // The emptied box also never lands 0 in the local value shown to the row.
    expect(item(w, 'self_improve.max_skill_writes').props('modelValue')).toBe(5)

    // Out of range is also rejected client-side (the server would 400), and
    // the limit is the row's own `:max` (50 for max_skill_writes).
    expect(item(w, 'self_improve.max_skill_writes').props('max')).toBe(50)
    item(w, 'self_improve.max_skill_writes').vm.$emit('update:modelValue', '51')
    await flushPromises()
    expect(patchConfig).not.toHaveBeenCalled()
    expect(toastShow).toHaveBeenCalledWith(expect.stringContaining('50'), expect.anything())
    w.unmount()
  })
})
