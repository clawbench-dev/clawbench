import { Languages } from 'lucide-vue-next'
import type { DockPlugin } from '@/composables/dockPluginTypes'

/**
 * PDF 译文：在 PDF 预览右侧开一栏整篇中文译文，可按段划选后「引用 / 讨论」。
 *
 * 没有左栏页签（`dockTab: false`）：这个功能不是一页，是 PDF 预览上的一个
 * 开关——入口在文件详情的翻译按钮里，开了就有、关了就没有。功能编排里仍然
 * 能看见它、能关掉，和其它功能一样。
 *
 * `feature: 'pdftrans.enabled'` 就是把开关接到服务端的那一条：关掉之后
 * 翻译按钮不出现，`/api/fs/pdf-text` 也会被拒（而不是只隐藏一个按钮）。
 */
export default {
  id: 'pdftrans',
  order: 120,
  titleKey: 'nav.pdfTranslate',
  descriptionKey: 'settings.dockPlugins.desc.pdftrans',
  group: 'system',
  closable: true,
  dockTab: false,
  feature: 'pdftrans.enabled',
  icon: Languages,
} satisfies DockPlugin
