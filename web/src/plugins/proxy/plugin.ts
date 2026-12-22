import { Cable } from 'lucide-vue-next'
import { store } from '@/stores/app'
import type { DockPlugin } from '@/composables/dockPluginTypes'
import { category as settingsCategory } from './settings'

/**
 * Port mapping.
 *
 * Always available: the tab holds the bridge list and bridge mappings, which
 * do not depend on any tunnel (the server binds the port itself and pushes the
 * stream over the device channel). Tunnel-dependent pieces inside the panel
 * (the transport row, the tunnel status banner, forward / local reverse
 * mappings) hide themselves by availability — the tab itself never disappears.
 */
export default {
  id: 'proxy',
  order: 120,
  titleKey: 'nav.portForward',
  descriptionKey: 'settings.dockPlugins.desc.proxy',
  group: 'project',
  closable: true,
  capability: 'portForward',
  settingsCategory,
  icon: Cable,
  settingsPage: {
    group: 'dockModules',
    icon: Cable,
    kind: 'group',
  },
  badge: () => ({ count: store.state.portForwardEnabledCount }),
  available: () => true,
  panel: {
    load: () => import('@/components/proxy/ProxyPanelContent.vue'),
  },
} satisfies DockPlugin
