/**
 * 界面重绘卡死后自动恢复。
 *
 * 为什么需要
 * ----------
 * Vue 的组件更新在队列里执行，单次更新抛错只会被上报给 `errorHandler`，队列
 * 继续跑；但该组件的 `subTree` 在抛错前已经被换成了半成品 —— 里面有从未挂载
 * 过的子 vnode。此后每次重绘都会在同一处再抛一次（典型报错
 * `Cannot read properties of null (reading 'nextSibling')`，也可能读
 * `emitsOptions`）。子树自己永远恢复不了：用户每次操作都是同一个报错、界面纹
 * 丝不动，体验就是「整块面板死了，点哪都没反应」。
 *
 * 半成品树没有从外部修复的办法，唯一真正的恢复是刷新页面 —— 也就是用户最后
 * 手动去做的那件事。本模块决定什么时候值得自动刷新：偶发一次渲染报错是正常
 * 的（抛错的组件自己会处理），同一个报错反复出现才说明界面已经卡死。
 *
 * 防循环：每个标签页有刷新次数预算 + 冷却时间，所以「一加载就必崩」的页面不
 * 会自己刷个不停。
 */

import { appLog, flushLogNow } from './appLog'

const TAG = 'RenderCrash'

/** 同一 (组件, 报错) 在这个窗口内出现这么多次 = 卡死。 */
const REPEAT_THRESHOLD = 2
const REPEAT_WINDOW_MS = 10_000
/** 两次自动刷新之间的最短间隔。 */
const RELOAD_COOLDOWN_MS = 60_000
/** 每个标签页会话的硬上限，即使冷却时间已过。 */
const MAX_RELOADS = 2
/** 留一点时间让日志发送出去，再离开页面。 */
const RELOAD_DELAY_MS = 200

/**
 * 只可能来自 Vue 自身补丁器「遍历一棵它已经看不懂的树」的报错。
 *
 * - `emitsOptions`：读到从未挂载的组件对象上的字段。
 * - `Cannot read properties of null (reading 'nextSibling' | 'insertBefore' |
 *   'removeChild' | 'nodeType')`：补丁器要参考的节点已经不在树里了。
 *
 * 这些都不用等第二次：子树在抛错的那一刻就已经坏了，下一次重绘必然在同一个
 * 位置再抛一次。
 *
 * 注意不要再往里加泛泛的 `Cannot read properties of null`：`store.ts` 里
 * `find(...).type` 这种取值的 TypeError 也被 `errorHandler` 报成
 * `component update`，却不会破坏任何一棵树 —— 按「立即刷新」处理就会把用户
 * 正在输入的内容无故刷掉。
 */
const CORRUPTION_RE =
    /emitsOptions|Cannot read properties of null \(reading '(?:nextSibling|insertBefore|removeChild|nodeType)'\)/

const RELOAD_COUNT_KEY = 'renderCrash:reloads'
const RELOAD_AT_KEY = 'renderCrash:reloadAt'

export interface RenderCrashOptions {
    /** Performs the reload. Injectable for tests. */
    reload?: () => void
    /** Clock. Injectable for tests. */
    now?: () => number
    /** 0 = reload synchronously (tests); production waits for the log flush. */
    reloadDelayMs?: number
    storage?: Pick<Storage, 'getItem' | 'setItem'>
}

export interface RenderCrashRecovery {
    /**
     * Record one `component update` error. Returns true when this call started
     * a reload.
     */
    note: (message: string, componentName: string) => boolean
    /** Reset the in-memory repeat tracker (tests / HMR). */
    reset: () => void
}

function safeStorage(): Pick<Storage, 'getItem' | 'setItem'> | null {
    try {
        if (typeof sessionStorage === 'undefined') return null
        // Touch it: some privacy modes throw on access rather than returning null.
        sessionStorage.getItem(RELOAD_COUNT_KEY)
        return sessionStorage
    } catch {
        return null
    }
}

export function createRenderCrashRecovery(options: RenderCrashOptions = {}): RenderCrashRecovery {
    const reload = options.reload ?? (() => window.location.reload())
    const now = options.now ?? (() => Date.now())
    const reloadDelayMs = options.reloadDelayMs ?? RELOAD_DELAY_MS
    const storage = options.storage ?? safeStorage()

    let lastKey = ''
    let firstSeenAt = 0
    let count = 0

    const readNumber = (key: string): number => {
        try {
            return Number(storage?.getItem(key) || 0) || 0
        } catch {
            return 0
        }
    }
    const writeNumber = (key: string, value: number): void => {
        try {
            storage?.setItem(key, String(value))
        } catch {
            /* storage full / disabled — the in-memory tracker still applies */
        }
    }

    const reset = (): void => {
        lastKey = ''
        firstSeenAt = 0
        count = 0
    }

    const note = (message: string, componentName: string): boolean => {
        const at = now()
        const key = `${componentName}\u0000${message}`
        const corrupt = CORRUPTION_RE.test(message)

        if (key !== lastKey || at - firstSeenAt > REPEAT_WINDOW_MS) {
            lastKey = key
            firstSeenAt = at
            count = 1
            if (corrupt) {
                // 树已经坏了。提前把计数记成「已到阈值」，下面的预算/冷却判断
                // 才不会被 `count < REPEAT_THRESHOLD` 提前 return 掉。
                count = REPEAT_THRESHOLD
            } else {
                appLog.w(
                    TAG,
                    `component update failed once in <${componentName || '?'}> — watching for a repeat: ${message}`,
                )
                return false
            }
        } else {
            count += 1
        }

        if (count < REPEAT_THRESHOLD) return false

        const reloads = readNumber(RELOAD_COUNT_KEY)
        if (reloads >= MAX_RELOADS) {
            appLog.e(
                TAG,
                `component update keeps failing in <${componentName || '?'}> but ${reloads} auto-reloads already used — reload by hand: ${message}`,
            )
            return false
        }
        const lastReloadAt = readNumber(RELOAD_AT_KEY)
        if (lastReloadAt && at - lastReloadAt < RELOAD_COOLDOWN_MS) {
            appLog.w(
                TAG,
                `component update keeps failing in <${componentName || '?'}> but a reload just happened — waiting for the cool-down: ${message}`,
            )
            return false
        }

        writeNumber(RELOAD_COUNT_KEY, reloads + 1)
        writeNumber(RELOAD_AT_KEY, at)
        appLog.e(
            TAG,
            `component update failed ${count}x in <${componentName || '?'}> — the UI cannot repaint, reloading: ${message}`,
        )
        reset()
        // Let the buffered log (which names the component) reach the server
        // before the page goes away; the relay's fetch is `keepalive`.
        flushLogNow()
        if (reloadDelayMs > 0) setTimeout(reload, reloadDelayMs)
        else reload()
        return true
    }

    return { note, reset }
}

/** The app-wide instance used by `main.ts`. */
export const renderCrashRecovery = createRenderCrashRecovery()
