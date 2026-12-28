import { describe, it, expect } from 'vitest'
import {
  describeDialog,
  needsAttach,
  waitForTarget,
  cookieQueryHost,
  cookieDomainMatches,
  cookieMatchesHost,
  formatNetworkStatus,
  formatNetworkDetail,
  NETWORK_DETAIL_MAX,
  formatCookies,
  formatNetwork,
  clipBody,
  headerMap,
  joinCappedLines,
  recordRequest,
  recordResponse,
  finishRequest,
  failRequest,
  validNetworkIndex,
  COOKIE_TEXT_MAX,
  NETWORK_BODY_MAX,
  NETWORK_TEXT_MAX,
  NETWORK_URL_MAX,
  type BrowserAction,
  type NetworkEntry,
  type NetworkSink,
} from './browserDriverPolicy'

describe('needsAttach', () => {
  it('navigations do not need the devtools protocol', () => {
    // loadURL / goBack / reload are webContents methods: no debugger needed,
    // and the debugger is a scarce resource (DevTools cannot share a target).
    expect(needsAttach('navigate')).toBe(false)
    expect(needsAttach('back')).toBe(false)
    expect(needsAttach('reload')).toBe(false)
  })

  it('real input and page queries do need it', () => {
    for (const kind of ['click', 'type', 'press', 'scroll', 'hover', 'select', 'find', 'wait', 'dialog', 'evaluate', 'cookies', 'network', 'network_detail'] as const) {
      expect(needsAttach(kind)).toBe(true)
    }
  })
})

describe('describeDialog', () => {
  it('names the dialog kind in words the model can act on', () => {
    expect(describeDialog('alert', '删除成功')).toContain('alert')
    expect(describeDialog('confirm', '确定删除吗')).toContain('confirm')
    expect(describeDialog('prompt', '输入名字')).toContain('prompt')
  })

  it('says so when the dialog has no text', () => {
    expect(describeDialog('alert', '')).toContain('没有文字')
  })
})

describe('waitForTarget', () => {
  it('time mode resolves without touching the page', async () => {
    const calls: string[] = []
    const res = await waitForTarget(0, { kind: 'wait', mode: 'time', time: 0.01 }, {
      evaluate: async (expr) => { calls.push(expr); return 'ok' },
    })
    expect(res.ok).toBe(true)
    expect(calls).toHaveLength(0)
  })

  it('text mode polls and succeeds when the page reports ok', async () => {
    const res = await waitForTarget(0, { kind: 'wait', mode: 'text', text: '成功' }, {
      evaluate: async (expr) => (expr.includes('成功') ? 'ok' : 'timeout'),
    })
    expect(res.ok).toBe(true)
    expect(res.text).toContain('成功')
  })

  it('a timeout is a failure whose message says what was waited for', async () => {
    const res = await waitForTarget(0, { kind: 'wait', mode: 'textGone', text: '加载中' }, {
      evaluate: async () => 'timeout',
    })
    expect(res.ok).toBe(false)
    expect(res.error).toContain('加载中')
    expect(res.error).toContain('30')
  })

  it('selector mode builds a querySelector condition', async () => {
    let seen = ''
    const res = await waitForTarget(0, { kind: 'wait', mode: 'selector', selector: '#done' }, {
      evaluate: async (expr) => { seen = expr; return 'ok' },
    })
    expect(res.ok).toBe(true)
    expect(seen).toContain('querySelector')
    expect(seen).toContain('#done')
  })

  it('a text containing a backslash or newline still builds a valid expression', async () => {
    // The old hand-rolled `replace(/"/g, '\"')` produced
    // `indexOf("a\b<newline>c")` — a SyntaxError inside the page, which the
    // wait then reported as "waited 30s and never saw it". A wait that can
    // never succeed is worse than no wait at all.
    let seen = ''
    const res = await waitForTarget(0, { kind: 'wait', mode: 'text', text: 'a\\b\nc"d' }, {
      evaluate: async (expr) => { seen = expr; return 'ok' },
    })
    expect(res.ok).toBe(true)
    // The expression must parse. `new Function` is the check: a SyntaxError
    // here means the page would have thrown the same.
    expect(() => new Function('document', 'window', `return ${seen}`)).not.toThrow()
    // and it must compare against the literal text, quotes and all.
    expect(seen).toContain(JSON.stringify('a\\b\nc"d'))
  })

  it('a selector containing a quote does not break the expression', async () => {
    let seen = ''
    await waitForTarget(0, { kind: 'wait', mode: 'selector', selector: 'input[name="q"]' }, {
      evaluate: async (expr) => { seen = expr; return 'ok' },
    })
    expect(() => new Function('document', 'window', `return ${seen}`)).not.toThrow()
    expect(seen).toContain(JSON.stringify('input[name="q"]'))
  })

  it('an evaluate that throws is reported, not swallowed', async () => {
    await expect(
      waitForTarget(0, { kind: 'wait', mode: 'text', text: 'x' }, {
        evaluate: async () => { throw new Error('页面没了') },
      }),
    ).rejects.toThrow('页面没了')
  })
})

