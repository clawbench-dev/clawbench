import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

const mockGetServerValue = vi.fn()
const mockSetServerValue = vi.fn().mockResolvedValue({ needsRestart: false, changedColdFields: [], warnings: [] })
const mockLoadConfig = vi.fn().mockResolvedValue(undefined)

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    getServerValue: mockGetServerValue,
    setServerValue: mockSetServerValue,
    loadConfig: mockLoadConfig,
  }),
}))

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

// The test button goes through the shared connectivity composable. Mocking it
// keeps these tests about the WIRING (which server gets probed, what the result
// renders as), not about HTTP.
const mockRunTests = vi.fn()
const mockTestResults = { value: [] as Array<{ success: boolean; message: string }> }
vi.mock('@/composables/useConnectivityTest', () => ({
  useConnectivityTest: () => ({
    testing: { value: false },
    testResults: mockTestResults,
    runTests: mockRunTests,
    clearResults: vi.fn(),
  }),
}))

// App-provided MCP servers come from GET /api/apps, not from config. The list
// is read-only here; what matters is that the row names the app it came from.
const mockApps = {
  value: [] as Array<{ id: string; name: string; mcp?: Array<{ name: string; transport: string }> }>,
}
const mockReloadApps = vi.fn(async () => {})
vi.mock('@/composables/useHostApps', () => ({
  useHostApps: () => ({ apps: mockApps, reload: mockReloadApps }),
}))

// 内置工具那一行只在后端报出工具数之后才出现；这里直接给一份统计，测试关注的是
// 抽屉跟页签的绑定，不是这次 GET。
const mockMcpTools = {
  tools: { value: [] as Array<Record<string, unknown>> },
  enabledCount: { value: 1 },
  totalCount: { value: 0 },
  loading: { value: false },
  loadError: { value: '' },
  load: vi.fn(async () => true),
  save: vi.fn(async () => {}),
}
vi.mock('@/composables/useMcpTools', () => ({
  useMcpTools: () => mockMcpTools,
}))

import MCPSetting from '@/components/settings/MCPSetting.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      common: { cancel: '取消', close: '关闭' },
      settings: {
        items: {
          mcpEmpty: '还没有配置',
          mcpName: '名称',
          mcpCommand: '命令',
          mcpArgs: '参数',
          mcpEnv: '环境变量',
          mcpUrl: '地址',
          mcpHeaders: '请求头',
          mcpAdd: '添加服务',
          mcpAddManual: '手动添加',
          marketOpen: '从市场添加',
          mcpEdit: '修改',
          mcpSave: '保存修改',
          mcpImport: '从 JSON 导入',
          mcpImportTitle: '从 JSON 导入 MCP 服务',
          mcpImportHint: '粘贴配置',
          mcpImportCount: '识别到 {count} 条',
          mcpImportSkipped: '{count} 条未导入',
          mcpImportExisting: '已存在',
          mcpImportConfirm: '导入 {count} 条',
          mcpImportInvalidJson: '不是合法的 JSON',
          mcpImportUnsupported: '没认出这是 MCP 配置',
          mcpImportEmpty: '没有可导入的服务',
          mcpImportIssueEmptyName: '名称不能为空',
          mcpImportIssueInvalidName: '名称非法',
          mcpImportIssueDuplicateName: '名称重复',
          mcpImportIssueMissingCommand: '缺少命令',
          mcpImportIssueMissingUrl: '缺少地址',
          mcpImportIssueBadUrl: '地址非法',
          mcpImportIssueBadTransport: '传输方式非法',
          mcpRemove: '删除',
          mcpTest: '测试',
          mcpTesting: '测试中…',
          mcpTestHint: '真实连接一次',
          marketUpdate: '更新',
          marketUpdating: '更新中…',
          mcpFromAppBadge: '来自应用',
          mcpFromAppSummary: '由「{app}」提供',
          mcpSearchPlaceholder: '搜索服务名称…',
          mcpNoneMatch: '没有匹配「{query}」的服务。',
          mcpBuiltIn: '内置',
          mcpBuiltInSummary: '已启用 {enabled}/{total} 个工具',
          mcpToolsConfigure: '配置工具',
        },
      },
    },
  },
})

function mountSetting(servers: unknown[]) {
  mockGetServerValue.mockReturnValue(servers)
  return mount(MCPSetting, {
    global: {
      plugins: [i18n],
      stubs: { AlertCircle: true, CheckCircle2: true, Loader2: true, PlugZap: true, Trash2: true, FileJson: true, Teleport: true },
    },
  })
}

