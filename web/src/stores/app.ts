// Global application state (singleton reactive store)
import { reactive } from 'vue'
import { apiGet, apiPost } from '@/utils/api'
import { clearPreferredEncoding, getPreferredEncoding, setPreferredEncoding, setEncodingProjectRoot } from '@/utils/fileEncoding'
import { coalescedJson } from '@/utils/inflightGet.ts'
import { appLog } from '@/utils/appLog'
import { baseName, dirName, isAbsolutePath, joinPath } from '@/utils/path.ts'
import { resolveDirRequest } from '@/utils/dirPath.ts'
import { gt } from '@/composables/useLocale'
import { useToast } from '@/composables/useToast'
import { useDialog } from '@/composables/useDialog'
import { useFileNavStack } from '@/composables/useFileNavStack'
import { resetForgeBindingState } from '@/composables/useForgeBinding'
import { clearMediaWatchState } from '@/composables/useMediaWatch.ts'
import { clearAllBaselines } from '@/composables/useFileChangeBaseline.ts'
import { resetSkillsCache } from '@/composables/useSkillsState'
import { getFileType } from '@/utils/fileType'

const TAG = 'Store'

// ── Open file persistence (per-project) ──
const OPEN_FILE_PREFIX = 'clawbench-open-file:'

function saveOpenFile(): void {
    if (!state.projectRoot) return
    try {
        const path = state.currentFile?.path
        if (path) {
            localStorage.setItem(OPEN_FILE_PREFIX + state.projectRoot, path)
        } else {
            localStorage.removeItem(OPEN_FILE_PREFIX + state.projectRoot)
        }
    } catch { /* ignore */ }
}

export function loadOpenFile(): string {
    if (!state.projectRoot) return ''
    try {
        return localStorage.getItem(OPEN_FILE_PREFIX + state.projectRoot) || ''
    } catch { return '' }
}

// Private — only closeCurrentFile() and clearStaleOpenFile() may clear the
// persisted open-file record. Exposing it as a public API invites misuse
// (e.g. calling it against the wrong project, which previously broke
// per-project restore on switch-back).
function clearOpenFile(): void {
    if (!state.projectRoot) return
    try {
        localStorage.removeItem(OPEN_FILE_PREFIX + state.projectRoot)
    } catch { /* ignore */ }
}

// Public cleanup for a stale open-file record (e.g. the saved file was deleted).
// Keeps the low-level clearOpenFile private; restore calls this when selectFile
// fails so the record isn't retried (and re-reported) on every launch/switch.
export function clearStaleOpenFile(): void {
    clearOpenFile()
}

/**
 * Close the currently open file in one place.
 * Clears in-memory state, the persisted "open file" record, and the nav stack entry.
 * @param path  Only close if the current file matches this path (optional).
 */
function closeCurrentFile(path?: string): void {
    if (path && state.currentFile?.path !== path) return
    if (state.currentFile) useFileNavStack().removePath(state.currentFile.path)
    state.currentFile = null
    clearOpenFile()
}

// ── Browse directory persistence (per-project) ──
const BROWSE_DIR_PREFIX = 'clawbench-browse-dir:'

function saveBrowseDir(): void {
    if (!state.projectRoot) return
    try {
        localStorage.setItem(BROWSE_DIR_PREFIX + state.projectRoot, state.currentDir)
    } catch { /* ignore */ }
}

export function loadBrowseDir(): string {
    if (!state.projectRoot) return ''
    try {
        return localStorage.getItem(BROWSE_DIR_PREFIX + state.projectRoot) || ''
    } catch { return '' }
}

interface DirEntry {
    name: string
    /** 'image' is emitted by the backend for picture/PDF extensions
     *  (model.IsImageFile), so it is not a subset of 'file'. */
    type: 'dir' | 'file' | 'image'
    size?: number
    modTime?: string
    modified?: string
    supported?: boolean
    symlink?: boolean
    broken?: boolean
    /** Absolute path to enter a symlink-to-directory whose target escapes the
     *  project root; the link's own path is refused by the listing endpoint.
     *  Absent for ordinary entries and for symlinks inside the project. */
    target?: string
    /** Git would not track this entry (matched by .gitignore, or under an
     *  excluded directory). Advisory only: the entry stays fully operable, the
     *  UI just dims it. Absent outside a git repository. */
    ignored?: boolean
    /** Archive container listed as a directory so it can be browsed into. */
    archive?: boolean
    /** Entry that lives inside an archive, not on disk. */
    virtual?: boolean
}

