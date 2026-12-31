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
 * 应用页面现在与主界面同页运行，SDK 直接用 `fetch` 发同源请求。所以这个世界
 * 需要三样东西：一个带路径的 `location`、一个记录调用的 `fetch`、一个可选的
 * 宿主对象（`window.__clawbenchHostApp`，由 HostAppFrame 装上）。
 */
function setup(options = {}) {
  const calls = []
  const fetched = []
  const fakeWindow = {}
  const host = options.host || null
  if (host) fakeWindow.__clawbenchHostApp = host

  const fetchImpl = async (url, init) => {
    fetched.push({ url, init })
    const reply = options.respond ? options.respond(url, init) : null
    return reply || new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
  }

  fakeWindow.location = { pathname: options.pathname || '/api/apps/demo/ui/' }
  // 同页渲染下平台会在挂载每个应用前写入 id；SDK 优先用它。
  if (options.appId) fakeWindow.__clawbenchAppId = options.appId

  const context = {
    window: fakeWindow,
    location: fakeWindow.location,
    fetch: fetchImpl,
    FormData,
    // SDK 用 `file instanceof Blob` 判断参数，所以 vm 里必须也有 Blob，
    // 否则传进去的真 Blob 会因为跨 realm 而认不出来。
    Blob,
    AbortController,
    setTimeout,
    clearTimeout,
    JSON,
    String,
    Object,
    Promise,
    Error,
    // 控制台不该在这个脚本里被调用；给了也只是兜底。
    console,
  }
  vm.runInNewContext(source, context)
  return { api: fakeWindow.clawbench, fetched, calls, window: fakeWindow }
}

/** 让微任务跑完。 */
const tick = () => new Promise((r) => setTimeout(r, 0))

test('invoke 以 net.fetch 之外的能力名打到本应用的 invoke 入口', async () => {
  const { api, fetched } = setup({
    respond: () => Response.json({ text: 'hi' }),
  })
  const result = await api.invoke('ai.ask', { prompt: 'x' })

  assert.equal(fetched[0].url, '/api/apps/demo/invoke')
  assert.equal(fetched[0].init.method, 'POST')
  assert.deepEqual(JSON.parse(fetched[0].init.body), {
    capability: 'ai.ask',
    payload: { prompt: 'x' },
  })
  assert.deepEqual(result, { text: 'hi' })
})

test('list 是 file.list 的简写', async () => {
  const { api, fetched } = setup()
  await api.list('src')
  assert.equal(JSON.parse(fetched[0].init.body).capability, 'file.list')
  assert.deepEqual(JSON.parse(fetched[0].init.body).payload, { path: 'src' })
})

test('outbound 只提交服务名，不提交地址', async () => {
  const { api, fetched } = setup()
  await api.outbound('weather', { path: 'now', query: { city: 'bj' } })

  const body = JSON.parse(fetched[0].init.body)
  assert.equal(body.capability, 'net.fetch')
  assert.equal(body.payload.service, 'weather')
  assert.equal(body.payload.path, 'now')
  // 地址由清单定死：这里绝不能出现 http(s)。
  assert.ok(!JSON.stringify(body).includes('http'))
})

test('request 带不带前导斜杠都拼对', async () => {
  // 这条钉的是一类真实会犯的错：写 '/api/todos' 是很自然的手感，但朴素拼接会
  // 变成 /api/apps/demo//api/todos（双斜杠），症状是 405 且看不出原因。
  for (const path of ['api/todos', '/api/todos', '///api/todos']) {
    const { api, fetched } = setup()
    await api.request('GET', path)
    assert.equal(fetched[0].url, '/api/apps/demo/api/todos', `path=${path}`)
  }
})

test('request 保留方法、路径与请求体', async () => {
  const { api, fetched } = setup()
  await api.request('POST', 'api/todos', { title: 'x' })
  assert.equal(fetched[0].init.method, 'POST')
  assert.equal(fetched[0].init.headers['Content-Type'], 'application/json')
  assert.deepEqual(JSON.parse(fetched[0].init.body), { title: 'x' })
})

test('失败响应变成带状态码的错误，文案取响应体里的 error', async () => {
  const { api } = setup({
    respond: () => Response.json({ error: '项目里没有 TODO.md' }, { status: 404 }),
  })
  await assert.rejects(api.request('GET', 'api/x'), (err) => {
    assert.equal(err.status, 404)
    assert.match(err.message, /项目里没有 TODO\.md/)
    return true
  })
})

test('响应不是 JSON 时原样给字符串，不硬当 JSON 解', async () => {
  const { api } = setup({
    respond: () => new Response('plain text', { status: 200 }),
  })
  assert.equal(await api.request('GET', 'api/x'), 'plain text')
})

test('不在平台下运行时给出可读的错误，而不是发到一个假地址', async () => {
  // 页面被单独打开（路径不是 /api/apps/<id>/ui/）时没有应用前缀。
  const { api } = setup({ pathname: '/' })
  await assert.rejects(api.invoke('ai.ask', { prompt: 'x' }), /not being served by ClawBench/)
})

