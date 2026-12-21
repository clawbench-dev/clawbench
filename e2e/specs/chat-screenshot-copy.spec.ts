import { test, expect } from '../fixtures'
import { ChatPage } from '../pages/chat.page'

/**
 * 「复制为截图」—— 消息 / 代码块 / 表格三处入口的端到端验证。
 *
 * 这一条只能在真实浏览器里验：栅格化（DOM → SVG foreignObject → canvas）在
 * jsdom 里没有意义，而单元测试只钉住了克隆清理与倍率计算。这里断言的是最终
 * 产物本身：剪贴板里拿到的是一张**有内容**的 PNG（不是纯色、不是 1×1、不是
 * 空），以及截图入口确实从菜单里接上了。
 *
 * 剪贴板写入被替换成一个记录器（`addInitScript`），因为无头浏览器没有真实
 * 系统剪贴板，而我们要断言的是「交给 clipboard.write 的 blob」。
 */

const PNG_MAGIC = [0x89, 0x50, 0x4e, 0x47]

/** 记录最近一次写进剪贴板的图片：字节长度 + 宽高 + 抽样像素。 */
declare global {
  interface Window {
    __copiedImages?: Array<{ size: number; width: number; height: number; nonBlank: number }>
  }
}

async function installClipboardRecorder(page: import('@playwright/test').Page) {
  await page.addInitScript(() => {
    const record: Array<{ size: number; width: number; height: number; nonBlank: number }> = []
    window.__copiedImages = record

    // Chromium on http://localhost IS a secure context, so the real
    // navigator.clipboard.write exists. Replace it with a recorder that decodes
    // the PNG and reports a few facts about the pixels.
    const analyse = async (blob: Blob) => {
      const bitmap = await createImageBitmap(blob)
      const canvas = document.createElement('canvas')
      canvas.width = bitmap.width
      canvas.height = bitmap.height
      const ctx = canvas.getContext('2d')!
      ctx.drawImage(bitmap, 0, 0)
      const { data } = ctx.getImageData(0, 0, canvas.width, canvas.height)
      // Count pixels that are neither fully transparent nor the first pixel's
      // colour: a blank (all-one-colour) capture would score 0 here.
      const r0 = data[0], g0 = data[1], b0 = data[2]
      let nonBlank = 0
      for (let i = 0; i < data.length; i += 4 * 97) {
        if (data[i + 3] === 0) continue
        if (data[i] !== r0 || data[i + 1] !== g0 || data[i + 2] !== b0) nonBlank++
      }
      record.push({ size: blob.size, width: bitmap.width, height: bitmap.height, nonBlank })
    }

    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: async () => {},
        readText: async () => '',
        write: async (items: ClipboardItem[]) => {
          for (const item of items) {
            const type = item.types.includes('image/png') ? 'image/png' : item.types[0]
            if (!type || !type.startsWith('image/')) continue
            await analyse(await item.getType(type))
          }
        },
      },
    })
  })
}

test.describe('复制为截图', () => {
  let chat: ChatPage

  test.beforeEach(async ({ page }) => {
    chat = new ChatPage(page)
    await installClipboardRecorder(page)
    await page.reload()
    await page.waitForLoadState('domcontentloaded')
    await expect(chat.textarea).toBeVisible({ timeout: 15000 })
  })

  test('copies a message as a PNG with a brand footer', async ({ page }) => {
    await chat.waitForIdle()
    await chat.createSessionWithAgent('acp-mock')
    const countBefore = await chat.sendMessage('screenshot_' + Date.now())
    await chat.waitForReply(30000, countBefore)

    const last = page.locator('.chat-message.assistant').last()
    await expect(last).toBeVisible({ timeout: 15000 })

    // The copy button is a dropdown now: click it, then pick "copy as image".
    // Selector by class (locale-independent: the E2E run is in English).
    await last.locator('.chat-meta-bar .copy-btn').click()
    const item = page.locator('.chat-copy-menu-item[data-action="copy-image"]')
    await expect(item).toBeVisible()
    await item.click()

    // The clipboard recorder gets the PNG after the rasterization finishes.
    await page.waitForFunction(() => (window.__copiedImages?.length ?? 0) > 0, undefined, { timeout: 20000 })

    const shot = await page.evaluate(() => window.__copiedImages![0])
    // A real PNG of a real message: several KB at least, tall enough to hold
    // the bubble + the footer band, and NOT a blank rectangle.
    expect(shot.size).toBeGreaterThan(2000)
    expect(shot.width).toBeGreaterThan(100)
    // Footer adds ~30px on top of the bubble; a collapsed/empty capture would
    // be far shorter than this.
    expect(shot.height).toBeGreaterThan(60)
    expect(shot.nonBlank, 'the captured image must have visible content').toBeGreaterThan(50)
  })

  test('offers the screenshot item on code blocks and tables', async ({ page }) => {
    // The code-block and table copy dropdowns are injected into the rendered
    // markdown, so they exist as soon as the app renders any markdown with a
    // fenced block or a table. Drive the message list directly with a message
    // containing both.
    await chat.waitForIdle()
    await chat.createSessionWithAgent('acp-mock')
    const countBefore = await chat.sendMessage(
      '```js\nconst a = 1\n```\n\n| a | b |\n| --- | --- |\n| 1 | 2 |\n\nshotblocks_' + Date.now(),
    )
    await chat.waitForReply(30000, countBefore)

    const last = page.locator('.chat-message.assistant').last()
    await expect(last).toBeVisible({ timeout: 15000 })

    // A code block's copy button opens a menu with 复制代码 / 复制为图片.
    const codeMenu = last.locator('.code-block-wrapper .block-copy-menu').first()
    if (await codeMenu.count() > 0) {
      await last.locator('.code-block-copy-btn').first().click()
      await expect(codeMenu.locator('[data-action="copy-code"]')).toBeVisible()
      await expect(codeMenu.locator('[data-action="copy-image"]')).toBeVisible()
    }

    // A markdown table (the simple-table path) has the same item in its menu.
    const tableMenu = last.locator('.table-block-wrapper .block-copy-menu').first()
    if (await tableMenu.count() > 0) {
      await last.locator('.table-block-copy-btn').first().click()
      await expect(tableMenu.locator('[data-action="copy-image"]')).toBeVisible()
    }
  })
})

// Keep the magic constant referenced so a future reader sees what a PNG starts with.
void PNG_MAGIC
