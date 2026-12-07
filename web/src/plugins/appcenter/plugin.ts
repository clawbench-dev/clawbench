import { Boxes } from 'lucide-vue-next'
import type { DockPlugin } from '@/composables/dockPluginTypes'

/**
 * 应用中心。
 *
 * 它是一个**插件**，但**没有左栏页签**：`dockTab: false`。
 *
 * 为什么不要页签：它不是一个"用"的地方，是一个"配"的地方——装了什么、什么状态、
 * 怎么装、怎么删。这些事用户一年做几次，占一个常驻的左栏入口只会挤掉真正每天
 * 用的功能。所以入口收敛成设置里的一个页面，和 WebDAV 那种"只有开关和配置页"
 * 的功能同一个形状。
 *
 * 它管的东西不是插件——是运行期装进来的应用（`internal/apphost` 托管，数据
 * 目录里放一个目录就多一个）。这两件事必须分开：
 *   - 插件是编译期的东西：加一个 = 加代码、重编、发版；
 *   - 应用是数据：装进去就出现，删掉就消失。
 * 如果应用本身做成插件，每装一个应用都要改程序，这条功能就没法用了。所以应用
 * 只在**外观上**和插件一致（同一套左栏按钮），来源仍然是数据。
 *
 * 应用**在不在左栏显示**由功能编排决定（那里的每一行就是一个开关），
 * 这一页不再重复一遍。
 */
export default {
  id: 'appcenter',
  // 排在通知中心之后、设置之前：它也是"系统级"的一栏，但不是最后一项。
  // 没有页签时这个值只影响它出现在功能编排里的先后。
  order: 135,
  titleKey: 'nav.appCenter',
  descriptionKey: 'settings.dockPlugins.desc.appcenter',
  group: 'system',
  closable: true,
  // 没有页签，所以没有"在左栏显示/隐藏"可言：功能编排里那一行不给开关，
  // 只留齿轮跳到下面的设置页。
  dockTab: false,
  settingsCategory: 'appcenter',
  icon: Boxes,
  // 装进来的应用在功能编排里是运行期追加的行；打开那一页时先拉一次清单。
  // （以前靠页签的 onEnter，没有页签之后它永远不会被调用。）
  settingsPage: {
    group: 'dockModules',
    icon: Boxes,
    kind: 'custom',
    component: () => import('@/components/settings/AppCenterSetting.vue'),
  },
} satisfies DockPlugin
