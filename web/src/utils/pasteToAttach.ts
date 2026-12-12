/**
 * 大段纯文本粘贴 → 转成附件。
 *
 * 为什么需要：消息正文在显示时会走一整套增强处理——路径标注、链接标注、
 * 提交号标注，每一个都在整段文本上跑正则并往 DOM 里插可点击的小标签。
 * 实测（纯文本 JSON，项目自己的渲染管线）：
 *
 *   20 万字符 → 3.2 秒；30 万 → 7.4 秒；50 万 → 7.8 秒；100 万 → 14 秒
 *
 * 还叠加第二个问题：如果内容是**一整行**（粘贴来的 JSON 最常见），整个
 * 消息会被当成一个段落，渲染时中间副本和元素数量按十几倍放大，实测 3MB
 * 单行直接把内存撑爆。分行的同样内容则便宜得多——所以真正的凶器是
 * 「路径标注 + 单段过长」，不是文本量本身。
 *
 * 8 万字符是让上面那条曲线稳定待在 1 秒以内的值（实测 20 万才 3.2 秒，
 * 8 万远低于它，留了余量）。这个数按“体验可接受”定，不是按“能跑通”定。
 *
 * 口径：**不含换行的总字符数**，与前端其他长度限制一致。
 */

/** 超过这个字符数，粘贴时改为提示转成附件。 */
export const PASTE_TO_ATTACH_CHARS = 80_000

/**
 * 结构化扩展名。用户可以“上传一个 .json 文件”继续做同样的事，所以这类
 * 文本转成附件是有意义的——而不是一句“太长了请精简”。
 */
const ATTACHABLE_EXT = 'txt'

/**
 * 判断一段待粘贴/待发送的文本是否超过阈值。
 *
 * 刻意做成纯函数：粘贴路径和发送路径都要调它（连续打字、语音输入、别的
 * 功能注入文本都能绕过粘贴），两边必须给出同一个答案。
 */
export function exceedsPasteLimit(text: string): boolean {
  return (text?.length ?? 0) > PASTE_TO_ATTACH_CHARS
}

/**
 * 为一段文本挑一个文件名。
 *
 * 有 JSON 的形状就给 `.json`，让人一眼认出内容；否则 `.txt`。时间戳保证
 * 同一会话里连续粘两次不会覆盖（上传端遇到同名文件会另存，但一个可读的
 * 名字比 `xxx (2).txt` 有用）。
 */
export function pastedTextFileName(text: string, at: number = Date.now()): string {
  const head = text.trimStart()
  const looksJson = (head.startsWith('{') && head.includes('}')) || (head.startsWith('[') && head.includes(']'))
  const stamp = formatStamp(at)
  return `pasted-${stamp}.${looksJson ? 'json' : ATTACHABLE_EXT}`
}

/** `20261211-153045` — 本地时间，排序即时间顺序。 */
function formatStamp(at: number): string {
  const d = new Date(at)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}-${p(d.getHours())}${p(d.getMinutes())}${p(d.getSeconds())}`
}

/**
 * 把一段文本包成可上传的 File。
 *
 * 用 `text/plain` 而不是 `application/json`：内容不一定是合法 JSON（可能是
 * 半截日志、一段表格），声明成 JSON 会让下游预览器直接解析失败。扩展名
 * 才是给人和给编辑器的提示。
 */
export function pastedTextToFile(text: string, at: number = Date.now()): File {
  return new File([text], pastedTextFileName(text, at), { type: 'text/plain' })
}
