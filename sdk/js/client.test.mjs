import { test } from 'node:test'
import assert from 'node:assert/strict'
import vm from 'node:vm'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

const here = dirname(fileURLToPath(import.meta.url))
const source = readFileSync(join(here, 'client.js'), 'utf8')

/**
 * 在一个假窗口里跑一遍 client.js。
 *
 * 这段脚本的整个世界就是 `window` + `window.parent`，所以不需要 jsdom：给它一个
 * 会记录 postMessage 的父窗口就够了。
 */
function setup(options = {}) {
  const posted = []
  const listeners = []
  const fakeWindow = {
    addEventListener(type, handler) {
      if (type === 'message') listeners.push(handler)
    },
  }
  const parent = {
    postMessage(message) {
      posted.push(message)
      const reply = options.respond ? options.respond(message) : null
      if (reply) {
        // 真 postMessage 是异步投递的，这里也异步，免得测试依赖同步顺序。
        queueMicrotask(() => {
          for (const listener of listeners) listener({ data: reply })
        })
      }
    },
  }
  fakeWindow.parent = options.noHost ? fakeWindow : parent

  vm.runInNewContext(source, {
    window: fakeWindow,
    Promise,
    setTimeout,
    clearTimeout,
    Error,
    String,
    Object,
    Blob,
  })
  // 脚本加载时会主动要一次宿主环境。它不算业务请求，从 posted 里摘掉，
  // 免得既有用例的 posted[0] 全部错位。
  const contextRequests = posted.filter((m) => m.__clawbenchHostApp === 'contextRequest')
  for (let i = posted.length - 1; i >= 0; i--) {
    if (posted[i].__clawbenchHostApp === 'contextRequest') posted.splice(i, 1)
  }
  return { client: fakeWindow.clawbench, posted, listeners, contextRequests }
}

function okReply(body) {
  return (msg) => ({ __clawbenchHostApp: 'response', id: msg.id, ok: true, status: 200, body })
}

test('invoke 把能力和参数交给父页面，并拿到结果', async () => {
  const { client, posted } = setup({ respond: okReply({ files: [] }) })

  const result = await client.invoke('file.list', { path: '.' })

  assert.deepEqual(result, { files: [] })
  assert.equal(posted.length, 1)
  assert.equal(posted[0].__clawbenchHostApp, 'request')
  assert.equal(posted[0].method, 'POST')
  assert.equal(posted[0].path, 'invoke')
  assert.equal(posted[0].body.capability, 'file.list')
  assert.equal(posted[0].body.payload.path, '.')
  assert.match(posted[0].id, /^r\d+$/)
})

test('list 是 file.list 的简写', async () => {
  const { client, posted } = setup({ respond: okReply({ items: [] }) })

  const result = await client.list('src')

  assert.deepEqual(result, { items: [] })
  assert.equal(posted[0].path, 'invoke')
  assert.equal(posted[0].body.capability, 'file.list')
  assert.equal(posted[0].body.payload.path, 'src')
})

test('加载后主动要一次宿主环境', () => {
  const { contextRequests } = setup()

  assert.equal(contextRequests.length, 1)
  assert.equal(contextRequests[0].__clawbenchHostApp, 'contextRequest')
})

test('getContext / onContext 拿到推送，注册即回调，取消后不再收到', () => {
  const { client, listeners } = setup()

  assert.equal(client.getContext(), null)
  const seen = []
  const off = client.onContext((ctx) => seen.push(ctx))

  const ctx = { theme: 'gruvbox-dark', themeBase: 'dark', themeValue: 'auto', locale: 'zh', uiScale: 1.1 }
  for (const listener of listeners) {
    listener({ data: { __clawbenchHostApp: 'context', context: ctx } })
  }
  assert.deepEqual(client.getContext(), ctx)
  assert.deepEqual(seen, [ctx])

  // 注册时已经有值：立刻回调一次，页面不用等下一次变化。
  const late = []
  client.onContext((value) => late.push(value))
  assert.deepEqual(late, [ctx])

  off()
  for (const listener of listeners) {
    listener({ data: { __clawbenchHostApp: 'context', context: { ...ctx, themeBase: 'light' } } })
  }
  assert.equal(seen.length, 1)
})

