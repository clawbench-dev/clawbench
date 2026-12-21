# 复制为截图：消息 / 代码块 / 表格（设计文档）

日期：2026-12-21
状态：已实现（2026-12-21）
关联：`web/src/components/chat/ChatMessageItem.vue`、`web/src/composables/useCodeBlockHeader.ts`、`web/src/components/common/DataTable.vue`、`web/src/utils/exportMarkdownHtml.ts`、`web/src/utils/clipboard.ts`、`desktop/src/main/bridge.ts`、`desktop/src/preload/index.ts`

## 一、要做什么

三个地方各加一个「复制为图片」：

| 位置 | 现在 | 改完 |
|---|---|---|
| 消息底部复制按钮（`ChatMessageItem.vue:299`） | 点一下直接复制文本 | 点一下弹两项菜单：**复制为文本** / **复制为截图** |
| 代码块表头复制按钮（`useCodeBlockHeader.ts:110`） | 点一下直接复制代码 | 改成下拉菜单：**复制代码** / **复制为图片** |
| 表格复制（注入的 markdown 表格 `useCodeBlockHeader.ts:271`、DataTable 组件 `DataTable.vue:308`） | 已有菜单：Markdown / HTML / TSV（DataTable 另有 CSV） | 菜单末尾加一项 **复制为图片** |

口径（已与用户确认）：**照屏幕所见** —— 当前主题、当前折叠状态原样搬走，图片底部加一条品牌页脚。自己实现栅格化，复用现有 CSS 内联 / 公式字体 / 图片内联三件套。

## 二、图片长什么样

- **消息**：截 `.chat-message` 去掉底部 `.chat-meta-bar`（时间 + 操作按钮）。含发言人头像行（`.msg-speaker`）、@ 摘要行、气泡（`.msg-card`）。不含任何抽屉、浮层、提示框。
- **代码块**：截 `.code-block-wrapper`，表头保留语言标签，按钮换成纯装饰（截图前把按钮删掉，表头高度不变）。
- **表格**：注入表格截 `.table-block-wrapper`；DataTable 截 `.dt` 根元素（表头栏保留模式按钮的静态外观，操作按钮删掉）。
- **底部页脚**：栅格化完成后在 canvas 上另画一条 38 设计像素高（`FOOTER_HEIGHT`）的横条 —— **整块右对齐**，右边缘贴着 12px pad：`ClawBench` 字样（当前主题的 `--text-primary`、600 字重）+ 左边一颗 `assets/logo-64.png` 圆形 logo（`?inline` 导入成 data URI，和 `exportMarkdownHtml.ts:46` 同一写法）。整块从右往左量宽度再落笔，所以 logo 取不到时名称仍贴右 pad。不在 DOM 里做，避免再引入一段依赖主题的 CSS。

## 三、怎么把 DOM 变成 PNG

浏览器没有「对元素截图」的 API，只能自己画。流程（全部在前端）：

1. **克隆 + 清理** `prepareSnapshotClone(el)`（纯函数，可单测）
   - `cloneNode(true)`；删掉 `.chat-meta-bar`、各类抽屉、`.table-block-copy-menu`、按钮里的图标（只留表头文字）。
   - **展开滚动容器**：表格 `.dt-scroll` 的 `max-height: min(60vh,420px)`、长代码块的 `overflow:auto` 在克隆上改成 `max-height:none; overflow:visible`，否则截到的是半张表。
2. **挂到隐藏宿主**：`position:fixed; left:-9999px; top:0; width:<原宽>px; visibility:hidden`，挂在 `document.body` 下（布局要真实存在才能量高度）。宿主上补 `data-theme` / `data-theme-base` / `data-hljs-theme` 与 `container-type: inline-size; container-name: chat-pane`，让 `[data-theme=…]` 变量块与 `@container chat-pane` 圆角规则照常命中。
3. **内联 CSS**：把 `exportMarkdownHtml.ts:302` 的 `serializeCss`、`:261` 的 `selectorReferencesContent`、`:1698` 的 `escapeRegExp`、`:1726` 的 `readInlineRootVars` 抽到共享模块 `web/src/utils/cssSerialize.ts`，导出时与截图共用同一份（导出模块的测试继续钉住它）。
4. **内联字体**：新增 `buildUsedFontCss(container)`：从根变量 `--font-ui` / `--font-mono` 与克隆里实际用到的 `font-family` 收集族名，在 `document.styleSheets` 的 `CSSFontFaceRule` 里找到对应 src，`fetch` 成 data URI 拼成 `@font-face`。一套逻辑同时覆盖内置字体（`web/src/assets/self-hosted-fonts.css`）、用户自定义字体（`/api/fonts/file`）。公式仍用现成的 `buildKatexFontCss`（`utils/katexFontEmbed.ts:104`）。
5. **内联图片**：把 `exportMarkdownHtml.ts:115` 的 `inlineImages`（`/api/fs/raw/` → `/api/file/batch-base64`）抽到 `web/src/utils/inlineMedia.ts`，两处共用。外链 `http(s)` 图片先尝试 `fetch` 成 blob → data URI；跨域被拒就换成一张「图片无法嵌入」占位块（不留空白）。
6. **拼 SVG 栅格化**：`<svg xmlns><foreignObject width height>…XHTML…</foreignObject></svg>` → Blob URL → `Image` → `canvas.drawImage`。克隆的外层要带 `xmlns="http://www.w3.org/1999/xhtml"`；Blob URL 用完 `revokeObjectURL`。
7. **倍率与上限**：`scale = min(devicePixelRatio, 2)`；若 `宽*scale` 或 `高*scale` 超过 16384，先把 scale 降到能放下（不低于 1）；再放不下就**明确报错**（toast「这条消息太长，截图放不下」），绝不输出白图。
8. **画页脚**：在 canvas 上补一条页脚带，右对齐写「圆形 logo + 产品名」（不再有标语与溯源小字）。

