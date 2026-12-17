import { onBeforeUnmount, onMounted } from 'vue'

export interface UseInfiniteScrollOptions {
  /** Element to watch (sentinel at the end of the list). */
  target: () => Element | null | undefined
  /** Scroll container; null/undefined => viewport. */
  root?: () => Element | null | undefined
  rootMargin?: string
  threshold?: number
  /** Whether a next page may be requested right now (e.g. `hasMore && !loadingMore`). */
  canLoad: () => boolean
  /** Fetch the next page. */
  onLoad: () => void
}

/**
 * One-shot infinite-scroll sentinel: re-observed on every `arm()` call so it
 * always holds the current sentinel node, and disarmed while a request is in
 * flight (no duplicate triggers until the list state changes).
 */
export function useInfiniteScroll(options: UseInfiniteScrollOptions) {
  const { target, root, rootMargin, threshold, canLoad, onLoad } = options
  let observer: IntersectionObserver | null = null

  function disarm() {
    if (observer) {
      observer.disconnect()
      observer = null
    }
  }

  function arm() {
    disarm()
    const el = target()
    if (!el || typeof IntersectionObserver === 'undefined') return
    observer = new IntersectionObserver(
      (entries) => {
        if (!entries[0]?.isIntersecting) return
        if (!canLoad()) return
        disarm()
        onLoad()
      },
      { threshold, rootMargin, root: root?.() ?? undefined },
    )
    observer.observe(el)
  }

  onMounted(arm)
  onBeforeUnmount(disarm)

  return { arm, disarm }
}