test('invokeStream 把增量交给 onDelta，并用 done 收尾', async () => {
  const { client, posted, listeners } = setup()

  const deltas = []
  const promise = client.invokeStream('ai.ask', { prompt: 'hi' }, (text) => deltas.push(text))

  assert.equal(posted[0].__clawbenchHostApp, 'stream')
  assert.equal(posted[0].method, 'POST')
  assert.equal(posted[0].path, 'invoke')
  assert.equal(posted[0].body.capability, 'ai.ask')
  assert.equal(posted[0].body.payload.stream, true)

  const id = posted[0].id
  for (const listener of listeners) {
    listener({ data: { __clawbenchHostApp: 'streamChunk', id, text: '你' } })
  }
  for (const listener of listeners) {
    listener({ data: { __clawbenchHostApp: 'streamChunk', id, text: '好' } })
  }
  for (const listener of listeners) {
    listener({
      data: {
        __clawbenchHostApp: 'streamEnd',
        id,
        ok: true,
        status: 200,
        text: '你好',
        truncated: false,
        finishReason: 'stop',
      },
    })
  }

  const result = await promise
  // 对象来自 vm 里的另一个 realm，deepEqual 会因原型不同失败；逐字段断言。
  assert.equal(result.text, '你好')
  assert.equal(result.truncated, false)
  assert.equal(result.finishReason, 'stop')
  assert.deepEqual(deltas, ['你', '好'])
})

test('invokeStream 的 signal 取消会通知父页面，并让 Promise 失败', async () => {
  const { client, posted, listeners } = setup()

  const controller = new AbortController()
  const promise = client.invokeStream('ai.ask', { prompt: 'hi' }, () => {}, { signal: controller.signal })
  const id = posted[0].id

  controller.abort()
  const cancel = posted.find((m) => m.__clawbenchHostApp === 'streamCancel')
  assert.equal(cancel.id, id)

  for (const listener of listeners) {
    listener({
      data: { __clawbenchHostApp: 'streamEnd', id, ok: false, status: 0, error: 'stream aborted', aborted: true },
    })
  }
  await assert.rejects(promise, (err) => err.aborted === true)
})

test('streamEnd 的失败变成带状态码的错误', async () => {
  const { client, posted, listeners } = setup()

  const promise = client.invokeStream('ai.ask', { prompt: 'hi' }, () => {})
  const id = posted[0].id
  for (const listener of listeners) {
    listener({
      data: { __clawbenchHostApp: 'streamEnd', id, ok: false, status: 502, error: 'upstream exploded' },
    })
  }
  await assert.rejects(promise, (err) => err.status === 502 && /upstream exploded/.test(err.message))
})

test('request 保留方法、路径与请求体', async () => {
  const { client, posted } = setup({ respond: okReply({ pid: 1 }) })

  await client.request('GET', 'api/self')

  assert.equal(posted[0].method, 'GET')
  assert.equal(posted[0].path, 'api/self')
  assert.equal(posted[0].body, undefined)
})

test('失败响应变成带状态码的错误', async () => {
  const { client } = setup({
    respond: (msg) => ({
      __clawbenchHostApp: 'response',
      id: msg.id,
      ok: false,
      status: 403,
      error: 'capability not declared',
    }),
  })

  await assert.rejects(client.invoke('share.link', {}), (err) => {
    assert.equal(err.message, 'capability not declared')
    assert.equal(err.status, 403)
    return true
  })
})

test('不在应用框架里时给出可读的错误，而不是挂 60 秒', async () => {
  const { client } = setup({ noHost: true })

  await assert.rejects(client.request('GET', 'api/self'), /not running inside the ClawBench app frame/)
})

