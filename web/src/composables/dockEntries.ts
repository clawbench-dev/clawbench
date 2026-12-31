import type { Component } from 'vue'
import { Boxes } from 'lucide-vue-next'
import {
  dockTabIcon,
  dockTabTitleKey,
  resolveDockIcon,
  resolveDockPlugin,
  resolveDockTitle,
} from './dockPluginRuntime'
import { hostAppIdFromTabId, useHostApps, type HostApp } from './useHostApps'

/**
 * 一个左栏条目的统一外观。
 *
 * 左栏里混着两种来源：编译进去的插件页签（`plugins/<id>/plugin.ts`）和运行期
 * 装进来的托管应用（数据目录里的 `apps/<id>/manifest.json`）。两者来源不同、
 * 生命周期不同，但在界面上是同一类东西——一个带图标、标题、徽标、点击去处的
 * 左栏条目。以前左栏按钮、功能编排行、面板标题栏各自写了一遍「插件怎么取名字、
 * 应用怎么取名字」，结果应用少了徽标、少了不可用原因、齿轮指向也不一样。
 *
 * 这个类型就是那份「同一种长相」：调用方只认 DockEntry，不再问「这是插件还是
 * 应用」。来源的差别（编译期 / 数据）仍由 `kind` 留着，因为功能编排要给它打
 * 「应用」标记。
 */
export interface DockEntry {
  /** 左栏条目 id（插件页签 id，或 `app:<id>`）。 */
  tab: string
  kind: 'plugin' | 'app'
  /** 已解析的动态标题（如代码托管集成会带平台名）；空则用 titleKey 翻译。 */
  title?: string
  /** 插件的 i18n 标题键。 */
  titleKey?: string
  /** lucide 图标（插件，或运行期图标）。 */
  icon?: Component
  /** 应用自己的图片图标（data URL）。没配就是空。 */
  image?: string
  /** 打不开的原因（应用坏了 / 进程起不来）；空串表示能打开。 */
  bad: string
  /**
   * 功能编排里齿轮跳去的设置分类：插件是它自己的设置页；应用是它自己的详情页
   * （`appcenter:<id>`）。
   */
  settingsTarget?: string
}

/** 按左栏条目 id 找应用（好的 + 坏的）。不是应用条目时返回 undefined。 */
function hostAppByTabId(tab: string): HostApp | undefined {
  const appId = hostAppIdFromTabId(tab)
  if (!appId) return undefined
  const { apps, broken } = useHostApps()
  return apps.value.find((a) => a.id === appId) ?? broken.value.find((a) => a.id === appId)
}

/**
 * 应用现在打不开的原因；能打开就是空串。
 *
 * 三种情况要区分：清单坏了（装的问题）、进程起不来（应用的问题）、只是没启动
 * （正常，点一下就起）。**没启动不算"坏"**——否则每次打开面板都看到一排感叹号。
 */
export function hostAppBadReason(app: HostApp): string {
  if (app.broken) return app.broken
  if (app.kind === 'hosted' && app.runtime.state === 'failed') {
    return app.runtime.lastError || 'failed to start'
  }
  return ''
}

function appEntry(tab: string, app: HostApp): DockEntry {
  return {
    tab,
    kind: 'app',
    title: app.name,
    image: app.icon || undefined,
    // 没配图片图标时退回 Boxes —— 和它自己面板头里的兜底是同一个字形。
    icon: app.icon ? undefined : Boxes,
    bad: hostAppBadReason(app),
    settingsTarget: `appcenter:${app.id}`,
  }
}

/**
 * 解析一个左栏条目的外观。既不是已安装应用、也不是已知插件时返回 undefined。
 *
 * 不看 `isDockTabId`：那个集合在插件运行时装配前是空的（首屏、以及只加载了
 * 运行时 mock 的测试），而按钮此时仍应能画出标题与图标。
 */
export function resolveDockEntry(tab: string): DockEntry | undefined {
  const app = hostAppByTabId(tab)
  if (app) return appEntry(tab, app)

  const plugin = resolveDockPlugin(tab)
  const title = resolveDockTitle(tab)
  const titleKey = dockTabTitleKey(tab)
  const icon = resolveDockIcon(tab) ?? dockTabIcon(tab)
  if (!plugin && !title && !titleKey && !icon) return undefined
  return {
    tab,
    kind: 'plugin',
    title: title || undefined,
    titleKey: title ? undefined : titleKey,
    icon,
    bad: '',
    settingsTarget: plugin && 'settingsCategory' in plugin ? plugin.settingsCategory : undefined,
  }
}
