// 「全部组件清单」的数据来源：用 import.meta.glob 扫 web/src/components 下所有
// .vue，构建期就定下来，永远和磁盘一致——不会出现清单漏了一个组件的情况。
//
// 公共组件（components/common/）有可交互样例，其余只列路径与分类。
const modules = import.meta.glob('@/components/**/*.vue')

export interface CatalogEntry {
  /** 组件名（文件名去扩展名） */
  name: string
  /** web/src 下的相对路径 */
  path: string
  /** 分类目录名，如 common / chat / settings */
  group: string
  /** 是否有可交互样例 */
  live: boolean
}

export function buildCatalog(liveNames: readonly string[]): CatalogEntry[] {
  const live = new Set(liveNames)
  return Object.keys(modules)
    .map((key) => {
      const path = key.replace(/^.*\/components\//, '')
      const parts = path.split('/')
      const name = parts[parts.length - 1].replace(/\.vue$/, '')
      return {
        name,
        path: `web/src/components/${path}`,
        group: parts.length > 1 ? parts[0] : '(root)',
        live: live.has(name) && parts[0] === 'common',
      }
    })
    .sort((a, b) => a.group.localeCompare(b.group) || a.name.localeCompare(b.name))
}

/** 按分类分组，供清单区展示。 */
export function groupCatalog(entries: CatalogEntry[]): Array<{ group: string; items: CatalogEntry[] }> {
  const map = new Map<string, CatalogEntry[]>()
  for (const e of entries) {
    const list = map.get(e.group)
    if (list) list.push(e)
    else map.set(e.group, [e])
  }
  return [...map.entries()]
    .map(([group, items]) => ({ group, items }))
    .sort((a, b) => (a.group === 'common' ? -1 : b.group === 'common' ? 1 : a.group.localeCompare(b.group)))
}
