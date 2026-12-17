import { describe, expect, it } from 'vitest'
import { StreamSpeechSegmenter, STREAM_SPEECH_MAX_CHARS, STREAM_SPEECH_MIN_CHARS } from '@/utils/streamSpeech'

/** 逐段喂进去，最后 flush，得到全部要朗读的段落。 */
function collect(chunks: string[]): string[] {
  const seg = new StreamSpeechSegmenter()
  const out: string[] = []
  for (const c of chunks) out.push(...seg.feed(c))
  out.push(...seg.flush())
  return out
}

describe('StreamSpeechSegmenter', () => {
  it('读正文，把成句的部分切成段', () => {
    const long = '这是一句足够长的说明文字，用来让第一段达到可以朗读的长度门槛。'
    const out = collect([long + '\n', '第二段也是正文。\n'])
    expect(out.length).toBeGreaterThanOrEqual(1)
    expect(out[0]).toContain('这是一句足够长的说明文字')
    expect(out.join('')).toContain('第二段也是正文')
  })

  it('把围栏代码块整块跳过，不念代码', () => {
    const text = [
      '先说明一下这个函数的作用和它的输入输出。',
      '```go',
      'func main() { fmt.Println("hello") }',
      '```',
      '改完之后行为保持不变。',
      '',
    ].join('\n')
    const out = collect([text])
    const joined = out.join('\n')
    expect(joined).toContain('先说明一下这个函数的作用')
    expect(joined).toContain('改完之后行为保持不变')
    expect(joined).not.toContain('fmt.Println')
    expect(joined).not.toContain('```')
  })

  it('没闭合的围栏代码块也不念（流式截断会只给一半）', () => {
    const out = collect(['前面的话说完了。\n', '```python\nprint("still streaming"'])
    const joined = out.join('\n')
    expect(joined).toContain('前面的话说完了')
    expect(joined).not.toContain('print(')
  })

  it('跳过表格行与公式块', () => {
    const out = collect([
      '下面这张表列出各个字段的含义与取值。\n',
      '| 字段 | 含义 |\n',
      '| --- | --- |\n',
      '| a | 甲 |\n',
      '$$\n',
      'x^2 + y^2 = z^2\n',
      '$$\n',
      '公式后面还有一句结论。\n',
    ])
    const joined = out.join('\n')
    expect(joined).toContain('各个字段的含义')
    expect(joined).toContain('公式后面还有一句结论')
    expect(joined).not.toContain('|')
    expect(joined).not.toContain('x^2')
  })

  it('不把一句话切成两半：句末标点处才切', () => {
    const seg = new StreamSpeechSegmenter()
    const out = seg.feed('前半句还没有说完')
    expect(out).toEqual([])
    const more = seg.feed('，接着往后说，然后这一句终于结束了。')
    // 长度不到门槛，仍攒着不切
    expect(more).toEqual([])
    const rest = seg.flush()
    expect(rest.join('')).toBe('前半句还没有说完，接着往后说，然后这一句终于结束了。')
  })

  it('超长没有标点也能读出去（不无限憋着）', () => {
    const seg = new StreamSpeechSegmenter()
    const chunk = '很长一段没有标点的文字'.repeat(Math.ceil(STREAM_SPEECH_MAX_CHARS / 4))
    const out = seg.feed(chunk + '\n')
    expect(out.length).toBeGreaterThan(0)
    expect(out.join('').length).toBeLessThan(chunk.length + 10)
  })

  it('增量是逐字喂的也能凑出整段', () => {
    const text = '这是一句足够长的说明文字，用来让第一段达到可以朗读的长度门槛。\n'
    const seg = new StreamSpeechSegmenter()
    const out: string[] = []
    for (const ch of text) out.push(...seg.feed(ch))
    out.push(...seg.flush())
    expect(out.join('').replace(/\s+/g, '')).toBe(text.replace(/\s+/g, ''))
  })

  it('英文句号只在后面跟空白时才算句末（不切开文件名和小数）', () => {
    const seg = new StreamSpeechSegmenter()
    const out = seg.feed('打开 web/src/utils/streamSpeech.ts 这个文件，版本是 1.2.3。')
    expect(out).toEqual([])
    expect(seg.flush().join('')).toContain('1.2.3')
  })

  it('阈值导出与行为一致（短文本不切）', () => {
    const seg = new StreamSpeechSegmenter()
    const short = '短句。'
    expect(short.length).toBeLessThan(STREAM_SPEECH_MIN_CHARS)
    expect(seg.feed(short)).toEqual([])
    expect(seg.flush()).toEqual(['短句。'])
  })
})
