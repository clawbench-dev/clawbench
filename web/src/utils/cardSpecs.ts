import { ref } from 'vue'
import { apiGet } from '@/utils/api'
import { appLog } from '@/utils/appLog'

/**
 * One card type, as declared by an installed app.
 *
 * The browser needs this before it can render a card block: the block only
 * carries the tag and the payload, while "which app draws it and how tall is
 * it" is runtime data that changes when apps are installed or removed.
 */
export interface CardSpec {
  tag: string
  app: string
  title?: string
  fallback?: string
  dataSource?: string
  readPath?: string
  kind?: string
  icon?: string
  entry?: string
  idField?: string
  version?: string
  attributes?: Array<{ name: string; required?: boolean; type?: string }>
  /** What the declaring app asked for; the card bridge enforces it. */
  capabilities?: string[]
}

let cache: Record<string, CardSpec> | null = null
let inflight: Promise<Record<string, CardSpec>> | null = null
let generation = 0

/** Bumps when the installed cards change; components watch it to reload. */
export const cardSpecsEpoch = ref(0)

/** Drop the cache; the next render loads the current declarations. */
export function invalidateCardSpecs(): void {
  generation++
  cache = null
  inflight = null
  cardSpecsEpoch.value++
}

/** Load (once) and index the installed card declarations. */
export function loadCardSpecs(): Promise<Record<string, CardSpec>> {
  if (cache) return Promise.resolve(cache)
  if (inflight) return inflight
  const startedAt = generation
  inflight = apiGet<{ cards?: CardSpec[] }>('/api/apps/_cards')
    .then((resp) => {
      // A newer invalidation owns the cache now; do not let this older
      // response overwrite it.
      if (startedAt !== generation) return cache || {}
      const index: Record<string, CardSpec> = {}
      for (const spec of resp.cards || []) {
        if (spec && spec.tag && spec.app) index[spec.tag] = spec
      }
      cache = index
      return index
    })
    .catch((err) => {
      // 503 = app hosting is off; 401 = a read-only share page. Neither is a
      // failure: there is simply no card app to render, so the block degrades to
      // text. Only unexpected errors deserve a line, or every share page view
      // would fill the log.
      const status = (err as { status?: number })?.status
      if (status !== 503 && status !== 401) {
        appLog.w('cardSpecs', 'failed to load card specs', err)
      }
      if (startedAt !== generation) return cache || {}
      cache = {}
      return cache
    })
    .finally(() => {
      if (startedAt === generation) inflight = null
    })
  return inflight
}

/** Synchronous lookup; null until the specs have loaded. */
export function getCardSpec(tag: string): CardSpec | null {
  return cache?.[tag] || null
}

/** Whether the specs have been loaded at least once. */
export function cardSpecsLoaded(): boolean {
  return cache !== null
}

/** Test helper: drop the cache so each case starts from a known state. */
export function resetCardSpecsForTest(): void {
  cache = null
  inflight = null
  cardSpecsEpoch.value = 0
}
