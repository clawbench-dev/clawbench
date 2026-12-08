import { FileText, Eye } from 'lucide-vue-next'
import { store } from '@/stores/app'
import { refreshCurrentFile } from '@/composables/useFileRefresh'
import type { DockPlugin } from '@/composables/dockPluginTypes'
import { category as settingsCategory } from './settings'

/**
 * File preview. Like the file manager, its panel is rendered directly by
 * App.vue (it owns the viewer's prop surface), so this plugin declares only its
 * manifest entry.
 */
export default {
  id: 'view',
  order: 20,
  titleKey: 'nav.fileView',
  descriptionKey: 'settings.dockPlugins.desc.view',
  group: 'workspace',
  closable: false,
  settingsCategory,
  icon: FileText,
  settingsPage: {
    group: 'dockModules',
    icon: Eye,
    kind: 'flat',
  },
  // The viewer keeps the file it loaded, and TabPanel hides the tab instead of
  // destroying it — switching back would otherwise show content from before the
  // switch. Reload the file and the listing beside it; an empty viewer has
  // nothing to reload.
  onEnter: () => {
    if (store.state.currentFile?.path) {
      void refreshCurrentFile({ clearOnError: true, loadDir: true })
    }
  },
} satisfies DockPlugin