/**
 * 打开「添加服务」抽屉。
 *
 * 添加表单现在住在 BottomSheet 里（原先常驻页面底部，占小半屏），不点开
 * 按钮的话表单根本不在 DOM 里 —— 所以每条用到表单的用例都得先走这一步。
 */
async function openAddDrawer(wrapper: ReturnType<typeof mountSetting>) {
  await wrapper.find('[data-mcp-add]').trigger('click')
  await wrapper.vm.$nextTick()
}

/** 抽屉底部那个提交按钮（标题里也有「添加服务」四个字，按位置取最后一个是提交）。 */
function addSubmit(wrapper: ReturnType<typeof mountSetting>) {
  const buttons = wrapper.findAll('button').filter((b) => b.text().includes('添加服务'))
  return buttons[buttons.length - 1]
}

describe('MCPSetting', () => {
  beforeEach(async () => {
    vi.clearAllMocks()
    mockApps.value = []
    mockSetServerValue.mockResolvedValue({ needsRestart: false, changedColdFields: [], warnings: [] })
    // 添加抽屉绑定的是「设置」页签（useTabDrawer）：不把当前页签切到设置，
    // effectiveOpen 恒为 false，抽屉里的表单不会渲染。jsdom 的 innerWidth 会让
    // isWideScreen 为 true（那样看的是左栏页签），所以先压到窄屏。
    const { _setWideScreenForTest } = await import('@/composables/useWideScreenLayout')
    _setWideScreenForTest(false)
    const { onTabSwitch } = await import('@/composables/useTabDrawer')
    onTabSwitch('settings')
  })

  it('renders the empty hint when nothing is configured', () => {
    const wrapper = mountSetting([])
    expect(wrapper.text()).toContain('还没有配置')
    expect(wrapper.findAll('.mcp-row')).toHaveLength(0)
  })

  // 三个入口（从市场添加 · 从 JSON 导入 · 手动添加）都在页面底部那条常驻动作行里，
  // 搜索框留在正文里；页面顶部不再堆一排按钮。
  it('puts the three add entries in one footer row, in order', () => {
    const wrapper = mountSetting([])
    const labels = wrapper.findAll('.mcp-footer-actions button').map((b) => b.text())
    expect(labels).toEqual(['从市场添加', '从 JSON 导入', '手动添加'])
    expect(wrapper.find('.mcp-toolbar').findAll('button')).toHaveLength(0)
    // 市场组件的「从市场添加」按钮已让位给底栏这一行，不能出现两个。
    expect(wrapper.findAll('[data-market-open]')).toHaveLength(0)
    expect(wrapper.findAll('[data-mcp-market-add]')).toHaveLength(1)
  })

  // The global list had no search box while the per-agent drawer did, so
  // finding one server in a long list meant reading every row.
  it('narrows the list by server name', async () => {
    const wrapper = mountSetting([
      { name: 'websearch', transport: 'stdio', command: 'node' },
      { name: 'remote', transport: 'http', url: 'https://x/mcp' },
    ])
    await wrapper.find('.search-pill input').setValue('web')
    const rows = wrapper.findAll('.mcp-row')
    expect(rows).toHaveLength(1)
    expect(rows[0].text()).toContain('websearch')
  })

  it('says so when nothing matches the search', async () => {
    const wrapper = mountSetting([{ name: 'websearch', transport: 'stdio', command: 'node' }])
    await wrapper.find('.search-pill input').setValue('zzz')
    expect(wrapper.findAll('.mcp-row')).toHaveLength(0)
    expect(wrapper.text()).toContain('没有匹配「zzz」的服务。')
  })

  // These servers are not in config.yaml, so without this section the user has
  // no way to see that installing an app also installed an MCP server.
  it('lists an app-provided server with the app name and no edit controls', () => {
    mockApps.value = [
      { id: 'todo-app', name: '待办', mcp: [{ name: 'todo', transport: 'stdio' }] },
    ]
    const wrapper = mountSetting([])

    const row = wrapper.find('.mcp-row--app')
    expect(row.exists()).toBe(true)
    expect(row.text()).toContain('todo')
    expect(row.text()).toContain('stdio')
    expect(row.text()).toContain('待办')
    // Read-only: the definition lives in the app manifest, so there is nothing
    // here to remove or test against the config list.
    expect(row.findAll('button')).toHaveLength(0)
    // It must not make the page look empty.
    expect(wrapper.text()).not.toContain('还没有配置')
  })

  // The list is read from the shared serverConfig snapshot. Without a refetch
  // here, a server added while Settings was already open (another device, the
  // AI editing config.yaml, a CLI) stayed invisible until a full page reload —
  // reported as "I open MCP services and it is not listed; refreshing fixes it".
  it('refetches the config on mount so an externally added server appears', async () => {
    mountSetting([])
    await flushPromises()
    expect(mockLoadConfig).toHaveBeenCalledTimes(1)
  })

  it('lists each configured server with its transport', () => {
    const wrapper = mountSetting([
      { name: 'websearch', transport: 'stdio', command: 'node', args: ['a.js'] },
      { name: 'remote', transport: 'http', url: 'https://x/mcp' },
    ])
    const rows = wrapper.findAll('.mcp-row')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('websearch')
    expect(rows[0].text()).toContain('stdio')
    expect(rows[0].text()).toContain('node a.js')
    expect(rows[1].text()).toContain('https://x/mcp')
  })

  it('hides a stored server named clawbench (the built-in row already represents it)', () => {
    // 内置服务有单独的一行；用户列表里若残存同名条目，不能重复显示。
    const wrapper = mountSetting([
      { name: 'clawbench', transport: 'stdio', command: 'clawbench' },
      { name: 'websearch', transport: 'stdio', command: 'node', args: ['a.js'] },
    ])
    const userRows = wrapper.findAll('.mcp-row:not(.mcp-row--builtin)')
    expect(userRows).toHaveLength(1)
    expect(userRows[0].text()).toContain('websearch')
  })

  it('adds a stdio server with parsed args and env', async () => {
    const wrapper = mountSetting([])
    await openAddDrawer(wrapper)
    await wrapper.find('input[placeholder="名称"]').setValue('srv')
    await wrapper.find('input[placeholder="命令"]').setValue('node')
    await wrapper.find('input[placeholder="参数"]').setValue('a.js  --flag')
    await wrapper.find('textarea').setValue('KEY=v1\nOTHER=v2\n')
    await addSubmit(wrapper).trigger('click')

    expect(mockSetServerValue).toHaveBeenCalledWith('mcp.servers', [
      {
        name: 'srv',
        transport: 'stdio',
        command: 'node',
        args: ['a.js', '--flag'],
        env: { KEY: 'v1', OTHER: 'v2' },
      },
    ])
  })

  it('adds an http server with parsed headers and no command fields', async () => {
    const wrapper = mountSetting([])
    await openAddDrawer(wrapper)
    await wrapper.find('input[placeholder="名称"]').setValue('remote')
    await wrapper.find('select').setValue('http')
    await wrapper.find('input[placeholder="地址"]').setValue('https://x/mcp')
    await wrapper.find('textarea').setValue('Authorization=Bearer t')
    await addSubmit(wrapper).trigger('click')

    expect(mockSetServerValue).toHaveBeenCalledWith('mcp.servers', [
      {
        name: 'remote',
        transport: 'http',
        url: 'https://x/mcp',
        headers: { Authorization: 'Bearer t' },
      },
    ])
  })

  it('omits an empty args list rather than sending []', async () => {
    const wrapper = mountSetting([])
    await openAddDrawer(wrapper)
    await wrapper.find('input[placeholder="名称"]').setValue('srv')
    await wrapper.find('input[placeholder="命令"]').setValue('node')
    await addSubmit(wrapper).trigger('click')

    const arg = mockSetServerValue.mock.calls[0][1] as unknown[]
    expect(Object.prototype.hasOwnProperty.call(arg[0], 'args')).toBe(false)
  })

  it('sends the whole list on removal (the endpoint replaces the array)', async () => {
    const wrapper = mountSetting([
      { name: 'a', transport: 'stdio', command: 'node' },
      { name: 'b', transport: 'stdio', command: 'node' },
    ])
    // The row's action buttons are icon-only (.icon-btn); target the remove
    // one by its data attribute, not by a label that no longer exists.
    const row = wrapper.findAll('.mcp-row')[0]
    const removeBtn = row.find('[data-mcp-remove]')
    expect(removeBtn.exists(), 'the remove button must be present').toBe(true)
    await removeBtn.trigger('click')

    expect(mockSetServerValue).toHaveBeenCalledWith('mcp.servers', [
      { name: 'b', transport: 'stdio', command: 'node' },
    ])
  })

  it('keeps the draft when saving fails, and shows the server error', async () => {
    // The server validates hard (unknown transport, missing command, a command
    // that is not on PATH) and the message names the offending entry. Losing the
    // draft on failure would force the user to retype it.
    mockSetServerValue.mockRejectedValueOnce(new Error('mcp.servers[0].command "nope" not found in PATH'))
    const wrapper = mountSetting([])
    await openAddDrawer(wrapper)
    await wrapper.find('input[placeholder="名称"]').setValue('srv')
    await wrapper.find('input[placeholder="命令"]').setValue('nope')
    await addSubmit(wrapper).trigger('click')
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('not found in PATH')
    expect((wrapper.find('input[placeholder="名称"]').element as HTMLInputElement).value).toBe('srv')
  })

  it('does not submit without a name', async () => {
    const wrapper = mountSetting([])
    await openAddDrawer(wrapper)
    await wrapper.find('input[placeholder="命令"]').setValue('node')
    expect(addSubmit(wrapper).attributes('disabled')).toBeDefined()
  })

  // 每一行都要能改：先前只有「测试」「删除」，改一个参数只能删掉重配一遍。
  it('offers an edit button on every configured server', () => {
    const wrapper = mountSetting([
      { name: 'a', transport: 'stdio', command: 'node' },
      { name: 'b', transport: 'http', url: 'https://x/mcp' },
    ])
    for (const row of wrapper.findAll('.mcp-row')) {
      expect(row.find('[data-mcp-edit]').exists(), 'each row needs an edit button').toBe(true)
    }
  })

  // 行里的动作（修改 / 测试 / 删除，有更新时再加一个）只放图标：带字的药丸在
  // 窄屏上把整行挤出去过（截图里文字被切掉）。含义靠 title 与 aria-label，两者
  // 都不能省——省了就只剩一个猜不出含义的图形。
  it('renders the row actions as icon-only buttons that still name themselves', () => {
    const wrapper = mountSetting([{ name: 'alpha', transport: 'stdio', command: 'node' }])
    const row = wrapper.findAll('.mcp-row')[0]
    const expectations: Array<[string, string]> = [
      ['[data-mcp-edit]', '修改'],
      ['[data-mcp-test]', '测试'],
      ['[data-mcp-remove]', '删除'],
    ]
    for (const [selector, label] of expectations) {
      const btn = row.find(selector)
      expect(btn.exists(), `${selector} must exist`).toBe(true)
      expect(btn.classes(), `${selector} must use the shared icon button`).toContain('icon-btn')
      expect(btn.text(), `${selector} must carry no visible text`).toBe('')
      expect(btn.attributes('aria-label')).toBe(label)
      expect(btn.attributes('title'), `${selector} needs a tooltip hint`).toBeTruthy()
    }
  })

  // 删除是破坏性动作，要和设置页其它行内删除按钮一样带红色家族（.icon-btn--danger），
  // 否则四个长得一样的灰图标里分不出哪一个是删掉配置。
  it('marks the remove action as destructive', () => {
    const wrapper = mountSetting([{ name: 'alpha', transport: 'stdio', command: 'node' }])
    expect(wrapper.find('[data-mcp-remove]').classes()).toContain('icon-btn--danger')
  })

  it('opens the form prefilled and replaces the edited entry in place', async () => {
    const wrapper = mountSetting([
      { name: 'alpha', transport: 'stdio', command: 'node', args: ['a.js'], env: { KEY: 'v1' } },
      { name: 'beta', transport: 'stdio', command: 'node' },
    ])
    await wrapper.findAll('.mcp-row')[0].find('[data-mcp-edit]').trigger('click')
    await wrapper.vm.$nextTick()

    // 表单带出原值（环境变量还原成「每行一个 K=V」），标题和提交按钮是「修改」。
    expect((wrapper.find('input[placeholder="名称"]').element as HTMLInputElement).value).toBe('alpha')
    expect((wrapper.find('input[placeholder="命令"]').element as HTMLInputElement).value).toBe('node')
    expect((wrapper.find('input[placeholder="参数"]').element as HTMLInputElement).value).toBe('a.js')
    expect((wrapper.find('textarea').element as HTMLTextAreaElement).value).toBe('KEY=v1')
    expect(wrapper.text()).toContain('保存修改')

    await wrapper.find('input[placeholder="参数"]').setValue('b.js --flag')
    await wrapper.find('textarea').setValue('KEY=v2\nOTHER=v3')
    const saveBtn = wrapper.findAll('button').filter((b) => b.text().includes('保存修改')).pop()
    await saveBtn!.trigger('click')
    await flushPromises()

    // 位置不变，其余服务原样带上（接口是整体替换）。
    expect(mockSetServerValue).toHaveBeenCalledWith('mcp.servers', [
      {
        name: 'alpha',
        transport: 'stdio',
        command: 'node',
        args: ['b.js', '--flag'],
        env: { KEY: 'v2', OTHER: 'v3' },
      },
      { name: 'beta', transport: 'stdio', command: 'node' },
    ])
  })

  it('edits an http server keeping its headers, and can rename it', async () => {
    const wrapper = mountSetting([
      { name: 'remote', transport: 'http', url: 'https://x/mcp', headers: { Authorization: 'Bearer t' } },
    ])
    await wrapper.findAll('.mcp-row')[0].find('[data-mcp-edit]').trigger('click')
    await wrapper.vm.$nextTick()

    expect((wrapper.find('input[placeholder="地址"]').element as HTMLInputElement).value).toBe('https://x/mcp')
    expect((wrapper.find('textarea').element as HTMLTextAreaElement).value).toBe('Authorization=Bearer t')

    await wrapper.find('input[placeholder="名称"]').setValue('renamed')
    const saveBtn = wrapper.findAll('button').filter((b) => b.text().includes('保存修改')).pop()
    await saveBtn!.trigger('click')
    await flushPromises()

    // 改名是替换原条目，不是再加一条。
    expect(mockSetServerValue).toHaveBeenCalledWith('mcp.servers', [
      {
        name: 'renamed',
        transport: 'http',
        url: 'https://x/mcp',
        headers: { Authorization: 'Bearer t' },
      },
    ])
  })

  it('keeps the edited draft open when the save is rejected', async () => {
    mockSetServerValue.mockRejectedValueOnce(new Error('mcp.servers[0].url must start with http'))
    const wrapper = mountSetting([{ name: 'remote', transport: 'http', url: 'https://x/mcp' }])
    await wrapper.findAll('.mcp-row')[0].find('[data-mcp-edit]').trigger('click')
    await wrapper.vm.$nextTick()
    await wrapper.find('input[placeholder="地址"]').setValue('ftp://x/mcp')
    const saveBtn = wrapper.findAll('button').filter((b) => b.text().includes('保存修改')).pop()
    await saveBtn!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('must start with http')
    expect((wrapper.find('input[placeholder="地址"]').element as HTMLInputElement).value).toBe('ftp://x/mcp')
  })

  // Import path: the pasted list is merged into the stored one and saved in a
  // single request, because the endpoint replaces the whole array.
  it('merges an imported config into the stored list', async () => {
    const wrapper = mountSetting([{ name: 'old', transport: 'stdio', command: 'node' }])
    await wrapper.findAll('button').filter((b) => b.text().includes('从 JSON 导入'))[0].trigger('click')
    await wrapper.find('.mcp-import__text').setValue(JSON.stringify({
      mcpServers: { fresh: { command: 'uvx', args: ['mcp-server-time'] } },
    }))
    await wrapper.findAll('button').filter((b) => b.text().includes('导入 1 条'))[0].trigger('click')
    await flushPromises()

    expect(mockSetServerValue).toHaveBeenCalledWith('mcp.servers', [
      { name: 'old', transport: 'stdio', command: 'node' },
      { name: 'fresh', transport: 'stdio', command: 'uvx', args: ['mcp-server-time'] },
    ])
  })

  it('keeps the import dialog open and shows the server error when the save is rejected', async () => {
    // Most likely failure when migrating: the command is not installed on this
    // machine. The user needs the pasted text and the server's message at the
    // same time to decide which entry to drop.
    mockSetServerValue.mockRejectedValueOnce(new Error('mcp.servers[1].command "uvx" not found in PATH'))
    const wrapper = mountSetting([])
    await wrapper.findAll('button').filter((b) => b.text().includes('从 JSON 导入'))[0].trigger('click')
    await wrapper.find('.mcp-import__text').setValue('{"mcpServers": {"time": {"command": "uvx"}}}')
    await wrapper.findAll('button').filter((b) => b.text().includes('导入 1 条'))[0].trigger('click')
    await flushPromises()

    expect(wrapper.find('.mcp-import__error').text()).toContain('not found in PATH')
    expect((wrapper.find('.mcp-import__text').element as HTMLTextAreaElement).value).toContain('uvx')
  })
})

