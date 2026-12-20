import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { existsSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 客户端内置浏览器的双端特性清单守卫（桌面端 ⇄ 安卓端）。
 *
 * 清单是仓库根的 `testdata/browser-parity.json`——两端共读同一份，
 * 安卓侧由 `android/app/src/test/java/com/clawbench/app/BrowserParityTest.java`
 * 校验同一份清单，所以哪一端跑 CI、哪一端先红都一样。
 *
 * 这个文件存在的理由是一次真实的双端分叉：删除「自动建端口映射」时，安卓
 * `BrowserActivity` 里「地址是 localhost 就等隧道」那段没有一起删掉——没建映射
 * 的本机端口也会盖「正在等待隧道连接…」等 30 秒再报失败，而桌面端一直直接打开。
 * 两端各写各的、谁也不知道另一端缺了什么，这类分叉就会一直发生。
 *
 * 这里钉三件事：
 *  1. 清单里标了 `both` 的特性，两端都要有对应入口（锚点是源码里真实出现的
 *     一段文字）；哪一端删了 / 改名了，这里就红；
 *  2. 两端各自的菜单项与菜单顶部快捷操作必须**全部**登记在清单里——新加一个
 *     只在一端有的按钮而不补另一端、也不写理由，这里就红；
 *  3. 只在单端有的特性必须写明理由（是刻意的平台差异，不是漏做）。
 */

function findRepoFile(relPath: string): string {
  let dir = process.cwd()
  for (let i = 0; i < 6; i++) {
    const candidate = resolve(dir, relPath)
    if (existsSync(candidate)) return candidate
    const parent = dirname(dir)
    if (parent === dir) break
    dir = parent
  }
  throw new Error(`${relPath} not found from cwd: ${process.cwd()}`)
}

interface Feature {
  id: string
  name: string
  desktop?: string
  android?: string
  anchor?: string
  reason?: string
}

interface Matrix {
  both: Feature[]
  desktopOnly: Feature[]
  androidOnly: Feature[]
}

const matrix = JSON.parse(readFileSync(findRepoFile('testdata/browser-parity.json'), 'utf8')) as Matrix

/** 桌面端浏览器面板（布局与入口都在这一份 SFC 里）。 */
const DESKTOP_FILES = ['src/components/browser/BrowserPanel.vue']
/** 安卓端浏览器的布局与页面逻辑。 */
const ANDROID_FILES = [
  'android/app/src/main/res/layout/activity_browser.xml',
  'android/app/src/main/java/com/clawbench/app/BrowserActivity.java',
]

function readAndroid(rel: string): string {
  return readFileSync(findRepoFile(rel), 'utf8')
}

const desktopSource = DESKTOP_FILES.map((f) => readWebFile(f)).join('\n')
const androidSource = ANDROID_FILES.map(readAndroid).join('\n')

describe('browser feature parity matrix', () => {
  it('has no duplicate ids and every entry is named', () => {
    const all = [...matrix.both, ...matrix.desktopOnly, ...matrix.androidOnly]
    const ids = all.map((f) => f.id)
    expect(new Set(ids).size, 'duplicate id in browser-parity.json').toBe(ids.length)
    for (const f of all) expect(f.name, `${f.id} has no name`).toBeTruthy()
  })

  it('every shared feature has a real entry point on both platforms', () => {
    const missing: string[] = []
    for (const f of matrix.both) {
      if (!f.desktop || !desktopSource.includes(f.desktop)) {
        missing.push(`${f.id}（${f.name}）：桌面端找不到锚点 ${f.desktop ?? '(未填)'}`)
      }
      if (!f.android || !androidSource.includes(f.android)) {
        missing.push(`${f.id}（${f.name}）：安卓端找不到锚点 ${f.android ?? '(未填)'}`)
      }
    }
    expect(
      missing,
      '两端特性分叉了：补上缺的那一端，或在 browser-parity.json 里说明它为什么只在单端有',
    ).toEqual([])
  })

  it('a single-platform feature says why it lives on one platform only', () => {
    for (const f of [...matrix.desktopOnly, ...matrix.androidOnly]) {
      expect(f.reason, `${f.id}（${f.name}）只在单端有，必须写明理由`).toBeTruthy()
      expect(f.anchor, `${f.id} 没有给出锚点`).toBeTruthy()
    }
  })

  it('keeps the listed single-platform anchors honest', () => {
    for (const f of matrix.desktopOnly) {
      expect(desktopSource, `桌面端找不到 ${f.id} 的锚点 ${f.anchor}`).toContain(f.anchor)
    }
    for (const f of matrix.androidOnly) {
      expect(androidSource, `安卓端找不到 ${f.id} 的锚点 ${f.anchor}`).toContain(f.anchor)
    }
  })

  it('every browser menu entry and quick action on either platform is registered', () => {
    const listedDesktop = new Set(
      [...matrix.both, ...matrix.desktopOnly].map((f) => f.desktop ?? f.anchor ?? ''),
    )
    const desktopActions = [...desktopSource.matchAll(/data-action="(menu-[a-z0-9-]+|quick-[a-z0-9-]+)"/g)]
      .map((m) => `data-action="${m[1]}"`)
    const unlistedDesktop = desktopActions.filter((a) => !listedDesktop.has(a))

    const listedAndroid = new Set(
      [...matrix.both, ...matrix.androidOnly].map((f) => f.android ?? f.anchor ?? ''),
    )
    const androidMenuIds = [
      ...androidSource.matchAll(/android:id="@\+id\/(mi[A-Za-z0-9]+|btnQuick[A-Za-z0-9]+)"/g),
    ].map((m) => `android:id="@+id/${m[1]}"`)
    const unlistedAndroid = androidMenuIds.filter((a) => !listedAndroid.has(a))

    expect(
      unlistedDesktop,
      '桌面端多出了没登记的菜单项/快捷操作：两端各补一份，并在 testdata/browser-parity.json 里登记',
    ).toEqual([])
    expect(
      unlistedAndroid,
      '安卓端多出了没登记的菜单项/快捷操作：两端各补一份，并在 testdata/browser-parity.json 里登记',
    ).toEqual([])
  })
})