test('getContext / onContext：推到就回调，注册即回调，取消后不再收到', async () => {
  const { api } = setup()
  const seen = []
  const off = api.onContext((ctx) => seen.push(ctx))

  api.__hostSetContext({ locale: 'zh', uiScale: 1 })
  assert.deepEqual(seen, [{ locale: 'zh', uiScale: 1 }])
  assert.deepEqual(api.getContext(), { locale: 'zh', uiScale: 1 })

  off()
  api.__hostSetContext({ locale: 'en' })
  assert.equal(seen.length, 1)
})

test('onDataChange 收到宿主的通知，取消后不再收到', async () => {
  const { api } = setup()
  let hits = 0
  const off = api.onDataChange(() => {
    hits++
  })

  api.__hostDataChanged()
  assert.equal(hits, 1)
  off()
  api.__hostDataChanged()
  assert.equal(hits, 1)
})

test('dataChanged 调宿主，不经过平台接口', async () => {
  const calls = []
  const { api, fetched } = setup({
    host: {
      dataChanged: () => calls.push('dataChanged'),
      injectChat: () => {},
      dragItem: () => {},
      dragItemEnd: () => {},
    },
  })

  api.dataChanged()
  assert.deepEqual(calls, ['dataChanged'])
  // 这条必须有：宿主通知不该产生一次网络请求。
  assert.equal(fetched.length, 0)
})

test('injectChat 把文字与图片交给宿主，不等待回应', async () => {
  const got = []
  const { api } = setup({
    host: {
      dataChanged: () => {},
      injectChat: (p) => got.push(p),
      dragItem: () => {},
      dragItemEnd: () => {},
    },
  })

  api.injectChat('放进输入框', ['a.png', { path: 'b.png' }, '', 7])
  // 用 JSON 比而不是 deepEqual：对象是在 vm 的另一个 realm 里造的，原型不同，
  // deepEqual 会判"结构相同但不是同一个引用"。真正要验的是内容。
  assert.equal(
    JSON.stringify(got[0]),
    JSON.stringify({ text: '放进输入框', files: [{ path: 'a.png' }, { path: 'b.png' }] }),
  )
})

test('没有宿主时 injectChat / dataChanged 静默无害', () => {
  const { api } = setup()
  // 页面被单独打开时没有宿主；这几个动作不该抛。
  assert.doesNotThrow(() => api.injectChat('x', []))
  assert.doesNotThrow(() => api.dataChanged())
  assert.doesNotThrow(() => api.openFile('README.md'))
})

test('openFile 只把路径交给宿主，不发请求', () => {
  const got = []
  const { api, fetched } = setup({
    host: {
      dataChanged: () => {},
      injectChat: () => {},
      dragItem: () => {},
      dragItemEnd: () => {},
      openFile: (p) => got.push(p),
    },
  })

  api.openFile('docs/方案.docx')

  // 路径原样转交：改写（trim、拼前缀）会让含空格的合法文件名打不开。
  assert.equal(JSON.stringify(got[0]), JSON.stringify({ path: 'docs/方案.docx' }))
  // 打开查看器是界面动作，不该产生一次网络请求。
  assert.equal(fetched.length, 0)
})

test('openFile 的路径不是非空字符串时不惊动宿主', () => {
  const got = []
  const { api } = setup({
    host: {
      dataChanged: () => {},
      injectChat: () => {},
      dragItem: () => {},
      dragItemEnd: () => {},
      openFile: (p) => got.push(p),
    },
  })

  api.openFile('')
  api.openFile('   ')
  api.openFile(undefined)
  api.openFile(42)
  api.openFile({ path: 'a.md' })

  assert.deepEqual(got, [])
})

test('upload 走 _upload，multipart，不带 Content-Type', async () => {
  const { api, fetched } = setup()
  await api.upload(new Blob(['x'], { type: 'image/png' }), 'a.png')

  assert.equal(fetched[0].url, '/api/apps/demo/_upload')
  assert.equal(fetched[0].init.method, 'POST')
  // 边界由浏览器生成，自己设 Content-Type 会让 multipart 解析失败。
  assert.equal(fetched[0].init.headers['Content-Type'], undefined)
  assert.ok(fetched[0].init.body instanceof FormData)
})

test('upload 拒绝非 Blob 参数', async () => {
  const { api } = setup()
  await assert.rejects(api.upload('not a blob'), /expects a File or Blob/)
})

