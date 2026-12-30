/**
 * 「复制为截图」的统一入口：消息 / 代码块 / 表格都走这里。
 *
 * 三件事：克隆并清理 DOM（snapshotCapture.ts）→ 画成 PNG → 写剪贴板或落盘
 * （imageClipboard.ts），最后用 toast 告诉用户结果。
 *
 * ⚠️ 手势要求：`writeImageToClipboard` 必须**同步**调用（见 imageClipboard.ts
 * 文件头），所以本函数不是 async —— 它同步构造 blobPromise 并立刻交出去。
 */

import { gt } from '@/composables/useLocale'
import { useToast } from '@/composables/useToast'
import { writeImageToClipboard, type ImageClipboardResult } from '@/utils/imageClipboard'
import { captureElementToPng, logSnapshotFailure } from '@/utils/snapshotCapture'
import logoDataUri from '../../../assets/logo-64.png?inline'

/** 被截的内容种类 —— 只影响文件名的前缀。 */
export type SnapshotKind = 'message' | 'code' | 'table'

export interface CopyAsImageOptions {
  /**
   * 是否在底部画 ClawBench 品牌条（默认画）。html-preview 的「复制为图片」要求
   * 所见即所得：图片就是那个预览框，多 38px 的页脚会让高度对不上。
   */
  footer?: boolean
}

const FILE_PREFIX: Record<SnapshotKind, string> = {
  message: 'clawbench-message',
  code: 'clawbench-code',
  table: 'clawbench-table',
}

function snapshotFileName(kind: SnapshotKind): string {
  const stamp = new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19)
  return `${FILE_PREFIX[kind]}-${stamp}.png`
}

/**
 * 把 `el` 截成图片并送进剪贴板（拿不到就存成文件），并弹出结果提示。
 *
 * @returns 结果；`'failed'` 时用户已经看到错误提示。
 */
export function copyElementAsImage(
  el: Element,
  kind: SnapshotKind,
  options: CopyAsImageOptions = {},
): Promise<ImageClipboardResult> {
  const toast = useToast()
  /** 失败原因码（超长时是 `too-large`），在下面的 catch 里记下，提示时读取。 */
  let failureCode = ''

  const blobPromise = captureElementToPng(el as HTMLElement, {
    footer: options.footer === false ? undefined : {
      logoDataUri,
      label: 'ClawBench',
    },
    imagePlaceholder: gt('common.imageUnavailable'),
  }).then((r) => r.blob)
  // 这里既记录失败原因、也避免「截图失败」在提示前被报成未捕获拒绝。
  blobPromise.catch((err) => {
    failureCode = (err as { code?: string } | null)?.code || ''
    logSnapshotFailure(err)
  })

  return writeImageToClipboard(blobPromise, snapshotFileName(kind)).then((result) => {
    if (result === 'copied') {
      toast.show(gt('common.copiedImage'), { icon: 'image', type: 'success', duration: 1800 })
    } else if (result === 'saved') {
      toast.show(gt('common.imageSaved'), { icon: 'image', type: 'success', duration: 2200 })
    } else if (result === 'saved-insecure') {
      // 地址不允许（http 局域网）而不是写入失败：必须说清原因，否则用户会以为
      // 「复制为截图」坏了 —— 其实是浏览器只在 https / localhost 下开放图片剪贴板。
      toast.show(gt('common.imageSavedInsecure'), { icon: 'image', type: 'success', duration: 3600 })
    } else {
      toast.show(
        failureCode === 'too-large' ? gt('common.imageTooLarge') : gt('common.operationFailed'),
        { type: 'error', icon: 'warning' },
      )
    }
    return result
  })
}
