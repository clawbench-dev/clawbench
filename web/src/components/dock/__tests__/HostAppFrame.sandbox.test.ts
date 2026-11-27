import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * 应用 iframe 的沙箱底线。
 *
 * `allow-same-origin` 会让页面与主站同源：读得到登录态、发得出任意请求。
 * 现有那些预览组件（文件预览、drawio、excalidraw）全都带它，因为它们展示的
 * 是用户自己的文件；应用则不一样——它是"可能被别人写、可能被别人用"的东西。
 *
 * 这条测试钉的是**不允许有人图省事把它加回来**。以后若真的需要放宽，必须先
 * 改这条测试，而改测试会让人看见"我在放宽什么"。
 */
const FRAME = resolve(__dirname, '../../dock/HostAppFrame.vue')

describe('HostAppFrame 沙箱', () => {
  const source = readFileSync(FRAME, 'utf-8')

  it('iframe 上不允许出现 allow-same-origin', () => {
    const iframeTag = source.slice(source.indexOf('<iframe'), source.indexOf('/>', source.indexOf('<iframe')))
    expect(iframeTag).not.toContain('allow-same-origin')
  })

  it('必须允许脚本，否则应用页面动不了', () => {
    const iframeTag = source.slice(source.indexOf('<iframe'), source.indexOf('/>', source.indexOf('<iframe')))
    expect(iframeTag).toContain('allow-scripts')
  })

  it('不允许弹窗：开了它，应用就能把 opener 交给外站页面', () => {
    // 外站页面经 opener 发回的 postMessage，其 `source` 同样是这个 iframe 的
    // 窗口，父侧按窗口身份认人的校验便形同虚设。
    const iframeTag = source.slice(source.indexOf('<iframe'), source.indexOf('/>', source.indexOf('<iframe')))
    expect(iframeTag).not.toContain('allow-popups')
  })

  it('页面地址走平台转发，不直连应用端口', () => {
    expect(source).toContain('hostAppURL')
    // 应用端口只在本机，浏览器不该知道它。
    expect(source).not.toMatch(/127\.0\.0\.1:\d+|localhost:\d+/)
  })
})