describe('BrowserAction shapes', () => {
  it('each action kind is a distinct discriminated union member', () => {
    const acts: BrowserAction[] = [
      { kind: 'navigate', url: 'https://example.com' },
      { kind: 'click', ref: 'r1' },
      { kind: 'select', ref: 'r2', values: ['a'] },
      { kind: 'wait', mode: 'text', text: 'x' },
      { kind: 'dialog', accept: false },
      { kind: 'evaluate', expression: '() => 1' },
      { kind: 'cookies', domain: 'example.com' },
      { kind: 'network' },
      { kind: 'network_detail', index: 1 },
    ]
    expect(acts.map((a) => a.kind)).toEqual(['navigate', 'click', 'select', 'wait', 'dialog', 'evaluate', 'cookies', 'network', 'network_detail'])
  })
})

// ── Cookie 读取 ─────────────────────────────────────────────────────────
describe('cookieQueryHost', () => {
  it('scopes to the hostname of an http(s) page', () => {
    // hostname, not the full URL: cookies.get({url}) also filters by path, so
    // a cookie scoped to /admin would vanish on /app.
    expect(cookieQueryHost('https://example.com/a/b?x=1')).toBe('example.com')
    expect(cookieQueryHost('http://localhost:3000/')).toBe('localhost')
  })

  it('refuses anything else — an empty query would return the WHOLE partition', () => {
    // cookies.get({}) returns every site's cookies in the partition. On
    // about:blank / an error page there is no site to scope to, so refuse.
    for (const u of ['', 'about:blank', 'chrome-error://chromewebdata/', 'file:///etc/passwd', 'devtools://x']) {
      expect(cookieQueryHost(u)).toBeNull()
    }
  })
})

describe('cookieDomainMatches', () => {
  it('matches the domain and its subdomains, dot-tolerant', () => {
    expect(cookieDomainMatches('.example.com', 'example.com')).toBe(true)
    expect(cookieDomainMatches('example.com', '.example.com')).toBe(true)
    expect(cookieDomainMatches('api.example.com', 'example.com')).toBe(true)
  })

  it('does not match a suffix that is not a subdomain boundary', () => {
    expect(cookieDomainMatches('notexample.com', 'example.com')).toBe(false)
    expect(cookieDomainMatches('example.com', 'other.com')).toBe(false)
  })
})

describe('cookieMatchesHost', () => {
  it('keeps a parent-domain cookie on a subdomain page', () => {
    // The common case for a site-wide login cookie: the page is www.example.com
    // and the cookie is scoped to .example.com. The old filter (cookieDomainMatches
    // with the arguments the wrong way round) dropped exactly this.
    expect(cookieMatchesHost('.example.com', 'www.example.com')).toBe(true)
    expect(cookieMatchesHost('example.com', 'www.example.com')).toBe(true)
    expect(cookieMatchesHost('.example.com', 'example.com')).toBe(true)
    expect(cookieMatchesHost('www.example.com', 'www.example.com')).toBe(true)
  })

  it('drops a cookie for an unrelated site', () => {
    expect(cookieMatchesHost('.other.com', 'www.example.com')).toBe(false)
    expect(cookieMatchesHost('notexample.com', 'example.com')).toBe(false)
  })

  it('strips the brackets off an IPv6 hostname', () => {
    // new URL('http://[::1]:3000/').hostname is '[::1]'; Electron stores the
    // cookie domain without brackets.
    expect(cookieMatchesHost('::1', '[::1]')).toBe(true)
  })
})

