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

/** 目录里的一个条目，形状与文件管理器一致。 */
export interface ClawbenchDirEntry {
  name: string
  type: 'dir' | 'file' | 'image'
  modified?: string
  size?: number
  supported?: boolean
  symlink?: boolean
  broken?: boolean
  ignored?: boolean
}

/** `file.list` 的返回。`truncated` 为 true 时 items 只是前若干条（目录优先）。 */
export interface ClawbenchDirListing {
  path: string
  parent: string | null
  items: ClawbenchDirEntry[]
  total: number
  truncated: boolean
}

/** 页面能拿到的宿主环境。 */
export interface ClawbenchContext {
  /** 解析后的主题 id，如 `gruvbox-dark`。 */
  theme: string
  /** 深色还是浅色，页面通常只需要这个。 */
  themeBase: 'dark' | 'light'
  /** 用户的原始设置，可能是 `auto`。 */
  themeValue: string
  locale: string
  uiScale: number
}

/** 流式调用的取消选项。 */
export interface ClawbenchStreamOptions {
  signal?: AbortSignal
}

/** 流式调用的最终结果；`text` 是完整答案，不只是增量。 */
export interface ClawbenchStreamResult {
  text: string
  truncated: boolean
  finishReason: string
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
  /** 列项目里的一层目录；需要清单里声明 `file.list`。 */
  list(path?: string): Promise<ClawbenchDirListing>
  /** 最近一次收到的宿主环境；还没收到时返回 null。 */
  getContext(): ClawbenchContext | null
  /** 订阅宿主环境变化；注册时已有值会立刻回调一次，返回取消订阅函数。 */
  onContext(fn: (ctx: ClawbenchContext) => void): () => void
  /**
   * 订阅"数据可能变了"：AI 完成一轮对话、或同一应用的其它视图改过数据时触发。
   * 回调里重新取一次自己的数据即可；返回取消订阅函数。
   */
  onDataChange(fn: () => void): () => void
  /** 告诉宿主"我刚改了自己的数据"，让同一应用的其它视图重新取数。 */
  dataChanged(): void
  /** 流式调平台代发的能力（目前只有 `ai.ask` 支持）。 */
  invokeStream(
    capability: string,
    payload: unknown,
    onDelta: (text: string) => void,
    options?: ClawbenchStreamOptions,
  ): Promise<ClawbenchStreamResult>
  /** 流式调应用自己的后端（带后台的应用才需要）。 */
  requestStream(
    method: string,
    path: string,
    body: unknown,
    onDelta: (text: string) => void,
    options?: ClawbenchStreamOptions,
  ): Promise<ClawbenchStreamResult>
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
export declare function list(path?: string): Promise<ClawbenchDirListing>
export declare function getContext(): ClawbenchContext | null
export declare function onContext(fn: (ctx: ClawbenchContext) => void): () => void
export declare function onDataChange(fn: () => void): () => void
export declare function dataChanged(): void
export declare function invokeStream(
  capability: string,
  payload: unknown,
  onDelta: (text: string) => void,
  options?: ClawbenchStreamOptions,
): Promise<ClawbenchStreamResult>
export declare function requestStream(
  method: string,
  path: string,
  body: unknown,
  onDelta: (text: string) => void,
  options?: ClawbenchStreamOptions,
): Promise<ClawbenchStreamResult>
export declare function request<T = unknown>(method: string, path: string, body?: unknown): Promise<T>
export declare function injectChat(text: string, files?: Array<string | { path: string }>): void
export declare function upload<T = { path: string; name: string; size: number; deduped: boolean }>(
  file: Blob,
  filename?: string,
): Promise<T>

declare const _default: {
  getClient: typeof getClient
  invoke: typeof invoke
  list: typeof list
  getContext: typeof getContext
  onContext: typeof onContext
  onDataChange: typeof onDataChange
  dataChanged: typeof dataChanged
  invokeStream: typeof invokeStream
  requestStream: typeof requestStream
  request: typeof request
  injectChat: typeof injectChat
  upload: typeof upload
}
export default _default
