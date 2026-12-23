import { describe, expect, it } from 'vitest'
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join } from 'node:path'

/**
 * 确认类弹窗走全站那一个 `useDialog().confirm()`，不用 `ModalDialog`。
 *
 * 出过的问题：流程列表的「删除流程」、画布的「删除节点 / 连线」、以及画布的
 * 「还有没保存的修改」都写成了 ModalDialog —— 一条问话套上了标题栏、关闭叉和
 * 脚注分区，看起来像一张表单弹窗。设计文档
 * docs/spec/client/design-guide.md「两种模态框，按内容量选」把这条钉死：
 * 只有一句问话 → useDialog；内容本身是要读要填的一块 → ModalDialog。
 *
 * jsdom 没有渲染断言的价值（组件里那些状态很难搭出来），所以和
 * workflowHeaderAlignment.css.test.ts 一样做源码检查。
 */

function readWebFile(relPath: string): string {
  for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
    try {
      return readFileSync(join(base, relPath), 'utf8')
    } catch {
      // try the next candidate root
    }
  }
  throw new Error(`${relPath} not found from cwd: ` + process.cwd())
}

function webSrcRoot(): string {
  for (const base of [process.cwd(), join(process.cwd(), 'web', 'src')]) {
    if (base.endsWith('src') && statSync(base, { throwIfNoEntry: false })) return base
    const candidate = join(base, 'src')
    if (statSync(candidate, { throwIfNoEntry: false })) return candidate
  }
  throw new Error('web/src not found from cwd: ' + process.cwd())
}

function vueFiles(dir: string): string[] {
  const out: string[] = []
  for (const name of readdirSync(dir)) {
    const full = join(dir, name)
    const st = statSync(full)
    if (st.isDirectory()) {
      if (name === 'node_modules' || name === '__tests__') continue
      out.push(...vueFiles(full))
    } else if (name.endsWith('.vue')) {
      out.push(full)
    }
  }
  return out
}

const listSfc = readWebFile('src/components/workflow/WorkflowList.vue')
const canvasSfc = readWebFile('src/components/workflow/WorkflowCanvas.vue')

describe('workflow confirmations use the shared confirm dialog', () => {
  it('leaves no ModalDialog with an empty body (a confirm dressed as a form) behind', () => {
    const offenders: string[] = []
    for (const file of vueFiles(webSrcRoot())) {
      const sfc = readFileSync(file, 'utf8')
      for (const m of sfc.matchAll(/<ModalDialog\b[\s\S]*?<\/ModalDialog>/g)) {
        const block = m[0]
        // 把 header 与 footer 摘掉后只剩文案的，就是一句问话，应当走 useDialog。
        const body = block
          .replace(/<template #header>[\s\S]*?<\/template>/, '')
          .replace(/<template #footer>[\s\S]*?<\/template>/, '')
          .replace(/<ModalDialog\b[^>]*>/, '')
        const tags = new Set([...body.matchAll(/<([a-zA-Z][\w-]*)/g)].map((x) => x[1]))
        const wordingOnly = tags.size > 0 && [...tags].every((tag) => ['p', 'span', 'br'].includes(tag))
        if (wordingOnly) offenders.push(`${file}: ${block.replace(/\s+/g, ' ').slice(0, 120)}`)
      }
    }
    expect(offenders, 'confirm-style dialogs must use useDialog().confirm()').toEqual([])
  })

  it('asks the leave guard through dialog.confirm, with the three-way save/discard pair', () => {
    expect(canvasSfc).toMatch(/dialog\.confirm\(t\('workflow\.canvas\.unsavedDesc'\)/)
    expect(canvasSfc).toMatch(/extraText:\s*t\('workflow\.canvas\.discard'\)/)
    expect(canvasSfc).toMatch(/confirmText:\s*t\('common\.save'\)/)
    expect(canvasSfc).not.toMatch(/leaveDialogOpen/)
  })

  it('asks the delete confirmations through dialog.confirm and keeps them dangerous', () => {
    expect(canvasSfc).toMatch(/dialog\.confirm\(confirmDeleteText\.value[\s\S]*?dangerous:\s*true/)
    expect(listSfc).toMatch(/dialog\.confirm\(t\('workflow\.list\.deleteConfirm'[\s\S]*?dangerous:\s*true/)
    // 删除流程那句「运行记录会保留」的说明用 hint 口子，不再自己写 <p>
    expect(listSfc).toMatch(/hint:\s*t\('workflow\.list\.deleteHint'\)/)
    expect(listSfc).not.toMatch(/deleteOpen/)
  })
})

