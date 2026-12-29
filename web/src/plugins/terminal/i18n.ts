/**
 * Copy for the `terminal` plugin: the dock manager's one-line description and the
 * reason shown when this host cannot run it.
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
    desc: '在服务器上打开交互式终端。',
    unavailable: '这台机器的系统不支持运行终端（仅 Linux / macOS 支持）。',
  },
  en: {
    desc: 'Open an interactive terminal on the server.',
    unavailable: 'This machine\'s OS cannot run a terminal (Linux / macOS only).',
  },
} as const
