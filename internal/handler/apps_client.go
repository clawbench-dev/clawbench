package handler

import (
	"net/http"
)

// appClientScript 是发给应用页面的"客户端脚本"。
//
// # 为什么必须有它
//
// 应用页面跑在不带 allow-same-origin 的沙箱 iframe 里，它文档的 origin 是
// **opaque**（"null"）。这意味着页面里任何 fetch 都是跨站请求：
//
//   - 带 cookie 的请求会被 SameSite 挡掉；
//   - 平台不会给 opaque origin 发 CORS 头（也不该发）；
//   - 预检（OPTIONS）直接被鉴权中间件拒掉。
//
// 结果就是页面里所有 fetch 都是 "TypeError: Failed to fetch"。这不是网络问题，
// 是沙箱的必然结果。
//
// 所以页面**不能自己发请求**。它把"我要请求这个路径"交给父页面（HostAppFrame），
// 父页面是平台同源文档，带 cookie 发出去，再把结果原样送回来。这段脚本就是
// 那半边协议：`window.clawbench.request(...)` / `.invoke(...)`。
//
// # 为什么是公开资源
//
// 页面是 opaque origin，加载这段脚本时浏览器不一定带 cookie。它只是一段协议
// 代码，不含任何秘密，所以放在公开路由上，避免"脚本没加载到，页面全哑"。
const appClientScript = `(function () {
  'use strict';
  var KEY = '__clawbenchHostApp';
  var seq = 0;
  var pending = {};
  var TIMEOUT_MS = 60000;

  function host() {
    // 被直接当普通网页打开时没有父页面，说清楚而不是让调用方等 60 秒。
    return (window.parent && window.parent !== window) ? window.parent : null;
  }

  function send(payload) {
    var p = host();
    if (!p) return null;
    var id = 'r' + (++seq);
    var promise = new Promise(function (resolve, reject) {
      var timer = setTimeout(function () {
        delete pending[id];
        reject(new Error('clawbench: request timed out'));
      }, TIMEOUT_MS);
      pending[id] = function (msg) {
        clearTimeout(timer);
        resolve(msg);
      };
    });
    payload[KEY] = 'request';
    payload.id = id;
    try {
      p.postMessage(payload, '*');
    } catch (err) {
      delete pending[id];
      return Promise.reject(err);
    }
    return promise;
  }

  window.addEventListener('message', function (ev) {
    var d = ev.data;
    if (!d || d[KEY] !== 'response' || typeof d.id !== 'string') return;
    var done = pending[d.id];
    if (!done) return;
    delete pending[d.id];
    done(d);
  });

  function request(method, path, body) {
    return send({ method: method || 'GET', path: String(path || ''), body: body }).then(function (msg) {
      if (!msg.ok) {
        var err = new Error(msg.error || ('HTTP ' + msg.status));
        err.status = msg.status;
        err.body = msg.body;
        throw err;
      }
      return msg.body;
    });
  }

  window.clawbench = {
    // 调平台代发的能力（清单里声明过才放行）。
    invoke: function (capability, payload) {
      return request('POST', 'invoke', { capability: capability, payload: payload });
    },
    // 调应用自己的后端（带后台的应用才需要）。
    request: request,
    // 把一段文字放进聊天输入框（不发送）。
    injectChat: function (text) {
      var p = host();
      if (!p) return;
      p.postMessage({ __clawbenchHostApp: 'injectChat', text: String(text || '') }, '*');
    },
  };
})();
`

// ServeAppClientJS 发出应用页面用的客户端脚本。
func ServeAppClientJS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	// 这段脚本跟着二进制走，URL 里没有指纹，所以不让中间层长期缓存：升级后
	// 页面必须拿到新协议，否则新旧两端对不上。
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(appClientScript))
}
