import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 左栏页签的骨架屏规则：**只有「正在加载 且 这一块还没有任何数据」才显示骨架屏**。
 * 已经有数据时刷新必须保留旧内容，等新数据到了直接替换（刷新按钮自己会转圈）。
 *
 * jsdom 里挂不动这些面板（Vue Flow、异步组件、网络），所以按源码钉住每个
 * `<PanelSkeleton>` / `<StatsSkeleton>` 的 `v-if`：它必须带一个「空」的条件。
 */

const readSource = (relPath: string): string => readWebFile(relPath.replace(/^web\//, ''))

/** 骨架屏所在文件 + 该文件里每个骨架的 `v-if` 必须含有的「没有数据」条件。 */
const GATED: Array<[file: string, emptyConditions: string[]]> = [
  ['web/src/components/workflow/WorkflowList.vue', ['items.length === 0']],
  ['web/src/components/workflow/WorkflowCanvas.vue', ['nodes.length === 0 && edges.length === 0']],
  ['web/src/components/workflow/WorkflowSnapshotPanel.vue', ['snapshots.length === 0']],
  ['web/src/components/proxy/ProxyPanelContent.vue', ['ports.length === 0', 'clients.length === 0', 'connectors.length === 0']],
  ['web/src/components/forge/ForgePanelContent.vue', ['pipelines.pipelines.value.length === 0', 'items.items.value.length === 0']],
  ['web/src/components/forge/ForgeDetail.vue', ['!detail.item.value']],
  ['web/src/components/forge/ForgePipelineDetail.vue', ['!detail.run.value']],
  ['web/src/components/settings/ProjectsSetting.vue', ['projects.length === 0']],
  ['web/src/components/settings/ProjectDetailSetting.vue', ['!detail']],
  ['web/src/components/live/MeetingDetail.vue', ['!record']],
  ['web/src/components/git/GitBranchList.vue', ['branches.length === 0']],
  ['web/src/components/git/GitTagList.vue', ['tags.length === 0']],
  ['web/src/components/git/GitWorktreeList.vue', ['worktrees.length === 0']],
  ['web/src/components/stats/UsageStatsPanel.vue', ['skeletonVisible']],
  ['web/src/components/stats/GitCodeStatsPanel.vue', ['skeletonVisible']],
  ['web/src/components/stats/ClocStatsPanel.vue', ['skeletonVisible']],
]

describe('左栏页签骨架屏：已有数据时刷新不切骨架屏', () => {
  for (const [file, conditions] of GATED) {
    it(`${file} 的骨架屏只在没有数据时显示`, () => {
      const src = readSource(file)
      const re = /<(?:PanelSkeleton|StatsSkeleton)\b[\s\S]*?\/>/g
      const tags = src.match(re) ?? []
      expect(tags.length, `${file} 必须渲染骨架屏组件`).toBeGreaterThan(0)
      let m: RegExpExecArray | null
      while ((m = re.exec(src)) !== null) {
        const tag = m[0]
        // 条件可能直接挂在骨架组件上，也可能挂在包着它的那一层（<div v-if=…>）。
        // 取前面最近的 v-if / v-else-if 当作它的显示条件。
        const before = src.slice(Math.max(0, m.index - 400), m.index)
        const conds = [...before.matchAll(/v-(?:else-)?if="([^"]+)"/g)].map(x => x[1])
        const cond = tag.match(/v-(?:else-)?if="([^"]+)"/)?.[1] ?? conds[conds.length - 1] ?? ''
        expect(
          cond,
          `${file} 的骨架屏必须带「正在加载 且 没有数据」的条件：${tag.replace(/\s+/g, ' ')}`,
        ).not.toBe('')
        expect(
          conditions.some(c => cond.includes(c)),
          `${file} 的骨架屏条件缺少「没有数据」判断：${cond}`,
        ).toBe(true)
        // 另一半：必须是「正在加载」时才显示（统计三页用 skeletonVisible 收口，
        // 由下面的用例钉住它同时判断 loading 与没有数据）。
        if (cond !== 'skeletonVisible') {
          expect(
            /loading/i.test(cond),
            `${file} 的骨架屏条件缺少「正在加载」判断：${cond}`,
          ).toBe(true)
        }
      }
    })
  }

  it('统计三页的 skeletonVisible 同时判断「正在加载」和「还没有数据」', () => {
    const usage = readSource('web/src/components/stats/UsageStatsPanel.vue')
    expect(usage).toMatch(/const skeletonVisible = computed\(\(\) => loading\.value && !stats\.raw\.value\)/)
    const git = readSource('web/src/components/stats/GitCodeStatsPanel.vue')
    expect(git).toMatch(/const skeletonVisible = computed\(\(\) => loading\.value && !rawLoaded\.value\)/)
    const cloc = readSource('web/src/components/stats/ClocStatsPanel.vue')
    expect(cloc).toMatch(/const skeletonVisible = computed\(\(\) => stats\.clocLoading\.value && !clocLoaded\.value\)/)
  })
})
