import { BarChart3 } from 'lucide-vue-next'
import type { DockPlugin } from '@/composables/dockPluginTypes'

/** Usage statistics: the panel is its only dock resource. */
export default {
  id: 'stats',
  order: 70,
  titleKey: 'nav.stats',
  descriptionKey: 'settings.dockPlugins.desc.stats',
  group: 'project',
  closable: true,
  settingsCategory: 'stats',
  icon: BarChart3,
  settingsPage: {
    group: 'dockModules',
    icon: BarChart3,
    kind: 'flat',
  },
  panel: {
    load: () => import('@/components/stats/StatsTabHost.vue'),
  },
} satisfies DockPlugin