模块划分（新增文件）：

| 文件 | 职责 |
|---|---|
| `web/src/utils/cssSerialize.ts` | 从 `exportMarkdownHtml.ts` 抽出的 `serializeCss` / `readInlineRootVars` / `selectorReferencesContent` |
| `web/src/utils/inlineMedia.ts` | 从 `exportMarkdownHtml.ts` 抽出的 `inlineImages` |
| `web/src/utils/snapshotCapture.ts` | `prepareSnapshotClone`（纯）、`computeScale`（纯）、`captureElementToPng(el, opts)`（编排 1–8） |
| `web/src/utils/imageClipboard.ts` | `copyPngBlob(blobPromise)`：各端写剪贴板 / 降级落盘，返回 `'copied' \| 'saved'` |
| `web/src/utils/blockImageCopy.ts` | 块级入口 `copyBlockAsImage(el, kind)`（代码块 / 表格共用，含 toast 与错误提示） |

## 四、怎么把图片放进剪贴板

按宿主依次尝试，失败就降级，每条路都给出用户看得见的反馈：

1. **原生桥（新增可选方法）** `ClawBenchNative.writeClipboardImage?(base64Png: string): Promise<void>`
   - `clawbenchNative.ts:490` 附近加声明（可选方法，只增不改，不触发协议号 +1）。
   - 桌面：`desktop/src/preload/index.ts` 加一行 + `desktop/src/main/bridge.ts` 注册 `native:write-clipboard-image`，复用 `screenshot.ts:432` 那套 `clipboard.write([new ClipboardItem({'image/png': blob})])`（Electron 44 已移除 `writeImage`）。IPC 参数是 base64，主进程解码成 `Uint8Array` 再包 Blob。
   - 安卓 / 鸿蒙第一版**不实现**（安卓往剪贴板放图片要经 FileProvider 授权，很多 App 粘贴不出来），走第 3 条。
2. **浏览器** `navigator.clipboard.write([new ClipboardItem({'image/png': promise})])`
   - 只有 https / localhost 可用（`window.isSecureContext`）。**手势陷阱**：写剪贴板必须在点击的同一拍发起，中间 await 一次截图就会丢用户激活 —— 所以 `ClipboardItem` 要在点击处理里**同步**构造，值传一个 `Promise<Blob>`。
3. **降级落盘**：`utils/download.ts:608` 的 `downloadBlob`（桌面/浏览器走下载；安卓写 `Downloads/ClawBench` 并发完成通知；鸿蒙弹保存位置选择）。toast 写明「已保存为图片」，不假装复制成功。

分享页（`readOnly` + `allowLocalActions`）保留这两个动作：截图与写剪贴板都不需要登录态或活会话。

## 五、界面改动

- **消息复制按钮**：`CopyButton`（`components/common/CopyButton.vue`）在聊天里改为受控模式，外面套 `PopupMenu`（`ChatStopMenu.vue` 的用法）。按钮本身保持纯图标（lucide `copy`），`aria-haspopup` / `aria-expanded`；菜单两项带文字。选「复制为文本」后按钮闪勾（沿用 `.is-copied` 反馈），选「复制为截图」成功后 toast「已复制图片」/「已保存为图片」。
- **代码块表头**：从单按钮改成和表格一样的下拉（`data-action="open-copy-menu"` + `.code-block-copy-menu`，样式沿用 `css/table.css:146` 的菜单，类名换成通用 `.block-copy-menu` 或复制一份）。菜单项：`copy-code`、`copy-image`。
  - 影响面：`useCodeBlockHeader.ts` 的 `handleCodeBlockClick`（`:158`）、`utils/exportMarkdownHtml.ts:924` 的导出脚本文本（独立 .html 里也要能弹出并处理这个菜单，至少 `copy-code` 要能复制）、`components/common/__tests__/BlockLandscape.component.test.ts:312` 等断言 `[data-action="copy"]` 的测试。全屏浮层（`BlockLandscape.vue`）克隆同一份 HTML，事件委托走同一函数，自动可用。
