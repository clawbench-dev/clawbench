import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref } from 'vue'
import AppCenterSetting from '@/components/settings/AppCenterSetting.vue'
import type { HostApp } from '@/composables/useHostApps'

/**
 * 这一页是应用的唯一入口：列清单（含坏掉的）、起停、卸载、以及三条安装路径。
 * 左栏没有应用中心的页签了，所以这些都不该只存在于某处而无法从这里到达。
 *
 * 交互全部走 mock：真请求、真确认框、真上传在单元测试里都只会变成等待。
 */

const apps = ref<HostApp[]>([])
const broken = ref<HostApp[]>([])
const loading = ref(false)
const appsDir = ref('/home/me/.clawbench/apps')

const reload = vi.fn(async () => {})
const startHostApp = vi.fn(async () => ({ runtime: { appId: 'a', state: 'running' }, error: null }))
const stopHostApp = vi.fn(async () => ({ runtime: { appId: 'a', state: 'stopped' }, error: null }))
const deleteHostApp = vi.fn(async () => ({ ok: true, error: null }))
const installHostAppFromArchive = vi.fn(async () => ({ ok: true, error: null, id: 'hello', name: 'Hello' }))
const loadHostApps = vi.fn(async () => {})

vi.mock('@/composables/useHostApps', () => ({
  useHostApps: () => ({
    apps,
    broken,
    loading,
    appsDir,
    isHidden: (id: string) => id === 'hidden-one',
    reload,
  }),
  loadHostApps: () => loadHostApps(),
  startHostApp: (...args: unknown[]) => startHostApp(...(args as [])),
  stopHostApp: (...args: unknown[]) => stopHostApp(...(args as [])),
  deleteHostApp: (...args: unknown[]) => deleteHostApp(...(args as [])),
  installHostAppFromArchive: (...args: unknown[]) => installHostAppFromArchive(...(args as [])),
}))

const confirmMock = vi.hoisted(() => vi.fn(async () => true))
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm: confirmMock }) }))

const toastShow = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))

vi.mock('@/components/settings/SettingsCard.vue', () => ({
  default: {
    name: 'SettingsCard',
    props: ['title'],
    template: '<section class="card-stub"><slot name="actions" /><slot /></section>',
  },
}))

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      hostApps: {
        refresh: '刷新',
        start: '启动',
        stop: '停止',
        remove: '删除',
        broken: '装得不对',
        manageEmpty: '还没有安装任何应用',
        manageEmptyHint: '在下面的「安装应用」里上传压缩包',
        kindHosted: '带后台',
        kindFrontend: '只有页面',
        stateRunning: '运行中',
        stateStarting: '正在启动',
        stateStopped: '未启动',
        stateFailed: '启动失败',
        removeConfirm: '删除应用“{name}”？',
        removeFailed: '删除失败：{error}',
        opFailed: '操作失败：{error}',
        opFailedGeneric: '未知错误',
      },
      appCenter: {
        installedTitle: '已安装的应用',
        hiddenTag: '已从左栏收起',
        install: {
          title: '安装应用',
          uploadTitle: '上传压缩包',
          uploadHint: '选一个 .zip',
          chooseFile: '选择文件',
          uploading: '正在安装…',
          uploadLimit: '单个包最大 50MB',
          manualTitle: '手动放目录',
          manualHint: '放进下面这个文件夹',
          manualUnknown: '（还没取到应用目录）',
          copy: '复制',
          copied: '已复制',
          installed: '已安装「{name}」',
          installedReplaced: '已更新「{name}」',
          failed: '安装失败：{error}',
          hiddenNote: '在「功能编排」里可以重新显示',
        },
        detail: {
          open: '详情',
        },
      },
    },
  },
})

function app(id: string, kind: HostApp['kind'], extra: Partial<HostApp> = {}): HostApp {
  return {
    id,
    name: id,
    kind,
    runtime: { appId: id, state: 'stopped' },
    capabilities: [],
    ...extra,
  } as HostApp
}

function mountPage() {
  return mount(AppCenterSetting, { global: { plugins: [i18n] } })
}

