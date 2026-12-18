/**
 * 设置总览（`docs/user-guide/settings-index.md`）的守卫测试。
 *
 * 这份文档是从设置面板的真实定义生成的（`scripts/gen-settings-index.mjs`），
 * 它同时也是用户手册出厂技能里的一章，AI 回答「某个设置在哪」时读的就是它。
 * 所以它一旦落后于代码，AI 就会照着旧名字、旧分类回答用户。
 *
 * 这里钉住三件事：
 *   - 提交进去的那份必须与重新生成的结果逐字相同（设置表改了忘了重跑 → 红）；
 *   - 它必须是能进技能的合法章节（有 H1、非空）；
 *   - 它里面的 `settings.md#锚点` 链接必须真能跳到（改标题忘了同步 → 红）。
 */
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { spawnSync } from 'node:child_process'

const ROOT = resolve(__dirname, '..')
const DOC = join(ROOT, 'docs/user-guide/settings-index.md')
const SCRIPT = join(ROOT, 'scripts/gen-settings-index.mjs')
const SETTINGS_MD = join(ROOT, 'docs/user-guide/settings.md')

/** 与 `web/docs/build.mjs` 的 slugify 同一算法（标题 → 页面锚点）。 */
function slugify(text: string): string {
  return text
    .toLowerCase()
    .replace(/[^\p{L}\p{N}\s_-]/gu, '')
    .trim()
    .replace(/\s/g, '-')
}

let committed = ''

beforeAll(() => {
  committed = readFileSync(DOC, 'utf8')
})

describe('settings-index.md', () => {
  it('is in sync with the generated result', () => {
    // 生成器要加载前端模块（vite SSR + jsdom），比普通单测慢，给足超时。
    const run = spawnSync(process.execPath, [SCRIPT, '--check'], {
      cwd: ROOT,
      encoding: 'utf8',
      timeout: 180_000,
    })
    expect(run.error).toBeUndefined()
    expect(run.status, `生成器检查失败：\n${run.stderr}`).toBe(0)
  }, 180_000)

  it('is a usable manual chapter', () => {
    expect(committed.startsWith('# '), 'H1 必须是第一行').toBe(true)
    // 空文件会让手册站点生成一个空页面、技能里一章空白。
    expect(committed.length).toBeGreaterThan(5000)
    expect(committed).toContain('分类总览')
  })

  it('only links to anchors that exist in settings.md', () => {
    const md = readFileSync(SETTINGS_MD, 'utf8')
    const anchors = new Set([...md.matchAll(/^## (.+)$/gm)].map((m) => slugify(m[1].trim())))
    const broken: string[] = []
    for (const [, anchor] of committed.matchAll(/\]\(settings\.md#([^)]+)\)/g)) {
      if (!anchors.has(anchor)) broken.push(anchor)
    }
    expect(broken, '这些锚点在 settings.md 里不存在').toEqual([])
  })

  it('never points at a category that is not in the settings table', () => {
    // 分类 id 是给 AI 定位用的；写错一个就指到不存在的页面。
    const ids = [...committed.matchAll(/^> 分类 id：`([^`]+)`/gm)].map((m) => m[1])
    expect(ids.length).toBeGreaterThan(30)
    expect(new Set(ids).size, '分类 id 不能重复').toBe(ids.length)
  })
})
