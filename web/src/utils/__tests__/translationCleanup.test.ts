import { describe, expect, it } from 'vitest'
import { stripModelPreamble } from '../translationCleanup'

// On very short inputs (a page-header fragment) the model sometimes adds a
// "将上述文本翻译成简体中文。" line despite the prompt forbidding it. The
// translation surfaces must not show it: it is the model talking about the
// task, not the translation.
describe('stripModelPreamble', () => {
    it('drops a stray task-describing line wherever it lands', () => {
        expect(stripModelPreamble('在提供适当署名的情况下，Google 特此授予许可\n将上述文本翻译成简体中文。'))
            .toBe('在提供适当署名的情况下，Google 特此授予许可')
        expect(stripModelPreamble('将上述文本翻译成简体中文。\n正文内容'))
            .toBe('正文内容')
    })

    it('keeps a translation that mentions 翻译 as part of its content', () => {
        const text = '机器翻译的质量在近年来显著提升，尤其是神经翻译模型。'
        expect(stripModelPreamble(text)).toBe(text)
    })

    it('passes through a single-line translation unchanged', () => {
        expect(stripModelPreamble('注意力就是你所需要的一切')).toBe('注意力就是你所需要的一切')
    })

    it('never returns an empty string when every line looked like a preamble', () => {
        // 全是「客套话」时保留原文，宁可留着那句也不要变成空白
        const zh = '将上述文本翻译成简体中文。\n请将以下内容译成中文。'
        expect(stripModelPreamble(zh)).toBe(zh)
    })
})