interface CurrentFile {
    name: string
    path: string
    content?: string | null
    /**
     * A not-yet-saved "Untitled" buffer opened from New File. `path` is empty
     * until the first save picks a filename; `targetDir` is the directory the
     * file will be written into once named.
     */
    untitled?: boolean
    targetDir?: string
    isImage?: boolean
    isPdf?: boolean
    isAudio?: boolean
    isVideo?: boolean
    isHtml?: boolean
    isOffice?: boolean
    isExcalidraw?: boolean
    isDrawio?: boolean
    isArchive?: boolean
    /** Last-modified timestamp from the listing, when known. */
    modified?: string
    isBinary?: boolean
    tooLarge?: boolean
    truncated?: boolean
    size?: number
    error?: string
    subtype?: string
    specJson?: string
    linkTarget?: string
    isSymlink?: boolean
    /** Charset the server decoded the content with (e.g. "UTF-8", "GBK"). */
    encoding?: string
    /** The encoding that was requested for this read ("auto" when detected). */
    requestedEncoding?: string
    /** The file was opened via "Open as text" (forceText=1); keep sending it
     *  when the encoding is switched so the binary placeholder does not return. */
    forcedText?: boolean
}

interface AppState {
    // Project
    projectRoot: string
    projectName: string
    rootPaths: string[]
    homeDir: string

    // Upload config
    uploadMaxSizeMB: number
    uploadMaxFiles: number

    // Chat UI config
    chatInitialMessages: number
    chatPageSize: number
    sessionMaxCount: number
    sessionCount: number

    // Group-chat member cap (max INSTANCES across all agents in one group).
    // Server-authoritative (service.MaxGroupMembers), mirrored here so the
    // create/add-members picker can disable "+" at the limit.
    groupMaxMembers: number

    // Monotonic version bumped whenever the session list changes (create,
    // archive, destroy, read, running-state). Watched by the session list
    // components to refresh in real time even when no WS event fires.
    sessionListVersion: number

    // Recent projects config
    recentProjectsMaxCount: number

    // Chat unread count (for dock badge — number of unread sessions)
    chatUnreadCount: number

    // Task unread count (for dock badge)
    taskUnreadCount: number

    // 待办未完成条数（dock 角标）
    todoOpenCount: number

    // Task running indicator (task is executing)
    taskRunning: boolean

    // Task just completed (brief flash for dock button animation)
    taskJustCompleted: boolean

    // Terminal session count (for dock badge)
    terminalSessionCount: number

    // Active port forward count (for dock badge)
    portForwardEnabledCount: number

    // Task list (kept in sync by global polling)
    tasks: Array<Record<string, unknown>>

    // File browser
    currentDir: string
    dirEntries: DirEntry[]
    dirLoading: boolean
    fileLoading: boolean

    // Current file
    currentFile: CurrentFile | null

    // Theme
    theme: string

    // Git
    gitBranch: string
    gitHead: string
    gitDirty: boolean
    gitWorkingTreeChangeCount: number

}

const state = reactive<AppState>({
    // Project
    projectRoot: '',
    projectName: '',
    rootPaths: [],
    homeDir: '',

    // Upload config
    uploadMaxSizeMB: 1024,
    uploadMaxFiles: 20,

    // Chat UI config
    chatInitialMessages: 20,
    chatPageSize: 20,
    sessionMaxCount: 15,
    sessionCount: 0,
    groupMaxMembers: 12,
    sessionListVersion: 0,
    recentProjectsMaxCount: 10,
    chatUnreadCount: 0,
    taskUnreadCount: 0,
    todoOpenCount: 0,
    taskRunning: false,
    taskJustCompleted: false,
    terminalSessionCount: 0,
    portForwardEnabledCount: 0,
    tasks: [],

    // File browser
    currentDir: '',
    dirEntries: [],
    dirLoading: false,
    fileLoading: false,

    // Current file
    currentFile: null,

    // Theme
    theme: 'light',

    // Git
    gitBranch: '',
    gitHead: '',
    gitDirty: false,
    gitWorkingTreeChangeCount: 0,

})

