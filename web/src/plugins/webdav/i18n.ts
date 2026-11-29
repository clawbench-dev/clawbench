/**
 * Copy for the `webdav` plugin: the dock manager's one-line description and the
 * reason shown when this host cannot run it.
 *
 * The settings-page wording lives in the global tables, because a plugin's
 * `i18n.ts` only carries `desc` / `unavailable`.
 */
export default {
  zh: {
    desc: '把服务器上的一个目录开放成网络磁盘，用访达或资源管理器挂载。',
    unavailable: '服务端没有启用 WebDAV 共享。',
  },
  en: {
    desc: 'Expose one server directory as a network drive for Finder or Explorer.',
    unavailable: 'WebDAV sharing is not enabled on the server.',
  },
} as const