// The add form mixes a ROW (.mcp-add-grid) and a COLUMN (.mcp-add) flex
// container, and `flex` means different things on each axis. A bare
// `flex: 1` on the shared `.mcp-input` class therefore collapses the height:
// in the column container it becomes `flex-basis: 0%` on the VERTICAL axis,
// which overrides the explicit height. Measured in a real browser before the fix:
// computed height 30px, rendered box 17px — the text fields looked shorter
// than the select next to them.
//
// jsdom performs no layout, so no rendered-geometry assertion can catch this
// (every rect is 0). This guard pins the CSS structure instead: the shared
// class must not set `flex`, and the two containers must size their own
// children.
describe('MCPSetting layout guard', () => {
  const css = Object.entries(
    import.meta.glob('@/components/settings/MCPSetting.vue', {
      eager: true,
      query: '?raw',
      import: 'default',
    }) as Record<string, string>,
  )[0][1]

  /** ruleBody returns the declarations of the first rule with this selector. */
  function ruleBody(selector: string): string {
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
    const m = css.match(new RegExp(`(?:^|\\n)${escaped}\\s*\\{([^}]*)\\}`))
    return m ? m[1] : ''
  }

  it('does not put a bare flex on the shared .mcp-input class', () => {
    const body = ruleBody('.mcp-input')
    expect(body, '.mcp-input rule must exist').not.toBe('')
    // `flex` (shorthand) or `flex-basis` on the shared class is the bug.
    expect(/(^|[\s;])flex\s*:/.test(body), '.mcp-input must not set `flex`').toBe(false)
    expect(/(^|[\s;])flex-basis\s*:/.test(body)).toBe(false)
    // 高度不再是这条私有规则的事：外观归一到了共享的 .form-input--compact
    // （24dp）。这里改钉「模板确实挂上了那个共享类 + 共享表里它真是 24dp」。
    expect(css, '.mcp-input must wear the shared compact form-input class').toMatch(
      /class="form-input form-input--compact mcp-input"/,
    )
    expect(css, '.mcp-input must not re-declare its own height').not.toMatch(
      /\.mcp-input\s*\{[^}]*height\s*:/,
    )
  })

  it('the compact control height comes from the shared sheet, not this file', () => {
    // jsdom 没有 CSS 引擎，共享表在 web/src/assets（vitest 源根之外按相对路径读盘），
    // 两个候选根都试（裸 vitest 在 web/，scripts/vitest-run.sh 在仓库根）。
    const readWeb = (rel: string): string => {
      for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
        try {
          return readFileSync(join(base, rel), 'utf8')
        } catch {
          // try the next candidate root
        }
      }
      return ''
    }
    const shared = readWeb('src/assets/form-controls.css')
    expect(shared, 'form-controls.css must be readable').not.toBe('')
    const compact = shared.match(/\.form-input--compact[^{]*\{([^}]*)\}/)
    expect(compact, '.form-input--compact rule must exist').not.toBeNull()
    expect(
      /height\s*:\s*var\(--form-control-height-compact\)/.test(compact![1]),
      '.form-input--compact must take the compact height token',
    ).toBe(true)
    const variables = readWeb('css/variables.css')
    expect(
      variables,
      '--form-control-height-compact must be 24 design-px',
    ).toMatch(/--form-control-height-compact\s*:\s*calc\(\s*24\s*\*\s*var\(--dp\)\s*\)/)
  })

  it('sizes row children and column children separately', () => {
    const rowChild = ruleBody('.mcp-add-grid > .mcp-input:not(.mcp-select)')
    expect(rowChild, 'the row child rule is what makes the name field share the row').not.toBe('')
    expect(/(^|[\s;])flex\s*:\s*1/.test(rowChild)).toBe(true)

    const colChild = ruleBody('.mcp-add > .mcp-input')
    expect(colChild, 'the column child rule keeps height by refusing to grow').not.toBe('')
    expect(/(^|[\s;])flex\s*:\s*none/.test(colChild)).toBe(true)
  })

  it('keeps the textarea height automatic', () => {
    // A textarea has no intrinsic control height; stretching it vertically would
    // make `rows` meaningless and force it to fill the column. That height:auto
    // now comes from the shared .form-textarea (form-controls.css); the local
    // hook must not put a fixed height back.
    expect(css, 'the textarea must wear the shared .form-textarea').toMatch(
      /class="form-input form-input--compact form-textarea form-input--mono mcp-textarea"/,
    )
    const body = ruleBody('.mcp-textarea')
    expect(body, '.mcp-textarea rule must exist').not.toBe('')
    expect(/height\s*:\s*(?!auto)/.test(body), '.mcp-textarea must not fix its height').toBe(false)
  })

  it('lets the server row head wrap instead of pushing buttons out of the card', () => {
    // 名字 + 传输方式 + 版本徽章 + 四个动作按钮，窄屏一行放不下；药丸自带
    // flex-shrink: 0，不折行就只能溢出卡片（截图里按钮文字被裁掉）。jsdom
    // 没有布局，所以钉住这条声明本身。
    const body = ruleBody('.mcp-row-head')
    expect(body, '.mcp-row-head rule must exist').not.toBe('')
    expect(/(^|[\s;])flex-wrap\s*:\s*wrap/.test(body), '.mcp-row-head must allow wrapping').toBe(true)
  })

  it('keeps the action buttons in one wrapping group', () => {
    // 四个按钮要作为一个整体贴右、整体折行；拆成四个散落的 flex 项会在折行时
    // 分成两半（比如只剩删除按钮孤零零挂在第二行）。
    const body = ruleBody('.mcp-row-actions')
    expect(body, '.mcp-row-actions rule must exist').not.toBe('')
    expect(/(^|[\s;])flex-wrap\s*:\s*wrap/.test(body), '.mcp-row-actions must allow wrapping').toBe(true)
    expect(/(^|[\s;])margin-left\s*:\s*auto/.test(body), 'the group sits flush right').toBe(true)
  })
})