// =============================================
// Project
// =============================================

async function loadProject(): Promise<void> {
    try {
        // The two requests are independent — issue them together so a weak
        // network pays one round trip instead of two.
        const rootsPromise = apiGet<{ roots: string[]; uploadMaxSizeMB: number; uploadMaxFiles: number; chatInitialMessages?: number; chatPageSize?: number; sessionMaxCount?: number; recentProjectsMaxCount?: number }>('/api/roots')
            .catch((error) => {
                appLog.e(TAG, '[loadProject] roots failed:', error)
                return null
            })
        const projectPromise = apiGet<{ path: string; homeDir?: string }>('/api/project')
        const [wd, data] = await Promise.all([rootsPromise, projectPromise])
        if (wd) {
            state.rootPaths = wd.roots || []
            applyServerLimits(wd)
        }
        if (!data.path) return
        state.projectRoot = data.path
        state.projectName = baseName(data.path)
        state.homeDir = data.homeDir || ''
        localStorage.setItem('currentProjectPath', data.path)
        setEncodingProjectRoot(state.projectRoot)
    } catch (error) {
        appLog.e(TAG, '[loadProject] failed:', error)
    }
}

async function setProject(path: string): Promise<string> {
    const data = await apiPost<{
        ok: string; path: string; homeDir?: string
        roots?: string[]; uploadMaxSizeMB?: number; uploadMaxFiles?: number
        chatInitialMessages?: number; chatPageSize?: number
        sessionMaxCount?: number; groupMaxMembers?: number; recentProjectsMaxCount?: number
    }>('/api/project', { path })
    resetProjectState()
    // Apply expanded response from POST — eliminates follow-up GET /api/roots + GET /api/project
    if (data.path) {
        state.projectRoot = data.path
        state.projectName = baseName(data.path)
        localStorage.setItem('currentProjectPath', data.path)
    }
    if (data.homeDir) state.homeDir = data.homeDir
    if (data.roots?.length) state.rootPaths = data.roots
    applyServerLimits(data)
    setEncodingProjectRoot(state.projectRoot)
    return data.path || path
}

/**
 * Mirror the server's hot-reloadable limits into the store.
 *
 * These values are read by client-side pre-checks (e.g. createSession's
 * sessionMaxCount guard, file upload size/count checks) and by the session
 * header. They used to be populated only by loadProject()/setProject(), so a
 * settings change did not take effect until the page was reloaded. Calling
 * this from useSettingsConfig.loadConfig() makes PATCH /api/config changes
 * apply immediately.
 *
 * sessionMaxCount uses `!== undefined` rather than `> 0`: 0 means "unlimited"
 * server-side, and a stale non-zero default would wrongly block creation.
 * The other limits keep the `> 0` guard because 0 is not a meaningful value.
 */
export function applyServerLimits(limits: {
    uploadMaxSizeMB?: number; uploadMaxFiles?: number
    chatInitialMessages?: number; chatPageSize?: number
    sessionMaxCount?: number; recentProjectsMaxCount?: number; groupMaxMembers?: number
}): void {
    if (typeof limits.sessionMaxCount === 'number') state.sessionMaxCount = limits.sessionMaxCount
    if ((limits.groupMaxMembers ?? 0) > 0) state.groupMaxMembers = limits.groupMaxMembers!
    if ((limits.uploadMaxSizeMB ?? 0) > 0) state.uploadMaxSizeMB = limits.uploadMaxSizeMB!
    if ((limits.uploadMaxFiles ?? 0) > 0) state.uploadMaxFiles = limits.uploadMaxFiles!
    if ((limits.chatInitialMessages ?? 0) > 0) state.chatInitialMessages = limits.chatInitialMessages!
    if ((limits.chatPageSize ?? 0) > 0) state.chatPageSize = limits.chatPageSize!
    if ((limits.recentProjectsMaxCount ?? 0) > 0) state.recentProjectsMaxCount = limits.recentProjectsMaxCount!
}

