// image family — ViewImage: the request (which file, which question) and the
// result (the picture itself).
//
// The click handler for the preview lives here too, as the declaration's
// `onAction`: clicking the picture opens the same file the header's open button
// does, so the image can be zoomed in the file viewer. The path rides on the
// <img> because the drawer body is rebuilt from an HTML string (no component
// refs).
//
// Moved verbatim out of utils/renderToolDetail.ts; the emitted HTML is pinned
// byte for byte by utils/__tests__/renderGolden.test.ts.

import type { RenderDecl, ToolOutputCtx } from '@/utils/renderModuleTypes.ts'
import type { ToolInput } from '@/utils/toolRenderKit.ts'
import { escapeHtml } from '@/utils/html.ts'
import { resolveFilePath, fileOpenButtonHtml } from '@/composables/useFilePathAnnotation.ts'
import { gt } from '@/composables/useLocale'
import { store } from '@/stores/app.ts'
import { ANNOTATION_SKIP_ATTR } from '@/utils/annotationScope.ts'
import {
  mountHtmlOutput,
  mountHtmlInput,
  str,
  imagePreviewSrc,
  renderJsonFallback,
  renderStatusOutput,
} from '@/utils/toolRenderKit.ts'
// `Image` shadows the DOM constructor inside this module — alias it.
import { Image as ImageIcon } from 'lucide-vue-next'
import { localizedToolName } from '@/utils/toolNames.ts'

/** ViewImage input keys that carry the image path, in priority order. */
const VIEW_IMAGE_PATH_KEYS = ['image_path', 'file_path', 'path', 'imagePath']

function viewImagePath(input: ToolInput): string {
  for (const key of VIEW_IMAGE_PATH_KEYS) {
    const value = str(input[key])
    if (value) return value
  }
  return ''
}

/**
 * Render the ViewImage (CodeBuddy) tool call: the file it was asked to look at
 * and the question it was asked about that file.
 *
 * The RESULT is not text at all — CodeBuddy returns the image as an
 * `[{type:"image_url",…}]` content block, which is why the picture lives in the
 * OUTPUT section (see renderViewImageOutput) while this view only describes what
 * was requested.
 */
function renderViewImage(input: ToolInput): string {
  const imagePath = viewImagePath(input)
  const query = str(input.query) || str(input.prompt)

  if (!imagePath && !query) return renderJsonFallback(input)

  const projectRoot = store.state.projectRoot || ''
  const homeDir = store.state.homeDir || ''
  const resolvedPath = imagePath ? resolveFilePath(imagePath, projectRoot, homeDir) : null
  const displayPath = resolvedPath || imagePath.replace(/^\.\//, '')

  let html = '<div class="image-view-view">'

  if (imagePath) {
    // Same header as Read/Write: path + open button (the file viewer is where
    // the image can be zoomed).
    html += `<div class="tool-file-header" ${ANNOTATION_SKIP_ATTR}>`
    html += `<span class="tool-file-path">${escapeHtml(displayPath)}</span>`
    if (resolvedPath) html += fileOpenButtonHtml(resolvedPath)
    html += '</div>'
  }

  if (query) {
    html += '<div class="image-view-query">'
    html += `<span class="image-view-label">${escapeHtml(gt('tool.viewImage.query'))}</span>`
    html += `<div class="image-view-query-text">${escapeHtml(query)}</div>`
    html += '</div>'
  }

  html += '</div>'
  return html
}

/**
 * Whether a tool output is an image content-block payload — either the JSON
 * array/object CodeBuddy returns or a bare data URL.
 *
 * The test must survive TRUNCATION: the payload is capped at 50 KB, so
 * `JSON.parse` fails on every real call and the closing brackets never arrive.
 */
function isImagePayload(text: string): boolean {
  if (/^data:image\//i.test(text)) return true
  if (!/^[[{]/.test(text)) return false
  return /"type"\s*:\s*"image(?:_url)?"/.test(text) || /"url"\s*:\s*"data:image\//i.test(text)
}

/**
 * The image as a complete data URL, or '' when the payload was clipped (the
 * normal case) or is not an image at all.
 *
 * `JSON.parse` is the completeness test: a truncated payload cannot parse, so a
 * successful parse means the whole base64 arrived (only images under the 50 KB
 * cap fit). A BARE data URL is deliberately not accepted — nothing about the
 * string says whether it was clipped, and a half-length base64 renders as a
 * broken image.
 */
function completeImageDataUrl(text: string): string {
  const trimmed = text.trim()
  if (!/^[[{]/.test(trimmed)) return ''
  try {
    const parsed = JSON.parse(trimmed)
    const blocks = Array.isArray(parsed) ? parsed : [parsed]
    for (const block of blocks) {
      if (!block || typeof block !== 'object') continue
      const b = block as ToolInput
      const url = str((b.image_url as ToolInput | undefined)?.url) || str(b.url)
      if (/^data:image\//i.test(url)) return url
    }
  } catch {
    // Clipped payload — no complete data URL.
  }
  return ''
}

/**
 * Render the ViewImage result — the picture itself, which is what the tool
 * actually returns.
 *
 * The payload is clipped at the backend's 50 KB output cap, so every real
 * screenshot arrives cut mid-base64 and cannot be decoded. The preview therefore
 * comes from the input's `image_path` (the same file the tool read); the data
 * URL is only used when it happens to be complete. Printing the clipped base64
 * — what the JSON fallback used to do — buries the answer under 50 KB of noise.
 *
 * Non-image output (an argument-validation error, "file not found") is the only
 * part the user can act on, so it is rendered as-is.
 */
function renderViewImageOutput(output: string, ctx?: ToolOutputCtx): string {
  const trimmed = output.trim()
  if (!trimmed) return ''
  if (!isImagePayload(trimmed)) return renderStatusOutput(trimmed)

  const imagePath = viewImagePath((ctx?.input || {}) as ToolInput)
  const projectRoot = store.state.projectRoot || ''
  const homeDir = store.state.homeDir || ''
  const resolvedPath = imagePath ? resolveFilePath(imagePath, projectRoot, homeDir) : null

  // A plain <img>, deliberately NOT the markdown `.lightbox-img` marker: the
  // lightbox only reacts to a click in touch mode (on desktop it needs its own
  // view button), while here a click routes through the tool action handler to
  // the file viewer on every platform.
  if (imagePath) {
    return '<div class="image-view-preview">'
      + `<img class="image-view-img" src="${escapeHtml(imagePreviewSrc(resolvedPath || imagePath))}"`
      + ` data-file-path="${escapeHtml(resolvedPath || imagePath)}" alt="" loading="lazy">`
      + '</div>'
  }

  const dataUrl = completeImageDataUrl(trimmed)
  if (dataUrl) {
    return `<div class="image-view-preview"><img class="image-view-img" src="${escapeHtml(dataUrl)}" alt=""></div>`
  }
  return ''
}

const decls: RenderDecl[] = [
  {
    bindings: ['tool:ViewImage'],
    presentation: 'expand',
    icon: ImageIcon,
    category: 'file',
    title: () => localizedToolName('ViewImage'),
    mount: mountHtmlInput(renderViewImage),
    mountOutput: mountHtmlOutput(renderViewImageOutput),
    onAction: (event, emit) => {
      const img = (event.target as HTMLElement).closest('.image-view-img') as HTMLElement | null
      if (!img) return false
      const filePath = img.getAttribute('data-file-path')
      if (filePath) emit('file-open', { path: filePath })
      return true
    },
  },
]

export default decls
