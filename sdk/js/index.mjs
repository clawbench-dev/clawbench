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

/** 列项目里的一层目录（需要清单声明 `file.list`）。 */
export function list(path) {
  return getClient().list(path)
}

/** 调一个外部服务。需要清单里声明 `net.fetch`，并在清单的 `outbound` 里声明过这个服务名。 */
export function outbound(service, options) {
  return getClient().outbound(service, options)
}

/** 写当前项目里的一个文件（需要清单声明 `file.write`）。 */
export function writeFile(path, content) {
  return getClient().writeFile(path, content)
}

/** 最近一次收到的宿主环境（主题/语言/缩放）。 */
export function getContext() {
  return getClient().getContext()
}

/** 订阅宿主环境变化；返回取消订阅函数。 */
export function onContext(fn) {
  return getClient().onContext(fn)
}

/** 流式调平台代发的能力（目前只有 `ai.ask` 支持）。 */
export function invokeStream(capability, payload, onDelta, options) {
  return getClient().invokeStream(capability, payload, onDelta, options)
}

/** 流式调应用自己的后端（带后台的应用才需要）。 */
export function requestStream(method, path, body, onDelta, options) {
  return getClient().requestStream(method, path, body, onDelta, options)
}

export function request(method, path, body) {
  return getClient().request(method, path, body)
}

export function onDataChange(fn) {
  return getClient().onDataChange(fn)
}

export function dataChanged() {
  return getClient().dataChanged()
}

/** 把一条内容做成可拖到聊天区的拖拽（在 dragstart 里调用）。 */
export function dragItem(event, item) {
  return getClient().dragItem(event, item)
}

/** 告诉平台这次拖拽结束了（可选，主界面十秒后也会自己丢掉载荷）。 */
export function dragItemEnd() {
  return getClient().dragItemEnd()
}

export function injectChat(text, files) {
  return getClient().injectChat(text, files)
}

/** 打开本应用自己的某个专家的聊天。text 只放进输入框，不自动发送。 */
export function openChat(payload) {
  return getClient().openChat(payload)
}

/** 用平台的文件查看器打开一个文件（路径相对项目根，或项目外的绝对路径）。 */
export function openFile(path) {
  return getClient().openFile(path)
}

export function upload(file, filename) {
  return getClient().upload(file, filename)
}

export default { getClient, invoke, list, outbound, writeFile, getContext, onContext, onDataChange, dataChanged, invokeStream, requestStream, request, dragItem, dragItemEnd, injectChat, openChat, openFile, openWorkflow, upload }
