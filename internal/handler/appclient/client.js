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
 * 为什么应用页面不能自己 fetch：它跑在不带 allow-same-origin 的沙箱 iframe 里，
 * 文档 origin 是 opaque（"null"）。在浏览器看来，页面里任何请求都是跨站：
 * 预检被鉴权中间件拒掉、响应也没有 CORS 头，结果统一是
 * "TypeError: Failed to fetch"。这不是网络问题，是沙箱的必然结果。
 *
 * 所以页面把"我要请求这个路径"交给父页面（平台界面），父页面用平台自己的同源
 * 身份发出去，再把结果原样送回来。这段脚本就是协议的另一半。
 *
 * 这段文件同时是 npm 包 `@xulongzhe/clawbench-app-sdk` 的浏览器入口，和平台内置的那份
 * 逐字节相同（仓库里有测试盯着，见 internal/handler/appclient）。
 */
;(function () {
  'use strict'

  var KEY = '__clawbenchHostApp'
  /**
   * 拖拽载荷的 MIME 类型，和主界面 `web/src/utils/itemDrag.ts` 里的
   * ITEM_DRAG_MIME 是同一份契约（页面在 iframe 里，import 不到那边）。
   */
  var ITEM_DRAG_MIME = 'application/x-clawbench-item'
  var TIMEOUT_MS = 60000
  var seq = 0
  var pending = {}
  /** 正在进行的流式请求：id → { onDelta, finish }。 */
  var streams = {}
  /** 最近一次从父页面收到的宿主环境（主题/语言/缩放）。 */
  var contextValue = null
  var contextHandlers = []
  /** 数据可能变了的订阅者（AI 每轮结束、或同一应用的其它视图改过数据）。 */
  var dataHandlers = []

  /** 父页面；被当普通网页直接打开时返回 null。 */
  function host() {
    return window.parent && window.parent !== window ? window.parent : null
  }

  function noHostError() {
    return new Error(
      'clawbench: this page is not running inside the ClawBench app frame, so it cannot reach the platform',
    )
  }

  function send(payload) {
    var target = host()
    if (!target) return Promise.reject(noHostError())

    var id = 'r' + ++seq
    var promise = new Promise(function (resolve, reject) {
      var timer = setTimeout(function () {
        delete pending[id]
        reject(new Error('clawbench: request timed out'))
      }, TIMEOUT_MS)
      pending[id] = function (msg) {
        clearTimeout(timer)
        resolve(msg)
      }
    })

    payload[KEY] = 'request'
    payload.id = id
    try {
      target.postMessage(payload, '*')
    } catch (err) {
      delete pending[id]
      return Promise.reject(err)
    }
    return promise
  }

  window.addEventListener('message', function (ev) {
    var data = ev.data
    if (!data) return
    if (data[KEY] === 'context') {
      contextValue = data.context || null
      for (var i = 0; i < contextHandlers.length; i++) contextHandlers[i](contextValue)
      return
    }
    if (data[KEY] === 'dataChanged') {
      for (var k = 0; k < dataHandlers.length; k++) dataHandlers[k]()
      return
    }
    if (data[KEY] === 'streamChunk') {
      var stream = streams[data.id]
      if (stream && stream.onDelta && typeof data.text === 'string' && data.text) stream.onDelta(data.text)
      return
    }
    if (data[KEY] === 'streamEnd') {
      var ending = streams[data.id]
      if (ending) ending.finish(data)
      return
    }
    if (data[KEY] !== 'response' || typeof data.id !== 'string') return
    var done = pending[data.id]
    if (!done) return
    delete pending[data.id]
    done(data)
  })

  /**
   * 发一次请求。路径相对于本应用的前缀：
   *   - 纯前端应用只允许 'invoke'（平台的能力代发入口）；
   *   - 带后台的应用可以访问自己的任意接口，例如 'api/self'。
   */
  /**
   * 从一次失败响应里取出"给人看的"那句话。
   *
   * 三层优先级：传输层的 error（连不上、路径不合法等，父页面直接给的）→
   * 响应体的 error 字段（平台接口的正常错误形状）→ `HTTP <code>`。
   *
   * 只取第一层是不够的：应用自己的后端回 `{"error":"项目里没有 TODO.md…"}` 时
   * msg.error 是空的，用户界面上就只剩一个 `HTTP 404`，真正的原因被扔掉了。
   */
  function errorMessage(msg) {
    if (msg && typeof msg.error === 'string' && msg.error) return msg.error
    var body = msg && msg.body
    if (typeof body === 'string' && body) return body
    if (body && typeof body === 'object') {
      if (typeof body.error === 'string' && body.error) return body.error
      if (typeof body.message === 'string' && body.message) return body.message
    }
    return 'HTTP ' + (msg && msg.status)
  }

  function request(method, path, body) {
    return send({
      method: method || 'GET',
      path: String(path || ''),
      body: body,
    }).then(function (msg) {
      if (!msg.ok) {
        var err = new Error(errorMessage(msg))
        err.status = msg.status
        err.body = msg.body
        throw err
      }
      return msg.body
    })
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
    var target = host()
    if (!target) return Promise.reject(noHostError())

    var id = 's' + ++seq
    var signal = options && options.signal
    return new Promise(function (resolve, reject) {
      var settled = false
      function cleanup() {
        delete streams[id]
        if (signal && signal.removeEventListener) signal.removeEventListener('abort', onAbort)
      }
      function onAbort() {
        if (settled) return
        target.postMessage({ __clawbenchHostApp: 'streamCancel', id: id }, '*')
      }
      streams[id] = {
        onDelta: typeof onDelta === 'function' ? onDelta : null,
        finish: function (msg) {
          if (settled) return
          settled = true
          cleanup()
          if (msg.ok) {
            resolve({
              text: msg.text || '',
              truncated: !!msg.truncated,
              finishReason: msg.finishReason || '',
            })
            return
          }
          var err = new Error(errorMessage(msg))
          err.status = msg.status
          err.aborted = !!msg.aborted
          reject(err)
        },
      }
      if (signal) {
        if (signal.aborted) {
          cleanup()
          reject(abortError())
          return
        }
        signal.addEventListener('abort', onAbort)
      }
      try {
        target.postMessage({
          __clawbenchHostApp: 'stream',
          id: id,
          method: method || 'POST',
          path: String(path || ''),
          body: body,
        }, '*')
      } catch (err) {
        cleanup()
        reject(err)
      }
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
     * 主题切换、语言切换、界面缩放调整都会触发；页面通常只需要
     * `document.documentElement.dataset.theme = ctx.themeBase`。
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
      var target = host()
      if (!target) return
      target.postMessage({ __clawbenchHostApp: 'dataChanged' }, '*')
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
      return send({
        method: 'POST',
        path: '_upload',
        file: file,
        filename: filename || file.name || 'image',
      }).then(function (msg) {
        if (!msg.ok) {
          var err = new Error(errorMessage(msg))
          err.status = msg.status
          err.body = msg.body
          throw err
        }
        return msg.body
      })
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
     * ⚠️ **沙箱页面里不生效**：页面跑在不带 allow-same-origin 的 iframe 里
     * （origin 是 opaque），对主界面来说是跨源文档，浏览器**不会把拖拽事件投递给
     * 父页面** —— 实测同源 iframe 父页面能收到 dragenter/dragover，沙箱 iframe
     * 一个都收不到，于是"松手落在聊天区"永远不会发生。
     *
     * 想真正实现"从应用里拖一条到聊天区"，用指针事件自己驱动：pointerdown +
     * setPointerCapture，pointermove/pointerup 里把坐标用 postMessage 交给父页面
     * （`__clawbenchHostApp: 'itemDragStart' | 'itemDragMove' | 'itemDragEnd'`，
     * 载荷字段与本方法一致）。完整实现见内置样例 `todo-app` 的 index.html
     * （搜 attachPointerDrag）。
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
      // 真正的载荷走 postMessage 交给主界面。为什么不能只放 dataTransfer：页面
      // 跑在 sandbox iframe 里（origin 是 opaque），对主页面来说是跨源拖拽，
      // 浏览器可能不允许主页面读自定义 MIME —— 那样落点根本认不出这是条目。
      // 这条消息比用户把指针移到聊天区要早得多（dragstart 里同步发出），
      // 所以落点时主界面手上已经有了。没有宿主时（页面被单独打开）忽略即可。
      var target = host()
      if (target) {
        try {
          target.postMessage({ __clawbenchHostApp: 'dragItem', item: payload }, '*')
        } catch (err) {
          // postMessage 失败不影响下面写 dataTransfer：同源时那条路仍然通。
        }
      }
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
      var target = host()
      if (!target) return
      try {
        target.postMessage({ __clawbenchHostApp: 'dragItemEnd' }, '*')
      } catch (err) {
        // 忽略：这只是一次清理提示。
      }
    },

    injectChat: function (text, files) {
      var target = host()
      if (!target) return
      var list = []
      if (Object.prototype.toString.call(files) === '[object Array]') {
        for (var i = 0; i < files.length; i++) {
          var f = files[i]
          if (typeof f === 'string' && f) list.push({ path: f })
          else if (f && typeof f === 'object' && typeof f.path === 'string' && f.path) list.push({ path: f.path })
        }
      }
      target.postMessage(
        { __clawbenchHostApp: 'injectChat', text: String(text || ''), files: list },
        '*',
      )
    },
  }

  // 主动要一次宿主环境。父页面在 iframe load 时也会推，但脚本可能晚于 load
  // 执行（带后台应用的页面常常异步插脚本），这条请求把那个时间窗补上。
  ;(function () {
    var target = host()
    if (target) target.postMessage({ __clawbenchHostApp: 'contextRequest' }, '*')
  })()
})()
