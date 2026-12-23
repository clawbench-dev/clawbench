import { escapeHtml } from '@/utils/html.ts'
import { splitPath, dirName, normalizeSlashes, isAbsolutePath, toProjectRelative } from '@/utils/path.ts'
import {
    parseLineRanges,
    serializeLineRanges,
    firstLineTarget,
    LINE_SUFFIX_RE,
    LINE_FRAGMENT_RE,
    LINE_TOKEN_SRC,
    type LineRange,
} from '@/utils/lineRanges.ts'
import { store } from '@/stores/app.ts'
import { gt } from '@/composables/useLocale'
import { isShareMode } from '@/share/shareMode'
import { clearCommitHashCache } from '@/composables/useCommitHashAnnotation.ts'
import { clearBranchCache, branchOpenButtonHtml } from '@/composables/useBranchAnnotation.ts'
import { EXTERNAL_LINK_CLASS } from '@/utils/externalLinkNode.ts'
import { isAnnotationSkipped } from '@/utils/annotationScope.ts'
import type { NavigationSurface } from '@/composables/useNavigationContext'
import { isArchiveFilePath } from '@/utils/archivePreview'
// NOTE: do NOT import clearWorktreeCache from useWorktreeAnnotation here —
// that creates a circular dependency (useFilePathAnnotation ↔ useWorktreeAnnotation).
// Instead, we use a lazy indirection registered at init time.
let _clearWorktreeCache: (() => void) | null = null

export function registerWorktreeCacheClearter(fn: () => void) {
  _clearWorktreeCache = fn
}

// ── Dual-candidate resolution types ─────────────────────────────────────────────

/**
 * Result of dual-candidate file path resolution.
 * - primary: preferred path (baseDir-relative if applicable, else projectRoot-relative)
 * - fallback: alternative path (projectRoot-relative). Same as primary when no baseDir
 *   or when both resolutions produce the same result.
 */
export interface ResolveResult {
    primary: string
    fallback: string
}

// ── URI decoding ────────────────────────────────────────────────────────────────

/**
 * Try to decode a percent-encoded URI component.
 * Browsers/DOMPurify may encode non-ASCII chars (e.g. 中文 → %E4%B8%AD%E6%96%87)
 * in href attributes when HTML is inserted via innerHTML/v-html.
 */
function tryDecodeUri(uri: string): string {
    try {
        if (!uri.includes('%')) return uri
        return decodeURIComponent(uri)
    } catch {
        return uri
    }
}

// ── File URI parsing ───────────────────────────────────────────────────────────

/**
 * Matching decoration pairs an AI routinely wraps a path in when it writes a
 * markdown link: ``[label](`path`)`` or `[label]("path")`.
 *
 * CommonMark treats the backticks/quotes as PART OF the destination, and marked
 * percent-encodes the quote family (`%60`/`%22`/`%27`) in the emitted `href`.
 * Both spellings must be recognized. Only a MATCHING pair is decoration — a
 * lone backtick is a real (if unusual) filename character.
 */
const WRAPPING_PAIRS: ReadonlyArray<readonly [string, string]> = [
    ['`', '`'],
    ["'", "'"],
    ['"', '"'],
    ['%60', '%60'],
    ['%27', '%27'],
    ['%22', '%22'],
]

/**
 * Strip ONE matching wrapping decoration pair from a raw path string.
 *
 * Runs before line-suffix parsing because the suffix sits INSIDE the wrapping
 * (`\`src/main.go:10\``) — the suffix regex anchors on `$`, so a trailing
 * backtick would otherwise hide the line target entirely. The empty-content
 * guard keeps a lone decoration character from being reduced to nothing.
 */
function stripWrappingDecoration(raw: string): string {
    for (const [open, close] of WRAPPING_PAIRS) {
        if (raw.length > open.length + close.length && raw.startsWith(open) && raw.endsWith(close)) {
            return raw.slice(open.length, raw.length - close.length)
        }
    }
    return raw
}

export interface ParsedFileUri {
    /** Clean filesystem path (percent-decoded, no file:// / hash / :line suffix). */
    path: string
    /** Earliest line (backward-compat single-target view of lineRanges). */
    lineStart?: number
    /** Earliest range end (omitted for a single-line target). */
    lineEnd?: number
    /** Full parsed range list; empty when no line suffix was present. */
    lineRanges: LineRange[]
}

/**
 * Parse a raw URI/path string into a clean filesystem path and optional line ranges.
 *
 * Supported forms:
 *   - file:///abs/path, file://localhost/abs/path
 *   - /abs/path, rel/path, ../rel/path
 *   - Optional line target: #L10-L20, #L10, #10-20, #10, or a trailing
 *     :10-20 / :10 — plus comma-separated lists (e.g. :90-91,309,938-943)
 *     with optional spaces after commas and an optional `L` prefix per token.
 *
 * Percent-encoded path components are decoded (e.g. %E4%B8%AD → 中).
 * Non-numeric hashes (e.g. "#section") are dropped from the path.
 * A trailing ":N[-M][,N…]" is only treated as a line range when it is the
 * last thing in the string, so Windows drive letters (C:/…) are unaffected.
 */
export function parseFileUri(rawInput: string): ParsedFileUri {
    const input = (rawInput ?? '').trim()
    if (!input) return { path: '', lineRanges: [] }

    // 0. Strip a matching wrapping decoration pair. Must precede the file://
    //    strip below (the decoration wraps the whole URI) and the line-suffix
    //    parse (`\`src/main.go:10\`` has the suffix inside the backticks, where
    //    the `$`-anchored suffix regex can never see it).
    let raw = stripWrappingDecoration(input)

    // 1. Strip the file:// scheme (handles file:///path and file://host/path).
    // Case-insensitive: `FILE://` is the same scheme, and the rejection test
    // above excludes every casing of it from `isOpaqueSchemePath`.
    if (/^file:\/\//i.test(raw)) {
        raw = raw.slice('file://'.length)
        if (!raw.startsWith('/')) {
            // file://host/… → drop the host, keep the absolute path.
            const slash = raw.indexOf('/')
            raw = slash === -1 ? '' : raw.slice(slash)
        }
        // file:///… leaves raw already starting with "/".
    }

    let lineRanges: LineRange[] = []

    // 2. Extract the line fragment from a hash (#L10-L20 / #10 / #section).
    const hashIdx = raw.indexOf('#')
    if (hashIdx !== -1) {
        const hash = raw.slice(hashIdx + 1)
        raw = raw.slice(0, hashIdx)
        if (LINE_FRAGMENT_RE.test(hash)) {
            lineRanges = parseLineRanges(hash)
        }
    }

    // 3. Fall back to a trailing ":N[-M][,N…]" suffix when no hash was present.
    // The suffix is stripped whenever it matches, even if every token is
    // invalid (e.g. ":0") — the path itself stays clean, matching the
    // historical single-range behavior.
    if (lineRanges.length === 0) {
        const cm = raw.match(LINE_SUFFIX_RE)
        if (cm) {
            raw = raw.slice(0, raw.length - cm[0].length)
            lineRanges = parseLineRanges(cm[1])
        }
    }

    // 4. Percent-decode the remaining path.
    if (raw.includes('%')) {
        try {
            raw = decodeURIComponent(raw)
        } catch {
            // Ignore malformed percent sequences; keep the raw path.
        }
    }

    const { lineStart, lineEnd } = firstLineTarget(lineRanges)
    return { path: raw, lineStart, lineEnd, lineRanges }
}

// ── Path resolution helpers ────────────────────────────────────────────────────

/**
 * Resolve a relative path against a base directory.
 * Returns project-relative path if within project, absolute path if outside,
 * or null if resolution fails.
 *
 * All inputs are expected to be normalized to forward slashes.
 * Windows drive prefixes ("E:") are preserved as the leading segment so the
 * result stays a valid absolute drive path (e.g. "E:/git/…") instead of
 * becoming "/E:/git/…".
 */
function resolveRelativePathAgainstBase(path: string, baseDir: string, projectRoot: string): string | null {
    const baseParts = baseDir.split('/').filter(Boolean)
    const segments = path.split('/')
    for (const seg of segments) {
        if (seg === '..') {
            if (baseParts.length > 0) baseParts.pop()
            else return null
        } else if (seg !== '.' && seg !== '') {
            baseParts.push(seg)
        }
    }
    const absolutePath = joinAbsolutePath(baseParts)
    if (projectRoot && absolutePath.startsWith(projectRoot + '/')) {
        return absolutePath.slice(projectRoot.length + 1)
    }
    if (projectRoot && absolutePath === projectRoot) return null
    return absolutePath
}

/**
 * Join path segments into an absolute path, preserving a Windows drive-letter
 * prefix ("E:") so "E:/git/x" stays "E:/git/x" rather than "/E:/git/x".
 * Segments are expected to be forward-slash separated.
 */
function joinAbsolutePath(parts: string[]): string {
    if (parts.length > 0 && /^[A-Za-z]:$/.test(parts[0])) {
        return parts.join('/')
    }
    return '/' + parts.join('/')
}

/**
 * Resolve a relative path against projectRoot only.
 * Returns ResolveResult where primary === fallback (single candidate).
 *
 * projectRoot is expected to be normalized to forward slashes.
 */
function resolveAgainstProjectRoot(path: string, projectRoot: string): ResolveResult | null {
    if (!projectRoot) return null
    const parts = projectRoot.split('/').filter(Boolean)
    const segments = path.split('/')
    for (const seg of segments) {
        if (seg === '..') {
            if (parts.length > 0) parts.pop()
            else return null
        } else if (seg !== '.' && seg !== '') {
            parts.push(seg)
        }
    }
    const absolutePath = joinAbsolutePath(parts)
    if (absolutePath.startsWith(projectRoot + '/')) {
        const rel = absolutePath.slice(projectRoot.length + 1)
        return { primary: rel, fallback: rel }
    }
    if (absolutePath === projectRoot) return null
    return { primary: absolutePath, fallback: absolutePath }
}

