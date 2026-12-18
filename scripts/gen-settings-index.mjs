#!/usr/bin/env node
/**
 * Generates `docs/user-guide/settings-index.md` — the settings reference the
 * user-manual skill hands to the AI.
 *
 * Why generated: the settings panel has ~40 categories and ~180 rows, spread
 * over `settingsFieldMap.ts` plus every `plugins/<id>/settings.ts`. The
 * hand-written chapter (`settings.md`) and the hand-written index table in
 * `configuration.md` both drifted — nine categories were missing from each and
 * 「摘要模型」 had already been renamed 「辅助模型」 in the code. A second copy of
 * this list can only drift again, so this file is computed from the real
 * tables and the guard test (`scripts/gen-settings-index.test.ts`) fails when
 * the committed copy falls behind.
 *
 * Data source (the ONLY one): `categoryItems` from settingsFieldMap.ts (which
 * already merges the plugin tables), `SETTINGS_GROUPS` (the home-page order),
 * and the zh/en locale tables for every label and description.
 *
 * Why vite in a node script: those modules are TypeScript with `@/` aliases
 * and `import.meta.glob`; vite's SSR loader resolves all of it the same way
 * the app does, so the script reads exactly what the UI renders. It needs the
 * repo's own `node_modules` (already present wherever npm build runs).
 *
 * Usage (repo root):
 *   node scripts/gen-settings-index.mjs            # rewrite the doc
 *   node scripts/gen-settings-index.mjs --check    # exit 1 if it is stale
 */
import { readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const OUT = join(ROOT, 'docs/user-guide/settings-index.md')
const DOC_ANCHOR = 'settings.md'

/**
 * Install the browser globals the frontend modules touch at import time.
 *
 * `dockPluginRuntime` eagerly globs every plugin manifest, which pulls the
 * whole plugin graph (stores, markdown diffing, canvas font probes) into this
 * process. jsdom (already a devDependency, and what vitest runs under) is the
 * smallest environment where that import completes unchanged.
 */
async function installBrowserShims() {
  const { JSDOM } = await import('jsdom')
  const dom = new JSDOM('<!doctype html><html><body></body></html>', { url: 'http://localhost:20000/' })
  globalThis.window = dom.window
  globalThis.document = dom.window.document
  globalThis.localStorage = {
    getItem: (k) => (k === 'clawbench-locale' ? 'zh' : null),
    setItem() {},
    removeItem() {},
  }
  globalThis.getComputedStyle = dom.window.getComputedStyle.bind(dom.window)
  globalThis.DOMParser = dom.window.DOMParser
  globalThis.HTMLElement = dom.window.HTMLElement
  globalThis.Element = dom.window.Element
  globalThis.Node = dom.window.Node
  globalThis.CustomEvent = dom.window.CustomEvent
  globalThis.Event = dom.window.Event
  globalThis.requestAnimationFrame = (cb) => setTimeout(cb, 0)
  globalThis.cancelAnimationFrame = () => {}
  globalThis.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} })
}

/** Escape a cell for a GFM table. */
function cell(text) {
  return String(text ?? '')
    .replace(/\|/g, '\\|')
    .replace(/\r?\n/g, ' ')
    .trim()
}

/** Group name in Chinese, matching the settings home page's card titles. */
const GROUP_TITLES = {
  projectAppearance: '项目与外观',
  aiChat: '智能体',
  modelCapability: '模型',
  dockModules: '功能',
  system: '系统',
}

/**
 * Human wording for a row's data source. The settings table stores it as
 * `server` (written to config.yaml or the database) or `local` (this device
 * only).
 */
function sourceText(spec) {
  if (spec.type === 'action') return '—'
  return spec.source === 'server' ? '服务端' : '本机'
}

/** Extra row notes: restart, platform, conditions. Empty when none apply. */
function notesOf(spec, labelOfKey) {
  const notes = []
  if (spec.needsRestart) notes.push('改完要重启')
  if (spec.appOnly) notes.push('只在手机 App 里显示')
  if (spec.androidOnly) notes.push('只在 Android App 里显示')
  if (spec.hideInAndroidApp) notes.push('Android App 里不显示')
  if (spec.dependsOn) notes.push(`满足「${describeCondition(spec.dependsOn, labelOfKey)}」时才显示`)
  if (spec.disableUnless) notes.push(`满足「${describeCondition(spec.disableUnless, labelOfKey)}」时才能改`)
  return notes.join('；')
}

