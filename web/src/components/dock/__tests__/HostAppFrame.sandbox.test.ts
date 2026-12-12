import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * 应用页面的运行方式。
 *
 * 这条测试以前钉的是"iframe 上不许加 allow-same-origin"。应用改成同页渲染之后，
 * iframe 与它的沙箱属性都不存在了——那条约束不再是约束。
 *
 * 现在要钉的是**同页渲染的代价必须被写下来、兜底必须留着**：
 * 拆掉跨源隔断换来了页面能同源发请求，也换来了"一个应用坏了会影响整个界面"。
 * 后者只在有兜底时才可接受。
 */
const FRAME = resolve(__dirname, '../../dock/HostAppFrame.vue')

describe('HostAppFrame 运行方式', () => {
  const source = readFileSync(FRAME, 'utf-8')

  it('页面同页挂载，不再用 iframe', () => {
    // 留着 iframe 会让"统一渲染方式"只统一一半：两套挂载路径就还是两套。
    expect(source).not.toContain('<iframe')
  })

  it('页面地址走平台，不直连应用端口', () => {
    expect(source).toContain('hostAppURL')
    expect(source).not.toMatch(/127\.0\.0\.1:\d+|localhost:\d+/)
  })

  it('挂载失败要有兜底：不能让整个界面白掉', () => {
    // 这条只做"结构存在"的粗查——真正的行为断言在
    // HostAppFrame.brokenAndInject.test.ts 的「页面挂不出来的兜底」里：
    // 那些用例会真的让 fetch 失败，然后断言屏幕上出现了提示和重试按钮。
    //
    // 为什么两条都要：只查源码字符串挡不住"变量赋值了但模板没渲染"——
    // 这个 bug 真实发生过一次，当时这条字符串断言照样是绿的。
    expect(source).toContain('mountError')
    expect(source).toMatch(/v-if="[^"]*mountError/)
  })

  it('注入的样式与脚本必须能被收回去', () => {
    // 同页渲染要往文档里插节点，卸载时不收就会越积越多（换应用、重建都插一遍）。
    expect(source).toContain('clearInjectedNodes')
  })

  it('代价要写在代码里，别让后来人以为是遗漏', () => {
    // 这是文档性断言（查注释里的词），故意保留：拆掉隔离的代价必须有记录，
    // 否则下一个人会以为"既然能同页，那就是没问题"。
    expect(source).toContain('卡死')
    expect(source).toContain('白屏')
    expect(source).toContain('登录态')
  })
})