// ── Core dual-candidate resolution ─────────────────────────────────────────────

/**
 * Matches a URI scheme prefix: `scheme://`, `scheme:` — but NOT a Windows drive
 * letter. A drive letter is a single ASCII letter followed by `:` (`E:/git/x`,
 * `C:\Users\x`), which is syntactically indistinguishable from a one-letter
 * scheme, so the letter is excluded here and re-allowed by `isWindowsDrivePath`
 * at each call site.
 *
 * `file:` is deliberately NOT matched: it is a real file reference that
 * `parseFileUri` knows how to strip, and treating it as an opaque scheme would
 * lose the path it carries.
 *
 * NO DOT IN THE SCHEME. RFC 3986 permits one (`com.example.app:`), but every
 * scheme this codebase must recognise is dotless (`ftp`, `ssh`, `ws`, `data`,
 * `javascript`), while the shape that must NOT be mistaken for one is exactly
 * `name.ext:line` — `main.go:10`, `README.md:12`, `config.yaml:5-8`,
 * `index.d.ts:3`. Allowing the dot silently disabled `<code>main.go:10</code>`
 * annotations (and their `:line` targets) across the whole app. A dotted scheme
 * is not a form this product emits; a dotted `path:line` is emitted constantly.
 */
const URI_SCHEME_RE = /^(?!file:)[a-zA-Z][a-zA-Z0-9+-]*:/i

/** True for a Windows drive path (`E:/git/x`, `C:\Users\x`) — not a scheme. */
function isWindowsDrivePath(path: string): boolean {
    return /^[a-zA-Z]:[\\/]/.test(path)
}

/**
 * True when `path` is an opaque URI with a scheme other than `file:` — e.g.
 * `ftp://host/a`, `ssh://host`, `data:text/plain`, `javascript:alert(1)`.
 *
 * These must never be resolved as files: the `/` in `ftp://` was being read as
 * a path separator, so `ftp://example.com/a/b` rendered a dead
 * `ftp:/example.com/a/b` chip (the doubled slash collapsed to one).
 */
function isOpaqueSchemePath(path: string): boolean {
    if (isWindowsDrivePath(path)) return false
    return URI_SCHEME_RE.test(path)
}

/**
 * Rejection checks shared by resolveFilePathDual and looksLikeFilePath.
 * Returns true if the path should be rejected (glob, URL, env var, bare identifier).
 */
