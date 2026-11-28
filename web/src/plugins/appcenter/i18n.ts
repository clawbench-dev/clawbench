/**
 * 应用中心的插件文案（只放"插件管理器里那一行描述"）。
 *
 * 面板与设置页的正文在全局 `i18n/locales/*.ts` 的 `appCenter.*` 下：它们属于
 * 这个功能，但不由插件注册表渲染。
 */
export default {
  zh: {
    desc: '管理装进这台机器的应用：启动、停止、在左栏显示或隐藏、删除。',
  },
  en: {
    desc: 'Manage the apps installed on this machine: start, stop, show or hide them in the left column, remove.',
  },
} as const