function resetProjectState(): void {
    // Project
    state.projectRoot = ''
    state.projectName = ''
    state.rootPaths = []
    state.homeDir = ''
    setEncodingProjectRoot('')
    // Media versions are keyed by PROJECT-RELATIVE path, so they belong to the
    // project being left behind — `assets/logo.png` in the new project must not
    // inherit the old project's version, and the old project's paths must stop
    // being reported to the file watcher. Covers every switch path (worktree
    // jumps call setProject() directly without remounting the app subtree).
    clearMediaWatchState()
    // Change baselines are keyed by PROJECT-RELATIVE path too: the baseline for
    // `src/main.go` recorded in the old project would otherwise survive into the
    // new one and derive phantom markers against unrelated content (worse, the
    // shared diff drawer's Undo could overwrite the new project's file with the
    // old project's content). Dropping them here covers every switch path.
    clearAllBaselines()
    // The forge binding belongs to the project being left behind. Dropping it
    // here — rather than in App.vue's hotSwitchProject — covers every switch
    // path: worktree jumps (task exec detail, chat messages, git panel) call
    // setProject() directly and never remount the app subtree, so a cached
    // binding would otherwise keep labelling the new project with the old repo.
    resetForgeBindingState()
    // The skills list is scoped by the project cookie (it includes
    // `<projectPath>/.agents/skills`), so it belongs to the project being left
    // behind. Dropping it here covers every switch path: worktree jumps call
    // setProject() directly and never remount the app subtree.
    resetSkillsCache()
    // File browser
    state.currentDir = ''
    state.dirEntries = []
    state.dirLoading = false
    state.fileLoading = false
    state.currentFile = null
    // Git
    state.gitBranch = ''
    state.gitHead = ''
    state.gitDirty = false
    state.gitWorkingTreeChangeCount = 0
    // Chat/task badges
    state.chatUnreadCount = 0
    state.taskUnreadCount = 0
    state.todoOpenCount = 0
    state.taskRunning = false
    state.taskJustCompleted = false
    state.terminalSessionCount = 0
    state.portForwardEnabledCount = 0
    state.tasks = []
    // Config defaults
    state.uploadMaxSizeMB = 1024
    state.uploadMaxFiles = 20
    state.chatInitialMessages = 20
    state.chatPageSize = 20
    state.sessionMaxCount = 15
    state.sessionCount = 0
    state.recentProjectsMaxCount = 10
}

// =============================================
// Git
// =============================================

async function loadGitBranch(): Promise<{ isGit: boolean; branch: string; head: string; dirty: boolean; changeCount: number }> {
    // Coalesced: fifteen call sites refresh the branch (project switch, stream
    // end, file-watch events, panel mounts), and a single project switch fired
    // three identical requests. Concurrent callers share one round-trip; a
    // later caller still gets a fresh read, since the entry clears on settle.
    try {
        const data = await coalescedJson<{ isGit: boolean; branch: string; head: string; dirty: boolean; changeCount: number }>('/api/git/branch')
        state.gitBranch = data.branch || ''
        state.gitHead = data.head || ''
        state.gitDirty = !!data.dirty
        state.gitWorkingTreeChangeCount = data.changeCount || 0
        return data
    } catch {
        state.gitBranch = ''
        state.gitHead = ''
        state.gitDirty = false
        state.gitWorkingTreeChangeCount = 0
        return { isGit: false, branch: '', head: '', dirty: false, changeCount: 0 }
    }
}

// =============================================
// File browser
// =============================================

let loadFilesSeq = 0 // monotonic counter to suppress stale concurrent loads
let selectFileSeq = 0 // monotonic counter to suppress stale concurrent file loads

