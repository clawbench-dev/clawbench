import { describe, it, expect, beforeEach, vi } from 'vitest'
import {
  itemEntryFromPayload,
  readItemDragData,
  hasItemDragData,
  setItemDragData,
  ITEM_DRAG_MIME,
  setPendingItemDrag,
  hasPendingItemDrag,
  takePendingItemDrag,
  clearPendingItemDrag,
  useAppScopedItem,
} from '@/utils/itemDrag'
import { fileEntryKey, normalizeFileEntry } from '@/utils/fileAttachmentUtils'

/**
 * 应用把一条东西拖到聊天区，载荷是应用自己写的（iframe 里，import 不到宿主）。
 * 所以这一层必须当成不可信输入：形状不对就不认，图片路径只收平台上传。
 *
 * 与 sdk/js/client.js 的 `dragItem` 是同一份契约（字段名和 MIME 字符串），
 * 那边的用例在 sdk/js/client.test.mjs。
 */
function uploadPath(ch = 'a') {
  return '.clawbench/uploads/' + ch.repeat(64) + '.png'
}

function dataTransfer(entries: Record<string, string>) {
  return {
    types: Object.keys(entries),
    getData: (type: string) => entries[type] ?? '',
  } as unknown as DataTransfer
}

describe('itemEntryFromPayload', () => {
  it('标题、正文、图片一起变成一条 item 条目', () => {
    const entry = itemEntryFromPayload({
      title: ' 把导出功能补上 ',
      subtitle: '待办 · 未完成',
      text: '待办 #12',
      images: [uploadPath('a'), uploadPath('b')],
    })
    expect(entry).toEqual({
      path: '',
      kind: 'item',
      title: '把导出功能补上',
      subtitle: '待办 · 未完成',
      text: '待办 #12',
      // 全部收下：卡片只显示第一张，但发送时图片一张都不能丢。
      images: [uploadPath('a'), uploadPath('b')],
    })
  })

  it('图片只收平台上传，别的路径一律丢掉', () => {
    const entry = itemEntryFromPayload({
      title: '带图待办',
      images: ['src/secret.png', '/etc/passwd', uploadPath('c'), '../../x.png'],
    })
    expect(entry?.images).toEqual([uploadPath('c')])
  })

  it('图片重复只留一份', () => {
    const entry = itemEntryFromPayload({ title: 'x', images: [uploadPath('d'), uploadPath('d')] })
    expect(entry?.images).toEqual([uploadPath('d')])
  })

  it('什么都没有就是 null（不能生成一张空卡片）', () => {
    expect(itemEntryFromPayload({})).toBeNull()
    expect(itemEntryFromPayload({ title: '   ', text: '  ' })).toBeNull()
    expect(itemEntryFromPayload(null)).toBeNull()
    expect(itemEntryFromPayload('nope')).toBeNull()
    // 只有被拒的图片、没有别的字段 → 也等于空。
    expect(itemEntryFromPayload({ images: ['src/a.png'] })).toBeNull()
  })

  it('超长文本被截断，不会把整页内容塞进 prompt', () => {
    const entry = itemEntryFromPayload({ title: 'x'.repeat(500), text: 'y'.repeat(9000) })
    expect(entry?.title).toHaveLength(200)
    expect(entry?.text).toHaveLength(8000)
  })

  it('图片最多 8 张', () => {
    const images = Array.from({ length: 12 }, (_, i) => uploadPath('0123456789abcdef'[i]))
    const entry = itemEntryFromPayload({ title: 'x', images })
    expect(entry?.images).toHaveLength(8)
  })
})

describe('拖拽载荷读写', () => {
  it('按 MIME 判断，并由 JSON 读回条目的身份', () => {
    const dt = dataTransfer({ [ITEM_DRAG_MIME]: JSON.stringify({ title: '把导出功能补上', images: [uploadPath('e')] }) })
    expect(hasItemDragData(dt)).toBe(true)
    const entry = readItemDragData(dt)
    expect(entry?.kind).toBe('item')
    expect(entry?.title).toBe('把导出功能补上')
  })

  it('坏载荷当作不是条目拖拽，而不是抛错', () => {
    expect(readItemDragData(dataTransfer({ [ITEM_DRAG_MIME]: '{oops' }))).toBeNull()
    expect(readItemDragData(dataTransfer({ [ITEM_DRAG_MIME]: '{"title":"  "}' }))).toBeNull()
    expect(readItemDragData(dataTransfer({}))).toBeNull()
    expect(hasItemDragData(null)).toBe(false)
  })

  it('宿主自己写载荷时，纯文本频道留个标题做兜底', () => {
    const entries: Record<string, string> = {}
    const dt = {
      types: [],
      setData: (type: string, value: string) => { entries[type] = value },
      getData: (type: string) => entries[type] ?? '',
    } as unknown as DataTransfer
    expect(setItemDragData(dt, { path: '', kind: 'item', title: '待办 A', text: '正文' })).toBe(true)
    expect(entries['text/plain']).toBe('待办 A')
    // 写进去的东西必须能被自己读回来（宿主侧往返）。
    expect(readItemDragData(dataTransfer(entries))?.title).toBe('待办 A')
  })
})