describe('formatCookies', () => {
  it('says so when there are none', () => {
    expect(formatCookies([])).toContain('没有 Cookie')
  })

  it('prints value, domain, path and flags', () => {
    const out = formatCookies([
      { name: 'sid', value: 'abc', domain: '.example.com', path: '/', httpOnly: true, secure: true, sameSite: 'Lax' },
    ])
    expect(out).toContain('sid=abc')
    expect(out).toContain('domain: .example.com')
    expect(out).toContain('HttpOnly')
    expect(out).toContain('Secure')
    expect(out).toContain('Lax')
  })

  it('caps the output and says how many were left out', () => {
    const many = Array.from({ length: 200 }, (_, i) => ({
      name: `c${i}`, value: 'x'.repeat(60), domain: 'example.com', path: '/',
    }))
    const out = formatCookies(many)
    expect(out.length).toBeLessThan(5000)
    expect(out).toMatch(/还有 \d+ 条没列出，共 200 条/)
  })

  it('a single over-long cookie (a JWT) is truncated, not dropped', () => {
    // The old loop broke on the first over-long line: a 6k session cookie made
    // the whole answer "…还有 1 条没列出" with nothing shown.
    const out = formatCookies([
      { name: 'sid', value: 'j'.repeat(9000), domain: 'example.com', path: '/' },
      { name: 'theme', value: 'dark', domain: 'example.com', path: '/' },
    ])
    expect(out).toContain('sid=jjj')
    expect(out.length).toBeLessThanOrEqual(COOKIE_TEXT_MAX + 40)
    expect(out.startsWith('\n')).toBe(false)
  })

  it('prints SameSite in words and omits unspecified', () => {
    const out = formatCookies([
      { name: 'a', value: '1', domain: 'x.test', path: '/', sameSite: 'no_restriction' },
      { name: 'b', value: '2', domain: 'x.test', path: '/', sameSite: 'unspecified' },
    ])
    expect(out).toContain('None')
    expect(out).not.toContain('unspecified')
  })
})

// ── 网络请求 ────────────────────────────────────────────────────────────
function sink(): NetworkSink {
  return { network: [] }
}

