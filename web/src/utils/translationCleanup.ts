/**
 * 去掉模型偶尔加的一句「我在做什么」的话。
 *
 * On a very short input (a page-header fragment) the model sometimes answers
 * with "将上述文本翻译成简体中文。" as an extra line, despite the prompt
 * forbidding it. The line can land anywhere, so every short line that talks
 * about the task is dropped. Sits in its own module because FileViewer's
 * <script setup> cannot export, and the reading rail is not the only future
 * caller (mail, the issue view — every text-translation surface shows this).
 */

/** A line that describes the task instead of translating. */
const PREAMBLE_RE = /^(请|将|把|以下|上述)?.*(翻译|译成|译为|翻译成|转换为).{0,24}(中文|英文|简体|繁体|语言|Chinese|English)/

export function stripModelPreamble(zh: string): string {
    const lines = zh.split(/\n/)
    if (lines.length < 2) return zh.trim()
    const out = lines.filter((line: string) => {
        const t = line.trim()
        if (!t) return false
        return !(PREAMBLE_RE.test(t) && t.length < 80)
    })
    return (out.length ? out.join('\n') : zh).trim()
}
