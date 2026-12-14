import { test, expect } from '../fixtures'
import { mkdtempSync, mkdirSync, rmSync } from 'fs'
import { join } from 'path'
import { tmpdir } from 'os'

/**
 * 回归：切换项目 → 浏览 → 一层层点进很深的子目录后，弹窗顶部那行路径必须自动
 * 滚到最右，让当前目录（路径末尾）落在弹窗里。
 *
 * 为什么放 E2E：这个毛病本质是「真实内容宽度超过弹窗宽度」，而 jsdom 不做布局、
 * 宽度恒为 0，单元测试只能伪造几何。真浏览器能量出真实宽度，才验证得了实际效果。
 */

const DEPTH = 14
const LAST = `level-${String(DEPTH).padStart(2, '0')}`

test.describe('项目选择弹窗：长路径自动滚到末尾', () => {
  let baseDir = ''
  let deepDir = ''

  test.beforeAll(() => {
    // 在系统临时目录下造一条足够深的目录链，确保路径总宽度超过弹窗宽度。
    // 不放仓库根：那里不在 .gitignore 里，测试被中断时残留目录会弄脏工作区；
    // 浏览接口按根路径校验（Unix 为 /，Windows 为盘符），临时目录同样可访问。
    baseDir = mkdtempSync(join(tmpdir(), 'clawbench-breadcrumb-scroll-'))
    const parts: string[] = []
    for (let i = 1; i <= DEPTH; i++) parts.push(`level-${String(i).padStart(2, '0')}`)
    deepDir = join(baseDir, ...parts)
    mkdirSync(deepDir, { recursive: true })
  })

  test.afterAll(() => {
    if (baseDir) {
      try { rmSync(baseDir, { recursive: true, force: true }) } catch { /* best effort */ }
    }
  })

  test('进入深层子目录后，当前目录在视野内且路径贴到最右', async ({ page }) => {
    // 打开「切换项目」下拉 → 点「浏览...」
    await page.locator('.project-switch-btn').click()
    const browse = page
      .locator('.app-menu .app-menu-item.other-item:visible')
      .filter({ hasText: /Browse|浏览/ })
      .first()
    await expect(browse).toBeVisible({ timeout: 10000 })
    await browse.click()

    const nav = page.locator('.dialog-nav')
    await expect(nav).toBeVisible({ timeout: 10000 })

    // 用「跳转」直接落到很深的目标目录，省去一层层点（那本身不是本用例的重点）
    await nav.locator('.jump-btn').click()
    await page.locator('.jump-path-input').fill(deepDir)
    await page.locator('.jump-path-input').press('Enter')

    const bar = page.locator('.dialog-nav .dir-breadcrumb')
    await expect(bar.locator('.crumb.current')).toHaveText(LAST, { timeout: 10000 })

    // 前提：路径确实比弹窗宽，否则本用例证明不了任何事
    const overflows = await bar.evaluate((el) => el.scrollWidth > el.clientWidth + 10)
    expect(overflows).toBe(true)

    // 修复点：视口自动贴到最右（允许 2px 的亚像素误差）
    await expect
      .poll(
        () => bar.evaluate((el) => Math.abs(el.scrollWidth - el.clientWidth - el.scrollLeft)),
        { timeout: 5000, message: '面包屑应自动滚到最右，露出路径末尾' },
      )
      .toBeLessThanOrEqual(2)

    // 用户真正在意的：当前目录那一段真的落在弹窗可见范围内
    const currentInView = await bar.evaluate((el) => {
      const cur = el.querySelector('.crumb.current') as HTMLElement | null
      if (!cur) return false
      const r = cur.getBoundingClientRect()
      const c = el.getBoundingClientRect()
      return r.right <= c.right + 1 && r.left >= c.left - 1
    })
    expect(currentInView).toBe(true)
  })
})
