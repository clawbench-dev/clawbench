/**
 * 把容器里的本地图片内联成 data URI —— 导出 HTML 与「复制为图片」共用。
 *
 * 搬到一个没有项目 cookie、也没有项目目录的容器里（独立 .html 文件 / 画进
 * canvas 的 SVG）时，`/api/fs/raw/...` 这种根绝对地址取不到，图片会裂开。
 * 所以先把它们换成 data URI。
 *
 * 外链 http(s) 图片不在这里处理（导出文档里它们需要联网，截图那边另有自己的
 * 处理），只统计数量并记进 issues。
 *
 * 原实现来自 exportMarkdownHtml.ts，行为未变。
 */

/** One image that could not be embedded. */
export interface ImageIssue {
    /** Image path or URL as it appears in the markdown. */
    path: string
    /** Machine-readable reason code (see imageIssueReasonCode). */
    reason: string
    /** Whether it was a skipped local file or an external URL. */
    kind: 'skipped' | 'external'
}

/**
 * Max paths per `/api/file/batch-base64` request. `ServeFileBatchBase64` rejects
 * more than 50 with 400 TooManyPaths, so image inlining is chunked to stay under
 * it. (Note: the sibling `/api/file/batch-exists` limit is 100, not 50.)
 */
const MAX_BATCH_BASE64_PATHS = 50

interface BatchBase64Result {
    mime: string
    data: string
}

interface BatchBase64Skipped {
    path: string
    reason: string
}

interface BatchBase64Response {
    results: Record<string, BatchBase64Result>
    skipped?: BatchBase64Skipped[]
}

/**
 * Extract image paths from /api/fs/raw/ URLs in the container DOM, call
 * batch-base64 API, and replace src with data URIs. Prefers data-full-src
 * (full-size original) over an inline thumbnail src.
 */
export async function inlineImages(container: HTMLElement): Promise<{ skipped: number; external: number; issues: ImageIssue[] }> {
    const imgs = Array.from(container.querySelectorAll('img')) as HTMLImageElement[]
    if (imgs.length === 0) return { skipped: 0, external: 0, issues: [] }

    const issues: ImageIssue[] = []
    let external = 0
    const pathToImg: Map<string, HTMLImageElement[]> = new Map()

    for (const img of imgs) {
        // Prefer the original full-size URL when present (inline src may be a
        // low-res /api/fs/thumb thumbnail); fall back to the visible src.
        const src = img.getAttribute('data-full-src') || img.getAttribute('src') || ''

        // Skip data URIs (already self-contained)
        if (src.startsWith('data:')) continue

        // External URLs (will need internet)
        if (/^(https?:|\/\/)/i.test(src)) {
            external++
            issues.push({ path: src, reason: 'external', kind: 'external' })
            continue
        }

        // Extract path from /api/fs/raw/...?t=...
        const match = src.match(/^\/api\/fs\/raw\/(.+?)(?:\?.*)?$/)
        if (!match) continue

        let imgPath: string
        try {
            imgPath = decodeURIComponent(match[1])
        } catch {
            imgPath = match[1]
        }

        const list = pathToImg.get(imgPath)
        if (list) list.push(img)
        else pathToImg.set(imgPath, [img])
    }

    if (pathToImg.size === 0) return { skipped: 0, external, issues }

    // Batch fetch base64. Chunked because the endpoint rejects more than
    // MAX_BATCH_BASE64_PATHS with 400 TooManyPaths — and a document can easily
    // reference more images than that. Un-chunked, a single oversized request
    // failed the WHOLE batch, so every local image kept its `/api/fs/raw/...`
    // src and showed up broken in the standalone export.
    const paths = Array.from(pathToImg.keys())
    let skipped = 0

    const addSkipped = (path: string, reason: string) => {
        skipped++
        issues.push({ path, reason, kind: 'skipped' })
    }

    const applyResults = (results: BatchBase64Response['results']) => {
        for (const [imgPath, result] of Object.entries(results || {})) {
            const imgsForPath = pathToImg.get(imgPath)
            if (!imgsForPath) continue
            for (const img of imgsForPath) {
                img.setAttribute('src', `data:${result.mime};base64,${result.data}`)
                img.removeAttribute('data-full-src')
            }
            pathToImg.delete(imgPath)
        }
    }

    for (let i = 0; i < paths.length; i += MAX_BATCH_BASE64_PATHS) {
        const chunk = paths.slice(i, i + MAX_BATCH_BASE64_PATHS)
        try {
            const resp = await fetch('/api/file/batch-base64', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ paths: chunk }),
            })

            if (!resp.ok) {
                // API failed — this chunk's images keep their original src.
                for (const p of chunk) addSkipped(p, 'api_error')
                continue
            }

            const data: BatchBase64Response = await resp.json()
            applyResults(data.results)

            // Remaining in this chunk are paths the server skipped. Use the
            // server-reported reason when available.
            const skippedByPath = new Map((data.skipped || []).map(s => [s.path, s.reason]))
            for (const p of chunk) {
                if (pathToImg.has(p)) addSkipped(p, skippedByPath.get(p) || 'unknown')
            }
        } catch {
            // Network error — this chunk's images keep their original src.
            for (const p of chunk) {
                if (pathToImg.has(p)) addSkipped(p, 'network_error')
            }
        }
    }

    return { skipped, external, issues }
}
