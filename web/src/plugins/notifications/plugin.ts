import { Inbox } from 'lucide-vue-next'
import type { DockPlugin } from '@/composables/dockPluginTypes'
import { useToast } from '@/composables/useToast'
import i18n from '@/i18n'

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
       *
       * 拒绝必须是**可见的**：`switchTab` 遇到被隐藏/不可用的页签会静默返回，
       * 用户点了横幅却什么都没发生，只会以为通知坏了。所以先问 `tabBlocked`，
       * 被挡住就给一句提示。
       */
      handler: (_raw, ctx) => {
        // `tabBlocked` 是宿主的新能力；老宿主没有它时按"可达"处理（与 switchTab
        // 自己的守卫重复也没关系，它同样会拒绝）。
        if (ctx.tabBlocked?.('notifications')) {
          useToast().show(i18n.global.t('notifications.tabHidden'), { type: 'info', duration: 3000 })
          return
        }
        ctx.switchTab('notifications')
      },
    },
  ],
} satisfies DockPlugin