async function loadFiles(dir = '', silent = false, _depth = 0, noLoading = false): Promise<boolean> {
    const seq = ++loadFilesSeq // this call supersedes any earlier in-flight call
    // Path classification (project-relative vs. project-external, which
    // endpoint to call) lives in utils/dirPath so the standalone file picker
    // applies the exact same rules. See that module for why each step exists.
    const req = resolveDirRequest(dir, state.projectRoot)
    dir = req.dir
    const prevDir = state.currentDir
    const prevEntries = state.dirEntries.slice()
    // noLoading: skip the loading mask on refreshes (delete/rename/watch/git ops);
    // first-open navigation still shows the overlay for visual feedback.
    if (!noLoading) state.dirLoading = true
    try {
        const data = await apiGet<{ items: DirEntry[] }>(req.url)
        // A newer loadFiles call started while we were awaiting — discard our result
        if (seq !== loadFilesSeq) {
            return false
        }
        state.currentDir = dir
        state.dirEntries = data.items || []
        saveBrowseDir()
        return true
    } catch (err: unknown) {
        // A newer loadFiles call started — don't corrupt its state
        if (seq !== loadFilesSeq) return false
        const msgKey = (err as Error & { msgKey?: string })?.msgKey
        if (msgKey === 'DirectoryNotFound' && prevDir !== '' && _depth < 10) {
            // Directory was deleted — navigate to parent instead of showing stale content
            const parent = dirName(prevDir)
            return await loadFiles(parent, silent, _depth + 1, noLoading)
        }
        if (msgKey === 'DirectoryNotFound') {
            // Current directory (or every ancestor) was deleted — reset to the
            // project root with an empty listing instead of an alarming error.
            state.currentDir = ''
            state.dirEntries = []
            if (!silent) useToast().show(gt('file.toast.dirRemoved'), { icon: 'info', type: 'info', duration: 2000 })
            return false
        }
        // Roll back to previous state on failure
        state.currentDir = prevDir
        state.dirEntries = prevEntries
        if (silent) throw err // let caller handle the error
        useToast().show(gt('file.toast.dirLoadFailed'), { type: 'error', icon: 'warning' })
        return false
    } finally {
        // The latest call owns dirLoading — always clear if we're still current,
        // even if this call was noLoading. A noLoading call that supersedes a
        // loading call must clear the flag, or dirLoading gets stuck at true.
        if (seq === loadFilesSeq) {
            state.dirLoading = false
        }
    }
}

