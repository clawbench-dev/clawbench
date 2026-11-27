import { Inbox } from 'lucide-vue-next'
import type { DockPlugin } from '@/composables/dockPluginTypes'

/**
 * Notification log: the panel is its only dock resource.
 *
 * Inbox, not Bell: this tab is a browsable, append-only log of what happened,
 * not an alert channel. A bell would read as "something needs your attention"
 * and imply the unread state the log deliberately does not have.
 *
 * It is closable but carries NO `feature`: hiding it only removes the entry.
 * The log keeps being appended (notifications are push + an append-only record;
 * the dock tab is just one way to read it), so this switch must not touch the
 * server.
 */
export default {
  id: 'notifications',
  order: 130,
  titleKey: 'nav.notifications',
  descriptionKey: 'settings.dockPlugins.desc.notifications',
  group: 'system',
  closable: true,
  settingsCategory: 'notifications',
  icon: Inbox,
  // Its settings page is a whole custom panel (retention + clear), not a field
  // list — so the plugin contributes the component and the settings category
  // dispatcher looks it up in the registry instead of a hand-written if-chain.
  settingsPage: {
    group: 'dockModules',
    icon: Inbox,
    kind: 'custom',
    component: () => import('@/components/settings/NotificationsSetting.vue'),
  },
  panel: {
    load: () => import('@/components/notifications/NotificationsPanelContent.vue'),
  },
  deeplinks: [
    {
      event: 'clawbench-open-notifications',
      /**
       * 点一条应用通知横幅后切到通知中心。
       *
       * 应用写的通知没有"具体某一条"可跳（它不对应会话或邮件），所以只需要把
       * 用户带到日志本身。走深链而不是让调用方直接 switchTab：页签可能被用户在
       * 管理器里藏起来、或此刻不可用，深链那套会统一处理这些拒绝。
       */
      handler: (_raw, ctx) => {
        ctx.switchTab('notifications')
      },
    },
  ],
} satisfies DockPlugin