/** Render one DependsOn (single or array, OR logic) as readable Chinese. */
function describeCondition(dep, labelOfKey) {
  const list = Array.isArray(dep) ? dep : [dep]
  return list
    .map((d) => {
      const target = labelOfKey(d.key)
      const value = 'value' in d ? d.value : d.values
      const shown = Array.isArray(value) ? value.join(' / ') : String(value)
      return `${target} = ${shown}`
    })
    .join(' 或 ')
}

async function loadTables() {
  const { createServer } = await import('vite')
  const server = await createServer({
    configFile: join(ROOT, 'vite.config.ts'),
    server: { middlewareMode: true, fs: { strict: false } },
    appType: 'custom',
    logLevel: 'silent',
  })
  try {
    const map = await server.ssrLoadModule('/src/components/settings/settingsFieldMap.ts')
    const groups = await server.ssrLoadModule('/src/components/settings/settingsGroups.ts')
    const runtime = await server.ssrLoadModule('/src/composables/dockPluginRuntime.ts')
    const i18n = (await server.ssrLoadModule('/src/i18n/index.ts')).default
    i18n.global.locale.value = 'zh'
    return { map, groups, runtime, t: (k) => i18n.global.t(k) }
  } finally {
    await server.close()
  }
}

/**
 * Flatten one category into rows: flat items, panel entry selectors, panel
 * common fields and every option's sub-fields. Each row carries the section
 * title it sits under (its own `sectionHeader`, the panel title, or the page's
 * trailing 「其他」 bucket).
 */
function rowsOfCategory(entries, t, labelOfKey) {
  const rows = []
  const add = (spec, fallbackSection) => {
    if (spec.type === 'header') return
    rows.push({
      label: t(spec.labelKey),
      description: spec.descriptionKey ? t(spec.descriptionKey) : '',
      // The field's own card title wins; a panel's fields fall back to the
      // panel's title (most panel fields have no sectionHeader of their own).
      section: spec.sectionHeader ? t(spec.sectionHeader) : fallbackSection,
      source: sourceText(spec),
      notes: notesOf(spec, labelOfKey),
      kind: spec.type,
    })
  }
  for (const entry of entries) {
    if (entry.type === 'item') {
      const spec = entry.spec
      const section = spec.sectionHeader ? t(spec.sectionHeader) : ''
      // A cardBody placeholder opens a dedicated component instead of drawing
      // a row; its label is the card title and its description explains it.
      if (spec.cardBody) {
        rows.push({
          label: t(spec.labelKey),
          description: spec.cardBody.descriptionKey ? t(spec.cardBody.descriptionKey) : spec.descriptionKey ? t(spec.descriptionKey) : '',
          section,
          source: sourceText(spec),
          notes: notesOf(spec, labelOfKey),
          kind: 'card',
        })
        continue
      }
      add(spec, section)
      continue
    }
    const cfg = entry.config
    const panelTitle = cfg.titleKey ? t(cfg.titleKey) : ''
    if (cfg.enableKey && cfg.enableLabelKey) {
      rows.push({
        label: t(cfg.enableLabelKey),
        description: '',
        section: panelTitle,
        source: '服务端',
        notes: '',
        kind: 'switch',
      })
    }
    if (cfg.entrySelector) add(cfg.entrySelector, panelTitle)
    for (const field of cfg.commonFields) add(field, panelTitle)
    for (const sub of cfg.optionSubFields ?? []) {
      for (const field of sub.fields) add(field, panelTitle)
    }
  }
  return rows
}