test('invokeStream 拆开 SSE 帧，只把 delta 交给回调', async () => {
  const sse = [
    'event: start\ndata: {"sessionCreated":false}\n\n',
    'event: delta\ndata: {"text":"你"}\n\n',
    'event: delta\ndata: {"text":"好"}\n\n',
    'event: done\ndata: {"text":"你好","truncated":false,"finishReason":"stop"}\n\n',
  ].join('')

  const { api } = setup({
    respond: () => new Response(sse, { status: 200, headers: { 'Content-Type': 'text/event-stream' } }),
  })

  const deltas = []
  const result = await api.invokeStream('ai.ask', { prompt: 'x' }, (d) => deltas.push(d))

  assert.deepEqual(deltas, ['你', '好'])
  assert.equal(result.text, '你好')
  assert.equal(result.finishReason, 'stop')
})

test('invokeStream 的 error 帧变成带状态码的错误', async () => {
  const sse = 'event: error\ndata: {"error":"模型没配","status":504}\n\n'
  const { api } = setup({
    respond: () => new Response(sse, { status: 200, headers: { 'Content-Type': 'text/event-stream' } }),
  })

  await assert.rejects(api.invokeStream('ai.ask', { prompt: 'x' }, () => {}), (err) => {
    assert.equal(err.status, 504)
    assert.match(err.message, /模型没配/)
    return true
  })
})

test('dragItem 把标题、正文和图片写进 dataTransfer', () => {
  const { api } = setup()
  const store = {}
  const event = {
    dataTransfer: {
      setData: (k, v) => {
        store[k] = v
      },
      effectAllowed: '',
    },
  }

  const ok = api.dragItem(event, {
    title: '把导出功能补上',
    subtitle: '待办',
    text: '待办 #12',
    images: ['u/a.png'],
  })

  assert.equal(ok, true)
  const payload = JSON.parse(store['application/x-clawbench-item'])
  assert.equal(payload.title, '把导出功能补上')
  assert.deepEqual(payload.images, ['u/a.png'])
  assert.equal(store['text/plain'], '把导出功能补上')
})

test('dragItem 什么都不带时返回 false，不写脏载荷', () => {
  const { api } = setup()
  const store = {}
  const event = { dataTransfer: { setData: (k, v) => (store[k] = v) } }
  assert.equal(api.dragItem(event, { title: '   ', text: '' }), false)
  assert.deepEqual(store, {})
})

test('dragItem 没有 dataTransfer 时安静失败', () => {
  const { api } = setup()
  assert.equal(api.dragItem({}, { title: 'x' }), false)
})

test('同页渲染：优先用平台注入的 app id，不依赖地址栏', async () => {
  // 页面被注入主文档，地址栏是主界面的 `/`，从路径解析不出应用 id。
  const { api, fetched } = setup({ pathname: '/', appId: 'todo-app' })
  await api.request('GET', 'api/todos')
  await tick()
  assert.equal(fetched[0].url, '/api/apps/todo-app/api/todos')
})

test('没有注入 id 时回退到地址栏（直接打开 /ui/ 的场景）', async () => {
  const { api, fetched } = setup({ pathname: '/api/apps/demo/ui/' })
  await api.request('GET', 'api/todos')
  await tick()
  assert.equal(fetched[0].url, '/api/apps/demo/api/todos')
})

test('openWorkflow 只把流程 id 交给宿主，不发请求', () => {
  const got = []
  const { api, fetched } = setup({
    host: {
      dataChanged: () => {},
      injectChat: () => {},
      dragItem: () => {},
      dragItemEnd: () => {},
      openWorkflow: (p) => got.push(p),
    },
  })

  api.openWorkflow('weekly-report')
  api.openWorkflow({ workflow: 'app.demo.weekly-report' })

  assert.equal(JSON.stringify(got[0]), JSON.stringify({ workflow: 'weekly-report' }))
  assert.equal(JSON.stringify(got[1]), JSON.stringify({ workflow: 'app.demo.weekly-report' }))
  assert.equal(fetched.length, 0)
})

test('openWorkflow 没有流程 id 时不惊动宿主', () => {
  const got = []
  const { api } = setup({
    host: {
      dataChanged: () => {},
      injectChat: () => {},
      dragItem: () => {},
      dragItemEnd: () => {},
      openWorkflow: (p) => got.push(p),
    },
  })
  api.openWorkflow('')
  api.openWorkflow({})
  api.openWorkflow(undefined)
  assert.equal(got.length, 0)
})
test('转发层回 409 app is not running 时通知宿主，照旧抛错', async () => {
  const notified = []
  const { api } = setup({
    host: { notRunning: () => notified.push(true) },
    respond: () => Response.json({ error: 'app is not running' }, { status: 409 }),
  })
  await assert.rejects(api.request('GET', 'api/todos'), (err) => {
    assert.equal(err.status, 409)
    return true
  })
  assert.equal(notified.length, 1)
})

test('其它 409 不触发 notRunning', async () => {
  const notified = []
  const { api } = setup({
    host: { notRunning: () => notified.push(true) },
    respond: () => Response.json({ error: 'todo already exists' }, { status: 409 }),
  })
  await assert.rejects(api.request('POST', 'api/todos'))
  assert.equal(notified.length, 0)
})