async function selectFile(path: string, isImageFile = false, isAudioFile = false, addToHistory = true, forceText = false, silent = false, noLoading = false): Promise<boolean> {
    const seq = ++selectFileSeq // this call supersedes any earlier in-flight call

    // Detect media files by extension (avoids dynamic import)
    const imageExts = ['.png', '.jpg', '.jpeg', '.gif', '.webp', '.svg', '.bmp', '.ico', '.tiff', '.tif', '.avif']
    const audioExts = ['.mp3', '.wav', '.ogg', '.m4a', '.aac', '.flac', '.wma', '.opus']
    const videoExts = ['.mp4', '.mkv', '.avi', '.mov', '.webm', '.flv', '.wmv', '.m4v', '.3gp', '.m3u8']
    const lower = path.toLowerCase()
    const isPdf = lower.endsWith('.pdf')
    const isImage = isImageFile || imageExts.some(ext => lower.endsWith(ext))
    const isAudio = isAudioFile || audioExts.some(ext => lower.endsWith(ext))
    const isVideo = videoExts.some(ext => lower.endsWith(ext))
    const officeExts = ['.docx', '.xlsx', '.pptx', '.xls']
    const isOffice = officeExts.some(ext => lower.endsWith(ext))
    if (isPdf) {
        const fileName = baseName(path)
        state.currentFile = { name: fileName, path, content: null, isPdf: true }
        saveOpenFile(); return true
    }
    if (isImage) {
        const fileName = baseName(path)
        state.currentFile = { name: fileName, path, content: null, isImage: true }
        saveOpenFile(); return true
    }
    if (isAudio) {
        const fileName = baseName(path)
        state.currentFile = { name: fileName, path, content: null, isAudio: true }
        saveOpenFile(); return true
    }
    if (isVideo) {
        const fileName = baseName(path)
        state.currentFile = { name: fileName, path, content: null, isVideo: true }
        saveOpenFile(); return true
    }
    if (isOffice) {
        const fileName = baseName(path)
        state.currentFile = { name: fileName, path, content: null, isOffice: true }
        saveOpenFile(); return true
    }
    if (getFileType(path).isArchive) {
        const fileName = baseName(path)
        // Carry the listing's size/mtime so the archive's own info view has
        // them immediately (same lookup the tooLarge branch does).
        const info = state.dirEntries.find(e => e.name === fileName && (state.currentDir || '') === dirName(path))
        state.currentFile = { name: fileName, path, content: null, isArchive: true, size: info?.size, modified: info?.modified }
        saveOpenFile(); return true
    }
    // .excalidraw files need their JSON content (the scene), so they go
    // through the normal fetch path below instead of short-circuiting like
    // media. The backend returns content + subtype="excalidraw".

    try {
        // Absolute paths (project-external) use query parameter to avoid URL path
        // encoding issues: encodeURIComponent("/path") produces %2Fpath which
        // Go's ServeMux decodes back to /, making it look like a relative path.
        // Project-internal relative paths continue to use URL path encoding.
        if (!noLoading) state.fileLoading = true
        const isAbsPath = isAbsolutePath(path)
        // The text encoding the user picked for this file (per-path, see
        // utils/fileEncoding). "auto" is the default and sends nothing.
        const encoding = getPreferredEncoding(path)
        const encodingParam = encoding && encoding !== 'auto' ? `encoding=${encodeURIComponent(encoding)}` : ''
        let url: string
        if (isAbsPath) {
            url = `/api/fs/file?target=${encodeURIComponent(path)}`
        } else {
            // Strip leading slash to prevent double-slash URLs (/api/fs/file//path)
            // which Go's ServeMux decodes from %2F, causing InvalidFilePath errors.
            const cleanPath = path.replace(/^\/+/, '')
            url = `/api/fs/file/${encodeURIComponent(cleanPath)}`
        }
        const params: string[] = []
        if (forceText) params.push('forceText=1')
        if (encodingParam) params.push(encodingParam)
        if (params.length) {
            // The absolute-path URL already carries `?target=...`.
            const sep = url.includes('?') ? '&' : '?'
            url += `${sep}${params.join('&')}`
        }
        const resp = await fetch(url)
        if (!resp.ok) {
            const err = await resp.json() as { error?: string, msgKey?: string }
            if (err.msgKey === 'FileTooLarge') {
                const fileName = baseName(path)
                const sizeInfo = state.dirEntries.find(e => e.name === fileName)
                state.currentFile = { name: fileName, path, content: null, tooLarge: true, size: sizeInfo?.size }
                saveOpenFile(); return true
            }
            // Attach msgKey so callers can distinguish "file not found" from
            // other failures (used to show an info toast instead of an error).
            const e = new Error(err.error || 'Failed') as Error & { msgKey?: string }
            if (err.msgKey) e.msgKey = err.msgKey
            throw e
        }
        const data = await resp.json() as CurrentFile
        // When forceText=true, clear isBinary/tooLarge so binary fallback disappears
        if (forceText) {
            data.isBinary = false
            data.tooLarge = false
            data.forcedText = true
        }
        data.requestedEncoding = encoding
        // Detect HTML files for preview mode
        const htmlExts = ['.html', '.htm', '.xhtml']
        if (htmlExts.some(ext => lower.endsWith(ext))) {
            data.isHtml = true
        }
        // Detect Excalidraw files (backend reports subtype="excalidraw")
        if (data.subtype === 'excalidraw') {
            data.isExcalidraw = true
        }
        // draw.io diagrams (backend reports subtype="drawio"). Without this the
        // file falls through to the plain-text viewer even though the extension
        // is registered — the viewer branches on the flag, not the name.
        if (data.subtype === 'drawio') {
            data.isDrawio = true
        }
        // Backend may also mark as binary if the file somehow passes frontend check
        // When refreshing the same file (auto-refresh from file watcher),
        // update content in-place to avoid a full object replacement which
        // causes visual flash (v-html teardown/rebuild in MarkdownPreview).
        if (state.currentFile?.path === path && !addToHistory) {
            Object.assign(state.currentFile, data)
        } else {
            state.currentFile = data
        }
        saveOpenFile(); return true
    } catch (err: unknown) {
        // silent: background/file-watcher deletion — just report failure so the
        // caller can close the file without an alarming error popup.
        if (silent) return false
        // Don't replace currentFile — keep the previously opened file visible.
        const msgKey = (err as Error & { msgKey?: string })?.msgKey
        if (msgKey === 'FileNotFoundShort' || msgKey === 'FileNotFound') {
            // File was deleted/moved externally — inform instead of alarming.
            useToast().show(gt('file.toast.fileRemoved'), { icon: 'info', type: 'info', duration: 2000 })
        } else {
            useToast().show((err as Error).message, { type: 'error', icon: 'warning' })
        }
        return false
    } finally {
        if (seq === selectFileSeq) {
            state.fileLoading = false
        }
    }
}