function render({ map, groups, runtime, t }) {
  const { categoryItems } = map
  const { SETTINGS_GROUPS } = groups

  // Category title: dock features take it from the plugin manifest (same rule
  // the settings home page uses), the rest from `settings.categories.*`.
  const titleOfCategory = (id) => {
    const key = runtime.dockCategoryTitleKey(id) ?? `settings.categories.${id}`
    return t(key)
  }
  const descriptionOfCategory = (id) => {
    const dockId = runtime.dockIdForSettingsCategory(id)
    const plugin = dockId ? runtime.resolveDockPlugin(dockId) : undefined
    return plugin?.descriptionKey ? t(plugin.descriptionKey) : ''
  }

  // Row key → label, so a condition can name the row it depends on.
  const labelByKey = new Map()
  for (const entries of Object.values(categoryItems)) {
    for (const entry of entries) {
      if (entry.type === 'item') {
        labelByKey.set(entry.spec.key, t(entry.spec.labelKey))
        continue
      }
      const cfg = entry.config
      if (cfg.entrySelector) labelByKey.set(cfg.entrySelector.key, t(cfg.entrySelector.labelKey))
      for (const field of cfg.commonFields) labelByKey.set(field.key, t(field.labelKey))
      for (const sub of cfg.optionSubFields ?? []) {
        for (const field of sub.fields) labelByKey.set(field.key, t(field.labelKey))
      }
    }
  }
  const labelOfKey = (key) => labelByKey.get(key) ?? key

  // Sub-page-only categories (tts_engine) back a drill-down page and are not
  // rows of the settings home list; their fields are listed under the parent.
  const subPageOnly = new Set(Object.keys(map.subPagePanelMap ?? {}).map((r) => r.split(':').pop()))
  const anchors = settingsAnchors()

  const lines = []
  lines.push('# 设置面板总览（自动生成）')
  lines.push('')
  lines.push('> 这份文件由 `scripts/gen-settings-index.mjs` 从设置面板的真实定义生成，**不要手改**——改了会被守卫测试拦下。要改内容，改 `web/src/components/settings/settingsFieldMap.ts`（或 `web/src/plugins/<id>/settings.ts`）与语言包，然后重新运行：')
  lines.push('>')
  lines.push('> ```bash')
  lines.push('> node scripts/gen-settings-index.mjs')
  lines.push('> ```')
  lines.push('')
  lines.push('它回答两个问题：**有没有这个功能**（下面的分类总览），以及**某个设置在哪一页、叫什么、做什么**（每个分类的明细）。详细操作步骤、截图与边界情况见 [设置](settings.md)；默认值与「改完什么时候生效」见 [配置手册](configuration.md)。')
  lines.push('')

  // ── 分类总览 ──
  lines.push('## 一、分类总览')
  lines.push('')
  let totalCategories = 0
  let totalRows = 0
  const categoryRows = new Map()
  for (const group of SETTINGS_GROUPS) {
    for (const id of group.categoryIds) {
      if (subPageOnly.has(id)) continue
      if (!categoryItems[id]) continue
      totalCategories++
      const rows = rowsOfCategory(categoryItems[id], t, labelOfKey)
      totalRows += rows.length
      categoryRows.set(id, { title: titleOfCategory(id), rows })
    }
  }
  lines.push(`设置面板按 ${SETTINGS_GROUPS.length} 个分组排列，共 ${totalCategories} 个分类、${totalRows} 条设置项。分组只影响首页卡片，分类 id 不变。`)
  lines.push('')
  lines.push('| 分组 | 分类 | 管什么 |')
  lines.push('|---|---|---|')
  for (const group of SETTINGS_GROUPS) {
    const ids = group.categoryIds.filter((id) => categoryRows.has(id))
    for (const id of ids) {
      const { title, rows } = categoryRows.get(id)
      const summary = categorySummary(id, rows, descriptionOfCategory, t)
      lines.push(`| ${GROUP_TITLES[group.id] ?? group.id} | ${cell(title)} | ${cell(summary)} |`)
    }
  }
  lines.push('')

  // ── 每个分类的明细 ──
  lines.push('## 二、每个分类里的设置项')
  lines.push('')
  lines.push('按首页的分组与顺序排列。每条给出：设置项名称、所在分组、一句说明、存在哪（服务端 / 本机）、以及额外的显示条件或重启要求。')
  lines.push('')
  for (const group of SETTINGS_GROUPS) {
    const ids = group.categoryIds.filter((id) => categoryRows.has(id))
    if (ids.length === 0) continue
    lines.push(`### ${GROUP_TITLES[group.id] ?? group.id}`)
    lines.push('')
    for (const id of ids) {
      const { title, rows } = categoryRows.get(id)
      lines.push(`#### ${title}`)
      lines.push('')
      lines.push(`> 分类 id：\`${id}\`。${descriptionOfCategory(id) ? ` ${descriptionOfCategory(id)}` : ''}详见 ${linkToSettings(title, anchors)}。`)
      lines.push('')
      if (rows.length === 0) {
        const desc = categorySummary(id, [], descriptionOfCategory, t)
        lines.push(`这一页是一个独立界面，设置项不来自设置表（所以这里列不出逐条明细）：${desc}`)
        lines.push('')
        continue
      }
      // Rows are grouped by their section title (the cards inside the page).
      let lastSection = null
      for (const row of rows) {
        const section = row.section || '其他'
        if (section !== lastSection) {
          if (lastSection !== null) lines.push('')
          lines.push(`**${section}**`)
          lines.push('')
          lines.push('| 设置项 | 说明 | 存在哪 | 备注 |')
          lines.push('|---|---|---|---|')
          lastSection = section
        }
        lines.push(`| **${cell(row.label)}** | ${cell(row.description)} | ${cell(row.source)} | ${cell(row.notes)} |`)
      }
      lines.push('')
    }
  }

  return lines.join('\n').replace(/\n{3,}/g, '\n\n').trimEnd() + '\n'
}

