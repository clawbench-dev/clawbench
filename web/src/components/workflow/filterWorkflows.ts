/**
 * 流程列表的标题 / 描述过滤：不区分大小写的子串匹配，空关键词原样返回。
 * 抽成纯函数是为了单测不用挂整个组件。
 */
export function filterWorkflows<T extends { name: string; description?: string }>(items: T[], query: string): T[] {
  const q = query.trim().toLowerCase()
  if (!q) return items
  return items.filter(
    (wf) => wf.name.toLowerCase().includes(q) || (wf.description ?? '').toLowerCase().includes(q),
  )
}
