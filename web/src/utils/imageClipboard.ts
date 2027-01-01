/**
 * 把一张 PNG 放进系统剪贴板（拿不到就落盘保存）——「复制为截图」的出口。
 *
 * 各端能力不同，按顺序尝试，最后一级永远有结果：
 *   1. 原生桥 `ClawBenchNative.writeClipboardImage(base64Png)` —— 桌面端用
 *      Electron 的 `clipboard.write([ClipboardItem])`；安卓端写一个
 *      FileProvider 的 `content://` URI 到剪贴板（系统会替粘贴方授予临时读
 *      权限），返回 false 表示没写进去 → 落到第 3 级；鸿蒙把解码后的像素写进
 *      系统剪贴板，失败时 Promise 拒绝 → 同样落到第 3 级。
 *   2. 浏览器 `navigator.clipboard.write([ClipboardItem])` —— 只有安全上下文
 *      （https / localhost）能用；局域网 http 会被拒绝，落到第 3 级。
 *   3. 落盘保存：原生端走 `downloadBlob`（安卓写 Downloads/ClawBench、鸿蒙弹
 *      保存位置选择），网页端走 `<a download>`。
 *
 * ⚠️ 手势要求：Safari 与部分 Chromium 版本要求 `clipboard.write()` 在用户点击的
 * 同一拍里发起，中间 `await` 一次截图就会丢用户激活。所以这里**同步**构造
 * `ClipboardItem`（值传一个 `Promise<Blob>`）并**同步**发起 `write()`，
 * 截图完成前就占住这次点击。
 */

import { appLog } from '@/utils/appLog'
import { getNative } from '@/utils/clawbenchNative'
import { saveBlob } from '@/utils/download'
import { blobToBase64 } from '@/utils/snapshotCapture'

const TAG = 'ImageClipboard'

/** 结果：写进剪贴板了 / 只能存成文件 / 连保存都失败（或截图本身失败）。 */
export type ImageClipboardResult = 'copied' | 'saved' | 'saved-insecure' | 'failed'

function canUseBrowserClipboard(): boolean {
  try {
    return (
      typeof ClipboardItem !== 'undefined' &&
      typeof navigator !== 'undefined' &&
      !!navigator.clipboard?.write &&
      window.isSecureContext === true
    )
  } catch {
    return false
  }
}

/**
 * 把 `blobPromise` 产出的 PNG 送进剪贴板（或落盘）。
 *
 * 必须**同步**调用（就在点击处理里），不能先 await 截图再调用 —— 见文件头的手势
 * 说明。`blobPromise` 本身拒绝时返回 `'failed'`，调用方负责提示。
 *
 * 返回值区分两种「存成文件」：
 *   - `'saved-insecure'` —— 浏览器 + 非安全上下文（http 局域网地址）。这种环境
 *     连 `navigator.clipboard` 都没有，**不是**写入失败，而是地址本身不允许。
 *     调用方要给出「换 https 才能直接复制」的提示，否则用户会以为功能坏了。
 *   - `'saved'` —— 尝试过写剪贴板但没成功（被拒 / 原生宿主不支持图片剪贴板）。
 */
export function writeImageToClipboard(
  blobPromise: Promise<Blob>,
  fileName: string,
): Promise<ImageClipboardResult> {
  const native = getNative()
  const nativeWriter = native?.writeClipboardImage ? native.writeClipboardImage.bind(native) : null
  // 浏览器且地址不允许（非 https/localhost）：压根没有剪贴板图片 API。
  const originBlocked = !native && !canUseBrowserClipboard()

  // 浏览器路径：同步占住手势。
  let clipboardWrite: Promise<boolean> | null = null
  if (!nativeWriter && canUseBrowserClipboard()) {
    try {
      const item = new ClipboardItem({ 'image/png': blobPromise })
      clipboardWrite = navigator.clipboard.write([item]).then(
        () => true,
        () => false,
      )
    } catch (e) {
      appLog.w(TAG, 'ClipboardItem construction failed', e)
      clipboardWrite = null
    }
  }

  return blobPromise.then(
    async (blob): Promise<ImageClipboardResult> => {
      if (nativeWriter) {
        try {
          // 有的宿主（安卓）是同步布尔方法：返回 false 表示没写进去，
          // 不能当成成功 —— 否则 toast 说「已复制图片」而剪贴板里什么都没有。
          const written = await nativeWriter(await blobToBase64(blob))
          if (written === false) throw new Error('native clipboard writer reported failure')
          return 'copied'
        } catch (e) {
          appLog.w(TAG, 'native writeClipboardImage failed', e)
        }
      } else if (clipboardWrite) {
        if (await clipboardWrite) return 'copied'
      }
      const saved = await savePng(blob, fileName)
      if (saved === 'failed') return 'failed'
      return originBlocked ? 'saved-insecure' : 'saved'
    },
    (e): ImageClipboardResult => {
      appLog.w(TAG, 'image capture failed', e)
      return 'failed'
    },
  )
}

async function savePng(blob: Blob, fileName: string): Promise<ImageClipboardResult> {
  const native = getNative()
  try {
    if (native?.downloadBlob) {
      await native.downloadBlob(await blobToBase64(blob), fileName)
      return 'saved'
    }
    saveBlob(blob, fileName)
    return 'saved'
  } catch (e) {
    appLog.w(TAG, 'saving the image failed', e)
    return 'failed'
  }
}