describe('network event recording', () => {
  it('records a request, its response, and the finish', () => {
    const s = sink()
    recordRequest(s, { requestId: 'r1', request: { method: 'GET', url: 'https://x.test/api', headers: { A: '1' } } })
    recordResponse(s, { requestId: 'r1', response: { status: 200, mimeType: 'application/json', headers: { 'Content-Type': 'application/json' } } })
    finishRequest(s, { requestId: 'r1' })

    expect(s.network).toHaveLength(1)
    expect(s.network[0]).toMatchObject({ id: 'r1', method: 'GET', url: 'https://x.test/api', status: 200, finished: true })
    expect(s.network[0].requestHeaders).toEqual({ A: '1' })
    expect(s.network[0].responseHeaders['Content-Type']).toBe('application/json')
  })

  it('a redirect reuses the requestId and clears the old status/headers', () => {
    // 302 then the real page: leaving the 302 status on the entry made the
    // model see "final URL + 302 + old headers".
    const s = sink()
    recordRequest(s, { requestId: 'r1', request: { method: 'GET', url: 'https://x.test/old' } })
    recordResponse(s, { requestId: 'r1', response: { status: 302, headers: { Location: '/new' } } })
    recordRequest(s, { requestId: 'r1', request: { method: 'GET', url: 'https://x.test/new' } })

    expect(s.network).toHaveLength(1)
    expect(s.network[0].url).toBe('https://x.test/new')
    expect(s.network[0].status).toBeUndefined()
    expect(s.network[0].responseHeaders).toEqual({})
    expect(s.network[0].finished).toBe(false)

    recordResponse(s, { requestId: 'r1', response: { status: 200 } })
    expect(s.network[0].status).toBe(200)
  })

  it('a canceled request is not reported as FAILED', () => {
    const s = sink()
    recordRequest(s, { requestId: 'r1', request: { method: 'GET', url: 'https://x.test/a' } })
    failRequest(s, { requestId: 'r1', errorText: 'net::ERR_ABORTED', canceled: true })
    expect(s.network[0].failed).toBe('(canceled)')
    expect(formatNetwork(s.network)).not.toContain('FAILED')
    expect(formatNetwork(s.network)).toContain('(canceled)')
  })

  it('a real failure is reported as FAILED', () => {
    const s = sink()
    recordRequest(s, { requestId: 'r1', request: { method: 'GET', url: 'https://x.test/a' } })
    failRequest(s, { requestId: 'r1', errorText: 'net::ERR_CONNECTION_REFUSED' })
    expect(formatNetwork(s.network)).toContain('FAILED net::ERR_CONNECTION_REFUSED')
  })

  it('drops the oldest entry past NETWORK_MAX', () => {
    const s = sink()
    for (let i = 0; i < 205; i++) {
      recordRequest(s, { requestId: `r${i}`, request: { method: 'GET', url: `https://x.test/${i}` } })
    }
    expect(s.network).toHaveLength(200)
    expect(s.network[0].id).toBe('r5')
  })

  it('headerMap accepts both the object and the array CDP shapes', () => {
    expect(headerMap({ a: '1' })).toEqual({ a: '1' })
    expect(headerMap([{ name: 'Set-Cookie', value: 'x=1' }])).toEqual({ 'Set-Cookie': 'x=1' })
    expect(headerMap(undefined)).toEqual({})
  })

  it('headerMap keeps repeated headers instead of overwriting them', () => {
    expect(headerMap([{ name: 'Set-Cookie', value: 'a=1' }, { name: 'Set-Cookie', value: 'b=2' }]))
      .toEqual({ 'Set-Cookie': 'a=1\nb=2' })
  })

  it('a redirect replaces the request headers with the new hop\'s', () => {
    const s = sink()
    recordRequest(s, { requestId: 'r1', request: { method: 'GET', url: 'https://x.test/a', headers: { A: '1' } } })
    recordRequest(s, { requestId: 'r1', request: { method: 'GET', url: 'https://x.test/b', headers: { B: '2' } } })
    expect(s.network[0].requestHeaders).toEqual({ B: '2' })
  })

  it('events for an unknown requestId are ignored quietly', () => {
    const s = sink()
    recordResponse(s, { requestId: 'nope', response: { status: 200 } })
    finishRequest(s, { requestId: 'nope' })
    failRequest(s, { requestId: 'nope', errorText: 'x' })
    expect(s.network).toEqual([])
  })

  it('exactly NETWORK_MAX entries are kept; one more drops the first', () => {
    const s = sink()
    for (let i = 0; i < 200; i++) {
      recordRequest(s, { requestId: `r${i}`, request: { method: 'GET', url: `https://x.test/${i}` } })
    }
    expect(s.network).toHaveLength(200)
    expect(s.network[0].id).toBe('r0')
    recordRequest(s, { requestId: 'r200', request: { method: 'GET', url: 'https://x.test/200' } })
    expect(s.network).toHaveLength(200)
    expect(s.network[0].id).toBe('r1')
  })
})

describe('formatNetwork', () => {
  it('says how to get going when nothing was recorded', () => {
    expect(formatNetwork([])).toContain('还没抓到网络请求')
  })

  it('numbers from 1 and shortens a very long URL', () => {
    const e: NetworkEntry = {
      id: 'r1', method: 'POST', url: 'https://x.test/' + 'q'.repeat(1000),
      status: 500, finished: true, requestHeaders: {}, responseHeaders: {},
    }
    const out = formatNetwork([e])
    expect(out).toContain('#1  POST  500')
    const line = out.split('\n')[1]
    expect(line.endsWith('…')).toBe(true)
    expect(line).toContain('https://x.test/' + 'q'.repeat(NETWORK_URL_MAX - 16))
    expect(line.length).toBeLessThan(NETWORK_URL_MAX + 40)
  })

  it('caps the total size and says how many were left out', () => {
    const many: NetworkEntry[] = Array.from({ length: 200 }, (_, i) => ({
      id: `r${i}`, method: 'GET', url: `https://x.test/${'p'.repeat(250)}/${i}`,
      status: 200, finished: true, requestHeaders: {}, responseHeaders: {},
    }))
    const out = formatNetwork(many)
    expect(out.length).toBeLessThan(NETWORK_TEXT_MAX + 200)
    expect(out).toMatch(/还有 \d+ 条没列出，共 200 条/)
  })
})