function shouldRejectPath(path: string): boolean {
    // Note: backslash is NOT rejected — it is the Windows path separator
    // (e.g. E:\git\...). Only glob wildcards and shell chars are rejected.
    if (hasGlobChars(path)) return true
    if (/^https?:\/\//i.test(path)) return true
    if (isOpaqueSchemePath(path)) return true
    if (/\$/.test(path)) return true
    return false
}

/**
 * True when a path is a glob pattern rather than a real file path.
 *
 * Mirrors the backend's `containsGlobChars` (internal/handler/file.go), which
 * short-circuits such paths to `'none'` in `/api/file/batch-exists` WITHOUT
 * touching the filesystem. Keeping the two in sync matters: a mismatch would
 * either annotate a link the server can never resolve, or leave a real file
 * unannotated.
 */
function hasGlobChars(path: string): boolean {
    return /[*?[\]<>]/.test(path) || path.includes('**')
}

/**
 * Resolve a file path with dual-candidate support.
 *
 * Returns a ResolveResult with:
 * - primary: the preferred resolution (baseDir-relative if available and project-internal)
 * - fallback: the projectRoot-relative resolution (for async verification fallback)
 *
 * When there is no baseDir or baseDir === projectRoot, primary === fallback.
 * When baseDir resolves to a project-external absolute path, primary === fallback (projectRoot wins).
 * When baseDir resolves to a different project-internal path, primary = baseDir result, fallback = projectRoot result.
 */
export function resolveFilePathDual(path: string, projectRoot: string, homeDir?: string, baseDir?: string): ResolveResult | null {
    // Normalize Windows backslashes to forward slashes so all prefix matching
    // and segment splitting below is consistent across platforms. The backend
    // returns absolute paths in platform-native form (E:\… on Windows), and
    // chat annotations may carry either separator style.
    // This must happen before the bare-identifier check below, so a Windows
    // directory path written with backslashes (E:\git\…, no extension) is not
    // rejected for lacking a "/" separator.
    path = normalizeSlashes(path)
    projectRoot = normalizeSlashes(projectRoot)
    if (homeDir) homeDir = normalizeSlashes(homeDir)
    if (baseDir) baseDir = normalizeSlashes(baseDir)

    // Reject glob patterns, URLs, env vars
    if (shouldRejectPath(path)) return null
    // Reject bare identifiers without / or file extension
    if (!/\//.test(path) && !/\.[a-zA-Z][a-zA-Z0-9]{0,3}$/.test(path.replace(LINE_SUFFIX_RE, ''))) return null

    // ── Tilde expansion ──
    if (path.startsWith('~/') || path === '~') {
        if (!homeDir) return null
        const expanded = homeDir + path.slice(1)
        if (!projectRoot) return { primary: expanded, fallback: expanded }
        if (expanded.startsWith(projectRoot + '/')) {
            const rel = expanded.slice(projectRoot.length + 1)
            return { primary: rel, fallback: rel }
        }
        if (expanded === projectRoot) return null
        return { primary: expanded, fallback: expanded }
    }

    // ── Absolute path (Unix "/" or Windows drive/UNC) ──
    if (isAbsolutePath(path)) {
        if (!projectRoot) return { primary: path, fallback: path }
        if (path.startsWith(projectRoot + '/')) {
            const rel = path.slice(projectRoot.length + 1)
            return { primary: rel, fallback: rel }
        }
        if (path === projectRoot) return null
        return { primary: path, fallback: path }
    }

    // ── Relative path without any root ──
    if (!projectRoot && !baseDir) {
        const clean = path.replace(/^\.\//, '')
        if (clean.startsWith('../')) return null
        return { primary: clean, fallback: clean }
    }

    // ── Relative path: compute projectRoot candidate (always the fallback) ──
    const projectResult = resolveAgainstProjectRoot(path, projectRoot)

    // No separate baseDir → single candidate
    if (!baseDir || baseDir === projectRoot) {
        return projectResult
    }

    // Normalize baseDir: if project-relative, convert to absolute
    const absBaseDir = isAbsolutePath(baseDir) ? baseDir : (projectRoot + '/' + baseDir)

    // Compute baseDir candidate
    const baseDirResult = resolveRelativePathAgainstBase(path, absBaseDir, projectRoot)

    // baseDir failed or resolved to project-external absolute → projectRoot wins
    if (!baseDirResult || isAbsolutePath(baseDirResult)) {
        return projectResult
    }

    // baseDir resolved to project-internal path → use as primary, projectRoot as fallback
    // If projectResult is project-external (e.g. ../README.md walks above projectRoot),
    // try a stripped fallback: resolve the path without leading ../ segments against projectRoot.
    // This handles the common pattern where ../README.md from a subdirectory is intended
    // to mean the project root's README.md.
    if (!projectResult) return { primary: baseDirResult, fallback: baseDirResult }

    // projectResult is project-external → try stripped fallback
    if (isAbsolutePath(projectResult.primary)) {
        const stripped = path.replace(/^(?:\.\.\/)+/, '')
        if (stripped !== path) {
            const strippedResult = resolveAgainstProjectRoot(stripped, projectRoot)
            if (strippedResult && !isAbsolutePath(strippedResult.primary)) {
                if (baseDirResult === strippedResult.primary) {
                    return strippedResult
                }
                return {
                    primary: baseDirResult,
                    fallback: strippedResult.primary,
                }
            }
        }
        // No valid stripped fallback → single candidate
        return { primary: baseDirResult, fallback: baseDirResult }
    }

    // Same path — no fallback needed
    if (baseDirResult === projectResult.primary) {
        return projectResult
    }

    return {
        primary: baseDirResult,
        fallback: projectResult.primary,
    }
}

/**
 * Convenience wrapper: resolve a file path and return only the primary candidate.
 * Used by renderToolDetail.ts (8 call sites) and other callers that don't need fallback.
 */
export function resolveFilePath(path: string, projectRoot: string, homeDir?: string, baseDir?: string): string | null {
    const result = resolveFilePathDual(path, projectRoot, homeDir, baseDir)
    return result?.primary ?? null
}

// ── SVG icon & button HTML ─────────────────────────────────────────────────────

export const FILE_OPEN_ICON_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="12" height="12"><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/><polyline points="15 3 21 3 21 9"/><line x1="10" y1="14" x2="21" y2="3"/></svg>'

/**
 * Build the line-target attribute pairs shared by annotated paths and open
 * buttons. `data-line-start`/`data-line-end` carry the earliest range (legacy
 * consumers keep working); `data-line-ranges` carries the full comma list.
 * `data-line-ranges` is omitted for a single-line target (redundant).
 */
export function lineTargetAttrPairs(lineRanges: LineRange[] | undefined): Array<[string, string]> {
    if (!lineRanges || lineRanges.length === 0) return []
    const { lineStart, lineEnd } = firstLineTarget(lineRanges)
    if (!lineStart) return []
    const pairs: Array<[string, string]> = [['data-line-start', String(lineStart)]]
    if (lineEnd) pairs.push(['data-line-end', String(lineEnd)])
    const serialized = serializeLineRanges(lineRanges)
    if (lineRanges.length > 1) pairs.push(['data-line-ranges', serialized])
    return pairs
}

/** Apply line-target attributes directly onto a DOM element. */
export function applyLineTargetAttrs(el: Element, lineRanges: LineRange[] | undefined): void {
    for (const [name, value] of lineTargetAttrPairs(lineRanges)) el.setAttribute(name, value)
}

/**
 * Generate HTML for the small open-file button.
 * Optionally includes line range attributes and a fallback path for dual-candidate verification.
 */
export function fileOpenButtonHtml(resolvedPath: string, lineStart?: number, lineEnd?: number, fallbackPath?: string, lineRanges?: LineRange[]): string {
    const isExternal = isAbsolutePath(resolvedPath)
    const pairs = lineRanges && lineRanges.length > 0
        ? lineTargetAttrPairs(lineRanges)
        : (lineStart ? [['data-line-start', String(lineStart)] as [string, string], ...(lineEnd ? [['data-line-end', String(lineEnd)] as [string, string]] : [])] : [])
    const lineAttrs = pairs.map(([name, value]) => ` ${name}="${escapeHtml(value)}"`).join('')
    const externalClass = isExternal ? ' external' : ''
    const fallbackAttr = fallbackPath && fallbackPath !== resolvedPath ? ` data-fallback-path="${escapeHtml(fallbackPath)}"` : ''
    return `<button class="chat-file-open-btn${externalClass}" data-file-path="${escapeHtml(resolvedPath)}"${fallbackAttr}${lineAttrs} title="${escapeHtml(gt('chat.attach.openFile'))}">${FILE_OPEN_ICON_SVG}</button>`
}

/**
 * Read the file target (path + full line ranges) from an annotated DOM element.
 * Centralizes the attribute reads repeated across chat/task/file click handlers.
 * `lineRanges` is the canonical serialized string; `data-line-ranges` is
 * authoritative, `data-line-start`/`data-line-end` remain the fallback for
 * elements produced before multi-range support.
 */
export function readLineTargetFromEl(el: Element): { filePath: string | null; lineRanges?: string; lineStart?: number; lineEnd?: number } {
    const filePath = el.getAttribute('data-file-path')
    const rangesAttr = el.getAttribute('data-line-ranges')
    if (rangesAttr) {
        const ranges = parseLineRanges(rangesAttr)
        if (ranges.length > 0) {
            return { filePath, lineRanges: serializeLineRanges(ranges), ...firstLineTarget(ranges) }
        }
    }
    const startAttr = el.getAttribute('data-line-start')
    const endAttr = el.getAttribute('data-line-end')
    const lineStart = startAttr ? parseInt(startAttr, 10) : undefined
    const lineEnd = endAttr ? parseInt(endAttr, 10) : undefined
    return { filePath, lineStart, lineEnd }
}

// ── Line info extraction ────────────────────────────────────────────────────────

/**
 * Extract the bare file path and optional line ranges from a regex match whose
 * single capture group (match[1]) holds the whole comma list.
 * E.g. "src/main.go:70-81" → { path: "src/main.go", lineRanges: [{start:70,end:81}] }
 */
function extractLineInfo(matchStr: string, match: RegExpExecArray): { path: string; lineRanges: LineRange[] } {
    const suffix = match[1]
    if (!suffix) return { path: matchStr, lineRanges: [] }
    const lineRanges = parseLineRanges(suffix)
    if (lineRanges.length === 0) return { path: matchStr, lineRanges: [] }
    const path = matchStr.slice(0, matchStr.length - suffix.length - 1)
    return { path, lineRanges }
}

/**
 * Extract bare path and optional line ranges from a plain text string.
 * Used by Step 2 for <code> tag content.
 *
 * Two spellings carry a line target: the annotation suffix (`main.go:42-48`)
 * and the hash form (`main.go#L42-L48`, used by GitHub-style links). Both must
 * be stripped, because the resolved path is what every downstream consumer
 * treats as a real filename: leaving `#L42` in it makes `/api/file/batch-exists`
 * report `none` (no file is named `main.go#L42`), which turns a live path into
 * an inert chip whose filename search then looks for that literal string.
 */
function extractLineInfoFromText(text: string): { path: string; lineRanges: LineRange[] } {
    const m = text.match(LINE_SUFFIX_RE)
    if (m) {
        const lineRanges = parseLineRanges(m[1])
        if (lineRanges.length > 0) {
            return { path: text.slice(0, text.length - m[0].length), lineRanges }
        }
    }
    const hashIdx = text.indexOf('#')
    if (hashIdx > 0) {
        const fragment = text.slice(hashIdx + 1)
        if (LINE_FRAGMENT_RE.test(fragment)) {
            const lineRanges = parseLineRanges(fragment)
            if (lineRanges.length > 0) return { path: text.slice(0, hashIdx), lineRanges }
        }
    }
    return { path: text, lineRanges: [] }
}

// ── Path detection regex & helper ───────────────────────────────────────────────

// NOTE: segment classes exclude '/' (and '\\' for the Windows drive form) so that
// separators are structurally unique. Otherwise a long whitespace-free string with
// many slashes but no file extension (e.g. a 2KB+ Base64 blob) triggers catastrophic
// backtracking (2^slashCount) and freezes the UI thread. A dedicated dotfile branch
// preserves matching of hidden last segments (e.g. /project/.worktrees).
// The trailing suffix is a single capture group holding the whole comma list
// (see LINE_TOKEN_SRC). Each list iteration consumes a literal comma, so the
// suffix adds no backtracking risk.
//
// The LAST alternative matches a DIRECTORY reference ending in a separator
// (`web/src/composables/`, `05_债务工程/ppt/gen_v7/`). Replies list directories
// this way constantly — tree listings especially — and a directory is a valid
// navigation target (the file manager browses files and directories alike), so
// it is annotated like any other path. Three constraints keep it from
// swallowing prose:
//   1. at least two segments, so single-separator prose (`A/B`, `N/A`,
//      `and/or`, `100MB/s`) never matches;
//   2. a REQUIRED trailing separator, so `cover/cover.png` is not truncated to
//      `cover/` — without it every extension path would also match as a
//      directory prefix;
//   3. BOTH the segment length and the segment COUNT are bounded, and the
//      right-hand boundary is a `(?!SEG)` lookahead. Bounding is what keeps
//      the boundary check affordable: an unbounded `SEG+` (or an unbounded
//      count of them) is quadratic on long slash-heavy runs, so a 40 KB run of
//      `src/src/…` went from 2.5 s to 4.8 s against the file's own 1 s hang
//      guard. With `{1,DIR_SEG_MAX}` on both, the same input is 65 ms — far
//      below the original — and every real case is unchanged (the longest
//      segment in a 400-message sample was 64, p99 = 35).
//      The boundary must stay a lookahead rather than a check in the scan
//      loop: a consuming match that is then rejected swallows the text it
//      covered, so `中文/output/x.mp4` lost the real `output/x.mp4` (the dir
//      branch matched `中文/output/` first, and rejecting it skipped past the
//      inner path). A lookahead never consumes, so the scan retries and finds
//      the inner path.
// CJK is included in the segment class because directory names in replies are
// routinely Chinese; the extension branches above stay ASCII-only.
// Groups are all non-capturing so the line-suffix stays in match[1].
const DIR_SEG_SRC = 'a-zA-Z0-9_.\\u4e00-\\u9fa5-'
/**
 * Bounds for the directory branch: max characters per segment, and max
 * segments. Real values are far smaller — across a 400-message sample the
 * longest segment was 64 chars (a hash, p99 = 35) and the deepest directory 10
 * segments (p99 = 8) — so these cap the regex's backtracking without truncating
 * anything real.
 */
const DIR_SEG_MAX = 128
const DIR_SEG_COUNT_MAX = 16
/** Right-hand boundary / prefix check: does the given char continue a segment? */
const DIR_SEG_RE = new RegExp('^[' + DIR_SEG_SRC + ']')
/**
 * A first segment that is really a hostname (`example.com`, `raw.githubusercontent.com`).
 * Only consulted for DIRECTORY matches (trailing separator): a schemeless URL like
 * `example.com/foo/bar/` is otherwise indistinguishable from a relative directory
 * path, and it is the only shape the new dir branch would newly annotate.
 * Deliberately NOT applied to extension matches — there the first segment is often
 * a real filename (`build.sh`), and rejecting those would lose working annotations.
 */
const DOMAINISH_FIRST_SEG_RE = /^[a-z0-9-]+(?:\.[a-z0-9-]+)*\.(?:com|org|net|io|dev|cn|ai|edu|gov|app)$/i
const FILE_PATH_SRC = '(?:~?\\/[^/\\s<>"\')\\]\\\\]+(?:\\/[^/\\s<>"\')\\]\\\\]+)+\\.[a-zA-Z][a-zA-Z0-9]*|~?\\/[^/\\s<>"\')\\]\\\\]+(?:\\/[^/\\s<>"\')\\]\\\\]+)+\\/\\.[^/\\s<>"\')\\]\\\\]+|\\.\\.?\\/[^/\\s<>"\')\\]\\\\]+(?:\\/[^/\\s<>"\')\\]\\\\]+)*\\.[a-zA-Z][a-zA-Z0-9]*|[a-zA-Z0-9_-]+(?:\\/[a-zA-Z0-9_.-]+)+\\.[a-zA-Z][a-zA-Z0-9]*|[A-Za-z]:[\\\\/](?![\\\\/])[^\\\\/\\s<>"\')\\]]+(?:[\\\\/][^\\\\/\\s<>"\')\\]]+)*(?:\\.[a-zA-Z][a-zA-Z0-9]*)?|(?:\\.\\.?\\/|\\/)?[' + DIR_SEG_SRC + ']{1,' + DIR_SEG_MAX + '}(?:\\/[' + DIR_SEG_SRC + ']{1,' + DIR_SEG_MAX + '}){1,' + DIR_SEG_COUNT_MAX + '}\\/(?![' + DIR_SEG_SRC + ']))'
const FILE_PATH_RE = new RegExp(FILE_PATH_SRC + '(?::(' + LINE_TOKEN_SRC + '))?', 'g')

/**
 * Check if a string looks like a file path that should be annotated.
 * Rejects bare identifiers like `useAutoSpeech`, `onUnmounted`, `ref`.
 */
export function looksLikeFilePath(text: string): boolean {
    if (shouldRejectPath(text)) return false
    const bare = text.replace(LINE_SUFFIX_RE, '')
    // A bare separator is not a path: `<code>/</code>` (prose about slashes, a
    // shell fragment, a JSON escape) was annotated as the file "/".
    if (bare === '/' || bare === '\\' || bare === './' || bare === '../') return false
    return /\/|\.[a-zA-Z][a-zA-Z0-9]{0,3}$/.test(bare)
}

// ── HTML annotation ────────────────────────────────────────────────────────────

export interface AnnotateFilePathsOptions {
    projectRoot: string
    /** Base directory for resolving relative paths (e.g. the md file's dir) */
    baseDir?: string
    /** User's home directory (from backend), used to expand ~/ paths */
    homeDir?: string
}

/**
 * Helper: push primary and fallback paths to detectedPaths list.
 * Always pushes primary; pushes fallback only if it differs from primary.
 */
function pushDetectedPaths(detectedPaths: string[], result: ResolveResult): void {
    detectedPaths.push(result.primary)
    if (result.fallback !== result.primary) {
        detectedPaths.push(result.fallback)
    }
}

/**
 * Detect file paths in rendered HTML and insert open-file buttons after them.
 *
 * Uses DOMParser + TreeWalker for robust HTML traversal. Dual-candidate resolution
 * stores both primary (baseDir-relative) and fallback (projectRoot-relative) paths,
 * enabling verifyFilePaths to swap to the fallback when the primary doesn't exist.
 *
 * Processing order:
 *   1. <a href="..."> tags with local-file hrefs → append open button
 *   2. <code> tags whose text content looks like a path → add class + button
 *   3. Text nodes (outside a/code) → regex match paths → insert span + button
 */
export function annotateFilePaths(
    html: string,
    options: AnnotateFilePathsOptions
): { html: string; detectedPaths: string[] } {
    if (!html) return { html: '', detectedPaths: [] }

    const doc = new DOMParser().parseFromString(html, 'text/html')
    const detectedPaths = annotateFilePathsIn(doc, options)
    return { html: doc.body.innerHTML, detectedPaths }
}

/** Class marking a path the app knows cannot be opened (missing / glob). */
export const INERT_PATH_CLASS = 'chat-file-path-inert'

/**
 * Line-target attributes stashed on a verified-missing path before the live
 * `data-line-*` ones are stripped.
 *
 * The live names cannot be kept: `data-line-start` et al. are the contract for
 * "this annotation points at a line in a real file", and the click interceptors
 * (`readLineTargetFromEl`, `extractTargetFromElement`) read them unconditionally
 * for verified paths. Leaving them on an inert element would make it look like a
 * resolvable line target. They are preserved under a separate namespace so that
 * clicking the chip can still search for the file and, if a candidate is chosen,
 * land on the originally-intended line.
 */
const INERT_LINE_ATTRS = [
    ['data-line-start', 'data-inert-line-start'],
    ['data-line-end', 'data-inert-line-end'],
    ['data-line-ranges', 'data-inert-line-ranges'],
] as const

/** Move the live line-target attributes to their inert-namespaced equivalents. */
export function stashLineTargetAttrs(el: Element): void {
    for (const [live, stashed] of INERT_LINE_ATTRS) {
        const value = el.getAttribute(live)
        if (value !== null) el.setAttribute(stashed, value)
        el.removeAttribute(live)
    }
}

/**
 * Read the stashed line target from an inert path element.
 *
 * Mirrors `readLineTargetFromEl`'s precedence: the full range list is
 * authoritative, `start`/`end` are the fallback for single ranges.
 */
export function readInertLineTarget(el: Element): { lineStart?: number; lineEnd?: number; lineRanges?: string } {
    const rangesAttr = el.getAttribute('data-inert-line-ranges')
    if (rangesAttr) {
        const ranges = parseLineRanges(rangesAttr)
        if (ranges.length > 0) {
            return { lineRanges: serializeLineRanges(ranges), ...firstLineTarget(ranges) }
        }
    }
    const startAttr = el.getAttribute('data-inert-line-start')
    const endAttr = el.getAttribute('data-inert-line-end')
    const lineStart = startAttr ? parseInt(startAttr, 10) : undefined
    const lineEnd = endAttr ? parseInt(endAttr, 10) : undefined
    if (lineStart === undefined) return {}
    return { lineStart, ...(lineEnd !== undefined ? { lineEnd } : {}) }
}

/**
 * Make a local `<a>` link visibly non-navigable while keeping its text.
 *
 * Used for two cases that share the same defect: a glob pattern (never a real
 * file) and a path verified as missing. Both used to render as an ordinary
 * link that either silently did nothing or toasted "File not found" on click,
 * with no visual difference from a working link.
 *
 * The `href` is removed so the browser cannot navigate (a `file:` URL from a
 * web context fails anyway, and a relative one would 404 against the site
 * root); the anchor degrades to an inert inline element. The original href is
 * stashed in `data-inert-href` for diagnostics — nothing reads it to navigate.
 * `data-path-type="none"` participates in the same contract as verified paths,
 * so the click interceptors (which only act on `file`/`dir`) ignore it.
 */
function markInertLink(a: Element, title: string): void {
    const href = a.getAttribute('href')
    if (href) {
        a.setAttribute('data-inert-href', href)
        a.removeAttribute('href')
    }
    a.classList.add(INERT_PATH_CLASS)
    a.setAttribute('data-path-type', 'none')
    a.setAttribute('title', title)
    a.setAttribute('aria-disabled', 'true')
}

/**
 * Annotate file paths inside an already-parsed Document, mutating it in place.
 *
 * Split out of `annotateFilePaths` so the markdown pipeline can run several
 * annotation steps over ONE parsed document instead of each step paying its own
 * `parseFromString` + `body.innerHTML` round trip. Behaviour is identical to
 * the string wrapper — that wrapper is now a thin parse/call/serialize shim.
 */
export function annotateFilePathsIn(
    doc: Document,
    options: AnnotateFilePathsOptions
): string[] {
    const { projectRoot, baseDir, homeDir } = options
    const detectedPaths: string[] = []

    // ── Step 1: <a> tags with local-file hrefs ──
    for (const a of doc.querySelectorAll('a[href]')) {
        // Regions the caller already annotated (tool file headers, ask-card
        // option labels, file content bodies) must not be rewritten: a second
        // chip inside them nests and appends a second open button.
        if (isAnnotationSkipped(a)) continue
        // Idempotency: the tool-detail path re-runs this pass over HTML that a
        // markdown renderer already annotated (Agent prompts, sub-agent output).
        // Without this guard every such pass appended another open button.
        if (a.classList.contains('chat-file-path')) continue
        const rawHref = a.getAttribute('href')!
        const href = tryDecodeUri(rawHref)
        // Skip non-file targets. The scheme test is `isOpaqueSchemePath` rather
        // than an allow-list: an allow-list only names the schemes someone
        // thought of, so `ftp:`/`ssh:`/`ws:`/`data:` fell through and rendered
        // dead `ftp:/host/a` chips. `file:` is excluded there and handled by
        // parseFileUri below.
        if (/^(\/\/|#)/.test(href)) continue
        if (isOpaqueSchemePath(href)) continue
        const parsed = parseFileUri(href)
        if (!parsed.path) continue
        // A glob pattern (`src/*.go`, `**/*.ts`) is a pattern, not a file, so
        // the backend short-circuits it to 'none' and it can never be opened.
        // Left alone it renders as an ordinary-looking dead link with no hint;
        // mark it non-navigable so the inertness is visible and explained.
        if (hasGlobChars(parsed.path)) {
            markInertLink(a, gt('file.toast.globPattern'))
            continue
        }
        const resolved = (isAbsolutePath(parsed.path) || !baseDir)
            ? resolveFilePath(parsed.path, projectRoot, homeDir)
            : resolveRelativePath(parsed.path, baseDir)
        if (!resolved) continue
        detectedPaths.push(resolved)
        // Mark the <a> so click handlers can open the resolved path with its
        // line range; the button is an additional affordance.
        a.setAttribute('data-file-path', resolved)
        applyLineTargetAttrs(a, parsed.lineRanges)
        a.classList.add('chat-file-path')
        a.insertAdjacentHTML('afterend', fileOpenButtonHtml(resolved, parsed.lineStart, parsed.lineEnd, undefined, parsed.lineRanges))
    }

    // ── Step 2: <code> tags whose content is purely a file path ──
    for (const code of doc.querySelectorAll('code')) {
        if (isAnnotationSkipped(code)) continue
        // Idempotency — see the matching guard in Step 1.
        if (code.classList.contains('chat-file-path')) continue
        if (code.closest('a')) continue
        if (code.classList.contains('chat-worktree-path')) continue
        // Already linkified by the URL annotator (which runs first). A <code>
        // body like `github.com/foo/bar` is a URL, not a file — without this it
        // also got a dead `chat-file-path` chip wrapping the link, so one token
        // was both a link and a file.
        if (code.querySelector('.' + EXTERNAL_LINK_CLASS)) continue
        const stripped = (code.textContent || '').trim()
        // This step treats the whole <code> body as ONE path and cannot rescan,
        // so it must decline LIST-shaped bodies — but only those.
        //
        // Replies carry raw JSON/JS, where `\n` is two literal characters and
        // separates entries: `\n/a/x.go\n/b/y.go\n`. Resolving that as one path
        // splices the entries together, so it goes to Step 3, whose regex scan
        // annotates each one separately.
        //
        // Declining on ANY backslash would be too broad: `src\main.go` and
        // `E:\git\x\y.go` are Windows paths, not escapes, and Step 3 has no
        // relative-backslash branch — those would stop being annotated at all.
        // So split on the line escapes and decide by shape: two or more
        // path-like pieces is a list; otherwise the body is a single path and
        // the whole-string resolve below handles it (it normalizes separators).
        const escapeParts = stripped.split(/\\[nr]/).map(p => p.trim()).filter(Boolean)
        if (escapeParts.length > 1 && escapeParts.filter(looksLikeFilePath).length > 1) continue
        // A single piece wrapped in escapes (`\n/home/docs/\n`) is still one
        // path; drop the wrapping rather than letting the `n` become a segment.
        const body = escapeParts.length === 1 && escapeParts[0] !== stripped ? escapeParts[0] : stripped
        // Step 2 does not run `parseFileUri`, so a `file://` scheme reaches the
        // resolver intact and becomes a bogus `file:/…` path. Strip it here the
        // same way: `file:///p` → `/p`, `file://host/p` → `/p`, and a scheme
        // with nothing behind it (bare `file://`, `file:///`) is not a path.
        let afterScheme = body
        if (/^file:\/\//i.test(body)) {
            const rest = body.slice('file://'.length)
            if (rest.startsWith('/')) {
                afterScheme = rest
            } else {
                const slash = rest.indexOf('/')
                afterScheme = slash === -1 ? '' : rest.slice(slash)
            }
        }
        if (!afterScheme || afterScheme === '/') continue
        if (!looksLikeFilePath(afterScheme)) continue
        const { path: barePath, lineRanges } = extractLineInfoFromText(afterScheme)
        const result = resolveFilePathDual(barePath, projectRoot, homeDir, baseDir)
        if (!result || result.primary.includes(' ') || result.primary.includes('"')) continue
        pushDetectedPaths(detectedPaths, result)
        code.classList.add('chat-file-path')
        code.setAttribute('data-file-path', result.primary)
        if (result.fallback !== result.primary) code.setAttribute('data-fallback-path', result.fallback)
        if (isAbsolutePath(result.primary)) code.setAttribute('data-external', 'true')
        applyLineTargetAttrs(code, lineRanges)
        code.insertAdjacentHTML('afterend', fileOpenButtonHtml(result.primary, undefined, undefined, result.fallback !== result.primary ? result.fallback : undefined, lineRanges))
    }

    // ── Step 3: Text nodes → regex match paths ──
    const textNodes: Text[] = []
    const walker = doc.createTreeWalker(doc.body, NodeFilter.SHOW_TEXT, {
        acceptNode(node: Text) {
            const parent = node.parentElement
            if (!parent) return NodeFilter.FILTER_REJECT
            if (isAnnotationSkipped(parent)) return NodeFilter.FILTER_REJECT
            if (parent.tagName === 'A' || parent.closest('a')) return NodeFilter.FILTER_REJECT
            // External links are <span class="md-external-link">, not <a> (see
            // externalLinkNode.ts — an <a> breaks Android's long-press menu).
            // Without this they were annotated a SECOND time as files: a
            // schemeless `vuejs.org/guide/intro.html` became a link wrapping a
            // dead `org/guide/intro.html` chip, because the tail after the dot
            // looks like a path. One URL must resolve to exactly one thing.
            if (parent.closest('.' + EXTERNAL_LINK_CLASS)) return NodeFilter.FILTER_REJECT
            if (parent.classList.contains('chat-file-path')) return NodeFilter.FILTER_REJECT
            if (parent.classList.contains('chat-worktree-path') || parent.closest('.chat-worktree-path')) return NodeFilter.FILTER_REJECT
            return NodeFilter.FILTER_ACCEPT
        }
    })
    while (walker.nextNode()) textNodes.push(walker.currentNode as Text)

    for (let i = textNodes.length - 1; i >= 0; i--) {
        const textNode = textNodes[i]
        const text = textNode.textContent || ''
        FILE_PATH_RE.lastIndex = 0
        if (!FILE_PATH_RE.test(text)) continue

        FILE_PATH_RE.lastIndex = 0
        const parts: Array<{ text: string; result: ResolveResult | null; lineRanges?: LineRange[] }> = []
        let lastIndex = 0
        let match: RegExpExecArray | null
        while ((match = FILE_PATH_RE.exec(text)) !== null) {
            let pathStr = match[0]
            let { path: barePath, lineRanges } = extractLineInfo(pathStr, match)
            let result = resolveFilePathDual(barePath, projectRoot, homeDir, baseDir)
            // Escape-sequence guard. Replies routinely carry raw JSON/JS string
            // content, so a literal `\n` (two characters, not a newline) is
            // common. It corrupts a match from the LEFT: the segment class
            // swallows the `n` as a leading directory name, so
            // `…\n/home/user/x/` matches as `n/home/user/x/`.
            //
            // REJECT AND RESCAN rather than trim: rewinding one character lets
            // the scan re-find the real path from its true start, and it finds
            // each entry SEPARATELY — which is what a multi-entry body needs
            // (two files, two chips). Dropping the match outright would lose the
            // real path it contains.
            //
            // The `pathStr.includes('\\')` half is now defensive only: the Unix
            // segment classes exclude `\`, so a match can no longer SPAN an
            // escape (`…\n/a/x.go\n/b/y.go\n` used to become one path). Keeping
            // the test costs nothing and keeps the invariant if a class is ever
            // widened again — but note that widening it also reintroduces a
            // quadratic scan, because every rejected match is retried one
            // character later.
            //
            // The Windows-drive branch is the one legitimate backslash carrier,
            // so it is exempt; a trailing escape on it is trimmed just below.
            // Everything else containing a backslash is a corrupted match.
            const isWindowsMatch = /^[a-zA-Z]:[\\/]/.test(pathStr)
            if (result && !isWindowsMatch && (pathStr.includes('\\') || (match.index > 0 && text[match.index - 1] === '\\'))) {
                FILE_PATH_RE.lastIndex = match.index + 1
                continue
            }
            // Windows path with a trailing literal escape (`E:/git/x/y.go\n`):
            // the real path is the prefix, so trim and re-resolve.
            if (result && isWindowsMatch) {
                const trimmed = pathStr.replace(/(?:\\[ntr\\])+$/, '')
                if (trimmed !== pathStr) {
                    const { path: trimmedPath, lineRanges: trimmedRanges } = extractLineInfo(trimmed, match)
                    const trimmedResult = resolveFilePathDual(trimmedPath, projectRoot, homeDir, baseDir)
                    if (trimmedResult) {
                        result = trimmedResult
                        pathStr = trimmed
                        barePath = trimmedPath
                        lineRanges = trimmedRanges
                    }
                }
            }
            // URL guard: a match that is the TAIL of a URL must not be a path.
            // `https://example.com/foo/bar/` and `//cdn.example.com/a/b.png`
            // reach the regex only after the scheme/authority slashes, so the
            // match itself looks like a plausible path — the surrounding text is
            // the only thing that gives it away. Without this the trailing-slash
            // directory branch turns every such link into a clickable chip.
            //
            // Preceded by `:` (scheme) or by `/` is a URL tail — EXCEPT when that
            // `/` is debris from the escape rescan above: rejecting `n/a/x.go`
            // leaves its `/` behind, and the re-found `a/x.go` sits right after
            // it. That leftover is identifiable by its own prefix
            // (`\` + escape letter), which no real URL has.
            //
            // A DOUBLED slash always wins, even when the escape signature also
            // matches: `\n//cdn.example.com/a/b.png` has `\`,`n`,`/` before the
            // match exactly like the debris case, but the match itself starts
            // with the second `/` — that is a protocol-relative URL, and exempting
            // it annotated `/cdn.example.com/a/b.png` as a file.
            //
            // A lookAHEAD cannot express this (the signal is to the LEFT) and a
            // lookBEHIND is a parse error on Safari/iPadOS < 16.4, so the check
            // runs here in the scan loop instead.
            if (result) {
                const prev = match.index > 0 ? text[match.index - 1] : ''
                const afterEscapeDebris =
                    match.index >= 3 &&
                    'ntr'.includes(text[match.index - 2]) &&
                    text[match.index - 3] === '\\'
                // The match itself starting with `/` while `prev` is also `/`
                // means the source text holds `//` — protocol-relative, and the
                // scan simply began at the second slash. Read it off the match
                // rather than `text[match.index - 2]`: after `\n//cdn…` the two
                // characters before the match are `n` and `/`, so a two-back
                // test sees the escape signature and would exempt a real URL.
                const doubledSlash = prev === '/' && text[match.index] === '/'
                if (prev === ':' || (prev === '/' && (doubledSlash || !afterEscapeDebris))) {
                    result = null
                }
                // The Windows-drive branch has no left boundary of its own: in
                // `ftp:/example.com/a/b` it happily matches `p:/example.com/a/b`,
                // turning a URL into a dead chip one letter in. A drive letter is
                // only a drive letter at the start of a token, so reject when the
                // match sits inside a longer word.
                //
                // A single preceding letter is NOT enough: after a literal `\n`
                // escape the previous character is `n`, and `\nE:/git/x/y.go` is a
                // real drive path. Require a letter run of 2+ (a scheme or path
                // body) — or a `+`/`-`/`_`, which a scheme may contain.
                if (result && /^[a-zA-Z]:[\\/]/.test(barePath) && match.index > 1) {
                    if (/[a-zA-Z0-9_+-]/.test(text[match.index - 1]) && /[a-zA-Z0-9_+-]/.test(text[match.index - 2])) {
                        result = null
                    }
                }
            }
            // Schemeless-URL guard for the directory branch only: `example.com/foo/bar/`
            // has no scheme, so neither the URL guard above nor shouldRejectPath sees it,
            // and it is indistinguishable from a relative directory path. The branch is
            // identified by its trailing separator, read off the bare path so a line
            // suffix (`ppt/gen_v7/:5`) does not hide it.
            if (result && barePath.endsWith('/')) {
                const first = barePath.replace(/^(?:\.\.?\/|\/)/, '').split('/')[0]
                if (DOMAINISH_FIRST_SEG_RE.test(first)) result = null
            }
            // Left boundary for the directory branch: bounding the segment length
            // lets a match begin mid-segment (the tail of a run longer than
            // DIR_SEG_MAX). A path character immediately before the match means
            // the match is a slice of one longer opaque token, not a real path.
            // Only reachable for runs longer than DIR_SEG_MAX (real segments are
            // well under it), so this never affects genuine paths.
            //
            // EXCEPT when that preceding character is itself the tail of an
            // escape sequence the guard above just rewound past: for
            // `…\n/home/user/docs/` the rescan lands on `/home/user/docs/`, whose
            // preceding `n` is the swallowed escape letter — a path character by
            // this test, but not part of any token. Rejecting there would undo
            // the rescan and lose the whole directory (the extension branch
            // survives because its match does not end in `/`).
            if (result && barePath.endsWith('/')) {
                const before = match.index > 0 ? text[match.index - 1] : ''
                const beforeIsEscapeTail = match.index > 1 && text[match.index - 2] === '\\'
                if (before !== '' && !beforeIsEscapeTail && DIR_SEG_RE.test(before)) result = null
            }
            // Directory-prefix suppression: if match is followed by /segment, skip it
            if (result) {
                const afterIdx = match.index + pathStr.length
                if (afterIdx < text.length && text[afterIdx] === '/') {
                    const rest = text.slice(afterIdx + 1)
                    if (rest.length > 0 && DIR_SEG_RE.test(rest)) {
                        result = null
                    }
                }
            }
            if (match.index > lastIndex) {
                parts.push({ text: text.slice(lastIndex, match.index), result: null })
            }
            parts.push({ text: pathStr, result, lineRanges: result ? lineRanges : undefined })
            lastIndex = match.index + pathStr.length
        }
        if (lastIndex < text.length) {
            parts.push({ text: text.slice(lastIndex), result: null })
        }

        // Build replacement nodes
        const parent = textNode.parentNode!
        const frag = doc.createDocumentFragment()
        let hasAnnotation = false
        for (const part of parts) {
            if (part.result) {
                hasAnnotation = true
                pushDetectedPaths(detectedPaths, part.result)
                const span = doc.createElement('span')
                span.className = 'chat-file-path'
                span.setAttribute('data-file-path', part.result.primary)
                if (part.result.fallback !== part.result.primary) span.setAttribute('data-fallback-path', part.result.fallback)
                if (isAbsolutePath(part.result.primary)) span.setAttribute('data-external', 'true')
                applyLineTargetAttrs(span, part.lineRanges)
                span.textContent = part.text
                frag.appendChild(span)
                const btnContainer = doc.createElement('span')
                btnContainer.innerHTML = fileOpenButtonHtml(part.result.primary, undefined, undefined, part.result.fallback !== part.result.primary ? part.result.fallback : undefined, part.lineRanges)
                while (btnContainer.firstChild) frag.appendChild(btnContainer.firstChild)
            } else {
                frag.appendChild(doc.createTextNode(part.text))
            }
        }

        if (hasAnnotation) {
            parent.replaceChild(frag, textNode)
        }
    }

    return detectedPaths
}

// ── Async verification with fallback swap ──────────────────────────────────────

/** Path type from batch-exists API: 'file', 'dir', or 'none' (not found). */
export type PathType = 'file' | 'dir' | 'none'

const MAX_CACHE_SIZE = 500
const verifiedCache = new Map<string, PathType>()

function cacheSet(key: string, value: PathType): void {
    if (verifiedCache.size >= MAX_CACHE_SIZE && !verifiedCache.has(key)) {
        const oldest = verifiedCache.keys().next().value
        if (oldest !== undefined) verifiedCache.delete(oldest)
    }
    verifiedCache.set(key, value)
}

let pendingPaths: string[] = []
let batchInFlight: Promise<void> | null = null

/**
 * Max paths per batch-exists request. `ServeFileBatchExists` rejects more than
 * this with 400 TooManyPaths, so requests are chunked to stay under it.
 */
const MAX_BATCH_PATHS = 100

/**
 * POST one chunk of paths and return the per-path types.
 *
 * Returns null when the response is unusable — a non-OK status (e.g. 400
 * TooManyPaths, or a 5xx) or a body without `results`. Callers must NOT treat
 * that as "these paths do not exist": the server never answered the question,
 * and caching 'none' would strip annotations from perfectly real files.
 */
async function fetchPathTypes(paths: string[]): Promise<Record<string, string> | null> {
    const resp = await fetch('/api/file/batch-exists', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ paths }),
    })
    if (!resp.ok) return null
    const data = await resp.json() as { results?: Record<string, string> }
    return data.results ?? null
}

async function drainBatch(): Promise<void> {
    const paths = [...new Set(pendingPaths)]
    pendingPaths = []

    for (let i = 0; i < paths.length; i += MAX_BATCH_PATHS) {
        const chunk = paths.slice(i, i + MAX_BATCH_PATHS)
        let results: Record<string, string> | null
        try {
            results = await fetchPathTypes(chunk)
        } catch {
            // Network error for THIS chunk. Assume these paths don't exist —
            // safer than assuming they do, which would leave dead annotations.
            //
            // Scoped to `chunk`, never the whole list: earlier chunks may have
            // already been verified as real files, and cacheSet would overwrite
            // those with 'none' (a cached 'none' is never re-checked and strips
            // the annotation outright).
            for (const p of chunk) cacheSet(p, 'none')
            return
        }
        if (!results) {
            // The server answered but told us nothing usable (non-OK status, or
            // no `results` field). Leave this and the remaining chunks uncached
            // rather than marking them missing, so their annotations survive and
            // a later pass can retry.
            return
        }
        for (const [path, type] of Object.entries(results)) {
            if (type === 'file' || type === 'dir') {
                cacheSet(path, type)
            } else {
                cacheSet(path, 'none')
            }
        }
    }
}

/**
 * Hand a path chip that is really a branch name over to the branch layer.
 *
 * Branch names are routinely shaped like relative paths (`feature/foo`,
 * `release/1.2`), so the file-path annotator claims them — in a `<code>` body
 * outright — and verification then finds no such file. That is not a missing
 * file, it is a branch: `annotateBranchNamesIn` stamps `data-branch-name` on
 * such a chip, and this is where the hand-off completes once the path has been
 * verified as absent. A chip whose path DOES exist keeps its path behaviour
 * (this function is only reached for a 'none' result).
 *
 * Returns true when the element was converted, so the caller skips the
 * missing-path marking.
 */
function handoutToBranchChip(el: Element): boolean {
    // An <a> carries an href to somewhere real; leave it as a path.
    if (el.tagName === 'A') return false
    const branch = el.getAttribute('data-branch-name')
    if (!branch) return false
    el.classList.remove('chat-file-path', 'code-file-path', INERT_PATH_CLASS)
    el.classList.add('chat-branch-name')
    el.removeAttribute('data-file-path')
    el.removeAttribute('data-fallback-path')
    el.removeAttribute('data-external')
    el.removeAttribute('data-line-start')
    el.removeAttribute('data-line-end')
    el.removeAttribute('data-line-ranges')
    el.setAttribute('title', gt('git.branchView.chipTitle', { branch }))
    // The path chip's open button was already torn down by the caller (there is
    // no file to open); give the branch chip its own trailing icon button, the
    // same affordance every other annotation chip carries.
    el.insertAdjacentHTML('afterend', branchOpenButtonHtml(branch))
    return true
}

/**
 * Verify which file paths actually exist on the server.
 * For non-existent paths with a data-fallback-path, swap to the fallback
 * (if it exists) instead of removing the annotation entirely.
 *
 * Both files and directories are annotated, project-internal or external: the
 * file manager can browse any directory the server exposes (see loadFiles),
 * and the preview card lists directories, so an external directory is a valid
 * click target rather than something to strip.
 */
export async function verifyFilePaths(paths: string[], containerEl: HTMLElement): Promise<void> {
    // The share page is anonymous and reaches this function through a DIFFERENT
    // pipeline than the file-preview one: the chat renderer (renderMarkdown →
    // useChatRender → ContentBlocks.reverifyAnnotations) annotates paths WITHOUT
    // a share branch, unlike buildMarkdownPreviewDom. Without this guard every
    // share page fires POST /api/file/batch-exists, gets 401, and — because
    // fetchPathTypes returns null for a non-OK response — leaves the chips
    // unverified. Returning early keeps them inert without the request.
    if (isShareMode()) return

    const unique = [...new Set(paths)]
    if (unique.length === 0) return

    const uncached: string[] = []
    const results = new Map<string, PathType>()

    for (const p of unique) {
        if (verifiedCache.has(p)) {
            results.set(p, verifiedCache.get(p)!)
        } else {
            uncached.push(p)
        }
    }

    if (uncached.length > 0) {
        pendingPaths.push(...uncached)

        if (!batchInFlight) {
            batchInFlight = (async () => {
                while (pendingPaths.length > 0) {
                    await drainBatch()
                }
                batchInFlight = null
            })()
        }

        await batchInFlight

        for (const p of uncached) {
            if (verifiedCache.has(p)) {
                results.set(p, verifiedCache.get(p)!)
            }
        }
    }

    // Process paths based on type
    for (const [path, pathType] of results) {
        // Keep existing files
        if (pathType === 'file') {
            containerEl.querySelectorAll(`[data-file-path="${CSS.escape(path)}"]`).forEach(el => {
                el.setAttribute('data-path-type', 'file')
            })
            continue
        }

        // Directories are valid navigation targets — inside the project AND
        // outside it (the manager browses both). Mark them and move on.
        if (pathType === 'dir') {
            containerEl.querySelectorAll(`[data-file-path="${CSS.escape(path)}"]`).forEach(el => {
                el.setAttribute('data-path-type', 'dir')
            })
            continue
        }

        // pathType === 'none' — try fallback swap before removing.
        //
        // Swap when the fallback exists as a file or as a directory. The
        // directory case matters because it is the normal shape for a directory
        // written in a doc: the primary candidate is resolved relative to the
        // FILE's own directory (which usually does not contain that directory),
        // while the real target is the project-root fallback.
        // e.g. `web/src/composables` in test/path-annotation/README.md →
        // primary `test/path-annotation/web/src/composables` (none) + fallback
        // `web/src/composables` (dir). Skipping dir fallbacks stripped the
        // annotation even though the directory exists.
        const els = containerEl.querySelectorAll(`[data-file-path="${CSS.escape(path)}"]`)
        let swapped = false
        for (const el of els) {
            const fallback = el.getAttribute('data-fallback-path')
            if (!fallback) continue
            const fallbackType = results.get(fallback)
            if (fallbackType !== 'file' && fallbackType !== 'dir') continue

            // Swap data-file-path to fallback
            el.setAttribute('data-file-path', fallback)
            el.removeAttribute('data-fallback-path')
            el.setAttribute('data-path-type', fallbackType)
            // Update external status
            if (isAbsolutePath(fallback)) {
                el.setAttribute('data-external', 'true')
                el.classList.add('external')
            } else {
                el.removeAttribute('data-external')
                el.classList.remove('external')
            }
            swapped = true
        }
        if (swapped) continue

        // No fallback available — the path is verified missing. Mark it
        // visibly instead of stripping every trace of the annotation.
        //
        // Stripping was the old behavior and produced the issue #501 symptom:
        // a <span> unwrapped to bare text, and an <a> / <code> kept its element
        // and (for <a>) its href but lost the class — so a dead link still
        // looked and clicked like a live one, only toasting "File not found".
        // A visible "missing" chip with a tooltip explains the state up front,
        // and the user can still read (and copy) the path.
        //
        // The annotation class is deliberately KEPT: it is what gives the path
        // its chip look, so a missing path still reads as "this was a file
        // reference", just muted. `data-file-path` is kept too, so a later
        // re-verification pass (see ContentBlocks.reverifyAnnotations) can
        // re-mark it after a list remount rebuilds the DOM from cached HTML —
        // `data-path-type="none"` is what tells the click interceptors (which
        // only act on `file`/`dir`) to leave it alone.
        //
        // `data-file-path` also separates the two inert shapes for the click
        // layer: a glob pattern never got one (markInertLink fires before the
        // annotation class is added), so only a verified-missing path is
        // clickable — it can be searched for by name. The line target is moved
        // to the `data-inert-line-*` namespace rather than deleted so that
        // picking a candidate can still land on the intended line.
        containerEl.querySelectorAll(`.chat-file-open-btn[data-file-path="${CSS.escape(path)}"]`).forEach(btn => {
            btn.remove()
        })
        containerEl.querySelectorAll(`.chat-file-path[data-file-path="${CSS.escape(path)}"], .code-file-path[data-file-path="${CSS.escape(path)}"]`).forEach(el => {
            // Not a path at all — a branch name the path annotator claimed (see
            // handoutToBranchChip). It must not become a dead-path chip.
            if (handoutToBranchChip(el)) return
            el.classList.add(INERT_PATH_CLASS)
            el.setAttribute('data-path-type', 'none')
            el.setAttribute('title', gt('file.toast.fileRemovedSearchable'))
            el.removeAttribute('data-fallback-path')
            el.removeAttribute('data-external')
            stashLineTargetAttrs(el)
            // An <a> must not stay navigable: it would 404 against the site
            // root (relative href) or fail in the web context (file:). Keep the
            // element and its text so the path remains readable.
            //
            // `aria-disabled` is deliberately NOT set: the chip is now an
            // interactive affordance (clicking searches for the file by name),
            // and marking an operable control disabled would hide it from
            // assistive tech. The glob case in markInertLink still sets it —
            // that one really is non-interactive.
            if (el.tagName === 'A') {
                const href = el.getAttribute('href')
                if (href) {
                    el.setAttribute('data-inert-href', href)
                    el.removeAttribute('href')
                }
            }
        })
    }
}

/**
 * Drop only the NEGATIVE ('none') entries, keeping verified 'file'/'dir' ones.
 *
 * A 'none' result is a point-in-time observation that a path did not exist —
 * and the frontend has no way to learn it later became real. That is fine for
 * a path that never exists, but an AI turn routinely creates files it already
 * mentioned earlier in the same turn: some pass (an earlier turn's
 * post-streaming render, or a tool-detail markdown the user expanded) annotates
 * and verifies the path BEFORE the file is written, caching 'none'. When a
 * later pass reports that path, verification hits the cached 'none' and STRIPS
 * the annotation — the file exists, yet the path stays dead until a hard
 * refresh resets the module-level cache.
 *
 * Called when a turn ends (streaming true → false). The post-streaming render
 * re-runs the full pipeline and re-verifies every span, so the just-created
 * files resolve on that pass. Clearing here — before that render's nextTick
 * verification — is what makes it succeed.
 *
 * Only negatives are dropped: 'file'/'dir' cannot be invalidated by a turn
 * creating files, and keeping them avoids re-requesting every path in a long
 * session on each turn boundary.
 */
export function invalidateNegativePathCache(): void {
    for (const [key, value] of verifiedCache) {
        if (value === 'none') verifiedCache.delete(key)
    }
}

export function clearVerifiedCache(): void {
    verifiedCache.clear()
    pendingPaths = []
    batchInFlight = null
    clearCommitHashCache()
    clearBranchCache()
    _clearWorktreeCache?.()
}

// ── Composable ─────────────────────────────────────────────────────────────────

export function useFilePathAnnotation() {
    return {
        parseFileUri,
        resolveFilePath,
        resolveFilePathDual,
        fileOpenButtonHtml,
        readLineTargetFromEl,
        annotateFilePaths,
        verifyFilePaths,
        resolveRelativePath,
        tryResolveCodeString,
        stripCodeString,
        openFilePath,
        navToFileInManager,
        revealInFileManager,
        clearVerifiedCache,
        invalidateNegativePathCache,
    }
}

// ── Shared helpers (used by CodePreview.vue) ───────────────────────────────────

/**
 * Resolve a relative href against a base directory.
 *
 * The result keeps the base directory's own root: an absolute base stays
 * absolute. `splitPath` splits on separators and therefore yields an EMPTY
 * leading segment for a rooted path; the loop below drops it, so without the
 * explicit root re-attach `/proj/docs` + `a.md` came back as `proj/docs/a.md`.
 * Every consumer reads that as project-relative, so it resolved to
 * `<project>/proj/docs/a.md` and the file was reported missing. The meeting
 * minutes are the visible case — their document path is absolute
 * (`.clawbench/notes/<meeting>/minutes.md`), so every relative link and image
 * in them was dead.
 *
 * A drive letter needs no special handling: `C:` is a non-empty segment and
 * survives the join. A UNC share does — both leading separators are dropped,
 * and collapsing them to one would turn the share into a POSIX path.
 */
export function resolveRelativePath(href: string, baseDir: string): string {
    if (!baseDir) return href
    const parts = splitPath(baseDir + '/' + href)
    const normalized: string[] = []
    for (const part of parts) {
        if (part === '.' || part === '') continue
        if (part === '..') { normalized.pop(); continue }
        normalized.push(part)
    }
    const root = /^[\\/]{2}/.test(baseDir) ? '//' : (/^[\\/]/.test(baseDir) ? '/' : '')
    return root + normalized.join('/')
}

/**
 * Strip surrounding quotes from a code string.
 * E.g. '"src/main.go"' → 'src/main.go'
 */
export function stripCodeString(rawText: string): string {
    return rawText.replace(/^['"`](.*)['"`]$/, '$1').trim()
}

/**
 * Try to resolve a code string (e.g. from a .hljs-string span) as a file path.
 * Returns ResolveResult with dual candidates for verification fallback.
 */
export function tryResolveCodeString(
    rawText: string,
    projectRoot: string,
    homeDir?: string,
    baseDir?: string,
): ResolveResult | null {
    const stripped = stripCodeString(rawText)
    if (!stripped || stripped.length < 3) return null
    if (!looksLikeFilePath(stripped)) return null
    return resolveFilePathDual(stripped, projectRoot, homeDir, baseDir)
}

// ── File opening ───────────────────────────────────────────────────────────────

/**
 * Open a file or directory path.
 * If the path is a directory, navigates to it and opens the file manager.
 * If it's a file, selects it in the store.
 * If the file doesn't exist, shows a toast and does not navigate.
 */
export async function openFilePath(resolvedPath: string, lineStart?: number, lineEnd?: number, source?: NavigationSurface, lineRanges?: string): Promise<boolean> {
    // Load-bearing on the public share page, and NOT redundant with the
    // handleShareLinkClick interceptor in MarkdownPreview: that interceptor
    // deliberately declines modified clicks (Ctrl/Cmd/Shift) so the browser can
    // open a new tab, after which the click chain continues and reaches this
    // function through handleAnchorClick — which routes ANY relative link here.
    // Without this guard an anonymous reader would fire an auth-protected file
    // request and could probe the creator's directory layout.
    if (isShareMode()) return false

    const parsed = parseFileUri(resolvedPath)
    let targetPath = parsed.path
    if (!targetPath) return false

    // Normalize Windows backslashes so the project-root prefix match and the
    // external-path check below work for drive-letter paths (C:\…/C:/…).
    targetPath = normalizeSlashes(targetPath)

    // Explicit ranges win; otherwise fall back to the path's own suffix. A
    // legacy (lineStart,lineEnd) pair becomes a single range when no full list
    // was supplied, so older callers keep working unchanged.
    const explicitRanges = lineRanges ? parseLineRanges(lineRanges) : []
    const effectiveRanges = explicitRanges.length > 0
        ? explicitRanges
        : (parsed.lineRanges.length > 0
            ? parsed.lineRanges
            : (lineStart ? [{ start: lineStart, end: lineEnd && lineEnd >= lineStart ? lineEnd : lineStart }] : []))
    const first = firstLineTarget(effectiveRanges)
    const finalLineStart = first.lineStart
    const finalLineEnd = first.lineEnd
    const finalLineRanges = effectiveRanges.length > 1 ? serializeLineRanges(effectiveRanges) : undefined

    // Normalize an absolute project path (e.g. file:///root/… or /root/…) to
    // a project-relative path so it is opened inside the current project.
    targetPath = toProjectRelative(targetPath, store.state.projectRoot)

    const isExternal = isAbsolutePath(targetPath)

    if (!isExternal && !isArchiveFilePath(targetPath)) {
        try {
            const resp = await fetch(`/api/dir?path=${encodeURIComponent(targetPath)}`)
            if (resp.ok) {
                window.dispatchEvent(new CustomEvent('open-directory-from-context', {
                    detail: { path: targetPath, source },
                }))
                return true
            }
        } catch {
            // Ignore, fall through to open as file
        }
    }

    try {
        const resp = await fetch(`/api/file/batch-exists`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ paths: [targetPath] }),
        })
        if (resp.ok) {
            const data = await resp.json() as { results: Record<string, string> }
            const type = data.results?.[targetPath]
            if (type !== 'file' && type !== 'dir') {
                const { useToast } = await import('@/composables/useToast')
                const { gt } = await import('@/composables/useLocale')
                useToast().show(gt('file.toast.fileNotFound'), { type: 'error', icon: 'warning', duration: 2000 })
                return false
            }
            if (type === 'dir') {
                // Path is a directory — dispatch unified directory jump. This
                // covers project-external directories too: the file manager
                // browses them via /api/projects (see loadFiles), so they are
                // ordinary navigation targets rather than a refusal.
                window.dispatchEvent(new CustomEvent('open-directory-from-context', {
                    detail: { path: targetPath, source },
                }))
                return true
            }
        }
    } catch {
        // Batch-exists check failed — proceed with selectFile as best-effort
    }

    const ok = await store.selectFile(targetPath)
    if (ok) {
        window.dispatchEvent(new CustomEvent('open-file-overlay', { detail: { path: targetPath, lineStart: finalLineStart, lineEnd: finalLineEnd, lineRanges: finalLineRanges, source } }))
        if (isExternal) {
            const { useToast } = await import('@/composables/useToast')
            useToast().show(gt('file.toast.externalFile'), { icon: 'info', type: 'info', duration: 2000 })
        }
    }
    return ok
}

/**
 * Ask the backend what a path is. Returns 'none' when it does not exist — or
 * when the check itself failed, matching navToFileInManager's best-effort
 * behavior (a failed check must not silently pass as "exists").
 */
async function fetchPathType(targetPath: string): Promise<'file' | 'dir' | 'none'> {
    try {
        const resp = await fetch('/api/file/batch-exists', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ paths: [targetPath] }),
        })
        if (resp.ok) {
            const data = await resp.json() as { results: Record<string, string> }
            return (data.results?.[targetPath] as 'file' | 'dir' | 'none') || 'none'
        }
    } catch { /* best-effort — treat as missing */ }
    return 'none'
}