// ── 跨文档交接 ────────────────────────────────────────────────────────────
//
// 应用页面在 sandbox iframe 里，对主页面来说是跨源拖拽，浏览器可能不让主页面读
// 自定义 MIME（连 types 里都可能没有）。所以载荷在 dragstart 时用 postMessage
// 提前交过来，落点先读 dataTransfer，读不到再用这一份。
describe('待落点的条目交接', () => {
  const entry = { path: '', kind: 'item' as const, title: '把导出功能补上', images: [] }

  beforeEach(() => clearPendingItemDrag())

  it('交接后可以被落点取到，且取一次就没了', () => {
    setPendingItemDrag(entry)
    expect(hasPendingItemDrag()).toBe(true)
    expect(takePendingItemDrag()).toMatchObject({ title: '把导出功能补上' })
    // 取走以后不能再用：否则下一次拖别的东西会沿用上一次的内容。
    expect(hasPendingItemDrag()).toBe(false)
    expect(takePendingItemDrag()).toBeNull()
  })

  it('没交接时取不到', () => {
    expect(hasPendingItemDrag()).toBe(false)
    expect(takePendingItemDrag()).toBeNull()
  })

  it('清掉以后不再生效（拖拽被取消）', () => {
    setPendingItemDrag(entry)
    clearPendingItemDrag()
    expect(hasPendingItemDrag()).toBe(false)
  })

  it('过期的交接不再生效', () => {
    vi.useFakeTimers()
    try {
      setPendingItemDrag(entry)
      vi.advanceTimersByTime(11_000)
      expect(hasPendingItemDrag()).toBe(false)
      expect(takePendingItemDrag()).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })

  it('交接 null 等于清掉', () => {
    setPendingItemDrag(entry)
    setPendingItemDrag(null)
    expect(hasPendingItemDrag()).toBe(false)
  })
})

// ── 来源应用（点卡片要能回到那个应用） ──────────────────────────────────────
describe('条目的来源应用', () => {
  const png = uploadPath('f')

  it('载荷里的 appId 会被保留', () => {
    const entry = itemEntryFromPayload({ title: '把导出功能补上', appId: 'todo-app', images: [png] })
    expect(entry?.appId).toBe('todo-app')
  })

  it('删除太长的 appId（会被持久化）', () => {
    const entry = itemEntryFromPayload({ title: 'x', appId: 'a'.repeat(200) })
    expect(entry?.appId).toHaveLength(64)
  })

  it('页面自己写的 appId 会被容器改写成本容器', () => {
    // 页面不能靠这个字段把卡片指到别的应用上。
    const entry = { path: '', kind: 'item' as const, title: 'x', appId: 'someone-else' }
    expect(useAppScopedItem(entry, 'todo-app')?.appId).toBe('todo-app')
  })

  it('容器给不出 id 时把它去掉，而不是留一个假的', () => {
    const entry = { path: '', kind: 'item' as const, title: 'x', appId: 'someone-else' }
    expect(useAppScopedItem(entry, '')?.appId).toBeUndefined()
  })

  it('来源应用是身份的一部分：同名条目来自不同应用不该被合并', () => {
    const a = fileEntryKey({ path: '', kind: 'item', title: '同名', appId: 'app-a' })
    const b = fileEntryKey({ path: '', kind: 'item', title: '同名', appId: 'app-b' })
    expect(a).not.toBe(b)
  })

  it('normalizeFileEntry 不会把 appId 丢掉（每次渲染都会跑）', () => {
    expect(normalizeFileEntry({ path: '', kind: 'item', title: 'x', appId: 'todo-app' }).appId).toBe('todo-app')
  })
})