// ── Test button ──────────────────────────────────────────────────────────

describe('MCPSetting test button', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockSetServerValue.mockResolvedValue({ needsRestart: false, changedColdFields: [], warnings: [] })
    mockTestResults.value = []
  })

  function testBtn(wrapper: ReturnType<typeof mountSetting>) {
    return wrapper.findAll('.mcp-row')[0].find('[data-mcp-test]')
  }

  it('probes the named server and sends the WHOLE list', async () => {
    // The backend resolves the definition from the list, so sending only the
    // target would leave it with nothing to resolve. Sending the whole list is
    // also what makes "test an unsaved edit" work.
    mockRunTests.mockResolvedValue(undefined)
    mockTestResults.value = [{ success: true, message: 'connected — 2 tool(s) available' }]

    const wrapper = mountSetting([
      { name: 'alpha', transport: 'stdio', command: 'node' },
      { name: 'beta', transport: 'http', url: 'https://x' },
    ])
    await testBtn(wrapper)!.trigger('click')
    await wrapper.vm.$nextTick()

    expect(mockRunTests).toHaveBeenCalledTimes(1)
    const arg = mockRunTests.mock.calls[0][0]
    expect(arg[0].category).toBe('mcp')
    expect(arg[0].values['mcp.name']).toBe('alpha')
    expect(arg[0].values['mcp.servers']).toHaveLength(2)
    // A launcher such as `npx -y` / `uvx` may download its package on the first
    // run, so the default 15s is not enough — and it must stay above the
    // server's own 45s MCP budget so the server's specific error wins.
    expect(arg[0].timeoutMs).toBe(60_000)
  })

  it('renders a success message with the tool count', async () => {
    mockRunTests.mockResolvedValue(undefined)
    mockTestResults.value = [{ success: true, message: 'connected — 2 tool(s) available' }]

    const wrapper = mountSetting([{ name: 'alpha', transport: 'stdio', command: 'node' }])
    await testBtn(wrapper)!.trigger('click')
    await wrapper.vm.$nextTick()

    const result = wrapper.find('.mcp-test-result')
    expect(result.exists()).toBe(true)
    expect(result.classes()).toContain('mcp-test-result--ok')
    expect(result.text()).toContain('2 tool(s)')
  })

  it('renders a failure message and marks it as failed', async () => {
    // A green result for a broken server is the failure mode that matters: the
    // user would save a configuration that never works.
    mockRunTests.mockResolvedValue(undefined)
    mockTestResults.value = [{ success: false, message: 'command "nope" not found in PATH' }]

    const wrapper = mountSetting([{ name: 'alpha', transport: 'stdio', command: 'nope' }])
    await testBtn(wrapper)!.trigger('click')
    await wrapper.vm.$nextTick()

    const result = wrapper.find('.mcp-test-result')
    expect(result.classes()).toContain('mcp-test-result--fail')
    expect(result.text()).toContain('not found in PATH')
  })

  it('shows a message even when the composable returns no result', async () => {
    // An empty result array must not render a blank box that looks like success.
    mockRunTests.mockResolvedValue(undefined)
    mockTestResults.value = []

    const wrapper = mountSetting([{ name: 'alpha', transport: 'stdio', command: 'node' }])
    await testBtn(wrapper)!.trigger('click')
    await wrapper.vm.$nextTick()

    const result = wrapper.find('.mcp-test-result')
    expect(result.exists()).toBe(true)
    expect(result.classes()).toContain('mcp-test-result--fail')
  })

  it('surfaces a thrown error instead of leaving the row blank', async () => {
    mockRunTests.mockRejectedValue(new Error('network down'))

    const wrapper = mountSetting([{ name: 'alpha', transport: 'stdio', command: 'node' }])
    await testBtn(wrapper)!.trigger('click')
    await wrapper.vm.$nextTick()

    expect(wrapper.find('.mcp-test-result').text()).toContain('network down')
  })

  it('puts the server list in the shared capped scroll container', () => {
    const wrapper = mountSetting([
      { name: 'alpha', transport: 'stdio', command: 'node' },
      { name: 'beta', transport: 'http', url: 'https://example.invalid/mcp' },
    ])
    const list = wrapper.find('.mcp-list')
    expect(list.exists()).toBe(true)
    expect(list.classes()).toContain('settings-scroll-list')
    expect(list.findAll('.mcp-row')).toHaveLength(2)
    // 添加表单已经收进抽屉，不再占着列表下面那块地方。
    expect(wrapper.find('.mcp-add').exists()).toBe(false)
  })

  it('drops the stored result when the server is removed', async () => {
    // The list is re-read from the server after a save, so the row disappearing
    // is the server's doing; what this test pins is that the RESULT is dropped
    // too. Otherwise re-adding a server with the same name shows the old
    // verdict before it has been probed — a stale green.
    mockRunTests.mockResolvedValue(undefined)
    mockTestResults.value = [{ success: true, message: 'ok' }]

    const wrapper = mountSetting([
      { name: 'alpha', transport: 'stdio', command: 'node' },
      { name: 'beta', transport: 'stdio', command: 'node' },
    ])
    await testBtn(wrapper)!.trigger('click')
    await wrapper.vm.$nextTick()
    expect(wrapper.findAll('.mcp-test-result')).toHaveLength(1)

    const removeBtn = wrapper.findAll('.mcp-row')[0].find('[data-mcp-remove]')
    await removeBtn.trigger('click')
    await wrapper.vm.$nextTick()

    // The save was issued with the remaining server only.
    expect(mockSetServerValue).toHaveBeenCalledWith('mcp.servers', [
      { name: 'beta', transport: 'stdio', command: 'node' },
    ])
  })
})

