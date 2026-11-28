import { HardDriveDownload } from 'lucide-vue-next'
import type { DockPlugin } from '@/composables/dockPluginTypes'
import { category as settingsCategory, settingsIcon } from './settings'

/**
 * WebDAV share.
 *
 * This plugin contributes a settings page and a feature switch, and no panel of
 * its own: the share is consumed by an external file manager (Finder, Explorer,
 * a phone app), so there is nothing to show inside the app. The dock tab exists
 * only so the feature can be turned off / renamed like any other — it is
 * `closable`, so a user who never shares anything can hide it from the dock and
 * still reach the settings page from the settings index.
 *
 * Order 115 puts it after share (110) and before port mapping (120).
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
  feature: 'webdav.enabled',
  settingsCategory,
  icon: HardDriveDownload,
  panel: {
    // The panel is a read-only "how to mount this" card (address, shared
    // directory, read-only state). Editing lives on the settings page, so the
    // tab is not empty and the address is one copy away.
    load: () => import('./WebDAVPanel.vue'),
    props: (host) => ({ openSettingsCategory: host.openSettingsCategory }),
  },
  settingsPage: {
    group: 'dockModules',
    icon: settingsIcon,
    kind: 'flat',
  },
} satisfies DockPlugin
