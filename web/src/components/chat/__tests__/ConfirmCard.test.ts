import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import ConfirmCard from '@/components/chat/ConfirmCard.vue'
import type { PendingCard } from '@/composables/useCardPending'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      cardConfirm: {
        countdown: '{seconds} 秒后自动取消',
        expired: '已超时，操作已取消',
        irreversible: '此操作不可撤销',
        notDelivered: '确认没送达，操作已取消',
      },
    },
  },
})

function card(detail: string): PendingCard {
  return {
    cardId: 'c1',
    tag: 'confirm',
    title: '新建技能',
    detail,
    data: {
      title: '新建技能',
      detail,
      options: [
        { id: 'allow', label: '允许', kind: 'allow_once' },
        { id: 'deny', label: '拒绝', kind: 'reject_once' },
      ],
    },
  }
}

function mountCard(detail: string) {
  return mount(ConfirmCard, {
    props: { card: card(detail) },
    global: { plugins: [i18n] },
  })
}

// 确认卡正文是 AI 输出的 Markdown（技能正文、记忆内容…），必须按 Markdown 渲染，
// 而不是把 `##`、`-`、反引号当字面字符显示。
describe('ConfirmCard — Markdown 正文', () => {
  it('renders the detail as Markdown (headings, lists, code)', () => {
    const md = '## 适用\n\n- 改界面时\n- 写测试时\n\n用 `npm run build` 构建。'
    const w = mountCard(md)
    const body = w.find('.confirm-card__detail')
    expect(body.exists()).toBe(true)
    expect(body.classes()).toContain('markdown-body')
    expect(body.find('h2').text()).toBe('适用')
    expect(body.findAll('li').map((li) => li.text())).toEqual(['改界面时', '写测试时'])
    expect(body.find('code').text()).toBe('npm run build')
    // Raw markdown markers must not leak into the rendered text.
    expect(body.text()).not.toContain('##')
    expect(body.text()).not.toContain('`')
  })

  it('turns a single newline into a line break (field-per-line detail)', () => {
    // 后端把「简介：…」「正文：…」拼成单换行的字段行；不转 <br> 会糊成一段。
    const w = mountCard('简介：Ship it.\n正文：\n\n## 步骤')
    const body = w.find('.confirm-card__detail')
    expect(body.html()).toContain('<br>')
    expect(body.find('h2').text()).toBe('步骤')
  })

  it('sanitizes the rendered HTML (AI-authored text)', () => {
    const w = mountCard('<img src=x onerror="alert(1)">\n\n<script>alert(2)</script>')
    const html = w.find('.confirm-card__detail').html()
    expect(html).not.toContain('onerror')
    expect(html).not.toContain('<script')
  })

  it('does not render the body element when detail is empty', () => {
    const w = mount(ConfirmCard, {
      props: { card: { ...card(''), detail: '' } },
      global: { plugins: [i18n] },
    })
    expect(w.find('.confirm-card__detail').exists()).toBe(false)
  })
})

// 打开这张卡的人要点「允许」之前先看清内容——正文不能因为超长被截断。
describe('ConfirmCard — 完整正文', () => {
  it('renders a long skill body in full (no 200-rune cut)', () => {
    const long = `${'一节正文。'.repeat(60)}\n\n## 尾部\n\n最后一行。`
    expect(long.length).toBeGreaterThan(200)
    const w = mountCard(long)
    const body = w.find('.confirm-card__detail')
    expect(body.find('h2').text()).toBe('尾部')
    expect(body.text()).toContain('最后一行。')
    expect(body.text()).not.toContain('…')
  })
})