/**
 * Reveal a path in the file manager *through the navigation coordinator*, so the
 * jump records a return origin and Back returns to the calling surface.
 *
 * This is the origin-recording counterpart of navToFileInManager. That primitive
 * navigates the manager directly and records nothing, so a reveal issued from a
 * jump-capable surface (chat, git history, task, forge) leaves no return target
 * and Back walks up the directory tree instead of going back. Prefer this one
 * whenever the caller is a jump; navToFileInManager stays for reveals that are
 * already inside the file/view context (its header menu, search results).
 *
 * Dispatches the same `open-directory-from-context` event the chat annotation
 * flow uses, so both end up in the same back-navigation stack. The parent
 * directory is the jump target and the path itself is highlighted inside it.
 *
 * The path is verified first, like openFilePath does for chat annotations. This
 * matters most for git history, which lists HISTORICAL commits: a file deleted
 * or renamed since is routine, and without the check the jump would land in the
 * parent directory and silently highlight nothing (the file manager retries for
 * 15s, then gives up with no explanation).
 *
 * Returns false when the path could not be revealed (missing), so a caller can
 * tell a no-op from a real jump.
 */
export async function revealInFileManager(resolvedPath: string, source?: NavigationSurface): Promise<boolean> {
    const parsed = parseFileUri(resolvedPath)
    let targetPath = parsed.path
    if (!targetPath) return false

    // Normalize Windows backslashes and relativize an absolute in-project path,
    // so the prefix match and the directory listing below agree on the form.
    targetPath = normalizeSlashes(targetPath)
    targetPath = toProjectRelative(targetPath, store.state.projectRoot)

    const pathType = await fetchPathType(targetPath)
    if (pathType === 'none') {
        const { useToast } = await import('@/composables/useToast')
        useToast().show(gt('file.toast.fileNotFound'), { type: 'error', icon: 'warning', duration: 2000 })
        return false
    }

    window.dispatchEvent(new CustomEvent('open-directory-from-context', {
        detail: { path: dirName(targetPath), revealPath: targetPath, source },
    }))
    return true
}