- **表格注入菜单**：`useCodeBlockHeader.ts:271` 的 `copyMenuItems` 加 `{ action: 'copy-image', label: gt('tableBlock.copyImage') }`，`handleTableBlockClick` 加分支；导出脚本的表格分支同步加一项（导出文档里可用同样的栅格化？不 —— 独立 .html 不带打包好的工具，**导出文档里不放「复制为图片」**，这一项只在应用内出现；注入的 HTML 在导出前由导出流程剥掉该项）。
- **DataTable 菜单**：`DataTable.vue:308` 的 `pop.kind === 'copy'` 加一个按钮，调 `copyBlockAsImage(rootRef)`。
- **i18n**（`zh.ts` / `en.ts`）：`chat.message.copyAsText`（复制为文本）、`chat.message.copyAsImage`（复制为截图）、`chat.message.copiedImage`（已复制图片）、`chat.message.imageSaved`（图片已保存）、`chat.message.imageTooLarge`（这条消息太长，截图放不下）、`common.copyImage`（复制为图片）、`codeBlock.copyCode`（复制代码）、`tableBlock.copyImage`、`dataTable.copyImage`。导出脚本里内联的文案仍是自己的一份（现有做法）。

## 六、测试

- **单测（Vitest）**
  - `cssSerialize.test.ts`：抽出来的函数行为与现有 `exportMarkdownHtml.test.ts` 一致（导出模块自己的测试一条不改、继续绿）。
  - `snapshotCapture.test.ts`：`prepareSnapshotClone` 删掉 `.chat-meta-bar` / 菜单 / 抽屉，展开 `.dt-scroll` 的 max-height；`computeScale` 的降倍率与超限返回 null；`captureElementToPng` 在 jsdom 里把 `Image`/`canvas.toBlob` mock 掉，断言 SVG 里带内联 CSS、字体 data URI、logo 页脚参数。
  - `imageClipboard.test.ts`：桥 → `navigator.clipboard.write` → `downloadBlob` 三级分派与各自返回值；非安全上下文直接走落盘；ClipboardItem 在同步阶段构造（断言调用时机）。
  - `useCodeBlockHeader.test.ts`：代码块菜单注入与 `copy-code` / `copy-image` 分支；表格菜单多一项。
  - `DataTable` 复制菜单多一项。
  - `ChatMessageItem.test.ts`：现有「点复制按钮就复制文本」的断言（`:725`、`:889`、`:1047`）改成「点按钮开菜单 → 点『复制为文本』才复制」，并新增「点『复制为截图』调用 capture」。
- **E2E（Playwright）** 一条 spec：真实消息上点复制 → 复制为截图，用 `page.evaluate` 截获 `navigator.clipboard.write` 的 Blob，断言是 PNG、宽高 > 0、像素不是纯色（抽样非空白）、页脚带里有 logo 的深色像素。

## 七、已知取舍

- **远程图片**：对方站点不允许跨域时截不到，用占位块代替，并在 toast 里点出张数。
- **超长消息**：自动降倍率，仍超画布上限就报错，不输出白图。
- **安卓 / 鸿蒙**：第一版落盘保存而不是写剪贴板；后续若要写剪贴板，加桥方法即可，前端不用改。
- **滚动容器一律展开**：截图里的表格 / 代码块是完整内容，不是屏幕上滚了一半的样子 —— 这是「块截图」该有的口径。
- **导出 HTML 不带「复制为图片」**：独立 .html 没有打包好的栅格化工具；注入的菜单项在导出时剥掉。
- **协议号**：只在 `clawbenchNative.ts` 增加可选方法，属于兼容性增长，不 +1（`scripts/lib/client-guard.mjs` 对 TS 接口按「可增不可删/不可变必填」判定）。

## 八、落地顺序

1. 抽 `cssSerialize.ts` + `inlineMedia.ts`，跑 `exportMarkdownHtml` 现有测试确认无回归。
2. `snapshotCapture.ts`（克隆清理、倍率、栅格化、页脚）+ 单测。
3. `imageClipboard.ts` + 桌面桥（preload / bridge）+ 单测。
4. 消息复制菜单 + `ChatMessageItem` 测试改造。
5. 代码块下拉 + 表格菜单项 + DataTable 菜单项 + 导出脚本同步 + 测试。
6. i18n 两份语言包 + 键名守卫测试。
7. `npm run build`；一条 E2E 验证真实像素。
