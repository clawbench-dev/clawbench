import { describe, it, expect } from 'vitest'
import { itemEntryFromPayload, readItemDragData, hasItemDragData, setItemDragData, ITEM_DRAG_MIME } from '@/utils/itemDrag'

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
