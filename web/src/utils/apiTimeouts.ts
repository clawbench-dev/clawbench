/**
 * Timeouts for long-running requests.
 *
 * Kept in its own module rather than next to the API helpers: the components
 * that need them are mounted by suites that mock `@/utils/api`, and a named
 * export added there would break every one of those mocks.
 */

/**
 * Translation calls run one model request per chunk and can legitimately take
 * minutes. This matches the server's own ceiling (30 minutes), so the request
 * is never cut off while the server is still working.
 */
export const TRANSLATE_TIMEOUT_MS = 30 * 60 * 1000
