import { Boxes } from 'lucide-vue-next'
import type { DockPlugin } from '@/composables/dockPluginTypes'
import { loadHostApps } from '@/composables/useHostApps'

/**
 * 应用中心。
 *
 * 它是一个**插件**：和别的页签一样有左栏入口、有自己的面板、有自己的设置页。
 * 但它管的东西不是插件——是运行期装进来的应用（`internal/apphost` 托管，数据
 * 目录里放一个清单就多一个）。
 *
 * 为什么要把这两件事分开：
 *   - 插件是编译期的东西：加一个 = 加代码、重编、发版；
 *   - 应用是数据：放进去就出现，删掉就消失。
 * 如果应用本身做成插件，每装一个应用都要改程序，这条功能就没法用了。所以应用
 * 只在**外观上**和插件一致（同一套 dock-btn），来源仍然是数据。
 *
 * 面板负责"看和管"（启停、删除、在栏里显示/隐藏），设置页负责"这个应用中心
 * 本身怎么表现"。
 */
export default {
  id: 'appcenter',
  // 排在通知中心之后、设置之前：它也是"系统级"的一栏，但不是最后一项。
  order: 135,
  titleKey: 'nav.appCenter',
  descriptionKey: 'settings.dockPlugins.desc.appcenter',
  group: 'system',
  closable: true,
  settingsCategory: 'appcenter',
  icon: Boxes,
  panel: {
    load: () => import('@/components/appcenter/AppCenterPanel.vue'),
  },
  // 每次切到这一页都重扫一遍：用户很可能刚把应用目录拷进数据目录，回来就想看到。
  onEnter: () => {
    void loadHostApps()
  },
  settingsPage: {
    group: 'dockModules',
    icon: Boxes,
    kind: 'custom',
    component: () => import('@/components/settings/AppCenterSetting.vue'),
  },
} satisfies DockPlugin