// ── 工具抽屉跟随设置页签 ──────────────────────────────────────────────────
//
// BottomSheet 是 teleport 到 body 的，所以它不受页签 v-show 的隐藏影响：不绑
// 页签的话，从设置里点开工具抽屉再切到聊天，抽屉还浮在聊天页上。设置里其它
// 抽屉（选择器、主题选择）都走 useTabDrawer('settings')，这里钉住同一个行为。
describe('MCPSetting tools drawer tab binding', () => {
  /** 模拟用户切到某个页签：窄屏只动 currentTab，宽屏还要动左栏页签。 */
  async function goToTab(tab: string) {
    const { onTabSwitch } = await import('@/composables/useTabDrawer')
    const { switchLeftTab } = await import('@/composables/useWideScreenLayout')
    onTabSwitch(tab)
    if (tab !== 'chat') switchLeftTab(tab)
    await flushPromises()
  }

  function openToolsDrawer(wrapper: ReturnType<typeof mountSetting>) {
    const btn = wrapper.find('.mcp-row--builtin').findAll('button')[0]
    expect(btn, '内置行必须有配置工具按钮').toBeTruthy()
    return btn.trigger('click')
  }

  beforeEach(async () => {
    vi.clearAllMocks()
    mockApps.value = []
    // 内置行只在后端报出工具数之后才出现（其它用例不关心它，保持 0）。
    mockMcpTools.totalCount.value = 3
    // 这条行为是窄屏（单列）的：宽屏下切到聊天并不隐藏左栏，设置面板还在屏上，
    // 抽屉本来就该留着。jsdom 的 innerWidth 会让 isWideScreen 为 true，所以显式压到窄屏。
    const { _setWideScreenForTest } = await import('@/composables/useWideScreenLayout')
    _setWideScreenForTest(false)
    await goToTab('settings')
  })

  afterEach(async () => {
    mockMcpTools.totalCount.value = 0
    const { _setWideScreenForTest } = await import('@/composables/useWideScreenLayout')
    _setWideScreenForTest(true)
  })

  it('切到聊天页签时抽屉关掉，不会浮在聊天页上', async () => {
    const wrapper = mountSetting([])
    await flushPromises()
    await openToolsDrawer(wrapper)
    expect(wrapper.findComponent({ name: 'McpToolsDialog' }).props('open')).toBe(true)

    await goToTab('chat')
    expect(wrapper.findComponent({ name: 'McpToolsDialog' }).props('open')).toBe(false)
  })

  it('切回设置页签时不自动弹回来（autoRestore: false）', async () => {
    const wrapper = mountSetting([])
    await flushPromises()
    await openToolsDrawer(wrapper)
    await goToTab('chat')
    await goToTab('settings')
    expect(wrapper.findComponent({ name: 'McpToolsDialog' }).props('open')).toBe(false)
  })
})
