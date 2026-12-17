import { Lightbulb } from 'lucide-vue-next'
import type { DockPlugin } from '@/composables/dockPluginTypes'
import {
  startSelfImprovePolling,
  stopSelfImprovePolling,
} from './store'

/**
 * 自我提升：看整理学到的记忆和它会改的技能（记忆 / 技能两个页签）。
 *
 * 位置排在知识库（90）之后、会议（100）之前：它读的是技能、产出的是技能，
 * 和知识库同属「参考材料」，是每天都会看一眼的东西，所以做成常驻页签而不是
 * 塞进设置（设计 7.1）。
 *
 * 没有角标：审核队列已下线（学习智能体边读边写），没有「待审条数」可数。
 *
 * 不挂 `feature`：总开关在 `self_improve.enabled`，但关掉后页签仍然要有入口
 * ——面板自己给出「未开启 + 去设置」，而不是让入口凭空消失、用户找不到原因。
 * 设置项全部留在设置页，本页签只放记忆与技能列表。
 */
export default {
  id: 'selfimprove',
  order: 95,
  titleKey: 'nav.selfImprove',
  descriptionKey: 'settings.dockPlugins.desc.selfimprove',
  group: 'system',
  closable: true,
  settingsCategory: 'selfimprove',
  icon: Lightbulb,
  // 关掉总开关时页签留着：面板本身显示「未开启 + 去设置」，也照常能看历史与
  // 记忆——所以关掉它时页签留着，设置里这个开关管的就是页签本身。服务端仍按
  // 插件关闭拒绝写入；两边归属一致由 cmd/server 的契约测试钉住。
  feature: 'self_improve.enabled',
  keepVisibleWhenDisabled: true,
  settingsPage: {
    group: 'dockModules',
    icon: Lightbulb,
    kind: 'custom',
    component: () => import('@/components/settings/SelfImproveSetting.vue'),
  },
  panel: {
    load: () => import('@/components/selfimprove/SelfImprovePanel.vue'),
    // The panel owns the banner's "去设置" button but not navigation: the host
    // does (the settings category is `selfimprove`).
    on: (host) => ({ 'open-settings': () => host.openSettingsCategory('selfimprove') }),
  },
  startBackground: () => {
    startSelfImprovePolling()
    return stopSelfImprovePolling
  },
} satisfies DockPlugin
