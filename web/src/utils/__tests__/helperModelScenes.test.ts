import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { HELPER_MODEL_SCENES } from '@/utils/helperModelScenes'

/**
 * 前端场景清单 ←→ 后端场景表的对照。
 *
 * 两侧各有一份 10 个场景的清单：后端 internal/model/summary_task.go 是配置键
 * 与解析逻辑的来源，前端 web/src/utils/helperModelScenes.ts 负责把"还没配过的
 * 场景"也渲出来（没配的场景不会出现在 /api/config 里）。
 *
 * 哪一边多一个少一个都会让用户看到一行配了不生效的空行，或者漏掉一个能配的
 * 场景 —— 所以这里直接读 Go 源码比两边的 id 集合。
 */
function goTaskIDs(): string[] {
  const src = readFileSync(
    resolve(__dirname, '../../../../internal/model/summary_task.go'),
    'utf8',
  )
  // 每个场景是 `SummaryTaskX SummaryTask = "id"`。
  const ids: string[] = []
  for (const m of src.matchAll(/SummaryTask\w+\s+SummaryTask\s*=\s*"([a-z_]+)"/g)) {
    ids.push(m[1])
  }
  return ids
}

describe('helper model scenes', () => {
  it('front end and back end list the same scene ids', () => {
    const back = goTaskIDs()
    const front = HELPER_MODEL_SCENES.map((s) => s.id)

    expect(back.length, 'the Go table should define 10 scenes').toBe(10)
    expect([...front].sort()).toEqual([...back].sort())
  })

  it('every scene carries its own label and hint keys', () => {
    const labels = HELPER_MODEL_SCENES.map((s) => s.labelKey)
    const hints = HELPER_MODEL_SCENES.map((s) => s.hintKey)
    expect(new Set(labels).size).toBe(labels.length)
    expect(new Set(hints).size).toBe(hints.length)
    for (const s of HELPER_MODEL_SCENES) {
      expect(s.labelKey).toContain('helperScene')
      expect(s.hintKey).toContain('helperScene')
    }
  })
})