describe('joinCappedLines', () => {
  it('keeps every line under the cap and does not start with a newline', () => {
    expect(joinCappedLines(['a', 'b'], 100, 2)).toBe('a\nb')
  })

  it('truncates one over-long line rather than showing nothing', () => {
    const out = joinCappedLines(['x'.repeat(50), 'y'], 20, 2)
    expect(out).toContain('xxxx')
    expect(out.endsWith('…')).toBe(false)
    expect(out.split('\n')[0].length).toBe(21)
  })
})

describe('clipBody', () => {
  it('leaves a short body alone', () => {
    expect(clipBody('{"ok":true}')).toBe('{"ok":true}')
  })

  it('leaves a body of exactly the limit alone', () => {
    const exact = 'a'.repeat(NETWORK_BODY_MAX)
    expect(clipBody(exact)).toBe(exact)
  })

  it('cuts a long body and says by how much (never silent)', () => {
    const out = clipBody('a'.repeat(NETWORK_BODY_MAX + 50))
    expect(out).toContain('已截断 50 个字符')
    expect(out).toContain('共 ' + (NETWORK_BODY_MAX + 50) + ' 字符')
  })
})

describe('validNetworkIndex', () => {
  it('accepts a positive integer', () => {
    expect(validNetworkIndex(1)).toBe(1)
    expect(validNetworkIndex(7)).toBe(7)
  })

  it('refuses 0, negatives, fractions and non-numbers', () => {
    for (const v of [0, -1, 1.5, NaN, undefined, null, '1', Infinity]) {
      expect(validNetworkIndex(v)).toBeNull()
    }
  })
})

describe('formatNetworkStatus', () => {
  it('writes failed, canceled and pending the same way in list and detail', () => {
    expect(formatNetworkStatus({ status: 200 })).toBe('200')
    expect(formatNetworkStatus({ status: undefined })).toBe('(pending)')
    expect(formatNetworkStatus({ status: 500, failed: 'net::ERR_FAILED' })).toBe('FAILED net::ERR_FAILED')
    expect(formatNetworkStatus({ status: undefined, failed: '(canceled)' })).toBe('(canceled)')
  })
})

describe('formatNetworkDetail', () => {
  const base: NetworkEntry = {
    id: 'r1', method: 'POST', url: 'https://x.test/api', status: 500, mimeType: 'application/json',
    finished: true, requestHeaders: { Authorization: 'Bearer ' + 'a'.repeat(3000) }, responseHeaders: { 'Set-Cookie': 's=' + 'b'.repeat(3000) },
  }

  it('caps the url, each header value and the whole output', () => {
    const many: Record<string, string> = {}
    for (let i = 0; i < 30; i++) many[`X-H-${i}`] = 'v'.repeat(1000)
    const out = formatNetworkDetail(
      { ...base, url: 'https://x.test/' + 'q'.repeat(5000), requestHeaders: { Authorization: 'Bearer ' + 'a'.repeat(3000), ...many }, responseHeaders: { 'Set-Cookie': 's=' + 'b'.repeat(3000) } },
      'x'.repeat(9000), 1,
    )
    expect(out).toContain('#1 POST https://x.test/')
    expect(out).toContain('…')
    // No header value may survive in full.
    expect(out).not.toContain('a'.repeat(3000))
    expect(out).not.toContain('b'.repeat(3000))
    // The whole output says how much was cut.
    expect(out).toMatch(/详情太长，已截断 \d+ 个字符/)
    expect(out.length).toBeLessThan(NETWORK_DETAIL_MAX + 200)
  })

  it('says so when the body could not be read instead of omitting the section', () => {
    const out = formatNetworkDetail(base, '(响应体没取到：已被浏览器回收，或这次请求没有响应体)', 2)
    expect(out).toContain('#2 POST')
    expect(out).toContain('status: 500')
    expect(out).toContain('response body:')
    expect(out).toContain('响应体没取到')
  })
})
