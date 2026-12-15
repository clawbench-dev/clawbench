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

/** 拖到聊天区时交给平台的一条内容（标题 + 正文 + 图片合成一条附件）。 */
export interface ClawbenchDragItem {
  /** 卡片上最大的一行文字，通常是这条东西的名字。 */
  title?: string
  /** 卡片上的次要一行（例如「待办 · 未完成」）。 */
  subtitle?: string
  /** 正文，原样交给 AI。 */
  text?: string
  /**
   * 图片路径，只能用 `upload()` 返回的值（如 `.clawbench/uploads/<哈希>.png`）。
   * 平台只接受自己分配的上传文件；卡片展示第一张，其余照样随条目一起发送。
   */
  images?: string[]
}

/** 调外部服务时可以带的东西。只有清单 `outbound` 里允许的方法与请求头才会生效。 */
export interface ClawbenchOutboundOptions {
  /** 默认 GET。 */
  method?: string
  /** 追加在清单里那个地址前缀后面的片段。 */
  path?: string
  query?: Record<string, string>
  /** 只有清单里声明过的请求头名才能带。 */
  headers?: Record<string, string>
  body?: string
}

/** `outbound` 的返回。`body` 永远是原始文本，平台不解析。 */
export interface ClawbenchOutboundResult {
  status: number
  headers: Record<string, string>
  body: string
  truncated: boolean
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
  /** 调清单 `outbound` 里声明过的外部服务；需要清单里声明 `net.fetch`。 */
  outbound(service: string, options?: ClawbenchOutboundOptions): Promise<ClawbenchOutboundResult>
  /** 写当前项目里的一个文件；需要清单里声明 `file.write`。 */
  writeFile(path: string, content: string): Promise<{ ok: boolean; path: string }>
  /** 最近一次收到的宿主环境；还没收到时返回 null。 */
  getContext(): ClawbenchContext | null
  /**
   * 订阅宿主环境变化；注册时已有值会立刻回调一次，返回取消订阅函数。
   * 主题只写应用自己的根容器（`root.dataset.theme = ctx.themeBase`），
   * 不要写 `document.documentElement`——那是主界面的根。
   */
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
  /**
   * 把一条内容写成拖拽载荷：在页面自己的 `dragstart` 里调用。
   *
   * ⚠️ 沙箱页面里**不生效**：页面在不带 `allow-same-origin` 的 iframe 里，对主界面
   * 来说是跨源文档，浏览器不会把拖拽事件投递给父页面。要真正实现"从应用里拖一条
   * 到聊天区"，用指针事件驱动并把坐标 postMessage 给父页面，见内置 `todo-app`。
   *
   * 返回是否写成功（合成事件里可能没有 `dataTransfer`）。
   */
  dragItem(event: DragEvent, item: ClawbenchDragItem): boolean
  /** 告诉平台这次拖拽结束了（在页面自己的 `dragend` 里调用，可选）。 */
  dragItemEnd(): void
  /** 把文字和/或图片放进聊天输入框（只放进去，不发送）。 */
  injectChat(text: string, files?: Array<string | { path: string }>): void
  /**
   * 打开本应用自己的某个专家的聊天。
   *
   * `agent` 可以是清单里的 id，也可以是 `app.self` 返回的 `agentId`；宿主会
   * 校验它属于当前应用。`text` 只放进输入框，不自动发送。
   */
  openChat(payload: { agent: string; text?: string }): void
  /**
   * 打开本应用自带的某个工作流（只读画布，可以直接运行）。
   *
   * `workflow` 可以是清单里的 id，也可以是 `app.self` 返回的 `workflowId`；宿主
   * 会校验它属于当前应用。
   */
  openWorkflow(payload: { workflow: string } | string): void
  /**
   * 用平台的文件查看器打开一个文件（与在文件管理器里双击完全一致）。
   *
   * `path` 相对项目根，也接受项目外的绝对路径。应用拿不到文件内容——要看内容用
   * `invoke('file.read', { path })`。
   */
  openFile(path: string): void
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
export declare function outbound(service: string, options?: ClawbenchOutboundOptions): Promise<ClawbenchOutboundResult>
export declare function writeFile(path: string, content: string): Promise<{ ok: boolean; path: string }>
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
export declare function dragItem(event: DragEvent, item: ClawbenchDragItem): boolean
export declare function dragItemEnd(): void
export declare function injectChat(text: string, files?: Array<string | { path: string }>): void
export declare function openChat(payload: { agent: string; text?: string }): void
export declare function openWorkflow(payload: { workflow: string } | string): void
/** 用平台的文件查看器打开一个文件（路径相对项目根，或项目外的绝对路径）。 */
export declare function openFile(path: string): void
export declare function upload<T = { path: string; name: string; size: number; deduped: boolean }>(
  file: Blob,
  filename?: string,
): Promise<T>

declare const _default: {
  getClient: typeof getClient
  invoke: typeof invoke
  list: typeof list
  outbound: typeof outbound
  writeFile: typeof writeFile
  getContext: typeof getContext
  onContext: typeof onContext
  onDataChange: typeof onDataChange
  dataChanged: typeof dataChanged
  invokeStream: typeof invokeStream
  requestStream: typeof requestStream
  request: typeof request
  dragItem: typeof dragItem
  dragItemEnd: typeof dragItemEnd
  injectChat: typeof injectChat
  openChat: typeof openChat
  openWorkflow: typeof openWorkflow
  openFile: typeof openFile
  upload: typeof upload
}
export default _default
