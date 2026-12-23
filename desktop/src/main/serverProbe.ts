import http from 'node:http'
import https from 'node:https'

/**
 * Ask whether the ClawBench server at `url` answers `/api/health`.
 *
 * The renderer cannot judge this itself: a page on origin A fetching origin B
 * runs into the browser's cross-origin rules (only an opaque answer is
 * available), and self-signed HTTPS certificates are refused. The main process
 * has neither limit, so the switcher's online dot comes through here.
 *
 * Any HTTP response below 500 counts as "online": the server is there and
 * talking, an auth error on the other hand is still a live server. Only a
 * network failure or timeout is "offline".
 */
export function probeServerOnline(url: string, timeoutMs = 2500): Promise<boolean> {
  return new Promise((resolve) => {
    let target: URL
    try {
      target = new URL(url)
    } catch {
      resolve(false)
      return
    }
    if (target.protocol !== 'http:' && target.protocol !== 'https:') {
      resolve(false)
      return
    }
    let settled = false
    const finish = (ok: boolean) => {
      if (settled) return
      settled = true
      resolve(ok)
    }
    const endpoint = target.origin + '/api/health'
    let req: http.ClientRequest
    try {
      req = target.protocol === 'https:'
        ? https.get(endpoint, { timeout: timeoutMs, rejectUnauthorized: false }, (res) => {
            res.resume()
            finish((res.statusCode ?? 0) > 0 && (res.statusCode ?? 0) < 500)
          })
        : http.get(endpoint, { timeout: timeoutMs }, (res) => {
            res.resume()
            finish((res.statusCode ?? 0) > 0 && (res.statusCode ?? 0) < 500)
          })
    } catch {
      resolve(false)
      return
    }
    req.on('timeout', () => {
      req.destroy()
      finish(false)
    })
    req.on('error', () => finish(false))
  })
}