async function deleteFile(filePath: string): Promise<void> {
    const confirmed = await useDialog().confirm(gt('file.header.confirmDelete', { name: baseName(filePath) }), { dangerous: true })
    if (!confirmed) {
        return
    }
    let deleted = false
    try {
        await apiPost('/api/file/delete', { path: filePath })
        deleted = true
    } catch (err: unknown) {
        // File not found = already deleted (e.g. concurrent delete), treat as success
        const msgKey = (err as Error & { msgKey?: string })?.msgKey
        if (msgKey === 'FileNotFoundShort') {
            deleted = true
        } else {
            appLog.e(TAG, '[deleteFile] API error:', err)
            useToast().show(gt('file.toast.deleteFailed'), { type: 'error', icon: 'warning' })
        }
    }
    if (state.currentFile?.path === filePath) {
        closeCurrentFile(filePath)
    }
    if (deleted) clearPreferredEncoding(filePath)
    await Promise.all([loadFiles(state.currentDir, false, 0, true), loadGitBranch()])
}

// Update the in-memory content of the currently open file after a save, without
// re-fetching from disk. The text we just wrote IS the on-disk state, so a
// network round-trip would only reset the editor's dirty flag (savedSnapshot)
// at the cost of a request + potential scroll flash. Instead we update the
// content in place: the editor's content watch then sees doc === content, so it
// skips the rebuild and merely re-syncs the saved snapshot (clears "dirty").
function markSaved(path: string, content: string): void {
    if (state.currentFile?.path !== path) return
    state.currentFile.content = content
    state.currentFile.truncated = false
    state.currentFile.tooLarge = false
    state.currentFile.isBinary = false
    saveOpenFile()
}

/**
 * Open a new, not-yet-saved "Untitled" buffer that will be written into `dir`.
 *
 * No file is created on disk: the user types first and is asked for a filename
 * only when they save. The persisted open-file record is deliberately left
 * untouched — an unsaved buffer cannot be restored after a reload, so the
 * previous file's record is a more useful thing to come back to than a dangling
 * untitled.
 */
function openUntitledFile(dir: string): void {
    state.currentFile = {
        name: '',
        path: '',
        content: '',
        untitled: true,
        targetDir: dir,
    }
}

/**
 * Turn the current untitled buffer into a real file after its first save.
 *
 * Mutates the existing object IN PLACE: replacing it would trip FileViewer's
 * `props.file` watcher, which resets edit mode — the user would be bounced out
 * of the editor the moment they saved. Returns false when the open file is not
 * an untitled buffer.
 */
function adoptUntitledPath(path: string, content: string): boolean {
    const file = state.currentFile
    if (!file?.untitled) return false
    file.path = path
    file.name = baseName(path)
    file.content = content
    file.untitled = false
    delete file.targetDir
    // The visit keeps its identity — only its path changes — so swap the nav
    // history entry in place instead of pushing a new one.
    useFileNavStack().replaceCurrentPath(path)
    saveOpenFile()
    return true
}

