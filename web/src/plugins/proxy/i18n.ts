/**
 * Copy for the `proxy` plugin: the dock manager's one-line description.
 *
 * Kept next to the plugin so a new plugin carries its own copy: the global
 * `i18n/locales/*.ts` tables used to hold a hand-maintained `dockPlugins.desc`
 * entry per plugin, which is one more file to remember when adding one.
 *
 * Shared wording ("保存"/"取消", and the generic "current host unsupported")
 * stays in the global tables — it is not this plugin's property.
 */
export default {
  zh: {
    desc: '把服务器上的端口映射到本机，或经桥接器访问它所在的网络。',
  },
  en: {
    desc: 'Map server ports to this machine, or reach a bridge’s network through it.',
  },
} as const
