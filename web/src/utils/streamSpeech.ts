/**
 * StreamSpeechSegmenter — 把「还在流式输出」的回复切成可以马上朗读的小段。
 *
 * 老模式（输出完毕后朗读）读的是整篇回复的 AI 摘要：摘要需要全文，所以只能等
 * 这轮结束。新模式（输出过程中朗读）不做摘要，只要把读不出来的东西去掉就能念，
 * 因此可以边输出边读。这个模块负责这件事的前半段：把不断追加的增量文字切成
 * 「一整句、长度合适、不含代码块/表格」的小段。
 *
 * 三条约束：
 *
 *  1. **只往前推进**。文字是 append-only 的增量流，模块自己攒 raw/prose 缓冲，
 *     每次 feed 只处理新到的那一点，所以每来一个增量是 O(1) 的。
 *  2. **代码块与表格整块跳过**。围栏代码块（```）和表格行（|）由这里挡掉，
 *     不让它们进 TTS —— 服务端 StripMarkdown 也会剥，但它拿到的是「半截」文本，
 *     一段从代码块中间开始的文本没有开围栏可配对，代码会被当成正文念出来。
 *  3. **句子边界才切**。切在半句话上，听众听到的是断句。所以只在句末标点
 *     （。！？；… 换行，以及后跟空白的英文句号）处切；实在等不到标点（长句、
 *     没有标点的列表）才退到逗号/空白处，避免一句话憋很久不读。
 *
 * 叶子模块：不 import 任何东西，方便单测。
 */

/** 一段至少要这么长才值得切出去读（太短的句子会让 TTS 请求变得很碎）。 */
export const STREAM_SPEECH_MIN_CHARS = 60

/** 到这么长还没等到句末标点，就退一步在逗号/空白处切。 */
export const STREAM_SPEECH_MAX_CHARS = 220

/** 句末标点（换行也算：一段结束就是一个自然的停顿）。 */
const SENTENCE_END = '。！？；…!?;'

/** 长句兜底时的可切点：逗号与空白。 */
const SOFT_BREAK = '，,、 '

export class StreamSpeechSegmenter {
  /** 还没处理完的原始文字（当前未换行的那一行，以及被切剩下的部分）。 */
  private raw = ''
  /** 已经攒下、还没读出去的正文。 */
  private prose = ''
  private inFence = false
  private inMath = false
  /** true = raw 是上一行没处理完的后半截（不要当行首判定围栏）。 */
  private midLine = false

  /**
   * 喂一个增量，返回这次可以立刻读出去的段落（可能为空数组）。
   */
  feed(delta: string): string[] {
    if (!delta) return []
    this.raw += delta
    const out: string[] = []

    // 完整行：围栏/公式块的开合与表格行都在这里判定。
    let nl = this.raw.indexOf('\n')
    while (nl >= 0) {
      const line = this.raw.slice(0, nl)
      this.raw = this.raw.slice(nl + 1)
      this.consumeLine(line, true)
      this.midLine = false
      nl = this.raw.indexOf('\n')
    }

    this.drainProse(out)
    this.consumeTail(out)
    return out
  }

  /**
   * 本轮结束：把还没读出去的尾巴也交出来（调用方读完就不再有下一次 feed）。
   */
  flush(): string[] {
    const out: string[] = []
    if (this.raw) {
      this.consumeLine(this.raw, true)
      this.raw = ''
    }
    this.drainProse(out)
    const rest = this.prose.trim()
    if (rest) out.push(rest)
    this.prose = ''
    return out
  }

  /** 处理一整行（complete=false 时是还没换行的半截行）。 */
  private consumeLine(line: string, complete: boolean) {
    if (!this.midLine) {
      const head = line.trimStart()
      if (head.startsWith('```')) {
        this.inFence = !this.inFence
        return
      }
      if (head.startsWith('$$')) {
        this.inMath = !this.inMath
        return
      }
      // 代码块 / 公式块里的内容一律不读；表格行（以 | 开头）整行跳过。
      if (this.inFence || this.inMath) return
      if (head.startsWith('|')) return
    } else if (this.inFence || this.inMath) {
      return
    }
    this.prose += complete ? line + '\n' : line
  }

  /**
   * 处理未换行的那半截行。
   *
   * 只有两种情况下会消费它：整行都在代码块/公式块里（那它一定是代码），或者
   * 它攒够了一句可以切出去的话。其余情况原样留着等下一个增量 —— 半截行可能
   * 就是「```」的开头，提前消费会把围栏判定弄错。
   */
  private consumeTail(out: string[]) {
    if (!this.raw) return
    if (this.inFence || this.inMath) {
      this.raw = ''
      this.midLine = true
      return
    }
    if (!this.midLine) {
      const head = this.raw.trimStart()
      if (head === '' || head.startsWith('```') || head.startsWith('$$') || head.startsWith('|')) return
    }

    const combined = this.prose + this.raw
    const cut = this.findCut(combined)
    if (cut < 0) return
    out.push(combined.slice(0, cut + 1).trim())

    const fromRaw = cut + 1 - this.prose.length
    if (fromRaw >= 0) {
      this.prose = ''
      this.raw = this.raw.slice(fromRaw)
    } else {
      this.prose = this.prose.slice(cut + 1)
    }
    this.midLine = true
  }

  /** 把 prose 里已经成句的部分切出去。 */
  private drainProse(out: string[]) {
    for (;;) {
      const cut = this.findCut(this.prose)
      if (cut < 0) return
      const seg = this.prose.slice(0, cut + 1).trim()
      this.prose = this.prose.slice(cut + 1)
      if (seg) out.push(seg)
    }
  }

  /**
   * 找切点：优先最后一个句末标点（这样一句话不会读成两半），但它前面得够长；
   * 不够长就退到「整段已经很长」时的第一个标点/软换行处。
   */
  private findCut(text: string): number {
    let firstEnd = -1
    let lastEnd = -1
    let soft = -1
    for (let i = 0; i < text.length; i++) {
      const ch = text[i]
      if (this.isSentenceEnd(text, i)) {
        if (firstEnd < 0) firstEnd = i
        lastEnd = i
      } else if (SOFT_BREAK.includes(ch)) {
        soft = i
      }
    }
    if (lastEnd >= 0 && text.slice(0, lastEnd + 1).trim().length >= STREAM_SPEECH_MIN_CHARS) return lastEnd
    if (text.trim().length >= STREAM_SPEECH_MAX_CHARS) {
      // 等不到句末标点（长句 / 无标点列表）：退到最后一个软切点，实在没有就切在末尾。
      if (lastEnd >= 0) return lastEnd
      if (soft >= 0) return soft
      return text.length - 1
    }
    return -1
  }

  private isSentenceEnd(text: string, i: number): boolean {
    const ch = text[i]
    if (ch === '\n') return true
    if (SENTENCE_END.includes(ch)) return true
    // 英文句号只在其后已经是空白时才算句末 —— 否则会切开小数、文件名、版本号。
    if (ch === '.') return i + 1 < text.length && /\s/.test(text[i + 1])
    return false
  }
}