/**
 * Open the containing directory of a file/dir path in the file manager,
 * then highlight and scroll to the target item.
 * If the path is a directory itself, navigate into its parent and highlight it.
 */
export async function navToFileInManager(resolvedPath: string): Promise<boolean> {
    const parsed = parseFileUri(resolvedPath)
    let targetPath = parsed.path
    if (!targetPath) return false

    // Normalize Windows backslashes to forward slashes so the project-root
    // prefix match below works for drive-letter paths (C:\…/C:/…).
    targetPath = normalizeSlashes(targetPath)

    // Convert an absolute project path to a project-relative one so the
    // directory listing (whose relative paths resolve against the project root)
    // can navigate into its parent directory. Paths that stay absolute are
    // outside the project — the manager browses those too, through
    // /api/projects (see loadFiles).
    targetPath = toProjectRelative(targetPath, store.state.projectRoot)

    // Verify the path exists. Project-relative paths resolve against the
    // project root on the backend; external paths are stat'd directly.
    const pathType = await fetchPathType(targetPath)
    if (pathType === 'none') {
        const { useToast } = await import('@/composables/useToast')
        useToast().show(gt('file.toast.fileNotFound'), { type: 'error', icon: 'warning', duration: 2000 })
        return false
    }

    // Dismiss any file overlay purely visually before revealing the file in the
    // manager. `force: true` bypasses the back-navigation state machine: going
    // through it would resolve to the `origin` step whenever a jump origin is
    // active, bouncing the user back to the chat surface and consuming the
    // origin that the reveal-in-manager action should leave untouched.
    window.dispatchEvent(new CustomEvent('close-file-overlay', { detail: { force: true } }))
    window.dispatchEvent(new CustomEvent('open-file-manager'))

    // Wait for any in-flight directory load to finish before navigating
    const maxWait = 3000
    const waitStart = Date.now()
    while (store.state.dirLoading && (Date.now() - waitStart) < maxWait) {
        await new Promise(r => setTimeout(r, 50))
    }

    // Navigate to the containing directory using loadFiles directly
    // (navigateToDir silently no-ops when dirLoading is true, which can race)
    const parentDir = dirName(targetPath)
    await store.loadFiles(parentDir, false, 0, true)

    // Brief delay to let DOM settle after loadFiles before highlighting the target
    setTimeout(() => {
        window.dispatchEvent(new CustomEvent('highlight-file-item', { detail: { path: targetPath } }))
    }, 50)

    return true
}