test('injectChat 只推内容，不等待回应', () => {
  const { client, posted } = setup()

  client.injectChat('放进输入框的话', ['.clawbench/uploads/a.png', { path: '.clawbench/uploads/b.jpg' }])

  assert.equal(posted.length, 1)
  assert.equal(posted[0].__clawbenchHostApp, 'injectChat')
  assert.equal(posted[0].text, '放进输入框的话')
  // 对象来自 VM 里另一个 realm，deepEqual 会因原型不同而失败，比 JSON 形态。
  assert.deepEqual(JSON.parse(JSON.stringify(posted[0].files)), [
    { path: '.clawbench/uploads/a.png' },
    { path: '.clawbench/uploads/b.jpg' },
  ])
})

test('upload 把图片交给父页面，路径走 _upload', async () => {
  const { client, posted } = setup({ respond: okReply({ path: '.clawbench/uploads/x.png' }) })

  const blob = new Blob([new Uint8Array([1, 2, 3])], { type: 'image/png' })
  const result = await client.upload(blob, 'shot.png')

  assert.equal(result.path, '.clawbench/uploads/x.png')
  assert.equal(posted.length, 1)
  assert.equal(posted[0].path, '_upload')
  assert.equal(posted[0].method, 'POST')
  assert.equal(posted[0].filename, 'shot.png')
  assert.equal(posted[0].file, blob)
})

test('upload 拒绝非 Blob 参数', async () => {
  const { client } = setup()
  await assert.rejects(client.upload('not a file'), /expects a File or Blob/)
})


test('onDataChange 收到宿主的“数据变了”，取消后不再收到', () => {
  const { client, listeners } = setup()

  let calls = 0
  const off = client.onDataChange(() => { calls++ })

  for (const listener of listeners) listener({ data: { __clawbenchHostApp: 'dataChanged' } })
  assert.equal(calls, 1)

  off()
  for (const listener of listeners) listener({ data: { __clawbenchHostApp: 'dataChanged' } })
  assert.equal(calls, 1, '取消订阅后不该再被通知')
})

test('dataChanged 告诉宿主自己改过数据，不经过平台接口', () => {
  const { client, posted } = setup()

  client.dataChanged()

  assert.equal(posted.length, 1)
  assert.equal(posted[0].__clawbenchHostApp, 'dataChanged')
})

test('不在应用框架里时 dataChanged 静默无害', () => {
  const { client } = setup({ noHost: true })
  assert.doesNotThrow(() => client.dataChanged())
})

/** 造一个只记录写入的 dataTransfer。 */
function fakeDataTransfer() {
  const store = {}
  return {
    store,
    effectAllowed: 'uninitialized',
    setData(type, value) { store[type] = value },
  }
}

test('dragItem 把标题、正文和图片写成一个条目载荷', () => {
  const { client } = setup()
  const dt = fakeDataTransfer()
  const png = '.clawbench/uploads/' + 'a'.repeat(64) + '.png'

  const ok = client.dragItem({ dataTransfer: dt }, {
    title: '把导出功能补上',
    subtitle: '待办 · 未完成',
    text: '待办 #12',
    images: [png, '', 42],
  })

  assert.equal(ok, true)
  assert.equal(dt.effectAllowed, 'copy')
  const payload = JSON.parse(dt.store['application/x-clawbench-item'])
  assert.deepEqual(payload, {
    title: '把导出功能补上',
    subtitle: '待办 · 未完成',
    text: '待办 #12',
    // 非字符串项被丢掉：载荷里只保留路径本身。
    images: [png],
  })
  // 落到普通文本落点时至少还有标题可用。
  assert.equal(dt.store['text/plain'], '把导出功能补上')
})

test('dragItem 什么都不带时返回 false，不写脏载荷', () => {
  const { client } = setup()
  const dt = fakeDataTransfer()

  assert.equal(client.dragItem({ dataTransfer: dt }, { title: '  ' }), false)
  assert.equal(client.dragItem({ dataTransfer: dt }, null), false)
  assert.equal(client.dragItem({}, { title: 'x' }), false)
  assert.deepEqual(dt.store, {})
})

