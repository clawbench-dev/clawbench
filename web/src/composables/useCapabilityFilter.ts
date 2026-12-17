import { computed, ref } from 'vue'

/** One filter chip: id, label, and how many rows carry it. */
export interface CapabilityChip {
  id: string
  label: string
  count: number
}

/** A source bucket: the chip id plus its (already localized) label. */
export interface CapabilityKind {
  id: string
  label: string
}

export interface CapabilityFilterOptions<T> {
  /** Every candidate row, unfiltered. */
  rows: () => T[]
  /** Source bucket id for one row; must be one of `kinds`, never 'all'. */
  kindOf: (row: T) => string
  /** Bucket definitions in display order — WITHOUT the leading "all" chip. */
  kinds: () => CapabilityKind[]
  /** Label for the leading "all" chip. */
  allLabel: () => string
  /** Text the search box matches (name, description…). */
  searchText: (row: T) => string
  /** Rows the bulk buttons may change; locked / unsupported rows are skipped. */
  selectable?: (row: T) => boolean
}

/**
 * The filter half of a capability list: source chips with counts, a search
 * box, and "which rows are visible" / "which of those can be ticked".
 *
 * The per-agent MCP drawer, the per-agent skills drawer and the global skills
 * page all narrow their list the same way; they used to keep three copies of
 * this logic, which is how the global page ended up without source chips at
 * all. What stays with the caller is the vocabulary (bucket ids and labels)
 * and what a row is called.
 */
export function useCapabilityFilter<T>(opts: CapabilityFilterOptions<T>) {
  const query = ref('')
  const filter = ref('all')

  const needle = computed(() => query.value.trim().toLowerCase())

  /** Does this row pass the current chip + search? */
  function matches(row: T): boolean {
    if (filter.value !== 'all' && opts.kindOf(row) !== filter.value) return false
    if (!needle.value) return true
    return opts.searchText(row).toLowerCase().includes(needle.value)
  }

  const filtered = computed(() => opts.rows().filter(matches))

  const selectable = computed(() =>
    opts.selectable ? filtered.value.filter(opts.selectable) : filtered.value,
  )

  const chips = computed<CapabilityChip[]>(() => {
    const list = opts.rows()
    const count = (id: string) => list.filter((r) => opts.kindOf(r) === id).length
    return [
      { id: 'all', label: opts.allLabel(), count: list.length },
      ...opts.kinds().map((k) => ({ id: k.id, label: k.label, count: count(k.id) })),
    ]
  })

  /** Back to "show everything" — the drawers do this each time they open. */
  function reset() {
    query.value = ''
    filter.value = 'all'
  }

  return { query, filter, needle, chips, filtered, selectable, matches, reset }
}
