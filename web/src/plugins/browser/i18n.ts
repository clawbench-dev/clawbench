/**
 * Copy for the `browser` plugin: the dock manager's one-line description and the
 * reason shown when this host cannot run it.
 */
export default {
  zh: {
    desc: '在客户端里开一个浏览器页签，AI 可以帮你打开网页、点击和填写。',
    unavailable: '浏览器页签只在桌面客户端和安卓客户端里能用（网页需要一个内嵌的浏览器组件）。',
  },
  en: {
    desc: 'A browser tab inside the client: AI can open pages, click and fill forms for you.',
    unavailable: 'The browser tab only works in the desktop and Android clients (it needs an embedded browser view).',
  },
} as const
