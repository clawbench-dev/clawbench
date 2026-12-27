import { existsSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { replaceBlocks, scanBlocks } from '@/utils/blockFence.ts'

/**
 * Go ↔ TS parity guard for the cb-card / cb-schedule fenced-block scanner.
 * Both implementations are pinned to
 * `internal/blockfence/testdata/parity_corpus.json`, so a fence rule changed
 * on one side only turns this red instead of silently hiding a card from the
 * chat or showing an engine signal to the user.
 */
function findCorpus(): string {
  const rel = 'internal/blockfence/testdata/parity_corpus.json'
  for (const root of [process.cwd(), resolve(process.cwd(), '..')]) {
    const candidate = resolve(root, rel)
    if (existsSync(candidate)) return candidate
  }
  throw new Error(`parity corpus not found relative to ${process.cwd()}`)
}

interface WantBlock {
  start: number
  end: number
  raw: string
  content: string
  name: string
  valid: boolean
  data?: Record<string, unknown> | null
}

interface Corpus {
  cases: Array<{
    name: string
    text: string
    language: string
    want: WantBlock[]
  }>
  replaceCases: Array<{
    name: string
    text: string
    language: string
    hitName: string
    replacement: string
    want: string
  }>
}

describe('blockFence parity with internal/blockfence', () => {
  const corpus: Corpus = JSON.parse(readFileSync(findCorpus(), 'utf-8'))

  it('has cases', () => {
    expect(corpus.cases.length).toBeGreaterThan(0)
    expect(corpus.replaceCases.length).toBeGreaterThan(0)
  })

  for (const tc of corpus.cases) {
    it(tc.name, () => {
      const got = scanBlocks(tc.text, tc.language)
      expect(got.length, `block count for ${tc.name}`).toBe(tc.want.length)
      got.forEach((b, i) => {
        const w = tc.want[i]
        // start/end are per-language units (Go bytes vs JS UTF-16 code units),
        // so they are checked for self-consistency instead of cross-language.
        expect(tc.text.slice(b.start, b.end)).toBe(b.raw)
        expect(b.raw).toBe(w.raw)
        expect(b.content).toBe(w.content)
        expect(b.name).toBe(w.name)
        expect(b.valid).toBe(w.valid)
        expect(b.data).toEqual(w.data ?? null)
      })
    })
  }

  for (const tc of corpus.replaceCases) {
    it(`replace: ${tc.name}`, () => {
      const got = replaceBlocks(
        tc.text,
        tc.language,
        (b) => b.name === tc.hitName,
        () => tc.replacement,
      )
      expect(got).toBe(tc.want)
    })
  }
})
