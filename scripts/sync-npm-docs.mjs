#!/usr/bin/env node
/**
 * 把应用开发文档与示例拷进 npm 包（`sdk/js/hosted-apps-dev/`）。
 *
 * 为什么要拷：文档、脚手架和示例都在仓库根下的 `hosted-apps-dev/`，而 npm 打包
 * 只收 `sdk/js/` 目录里的文件。不拷的话，装了 SDK 的人拿到的只有一份 README，
 * 得能上 GitHub 才看得到「怎么做个应用」。
 *
 * 为什么不用「手工同步 + 测试盯漂移」：这是每次打包现拷的产物，不存在第二份要
 * 维护的源。由 `npm publish` / `npm pack` 的 prepack 调起，postpack 再删掉，
 * 所以仓库里永远只有 `hosted-apps-dev/` 那一份。
 *
 * 为什么整个目录原样拷、不改链接：文档之间、文档到示例的链接都是相对路径
 * （`docs/README.md` 里的 `../scaffold`、`../AGENTS.md` 之类），保持目录结构
 * 不变，链接进包之后照样成立。
 */
import { cp, rm, readdir, stat } from 'node:fs/promises'
import { existsSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const HERE = path.dirname(fileURLToPath(import.meta.url))
const ROOT = path.resolve(HERE, '..')
const SRC = path.join(ROOT, 'hosted-apps-dev')
const DST = path.join(ROOT, 'sdk', 'js', 'hosted-apps-dev')

/** 仓库侧的测试，不属于示例本身：拷进去只会让包里多一个跑不起来的 Go 测试。 */
const SKIP = new Set(['examples_test.go'])

export async function syncDocs({ quiet = false } = {}) {
  if (!existsSync(SRC)) {
    throw new Error(`hosted-apps-dev not found at ${SRC}`)
  }
  await rm(DST, { recursive: true, force: true })
  await cp(SRC, DST, {
    recursive: true,
    filter: (src) => !SKIP.has(path.basename(src)),
  })
  if (!quiet) {
    const files = await countFiles(DST)
    process.stdout.write(`synced ${path.relative(ROOT, DST)} (${files} files)\n`)
  }
}

export async function cleanDocs() {
  await rm(DST, { recursive: true, force: true })
}

async function countFiles(dir) {
  let n = 0
  for (const entry of await readdir(dir, { withFileTypes: true })) {
    if (entry.isDirectory()) n += await countFiles(path.join(dir, entry.name))
    else n += 1
  }
  return n
}

// 直接 `node scripts/sync-npm-docs.mjs` 时执行；被 import 时不执行。
if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const clean = process.argv.includes('--clean')
  await (clean ? cleanDocs() : syncDocs())
}
