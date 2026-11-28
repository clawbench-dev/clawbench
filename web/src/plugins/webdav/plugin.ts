import { HardDriveDownload } from 'lucide-vue-next'
import type { DockPlugin } from '@/composables/dockPluginTypes'
import { category as settingsCategory, settingsIcon } from './settings'

/**
 * WebDAV share.
 *
 * A BACKEND-ONLY feature: the share is consumed by an external file manager
 * (Finder, Explorer, a phone app), so there is nothing to render in the left
 * column. `dockTab: false` says so, and the feature manager labels the row
 * "background only" instead of implying a tab the user cannot find.
 *
 * It still declares `feature` and `settingsPage`, so the master switch lives in
 * 设置 → 功能编排 alongside every other feature, and its own settings page holds
 * the directory, credentials and read-only rule.
 *
 * `feature: 'webdav.enabled'` is what wires the switch to the server: turning it
 * off stops the endpoint being served rather than merely hiding a tab.
 */
export default {
  id: 'webdav',
  order: 115,
  titleKey: 'nav.webdav',
  descriptionKey: 'settings.dockPlugins.desc.webdav',
  group: 'system',
  closable: true,
  dockTab: false,
  feature: 'webdav.enabled',
  settingsCategory,
  icon: HardDriveDownload,
  settingsPage: {
    group: 'dockModules',
    icon: settingsIcon,
    kind: 'flat',
  },
} satisfies DockPlugin
