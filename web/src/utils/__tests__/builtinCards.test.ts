import { describe, expect, it } from 'vitest'
import { builtinCardFor, builtinCardTags, HANDOFF_TAG, SCHEDULED_TASK_TAG } from '@/utils/builtinCards'

// The platform's own card declaration. It is the frontend half of
// `internal/cardkit`'s builtin table builtinSpecs: `GET /api/apps/_renderers` sends
// the same spec with `app: "builtin"`, so the two must say the same thing —
// 一个应用都没装的时候，这张卡也要画得出来。
describe('builtinCards — scheduled-task 的规格', () => {
  it('形状和 Go 侧内置规格一致', () => {
    const spec = builtinCardFor(SCHEDULED_TASK_TAG)
    expect(spec).not.toBeNull()
    expect(spec!.tag).toBe('scheduled-task')
    // app 是哨兵值，不是某个应用 id：没有应用目录、没有模块文件。
    expect(spec!.app).toBe('builtin')
    expect(spec!.icon).toBe('clock')
    // 卡片只带 id，任务详情由平台按 id 取（复用 dataSource: "task"）。
    expect(spec!.dataSource).toBe('task')
    expect(spec!.idField).toBe('id')
    expect(spec!.attributes).toEqual([{ name: 'id', required: true, type: 'number' }])
    expect(spec!.title).toBe('定时任务')
    expect(spec!.fallback).toBe('已创建定时任务 #{{id}}')
  })

  it('自己带了挂载函数（平台组件包成 mount，不加载任何应用模块）', () => {
    const spec = builtinCardFor('scheduled-task')
    expect(typeof spec!.mount).toBe('function')
  })

  it('呈现方式是内联（卡片缺省值），由声明读出来', () => {
    // 卡片缺省 inline；要变胶囊得在清单里写 presentation: "expand"。
    expect(builtinCardFor('scheduled-task')!.presentation).toBe('inline')
  })

  it('未内置的标签返回 null，表里只有平台自己的那几张', () => {
    expect(builtinCardFor('todo')).toBeNull()
    expect(builtinCardFor('')).toBeNull()
    // 原型上的名字不能被当成卡片（标签来自模型的 payload）。
    expect(builtinCardFor('constructor')).toBeNull()
    expect(builtinCardFor('__proto__')).toBeNull()
    expect(builtinCardTags()).toContain('scheduled-task')
  })
})

// 交接卡（handoff）：与 Go 侧 internal/cardkit 的 handoff 内置声明对齐（title /
// fallback / icon / presentation），并自带挂载函数。
describe('builtinCards — handoff 的规格', () => {
  it('形状和 Go 侧内置规格一致', () => {
    const spec = builtinCardFor(HANDOFF_TAG)
    expect(spec).not.toBeNull()
    expect(spec!.tag).toBe('handoff')
    expect(spec!.app).toBe('builtin')
    expect(spec!.title).toBe('交接')
    expect(spec!.fallback).toBe('已交接给下一步')
    expect(spec!.icon).toBe('handoff')
    expect(spec!.presentation).toBe('inline')
    expect(typeof spec!.mount).toBe('function')
    expect(builtinCardTags()).toContain('handoff')
  })
})
