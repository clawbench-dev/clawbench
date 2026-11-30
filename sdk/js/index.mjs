/**
 * ES module 入口。
 *
 * 浏览器里用 `<script src=".../client.js">` 之后，`window.clawbench` 就绪；这个
 * 模块只是给打包器（Vite/webpack）一个正常的 import 入口，不重复实现协议。
 *
 *   import { invoke } from '@xulongzhe/clawbench-app-sdk'
 *   const files = await invoke('file.list', {})
 */

/**
 * 当前页面的客户端。必须在 `client.js` 已经加载之后调用。
 *
 * 之所以不自动注入脚本：脚本地址由**平台**提供（可能不是当前站点），SDK 不该
 * 猜；而且注入是异步的，会让"调用失败"变成时序问题。
 */
export function getClient() {
  if (typeof window === 'undefined' || !window.clawbench) {
    throw new Error(
      '@xulongzhe/clawbench-app-sdk: window.clawbench is missing — load the client script (<script src="/clawbench-app-client.js">) before calling the SDK',
    )
  }
  return window.clawbench
}

export function invoke(capability, payload) {
  return getClient().invoke(capability, payload)
}

export function request(method, path, body) {
  return getClient().request(method, path, body)
}

export function injectChat(text, files) {
  return getClient().injectChat(text, files)
}

export function upload(file, filename) {
  return getClient().upload(file, filename)
}

export default { getClient, invoke, request, injectChat, upload }
