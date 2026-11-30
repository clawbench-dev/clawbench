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
  var TIMEOUT_MS = 60000
  var seq = 0
  var pending = {}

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
    if (!data || data[KEY] !== 'response' || typeof data.id !== 'string') return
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
  function request(method, path, body) {
    return send({
      method: method || 'GET',
      path: String(path || ''),
      body: body,
    }).then(function (msg) {
      if (!msg.ok) {
        var err = new Error(msg.error || 'HTTP ' + msg.status)
        err.status = msg.status
        err.body = msg.body
        throw err
      }
      return msg.body
    })
  }

  window.clawbench = {
    /** 调平台代发的能力（清单里声明过才放行）。 */
    invoke: function (capability, payload) {
      return request('POST', 'invoke', { capability: capability, payload: payload })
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
          var err = new Error(msg.error || 'HTTP ' + msg.status)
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
})()