describe('AppCenterSetting', () => {
  beforeEach(() => {
    apps.value = []
    broken.value = []
    loading.value = false
    appsDir.value = '/home/me/.clawbench/apps'
    for (const fn of [reload, startHostApp, stopHostApp, deleteHostApp, installHostAppFromArchive, loadHostApps, toastShow]) {
      fn.mockClear()
    }
    confirmMock.mockClear()
  })

  it('loads the list on mount so a direct visit is not empty', () => {
    mountPage()
    expect(loadHostApps).toHaveBeenCalledTimes(1)
  })

  it('lists installed and broken apps — a broken one is only removable from here', () => {
    apps.value = [app('hosted-one', 'hosted')]
    broken.value = [{ ...app('broken-one', '' as HostApp['kind']), broken: 'manifest.json: bad' }]
    const w = mountPage()

    expect(w.text()).toContain('hosted-one')
    expect(w.text()).toContain('broken-one')
    // 坏在哪要当场说出来，用户不需要去翻日志。
    expect(w.text()).toContain('manifest.json: bad')
  })

  it('shows the empty state and the apps directory when nothing is installed', () => {
    const w = mountPage()
    expect(w.text()).toContain('还没有安装任何应用')
    expect(w.find('[data-apps-dir]').text()).toBe('/home/me/.clawbench/apps')
  })

  it('marks an app the user hid in the left column, and says where to show it again', () => {
    apps.value = [app('hidden-one', 'hosted')]
    const w = mountPage()
    expect(w.text()).toContain('已从左栏收起')
    expect(w.text()).toContain('功能编排')
  })

  it('starts and stops a hosted app', async () => {
    // 按文案找按钮，不按下标：一行里的按钮会随功能增减（"详情"就是这么加进来的），
    // 用 buttons[0] 会让这条测试在无关改动下红掉，而它真正想断言的是"点启动会调启动"。
    const byText = (root: ReturnType<typeof mountPage>, label: string) =>
      root.findAll('.fbtn').find(b => b.text() === label)!

    apps.value = [app('hosted-one', 'hosted')]
    const w = mountPage()
    await byText(w, '启动').trigger('click')
    expect(startHostApp).toHaveBeenCalledWith('hosted-one')

    apps.value = [app('hosted-one', 'hosted', { runtime: { appId: 'hosted-one', state: 'running' } })]
    const running = mountPage()
    await byText(running, '停止').trigger('click')
    expect(stopHostApp).toHaveBeenCalledWith('hosted-one')
  })

  it('confirms before removing an app', async () => {
    apps.value = [app('hosted-one', 'hosted')]
    const w = mountPage()

    const danger = w.find('[data-app-id="hosted-one"] .fbtn-danger')
    await danger.trigger('click')
    expect(confirmMock).toHaveBeenCalledTimes(1)
    expect(deleteHostApp).toHaveBeenCalledWith('hosted-one')
  })

  it('does not remove anything when the confirmation is declined', async () => {
    confirmMock.mockResolvedValueOnce(false)
    apps.value = [app('hosted-one', 'hosted')]
    const w = mountPage()
    await w.find('[data-app-id="hosted-one"] .fbtn-danger').trigger('click')
    expect(deleteHostApp).not.toHaveBeenCalled()
  })

  it('installs from an uploaded archive', async () => {
    const w = mountPage()
    const input = w.find('[data-install-file]')
    const file = new File(['zip bytes'], 'hello.zip', { type: 'application/zip' })
    // jsdom 的 file input 没有 files 的可写入口，只能这样喂一个。
    Object.defineProperty(input.element, 'files', { value: [file], configurable: true })

    await input.trigger('change')

    expect(installHostAppFromArchive).toHaveBeenCalledWith(file)
    expect(toastShow).toHaveBeenCalledTimes(1)
  })

  it('reports the server reason when an install is rejected', async () => {
    installHostAppFromArchive.mockResolvedValueOnce({
      ok: false,
      error: 'not an app: no manifest.json at the top level',
    })
    const w = mountPage()
    const input = w.find('[data-install-file]')
    Object.defineProperty(input.element, 'files', {
      value: [new File(['x'], 'bad.zip')],
      configurable: true,
    })
    await input.trigger('change')

    expect(toastShow).toHaveBeenCalledTimes(1)
    const [, opts] = toastShow.mock.calls[0] as [string, { type: string }]
    expect(opts.type).toBe('error')
    expect(String((toastShow.mock.calls[0] as unknown[])[0])).toContain('no manifest.json')
  })

  it('says "updated" rather than "installed" when an overwrite happened', async () => {
    installHostAppFromArchive.mockResolvedValueOnce({ ok: true, error: null, id: 'hello', name: 'Hello', replaced: true })
    const w = mountPage()
    const input = w.find('[data-install-file]')
    Object.defineProperty(input.element, 'files', {
      value: [new File(['x'], 'hello.zip')],
      configurable: true,
    })
    await input.trigger('change')

    const [text] = toastShow.mock.calls[0] as [string]
    expect(text).toContain('已更新')
  })

  it('shows the apps directory with a copy action, not just a sentence about it', () => {
    const w = mountPage()
    // 手动放目录那条路：只说"放进 apps 文件夹"等于让用户自己去找数据目录。
    expect(w.find('[data-apps-dir]').text()).toBe('/home/me/.clawbench/apps')
    expect(w.find('[data-install-copy]').exists()).toBe(true)
  })
})


// 详情页的入口必须真的存在：应用中心是唯一的管理入口，如果这一页不能进详情，
// 用户就只剩"改目录里的 json"这一条路。
describe('进入应用详情', () => {
  beforeEach(() => {
    apps.value = []
    broken.value = []
  })

  it('点应用名字发出 open 事件，带上应用 id', async () => {
    apps.value = [app('todo-app', 'hosted')]
    const wrapper = mountPage()
    await wrapper.find('[data-app-open="todo-app"]').trigger('click')
    expect(wrapper.emitted('open')).toEqual([['todo-app']])
  })

  it('坏掉的应用也能进详情——那里才看得到坏在哪', async () => {
    broken.value = [{ ...app('bad', ''), broken: 'manifest.json: id 和目录名不一致' } as HostApp]
    const wrapper = mountPage()
    await wrapper.find('[data-app-open="bad"]').trigger('click')
    expect(wrapper.emitted('open')).toEqual([['bad']])
  })

  it('列表里显示应用简介，让人不用点进去就知道它是干什么的', () => {
    apps.value = [app('todo-app', 'hosted', { description: '一个能加待办的小应用' })]
    const wrapper = mountPage()
    expect(wrapper.text()).toContain('一个能加待办的小应用')
  })
})