async function deleteFiles(paths: string[]): Promise<void> {
    if (!paths.length) return
    const results = await Promise.allSettled(paths.map(p => apiPost('/api/file/delete', { path: p })))
    const realFailures = results.filter(r => {
        if (r.status !== 'rejected') return false
        const msgKey = ((r as PromiseRejectedResult).reason as Error & { msgKey?: string })?.msgKey
        return msgKey !== 'FileNotFoundShort' // already deleted = not a real failure
    })
    if (realFailures.length) {
        appLog.e(TAG, '[deleteFiles] some deletes failed:', realFailures.map(r => (r as PromiseRejectedResult).reason))
        useToast().show(gt('file.toast.deleteFailed'), { type: 'error', icon: 'warning' })
    }
    // Only paths that really went away lose their remembered encoding.
    const failed = new Set<string>()
    results.forEach((r, i) => {
        if (r.status !== 'fulfilled') {
            const msgKey = ((r as PromiseRejectedResult).reason as Error & { msgKey?: string })?.msgKey
            if (msgKey !== 'FileNotFoundShort') failed.add(paths[i])
        }
    })
    for (const p of paths) if (!failed.has(p)) clearPreferredEncoding(p)
    if (state.currentFile && paths.includes(state.currentFile.path)) {
        closeCurrentFile()
    }
    await Promise.all([loadFiles(state.currentDir, false, 0, true), loadGitBranch()])
}

async function renameFile(path: string, newName: string): Promise<void> {
    try {
        await apiPost('/api/file/rename', { path, name: newName })
    } catch (err: unknown) {
        const msgKey = (err as Error & { msgKey?: string })?.msgKey
        if (msgKey === 'FileNotFoundShort') {
            // File already gone — treat as success
        } else {
            const toast = useToast()
            toast.show(gt('file.toast.renameFailed') || 'Rename failed', { icon: 'error', type: 'error', duration: 2000 })
            throw err
        }
    }
    // The remembered text encoding is keyed by path — carry it over to the
    // new name so a renamed GBK file stays GBK.
    const remembered = getPreferredEncoding(path)
    if (remembered !== 'auto') {
        setPreferredEncoding(joinPath(dirName(path), newName), remembered)
    }
    clearPreferredEncoding(path)
    // If the renamed file is currently being viewed, re-select it at the new path
    if (state.currentFile?.path === path) {
        const dir = dirName(path)
        const newPath = dir ? `${dir}/${newName}` : newName
        await selectFile(newPath)
    }
    await loadFiles(state.currentDir, false, 0, true)
}

// =============================================
// Directory navigation
// =============================================

async function navigateToDir(path: string): Promise<boolean> {
    if (state.dirLoading) return false
    return await loadFiles(path)
}

async function navigateToParentDir(): Promise<boolean> {
    if (state.dirLoading) return false
    if (state.currentDir === '') return false // already at project root, nothing to go back to
    const parent = dirName(state.currentDir)
    // A filesystem root ("/", "C:/") has no parent above it: dirName returns the
    // root ITSELF, so loading it again would just re-list the same directory.
    //
    // Do NOT also guard on `parent === ''`: that is the normal result for a
    // single-segment project-relative dir (dirName("web") === ""), and "" means
    // the PROJECT ROOT here — a perfectly valid parent. Guarding it stranded the
    // user one level below the root (the state machine still reported "can go
    // back" because currentDir !== "", so the press was consumed and did nothing).
    if (parent === state.currentDir) return false
    return await loadFiles(parent)
}

export const store = {
    state,
    loadProject,
    setProject,
    resetProjectState,
    loadGitBranch,
    loadFiles,
    selectFile,
    markSaved,
    openUntitledFile,
    adoptUntitledPath,
    closeCurrentFile,
    deleteFile,
    deleteFiles,
    renameFile,
    navigateToDir,
    navigateToParentDir,
}
