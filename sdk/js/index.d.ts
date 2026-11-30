/**
 * ClawBench 应用页面 SDK 的类型。
 *
 * 页面运行在沙箱 iframe 里，所有请求都经父页面（平台界面）代发；这些类型描述
 * 的就是那条通道的返回值与错误形状。
 */

/** 请求失败时抛出的错误。 */
export interface ClawbenchRequestError extends Error {
  /** HTTP 状态码；父页面没拿到响应时为 0。 */
  status: number
  /** 平台返回的响应体（可能是 JSON，也可能是纯文本）。 */
  body: unknown
}

export interface ClawbenchClient {
  /**
   * 调应用自己的接口。路径相对于本应用的前缀：
   * 例如 `'api/self'` 实际请求 `/api/apps/<你的应用 id>/api/self`。
   *
   * 纯前端应用只允许 `'invoke'`；带后台的应用可以访问自己的任意路径。
   */
  request<T = unknown>(method: string, path: string, body?: unknown): Promise<T>
  /** 调平台代发的能力；清单里没声明会失败。 */
  invoke<T = unknown>(capability: string, payload?: unknown): Promise<T>
  /**
   * 上传一张图片，返回平台分配的路径（如 `.clawbench/uploads/<哈希>.png`）。
   * 需要清单里声明 `file.upload`；单张上限 2MB，只接受图片。
   */
  upload<T = { path: string; name: string; size: number; deduped: boolean }>(
    file: Blob,
    filename?: string,
  ): Promise<T>
  /** 把文字和/或图片放进聊天输入框（只放进去，不发送）。 */
  injectChat(text: string, files?: Array<string | { path: string }>): void
}

declare global {
  interface Window {
    /** 由 client.js 注入；加载之前是 undefined。 */
    clawbench?: ClawbenchClient
  }
}

/** 当前页面的客户端；client.js 未加载时抛错。 */
export declare function getClient(): ClawbenchClient
export declare function invoke<T = unknown>(capability: string, payload?: unknown): Promise<T>
export declare function request<T = unknown>(method: string, path: string, body?: unknown): Promise<T>
export declare function injectChat(text: string, files?: Array<string | { path: string }>): void
export declare function upload<T = { path: string; name: string; size: number; deduped: boolean }>(
  file: Blob,
  filename?: string,
): Promise<T>

declare const _default: {
  getClient: typeof getClient
  invoke: typeof invoke
  request: typeof request
  injectChat: typeof injectChat
  upload: typeof upload
}
export default _default
