import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import AgentKBDrawer from '@/components/settings/AgentKBDrawer.vue'

const messages = {
  settings: {
    items: {
      kbAgentSection: '知识库',
      kbAgentDrawerDesc: '勾选这个智能体能访问哪些知识库',
      kbAgentSearchPlaceholder: '搜索知识库名称…',
      kbAgentNoneMatch: '没有匹配「{query}」的知识库。',
      kbAgentCount: '已勾选 {selected} / {total} 个知识库',
      kbAgentScopeGlobal: '全局库',
      kbAgentScopeProject: '当前项目库',
      kbAgentDocCount: '{count} 个文件',
      kbAgentNewAutoHint: '以后新建的知识库会自动对所有智能体生效',
      kbAgentNoProjectHint: '项目知识库需要先选项目',
      kbAgentError: '保存失败：{message}',
      capFilterAll: '全部',
    },
  },
  common: { done: '完成' },
}

function makeI18n() {
  return createI18n({
    legacy: false,
    locale: 'zh',
    messages: { zh: messages },
  })
}

const ROWS = [
  { id: 1, name: '产品手册', scope: 'global', doc_count: 12, selected: true },
  { id: 2, name: '项目资料', scope: 'project', doc_count: 3, selected: false },
]

function mountDrawer(props: Record<string, unknown> = {}) {
  return mount(AgentKBDrawer, {
    props: {
      open: true,
      rows: ROWS,
      projectPath: '/proj',
      loaded: true,
      loading: false,
      saving: false,
      error: '',
      selectedCount: 1,
      ...props,
    },
    global: { plugins: [makeI18n()], stubs: { Teleport: true } },
  })
}

describe('AgentKBDrawer', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('renders one row per knowledge base with its scope badge', () => {
    const w = mountDrawer()
    expect(w.text()).toContain('产品手册')
    expect(w.text()).toContain('项目资料')
    expect(w.text()).toContain('全局库')
    expect(w.text()).toContain('当前项目库')
  })

  it('reflects the server-computed selected state on the checkbox', () => {
    const w = mountDrawer()
    const boxes = w.findAll('input[type="checkbox"]')
    expect(boxes.length).toBe(2)
    expect((boxes[0].element as HTMLInputElement).checked).toBe(true)
    expect((boxes[1].element as HTMLInputElement).checked).toBe(false)
  })

  it('emits toggle with the collection id when a row is ticked', async () => {
    const w = mountDrawer()
    const boxes = w.findAll('input[type="checkbox"]')
    await boxes[1].setValue(true)
    expect(w.emitted('toggle')).toBeTruthy()
    expect(w.emitted('toggle')![0]).toEqual([2, true])
  })

  it('emits bulk with every visible collection id on select-all', async () => {
    const w = mountDrawer()
    const selectAll = w.find('[data-action="select-visible"]')
    expect(selectAll.exists()).toBe(true)
    await selectAll.trigger('click')
    expect(w.emitted('bulk')).toBeTruthy()
    expect(w.emitted('bulk')![0]).toEqual([[1, 2], true])
  })

  it('says so when there is no project (project collections are absent)', () => {
    const w = mountDrawer({ projectPath: '', rows: [] })
    expect(w.text()).toContain('项目知识库需要先选项目')
  })

  it('shows the "new collections auto-apply" hint', () => {
    const w = mountDrawer()
    expect(w.text()).toContain('以后新建的知识库会自动对所有智能体生效')
  })
})