/**
 * One-liner for the pages that are NOT dock features (so they have no plugin
 * `descriptionKey`) but still deserve a sentence in the overview.
 *
 * Where the page already has an intro sentence in the locale table, that key
 * is quoted — the overview then says what the UI says. Only the two pages with
 * no such string get a hand-written line here.
 */
const EXTRA_DESCRIPTION_KEYS = {
  voiceprint: 'settings.items.voiceprintIntro',
  secrets: 'settings.secrets.intro',
}

const EXTRA_DESCRIPTIONS = {
  dockPlugins: '左栏功能的显示、顺序与后台开关。所有功能的开关都在这一页。',
  agents: '已装的 AI 智能体清单：新建、复制、自检、模型与项目范围，以及拖拽排序。',
}

/**
 * One-line "what it manages" for a category.
 *
 * A dock plugin declares its own one-liner (`descriptionKey`) — that is the
 * exact sentence the manager shows, so the overview quotes it instead of
 * inventing a second wording. Pages with no plugin description fall back to a
 * locale intro, then to a short hand-written line, and finally to listing the
 * page's own section titles.
 */
function categorySummary(id, rows, descriptionOfCategory, t) {
  const desc = descriptionOfCategory(id)
  if (desc) return desc
  const key = EXTRA_DESCRIPTION_KEYS[id]
  if (key && t(key)) return t(key)
  if (EXTRA_DESCRIPTIONS[id]) return EXTRA_DESCRIPTIONS[id]
  // Deduplicate section titles in order: a page is usually 2-4 cards. A page
  // with no card titles at all (one panel, no headers) falls back to its row
  // labels instead of the bare 「其他」 bucket.
  const sections = []
  for (const row of rows) {
    if (row.section && !sections.includes(row.section)) sections.push(row.section)
  }
  const picks = sections.length > 0 ? sections : rows.map((r) => r.label).filter(Boolean)
  if (picks.length === 0) return '（自定义界面，见设置手册）'
  const head = picks.slice(0, 4).join('、')
  return picks.length > 4 ? `${head} 等 ${picks.length} 项` : head
}

/** Heading anchor matching the docs site's slugify (lowercase, keep CJK). */
function anchorOf(text) {
  return String(text)
    .toLowerCase()
    .replace(/[^\p{L}\p{N}\s_-]/gu, '')
    .trim()
    .replace(/\s/g, '-')
}

/**
 * Anchors that actually exist in `settings.md`.
 *
 * The category title comes from the UI (a dock plugin's tab name, e.g.
 * 「数据统计」) while the manual's heading may use the older wording
 * (「统计」). Linking to an anchor that is not there makes the docs site's
 * link check fail and gives the reader a dead jump, so the link is only
 * anchored when the heading really exists — otherwise it points at the
 * chapter itself.
 */
function settingsAnchors() {
  const md = readFileSync(join(ROOT, 'docs/user-guide/settings.md'), 'utf8')
  const set = new Set()
  for (const m of md.matchAll(/^## (.+)$/gm)) set.add(anchorOf(m[1].trim()))
  return set
}

function linkToSettings(title, anchors) {
  const anchor = anchorOf(title)
  if (anchors.has(anchor)) return `[设置 § ${title}](${DOC_ANCHOR}#${anchor})`
  return `[设置](${DOC_ANCHOR})`
}

async function main() {
  const check = process.argv.includes('--check')
  await installBrowserShims()
  const tables = await loadTables()
  const next = render(tables)

  if (check) {
    let current = ''
    try {
      current = readFileSync(OUT, 'utf8')
    } catch {
      // missing file reads as stale
    }
    if (current !== next) {
      process.stderr.write('settings-index.md 已过期：设置面板的定义改了，这份文档没重新生成。\n请运行：node scripts/gen-settings-index.mjs\n')
      process.exit(1)
    }
    process.stdout.write('settings-index.md 是最新的。\n')
    return
  }

  writeFileSync(OUT, next)
  process.stdout.write(`已写入 ${OUT}（${next.length} 字）\n`)
}

main().catch((err) => {
  process.stderr.write(`生成设置总览失败：${err?.stack || err}\n`)
  process.exit(1)
})
