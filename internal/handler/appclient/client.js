// Code generated from sdk/js/client.js by scripts/sync-app-sdk.sh; DO NOT EDIT.
/*
 * ClawBench App SDK — 应用页面这一侧。
 *
 * 用法（页面里）：
 *
 *   <script src="/clawbench-app-client.js"></script>
 *   <script>
 *     const result = await window.clawbench.invoke('file.read', { path: 'a.md' })
 *   </script>
 *
 * 应用页面与主界面**同页运行**（不再放在隔离的 iframe 里），所以这段脚本直接
 * 发同源请求，不再经父页面转交。
 *
 * 但**应用仍然只应该经这段脚本调平台**，不要自己 `fetch('/api/...')`：
 *  - 平台改一个接口的字段名，经 SDK 调的应用不受影响，裸 fetch 的会静默失效；
 *  - 清单的能力白名单是加在能力入口上的，绕过它就等于没有白名单；
 *  - 出站地址写在清单里、由平台按名字查，裸 fetch 外部地址绕过了那张表。
 * 规则写在 `hosted-apps-dev/AGENTS.md`，靠约定，没有机制拦截。
 *
 * 这段文件同时是 npm 包 `@xulongzhe/clawbench-app-sdk` 的浏览器入口，和平台内置的那份
 * 逐字节相同（仓库里有测试盯着，见 internal/handler/appclient）。
 */