test('dragItem 不经过平台接口：没有 dataTransfer 时安静失败', () => {
  const { client, posted } = setup()
  assert.equal(client.dragItem({ dataTransfer: null }, { title: 'x' }), false)
  assert.equal(posted.length, 0, '拖拽是纯前端动作，不该产生 postMessage')
})

test('dragItem 同时把条目交给主界面：跨源拖拽时 dataTransfer 可能读不到', async () => {
  const { client, posted } = setup()
  const dt = fakeDataTransfer()
  const png = '.clawbench/uploads/' + 'b'.repeat(64) + '.png'

  client.dragItem({ dataTransfer: dt }, { title: '把导出功能补上', subtitle: '待办 · 未完成', text: '待办 #12', images: [png] })

  const handoff = posted.find((m) => m.__clawbenchHostApp === 'dragItem')
  assert.ok(handoff, '必须有一条 dragItem 交接消息')
  // 跨 vm 边界的对象原型不同，deepStrictEqual 会比原型：先落成普通 JSON。
  assert.deepEqual(JSON.parse(JSON.stringify(handoff.item)), {
    title: '把导出功能补上',
    subtitle: '待办 · 未完成',
    text: '待办 #12',
    images: [png],
  })
})

test('dragItemEnd 通知主界面这次拖拽结束', async () => {
  const { client, posted } = setup()
  client.dragItemEnd()
  assert.equal(posted.length, 1)
  assert.equal(posted[0].__clawbenchHostApp, 'dragItemEnd')
})

test('页面被单独打开（没有宿主）时 dragItem 仍然写 dataTransfer，不抛错', async () => {
  const { client } = setup({ noHost: true })
  const dt = fakeDataTransfer()
  assert.equal(client.dragItem({ dataTransfer: dt }, { title: 'x' }), true)
  assert.deepEqual(JSON.parse(dt.store['application/x-clawbench-item']), { title: 'x', subtitle: '', text: '', images: [] })
  assert.doesNotThrow(() => client.dragItemEnd())
})

// 应用自己的后端常常回 {"error": "..."}，而传输层的 msg.error 是空的。
// 只读 msg.error 的话，界面上就只剩一个 `HTTP 404`，真正的原因被扔掉了——
// 用户看到的就是「导入 TODO.md → HTTP 404」，不知道该改什么。
test('错误说明优先取响应体里的 error 字段，而不是只报状态码', async () => {
  const { client } = setup({
    respond: (msg) => ({
      __clawbenchHostApp: 'response',
      id: msg.id,
      ok: false,
      status: 404,
      // 传输层没有 error（不是"连不上"，是后端正常回了一个错误体）
      body: { error: '项目里没有 TODO.md。这里要填相对项目根目录的路径。' },
    }),
  })

  await assert.rejects(client.request('POST', 'api/import', { path: 'TODO.md' }), (err) => {
    assert.equal(err.message, '项目里没有 TODO.md。这里要填相对项目根目录的路径。')
    assert.equal(err.status, 404)
    assert.deepEqual(err.body, { error: '项目里没有 TODO.md。这里要填相对项目根目录的路径。' })
    return true
  })
})

test('响应体是纯文本时，用它当消息', async () => {
  const { client } = setup({
    respond: (msg) => ({
      __clawbenchHostApp: 'response',
      id: msg.id,
      ok: false,
      status: 500,
      body: 'plain failure text',
    }),
  })
  await assert.rejects(client.request('GET', 'api/x'), (err) => {
    assert.equal(err.message, 'plain failure text')
    return true
  })
})

test('响应体里也没有可用说明时，退回 HTTP 状态码', async () => {
  const { client } = setup({
    respond: (msg) => ({
      __clawbenchHostApp: 'response',
      id: msg.id,
      ok: false,
      status: 502,
      body: {},
    }),
  })
  await assert.rejects(client.request('GET', 'api/x'), (err) => {
    assert.equal(err.message, 'HTTP 502')
    return true
  })
})
