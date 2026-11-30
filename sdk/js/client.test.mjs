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
  return { client: fakeWindow.clawbench, posted, listeners }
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