;(function () {
  'use strict'

  var KEY = '__clawbenchHostApp'
  /**
   * 拖拽载荷的 MIME 类型，和主界面 `web/src/utils/itemDrag.ts` 里的
   * ITEM_DRAG_MIME 是同一份契约。
   */
  var ITEM_DRAG_MIME = 'application/x-clawbench-item'
  var TIMEOUT_MS = 60000
  /** 最近一次从宿主收到的环境（主题/语言/缩放）。 */
  var contextValue = null
  var contextHandlers = []
  /** 数据可能变了的订阅者（AI 每轮结束、或同一应用的其它视图改过数据）。 */
  var dataHandlers = []

  /**
   * 本应用在平台上的地址前缀。
   *
   * 页面是从 `/api/apps/<id>/ui/` 发出来的，所以取路径里的第二段就是应用 id。
   * 拿不到 id（比如有人把页面单独拷出来用浏览器打开）时返回 null，
   * 此时所有平台调用都会给一句说得清的错误，而不是发到一个不存在的地址上。
   */
  var appBase = (function () {
    // 同页渲染之后页面是被**注入主文档**的，location 还是主界面的地址
    // （`/`），从路径里解析不出应用 id。平台在挂载每个应用前把 id 写进
    // `window.__clawbenchAppId`，优先用它。
    var injected = window.__clawbenchAppId
    if (typeof injected === 'string' && injected) {
      return '/api/apps/' + encodeURIComponent(injected) + '/'
    }
    // 回退：页面确实是从 /api/apps/<id>/ui/ 单独打开的（调试、旧版 iframe）。
    var m = /^\/api\/apps\/([^/]+)\//.exec(window.location.pathname || '')
    return m ? '/api/apps/' + m[1] + '/' : null
  })()

  function notHostedError() {
    return new Error(
      'clawbench: this page is not being served by ClawBench (it should be at /api/apps/<id>/ui/), so it cannot reach the platform',
    )
  }

  /** 把一次失败响应变成带 status/body 的 Error，文案按三层优先级取。 */
  function toError(status, bodyText, parsed) {
    var err = new Error(errorMessageOf(status, parsed, bodyText))
    err.status = status
    err.body = parsed !== undefined ? parsed : bodyText
    return err
  }

  /**
   * 从一次失败响应里取出"给人看的"那句话。
   *
   * 三层优先级：响应体的 error 字段（平台接口的正常错误形状）→ body 里的
   * message → `HTTP <code>`。
   *
   * 只取最后一层是不够的：应用自己的后端回 `{"error":"项目里没有 TODO.md…"}`
   * 时，用户界面上就只剩一个 `HTTP 404`，真正的原因被扔掉了。
   */
  function errorMessageOf(status, parsed, text) {
    if (parsed && typeof parsed.error === 'string' && parsed.error) return parsed.error
    if (parsed && typeof parsed.message === 'string' && parsed.message) return parsed.message
    if (typeof text === 'string' && text) return text
    return 'HTTP ' + status
  }

  /** 读响应体：优先当 JSON，读不成就是原文。 */
  function readBody(res) {
    return res.text().then(function (text) {
      var parsed
      if (text) {
        try {
          parsed = JSON.parse(text)
        } catch (err) {
          parsed = undefined
        }
      }
      return { text: text, parsed: parsed }
    })
  }

  /**
   * 发一次请求。路径相对于本应用的前缀：
   *   - 'invoke' 是平台的能力代发入口（清单里声明过才放行）；
   *   - 'api/...' 是这个应用自己的后端；
   *   - '_upload' 是图片上传入口。
   *
   * 前导斜杠会被吃掉：`'/api/todos'` 与 `'api/todos'` 等价。
   *
   * 为什么要容错而不是只认一种：写成 `'/api/todos'` 是很自然的手感（看起来像
   * 绝对路径），但拼上去会变成 `/api/apps/x//api/todos`——双斜杠会走到平台的
   * 别处，症状是 405，且报错里看不出是斜杠的问题。让两种写法都对，比在文档里
   * 反复强调一种更可靠。
   */
  function send(method, path, body, options) {
    if (!appBase) return Promise.reject(notHostedError())

    var init = { method: method || 'GET', credentials: 'same-origin', headers: {} }
    var signal = options && options.signal

    if (body && typeof body.file !== 'undefined') {
      // multipart：不能自己设 Content-Type，边界由浏览器生成。
      var form = new FormData()
      form.append('file', body.file, body.filename || 'file')
      init.body = form
      init.method = 'POST'
    } else if (body !== undefined && body !== null) {
      init.headers['Content-Type'] = 'application/json'
      init.body = JSON.stringify(body)
    }

    var controller = null
    if (typeof AbortController !== 'undefined') {
      controller = new AbortController()
      if (signal) {
        if (signal.aborted) {
          controller.abort()
        } else if (signal.addEventListener) {
          signal.addEventListener('abort', function () {
            controller.abort()
          })
        }
      }
      init.signal = controller.signal
    }

    var timer = null
    if (!signal) {
      // 有 AbortSignal 时不设总超时：流式回答的时长由服务端预算控制。
      timer = setTimeout(function () {
        if (controller) controller.abort()
      }, TIMEOUT_MS)
    }

    var rel = String(path == null ? '' : path).replace(/^\/+/, '')
    return fetch(appBase + rel, init).then(
      function (res) {
        if (timer) clearTimeout(timer)
        return readBody(res).then(function (read) {
          if (!res.ok) {
            // 应用进程被后台闲置回收后，转发层会回 409 "app is not running"。
            // 告诉宿主一声，由它决定是否自动拉起并重新加载页面；这里照旧
            // 抛错，应用的调用链不该因为宿主重试而挂起。
            if (res.status === 409 && read.parsed && read.parsed.error === 'app is not running') {
              notifyHost('notRunning')
            }
            throw toError(res.status, read.text, read.parsed)
          }
          return read.parsed !== undefined ? read.parsed : read.text
        })
      },
      function (err) {
        if (timer) clearTimeout(timer)
        if (err && err.name === 'AbortError') {
          var abort = new Error('clawbench: request aborted')
          abort.name = 'AbortError'
          throw abort
        }
        throw err
      },
    )
  }

  /**
   * 发一次请求。路径相对于本应用的前缀：
   *   - 纯前端应用只允许 'invoke'（平台的能力代发入口）；
   *   - 带后台的应用可以访问自己的任意接口，例如 'api/self'。
   */
  function request(method, path, body, options) {
    return send(method || 'GET', String(path || ''), body, options)
  }

  function abortError() {
    var err = new Error('clawbench: request aborted')
    err.name = 'AbortError'
    return err
  }

  /**
   * 发一次流式请求。onDelta 每收到一段文本调用一次，Promise 用完整结果收尾。
   *
   * 不设总超时：流式回答的时长由服务端预算控制，客户端只用 options.signal
   * 取消。取消会同时通知父页面中止上游请求，不是“只是不再听了”。
   */
  function requestStream(method, path, body, onDelta, options) {
    if (!appBase) return Promise.reject(notHostedError())

    var merged = {}
    if (body && typeof body === 'object') {
      for (var key in body) {
        if (Object.prototype.hasOwnProperty.call(body, key)) merged[key] = body[key]
      }
    }
    merged.stream = true

    var signal = options && options.signal
    return request(method || 'POST', String(path || ''), merged, { signal: signal }).then(function (result) {
      // 平台对 stream:true 返回的是 SSE 文本；fetch 已经把整段读完了，
      // 这里把帧拆开交给 onDelta，最后返回 done 帧里的完整结果。
      var text = typeof result === 'string' ? result : ''
      var done = { text: '', truncated: false, finishReason: '' }
      var frames = text.split('\n\n')
      for (var i = 0; i < frames.length; i++) {
        var frame = frames[i]
        if (!frame) continue
        var event = ''
        var dataLines = []
        var lines = frame.split('\n')
        for (var j = 0; j < lines.length; j++) {
          var line = lines[j]
          if (line.indexOf('event:') === 0) event = line.slice(6).trim()
          else if (line.indexOf('data:') === 0) dataLines.push(line.slice(5).trim())
        }
        if (!dataLines.length) continue
        var payload
        try {
          payload = JSON.parse(dataLines.join('\n'))
        } catch (err) {
          continue
        }
        if (event === 'delta') {
          if (typeof onDelta === 'function' && typeof payload.text === 'string' && payload.text) {
            onDelta(payload.text)
          }
        } else if (event === 'done') {
          done = {
            text: payload.text || '',
            truncated: !!payload.truncated,
            finishReason: payload.finishReason || '',
          }
        } else if (event === 'error') {
          var err = new Error(payload.error || 'stream failed')
          err.status = payload.status
          throw err
        }
      }
      return done
    })
  }

  window.clawbench = {
    /** 调平台代发的能力（清单里声明过才放行）。 */
    invoke: function (capability, payload) {
      return request('POST', 'invoke', { capability: capability, payload: payload })
    },

    /**
     * 调一个外部服务。需要清单里声明 `net.fetch`，并在清单的 `outbound`
     * 里为它写一条地址声明。
     *
     * 这里只能报**服务名**，报不出地址——地址由清单定死，所以一个应用
     * 往哪里发数据是可以事先看清楚的。
     *
     *   const r = await clawbench.outbound('weather', {
     *     method: 'GET', path: 'now', query: { city: 'beijing' },
     *   })
     *   // r: {status, headers, body, truncated}
     *
     * `body` 永远是**原始文本**，平台不解析它。把它当 HTML 塞进页面的风险
     * 由调用方自己承担。
     *
     * 凭证（如 `Authorization`）要自己带，且必须先写进清单的 `headers` 白名单。
     * 平台不保存、不注入任何凭证。
     */
    outbound: function (service, options) {
      var opts = options || {}
      var payload = { service: service }
      if (opts.method) payload.method = opts.method
      if (opts.path) payload.path = opts.path
      if (opts.query) payload.query = opts.query
      if (opts.headers) payload.headers = opts.headers
      if (opts.body != null) payload.body = String(opts.body)
      return request('POST', 'invoke', { capability: 'net.fetch', payload: payload })
    },

    /**
     * 列项目里的一层目录。需要清单里声明 `file.list`。
     *
     * path 相对项目根，空串表示根目录。返回 `{path, parent, items, total,
     * truncated}`；`truncated` 为 true 时 items 只是前 500 条（目录优先）。
     */
    list: function (path) {
      return request('POST', 'invoke', { capability: 'file.list', payload: { path: path || '' } })
    },

    /**
     * 写当前项目里的一个文件。需要清单里声明 `file.write`。
     *
     * 路径相对项目根；父目录必须已经存在，不能越出项目，也不能穿过符号链接。
     * 写入是原子的（先写临时文件再改名）。
     */
    writeFile: function (path, content) {
      return request('POST', 'invoke', {
        capability: 'file.write',
        payload: { path: String(path || ''), content: String(content == null ? '' : content) },
      })
    },

    /**
     * 流式调平台代发的能力。onDelta 每收到一段文本调用一次，返回
     * `{text, truncated, finishReason}`。目前只有 `ai.ask` 支持流式。
     *
     * options.signal 可取消；取消会同时中止服务端的模型请求。
     */
    invokeStream: function (capability, payload, onDelta, options) {
      var merged = {}
      if (payload && typeof payload === 'object') {
        for (var key in payload) {
          if (Object.prototype.hasOwnProperty.call(payload, key)) merged[key] = payload[key]
        }
      }
      merged.stream = true
      return requestStream('POST', 'invoke', { capability: capability, payload: merged }, onDelta, options)
    },

    /** 流式调应用自己的后端（带后台的应用才需要）。 */
    requestStream: requestStream,

    /**
     * 最近一次收到的宿主环境：`{theme, themeBase, themeValue, locale, uiScale}`。
     * 还没收到时返回 null。同步返回，不需要 await。
     */
    getContext: function () {
      return contextValue
    },

    /**
     * 订阅宿主环境变化。注册时如果已经有值，会立刻回调一次；返回取消订阅的函数。
     *
     * 主题切换、语言切换、界面缩放调整都会触发。页面通常只需要把 `ctx.themeBase`
     * 写到**自己的根容器**上（如 `root.dataset.theme = ctx.themeBase`）；不要写
     * `documentElement`——那是主界面的根，会改掉整个 ClawBench 的主题。
     */
    onContext: function (fn) {
      if (typeof fn !== 'function') return function () {}
      contextHandlers.push(fn)
      if (contextValue) fn(contextValue)
      return function () {
        var i = contextHandlers.indexOf(fn)
        if (i >= 0) contextHandlers.splice(i, 1)
      }
    },

    /**
     * 订阅"数据可能变了"：AI 完成一轮对话、或同一应用的其它视图（聊天卡片、
     * 别的窗口）改过数据时触发。回调里重新取一次自己的数据即可；平台不知道
     * 数据内容，只转发"变了"这件事。
     *
     * 返回取消订阅的函数。
     */
    onDataChange: function (fn) {
      if (typeof fn !== 'function') return function () {}
      dataHandlers.push(fn)
      return function () {
        var i = dataHandlers.indexOf(fn)
        if (i >= 0) dataHandlers.splice(i, 1)
      }
    },

    /**
     * 告诉宿主"我刚改了自己的数据"，让同一应用的其它视图（左栏页面、卡片）
     * 重新取数。页面自己改完后端之后调一次。
     */
    dataChanged: function () {
      notifyHost('dataChanged')
    },

    /** 调应用自己的后端（带后台的应用才需要）。 */
    request: request,

    /**
     * 上传一张图片，返回平台分配的路径（如 `.clawbench/uploads/<哈希>.png`）。
     *
     * 需要清单里声明 `file.upload`。传上来的图只用于 `injectChat` 的 files：
     * 平台按内容哈希去重，落在项目的 `.clawbench/uploads/` 下。单张上限 2MB，
     * 只接受 PNG / JPEG / GIF / WebP（按内容判断，不看文件名）。
     */
    upload: function (file, filename) {
      if (typeof Blob === 'undefined' || !(file instanceof Blob)) {
        return Promise.reject(new Error('clawbench: upload expects a File or Blob'))
      }
      return send('POST', '_upload', { file: file, filename: filename || file.name || 'image' })
    },

    /**
     * 把文字和/或图片放进聊天输入框（不发送）。
     *
     * `files` 是 `upload` 返回的路径数组（也可以传 `{ path }`）。只挂到待发送区，
     * 用户确认后才发。
     */
    /**
     * 把一条内容写成拖拽载荷：在页面自己的 dragstart 里调用。
     *
     * 同页运行之后拖拽就是普通 HTML5 拖拽：主界面能直接读该事件的 dataTransfer。
     * 
     *   row.addEventListener('dragstart', (e) => {
     *     clawbench.dragItem(e, { title: '把导出功能补上', subtitle: '待办 · 未完成',
     *                             text: '待办 #12', images: [uploaded.path] })
     *   })
     *
     * `event` 是本页面的 dragstart（里面的 `dataTransfer` 必须有），`item` 是
     * `{title, subtitle, text, images}`。文字和图片是同一条附件：落到聊天区是一张
     * 卡片（左侧缩略图取 images[0]），不是"一张图 + 一段字"两条。
     *
     * `images` 只能用 `upload()` 返回的路径：平台只接受自己分配的上传文件，其它
     * 路径会在发送时被服务端拒掉（条目的图片不允许指向项目里的任意文件）。
     *
     * 不需要清单声明能力：它只往 dataTransfer 里写数据，收下并校验的是主界面。
     * 返回是否真的写成功（合成事件里可能没有 dataTransfer）。
     */
    dragItem: function (event, item) {
      var dt = event && event.dataTransfer
      if (!dt || !item) return false
      var images = []
      if (Object.prototype.toString.call(item.images) === '[object Array]') {
        for (var i = 0; i < item.images.length; i++) {
          var img = item.images[i]
          if (typeof img === 'string' && img) images.push(img)
        }
      }
      // 去掉首尾空白再判断"有没有内容"：只填了空格的行不该开始一次空拖拽。
      var title = String(item.title == null ? '' : item.title).trim()
      var text = String(item.text == null ? '' : item.text).trim()
      if (!title && !text && !images.length) return false
      var payload = {
        title: title,
        subtitle: String(item.subtitle == null ? '' : item.subtitle).trim(),
        text: text,
        images: images,
      }
      // 同页之后主界面能直接读这个 dataTransfer（不再是跨源拖拽），
      // 所以只写 MIME 就够了，不需要再额外回传一份载荷。
      try {
        dt.setData(ITEM_DRAG_MIME, JSON.stringify(payload))
        // 拖到普通文本落点时至少还有标题/正文可用。
        dt.setData('text/plain', title || text)
        if ('effectAllowed' in dt) dt.effectAllowed = 'copy'
      } catch (err) {
        return false
      }
      return true
    },

    /**
     * 告诉主界面"这次拖拽结束了"（在页面自己的 dragend 里调用）。
     *
     * 可选：主界面那边十秒后也会自己丢掉这份载荷。调一下只是让它更早清掉，
     * 避免用户取消一次拖拽后马上拖别的东西时读到上一次的内容。
     */
    dragItemEnd: function () {
      // 同页之后主界面自己就能感知 dragend，不需要应用再打招呼。
      // 保留这个方法只是为了让已有写法不至于报错。
    },

    injectChat: function (text, files) {
      var list = []
      if (Object.prototype.toString.call(files) === '[object Array]') {
        for (var i = 0; i < files.length; i++) {
          var f = files[i]
          if (typeof f === 'string' && f) list.push({ path: f })
          else if (f && typeof f === 'object' && typeof f.path === 'string' && f.path) list.push({ path: f.path })
        }
      }
      notifyHost('injectChat', { text: String(text || ''), files: list })
    },

    /**
     * 打开本应用自己的某个专家的聊天。
     *
     * `agent` 可以是清单里的 id，也可以是 app.self 返回的 agentId。宿主会校验
     * 它确实属于当前应用；`text` 只放进输入框，不自动发送。
     */
    openChat: function (payload) {
      var agent = typeof payload === 'string' ? payload : (payload && payload.agent)
      var text = payload && typeof payload === 'object' && typeof payload.text === 'string' ? payload.text : ''
      if (!agent) return
      notifyHost('openChat', { agent: String(agent), text: text })
    },

    /**
     * 打开本应用自带的某个工作流（只读画布，可以直接运行）。
     *
     * `workflow` 可以是清单里的 id，也可以是 app.self 返回的 workflowId。宿主会
     * 校验它确实属于当前应用。
     */
    openWorkflow: function (payload) {
      var workflow = typeof payload === 'string' ? payload : (payload && payload.workflow)
      if (!workflow) return
      notifyHost('openWorkflow', { workflow: String(workflow) })
    },

    /**
     * 用平台自己的文件查看器打开一个文件。
     *
     * `path` 相对项目根，也接受项目外的绝对路径（平台照常打开，并提示这是外部
     * 文件）。平台查看器认的格式就是主界面那一套：文本、Markdown、图片、PDF、
     * Office、drawio、excalidraw、音视频……应用不必自己实现预览。目录不是文件，
     * 会跳到文件管理器。
     *
     * 打开的是**用户**的查看器：应用拿不到文件内容，要内容请用 `file.read`。
     */
    openFile: function (path) {
      if (typeof path !== 'string' || !path.trim()) return
      notifyHost('openFile', { path: path })
    },
  }

  /**
   * 同页之后，"告诉宿主"就是调用宿主挂在这个窗口上的一个函数。
   *
   * 宿主（`HostAppFrame.vue`）在挂载应用页面之前把 `window.__clawbenchHostApp`
   * 装好；应用脚本晚于它执行，所以这里能直接用。拿不到时静默忽略：页面被单独
   * 打开时没有宿主，而这几件事（数据变了、注入聊天、拖拽）本来就是宿主侧的
   * 功能，没有宿主就没什么可做的。
   */
  function notifyHost(kind, payload) {
    var host = window.__clawbenchHostApp
    if (!host || typeof host[kind] !== 'function') return
    try {
      host[kind](payload)
    } catch (err) {
      // 宿主自己出错不该让应用的调用链断掉。
    }
  }

  /**
   * 宿主推送宿主环境（主题、语言、缩放），以及"数据可能变了"的通知。
   *
   * 这两件事以前走 postMessage，现在由宿主直接调这两个函数——它们挂在
   * `window.clawbench` 上（见下面的 `__host*`）。
   */
  function applyContext(context) {
    contextValue = context || null
    for (var i = 0; i < contextHandlers.length; i++) contextHandlers[i](contextValue)
  }

  function fireDataChanged() {
    for (var k = 0; k < dataHandlers.length; k++) dataHandlers[k]()
  }

  // 宿主用的两个入口。挂在 SDK 对象上而不是 window 上：应用作者看到的
  // `window.clawbench` 里只有他自己该用的东西。
  window.clawbench.__hostSetContext = applyContext
  window.clawbench.__hostDataChanged = fireDataChanged
})()
