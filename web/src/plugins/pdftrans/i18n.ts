/**
 * Copy for the `pdftrans` plugin: the dock manager's one-line description and
 * the reason shown when this host cannot run it.
 *
 * The other wordings (the header button, the panel's own strings) live in the
 * global tables — a plugin's `i18n.ts` only carries `desc` / `unavailable`.
 */
export default {
  zh: {
    desc: '在 PDF 预览右侧开一栏整篇译文，按页排；划选译文可引用或讨论。',
    unavailable: '服务端没有开启 PDF 译文功能。',
  },
  en: {
    desc: 'Show a full-page translation column beside a PDF; select translated text to quote or discuss it.',
    unavailable: 'PDF translation is not enabled on the server.',
  },
} as const
