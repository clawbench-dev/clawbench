import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import zh from '@/i18n/locales/zh'
import en from '@/i18n/locales/en'
import WorkProgress from '../WorkProgress.vue'

const i18n = createI18n({ legacy: false, locale: 'zh', messages: { zh, en } })

function mountProgress(props: Record<string, unknown>) {
  return mount(WorkProgress, { props: props as never, global: { plugins: [i18n] } })
}

describe('WorkProgress', () => {
  it('空闲时显示「已整理 x / y」和还剩多少，条走整体百分比', () => {
    const w = mountProgress({ pending: 8, improved: 12, countsKnown: true, progress: null })
    expect(w.find('[data-work-progress]').exists()).toBe(true)
    expect(w.text()).toContain('已整理 12 / 20')
    expect(w.text()).toContain('还有 8 个会话待整理')
    // 12 / 20 = 60%
    expect(w.find('.si-progress__fill').attributes('style')).toContain('width: 60%')
  })

  it('跑着的那一轮盖过整体进度：文字换「正在整理 done / total」，条走这一轮', () => {
    const w = mountProgress({
      pending: 8,
      improved: 12,
      countsKnown: true,
      progress: { total: 12, done: 3 },
    })
    expect(w.text()).toContain('正在整理 3 / 12')
    expect(w.find('.si-progress__fill').attributes('style')).toContain('width: 25%')
    // 「还剩多少」那一行照旧在：跑着的时候用户更想知道还剩多少。
    expect(w.text()).toContain('还有 8 个会话待整理')
  })

  it('都整理完了说「全部整理完了」，不显示一个空荡荡的 0', () => {
    const w = mountProgress({ pending: 0, improved: 5, countsKnown: true, progress: null })
    expect(w.text()).toContain('已整理 5 / 5')
    expect(w.text()).toContain('全部整理完了')
    expect(w.text()).not.toContain('待整理')
  })

  it('计数读不到时整块不画（不显示假的 0）', () => {
    const w = mountProgress({ pending: 0, improved: 0, countsKnown: false, progress: null })
    expect(w.find('[data-work-progress]').exists()).toBe(false)
  })

  it('一条会话都没有、也没在跑时整块不画', () => {
    const w = mountProgress({ pending: 0, improved: 0, countsKnown: true, progress: null })
    expect(w.find('[data-work-progress]').exists()).toBe(false)
  })

  it('进度条带无障碍语义：role=progressbar + aria-valuenow', () => {
    const w = mountProgress({ pending: 4, improved: 4, countsKnown: true, progress: null })
    const bar = w.find('[role="progressbar"]')
    expect(bar.exists()).toBe(true)
    expect(bar.attributes('aria-valuenow')).toBe('50')
    expect(bar.attributes('aria-label')).toBeTruthy()
  })

  it('数字不会超过 100%（服务端计数抖动时也不能画出去）', () => {
    const w = mountProgress({ pending: 0, improved: 5, countsKnown: true, progress: { total: 5, done: 9 } })
    expect(w.find('.si-progress__fill').attributes('style')).toContain('width: 100%')
  })
})
