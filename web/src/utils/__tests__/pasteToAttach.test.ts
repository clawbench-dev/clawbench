import { describe, expect, it } from 'vitest'
import {
  PASTE_TO_ATTACH_CHARS,
  exceedsPasteLimit,
  pastedTextFileName,
  pastedTextToFile,
} from '@/utils/pasteToAttach'

/**
 * 大段文本转附件的门槛。
 *
 * 这些测试钉的是三件事：门槛的边界在哪、文件名是否可读且不重名、以及
 * 转出来的 File 能不能走现有上传通道。它们也是粘贴路径和发送路径共用
 * 同一个判断函数的保证——两边各写一份阈值就会漂。
 */

describe('exceedsPasteLimit', () => {
  it('正好等于阈值时不触发（边界取闭区间，避免临界值来回抖）', () => {
    expect(exceedsPasteLimit('a'.repeat(PASTE_TO_ATTACH_CHARS))).toBe(false)
  })

  it('超过一个字符就触发', () => {
    expect(exceedsPasteLimit('a'.repeat(PASTE_TO_ATTACH_CHARS + 1))).toBe(true)
  })

  it('空字符串和短文本不触发', () => {
    expect(exceedsPasteLimit('')).toBe(false)
    expect(exceedsPasteLimit('一段普通的话')).toBe(false)
  })

  it('按不含换行的总长度算：几万行的 JSON 一样会被判定', () => {
    const json = '  "field": "value",\n'.repeat(PASTE_TO_ATTACH_CHARS / 10)
    expect(exceedsPasteLimit(json)).toBe(true)
  })
})

describe('pastedTextFileName', () => {
  const at = new Date(2026, 11, 11, 15, 30, 45).getTime()

  it('JSON 形状给 .json 扩展名', () => {
    expect(pastedTextFileName('{"a":1}', at)).toBe('pasted-20261211-153045.json')
  })

  it('数组形状也算 JSON', () => {
    expect(pastedTextFileName('[1,2,3]', at)).toBe('pasted-20261211-153045.json')
  })

  it('普通文本给 .txt', () => {
    expect(pastedTextFileName('一段日志内容', at)).toBe('pasted-20261211-153045.txt')
  })

  it('开头有空白也能认出 JSON（粘贴常常带前导换行）', () => {
    expect(pastedTextFileName('\n\n  {"a":1}', at)).toBe('pasted-20261211-153045.json')
  })

  it('时间戳精确到秒，不同时刻不会撞名', () => {
    const later = at + 1000
    expect(pastedTextFileName('x', at)).not.toBe(pastedTextFileName('x', later))
  })
})

describe('pastedTextToFile', () => {
  it('内容和原文本逐字一致', async () => {
    const text = '{"k":"v"}'.repeat(1000)
    const file = pastedTextToFile(text)
    expect(await file.text()).toBe(text)
  })

  it('声明为 text/plain：内容不一定是合法 JSON，不能骗下游预览器', () => {
    expect(pastedTextToFile('{"a":1}').type).toBe('text/plain')
  })

  it('文件名带扩展名（上传端要求非空扩展名）', () => {
    expect(pastedTextToFile('随便一段话').name).toMatch(/\.[a-z]+$/)
  })
})
