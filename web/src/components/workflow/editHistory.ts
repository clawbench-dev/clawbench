/**
 * 画布编辑的撤销/重做栈：存的是「可保存快照」字符串（见 WorkflowCanvas 的
 * saveableSnapshot），撤回就是把旧快照整张放回去。
 *
 * 纯数据结构，不碰 Vue / Vue Flow，方便单测。上限默认 50 步，超了丢最旧的。
 */
export const EDIT_HISTORY_LIMIT = 50

export interface EditHistory {
  /** 记录一份新快照。和当前那一条相同则忽略；记录后丢弃后面可重做的分支。 */
  record(snapshot: string): void
  /** 撤回一步，返回要恢复的快照；没得撤返回 null。 */
  undo(): string | null
  /** 重做一步，返回要恢复的快照；没得重做返回 null。 */
  redo(): string | null
  canUndo(): boolean
  canRedo(): boolean
  /** 载入一张新图时重置：只保留这一条，清掉撤销/重做。 */
  reset(snapshot: string): void
}

export function createEditHistory(limit = EDIT_HISTORY_LIMIT): EditHistory {
  let entries: string[] = []
  let index = -1
  return {
    record(snapshot) {
      if (index >= 0 && entries[index] === snapshot) return
      entries = entries.slice(0, index + 1)
      entries.push(snapshot)
      if (entries.length > limit) entries = entries.slice(entries.length - limit)
      index = entries.length - 1
    },
    undo() {
      if (index <= 0) return null
      index--
      return entries[index]
    },
    redo() {
      if (index < 0 || index >= entries.length - 1) return null
      index++
      return entries[index]
    },
    canUndo: () => index > 0,
    canRedo: () => index >= 0 && index < entries.length - 1,
    reset(snapshot) {
      entries = [snapshot]
      index = 0
    },
  }
}
