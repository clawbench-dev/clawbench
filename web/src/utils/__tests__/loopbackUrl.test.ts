import { describe, it, expect } from 'vitest'
import {
  isLoopbackHostname,
  pageIsLoopbackOrigin,
  parseLoopbackTarget,
  rewriteUrlToLocalPort,
} from '@/utils/loopbackUrl'

/**
 * 地址栏里的本机地址：哪些算「服务端本机」、指向哪个端口，以及改写后的地址。
 *
 * 判定口径与 internal/plugin/browser/loopback.go 的 parseLoopbackURL 对齐 ——
 * 两边都改写的同一类地址，规则不一致就会出现「AI 打开的能开、自己敲的打不开」。
 */

describe('isLoopbackHostname', () => {
  it('accepts every spelling of "this machine"', () => {
    for (const h of ['127.0.0.1', 'localhost', 'LOCALHOST', 'localhost.', '::1', '0:0:0:0:0:0:0:1', '127.1.2.3', 'app.localhost']) {
      expect(isLoopbackHostname(h), h).toBe(true)
    }
  })

  it('rejects everything else', () => {
    for (const h of ['', 'example.com', '192.168.1.1', '10.0.0.1', '0.0.0.0', 'localhost.example.com', '::2', '::']) {
      expect(isLoopbackHostname(h), h).toBe(false)
    }
  })
})

describe('parseLoopbackTarget', () => {
  it('reads the port and protocol of a loopback URL', () => {
    expect(parseLoopbackTarget('http://127.0.0.1:3000/a?x=1')).toEqual({ port: 3000, protocol: 'http' })
    expect(parseLoopbackTarget('https://localhost:8443/')).toEqual({ port: 8443, protocol: 'https' })
    expect(parseLoopbackTarget('http://[::1]:5173/')).toEqual({ port: 5173, protocol: 'http' })
  })

  it('keeps an explicit default port', () => {
    // URL.port 会把 :80 吃掉，看起来像「没写端口」；写明了就该映射。
    expect(parseLoopbackTarget('http://127.0.0.1:80/')).toEqual({ port: 80, protocol: 'http' })
    expect(parseLoopbackTarget('https://localhost:443/')).toEqual({ port: 443, protocol: 'https' })
  })

  it('returns null when no port is written', () => {
    // 没有端口的 localhost 通常是服务端自己那个网页服务，不猜。
    expect(parseLoopbackTarget('http://localhost/')).toBeNull()
    expect(parseLoopbackTarget('http://127.0.0.1/')).toBeNull()
  })

  it('returns null for non-loopback and non-http URLs', () => {
    expect(parseLoopbackTarget('https://example.com:443/x')).toBeNull()
    expect(parseLoopbackTarget('ftp://127.0.0.1:21/')).toBeNull()
    expect(parseLoopbackTarget('file:///etc/passwd')).toBeNull()
  })

  it('returns null for junk instead of throwing', () => {
    for (const raw of ['', '   ', '127.0.0.1:3000', 'http://', 'http://127.0.0.1:99999/', 'http://127.0.0.1:abc/']) {
      expect(parseLoopbackTarget(raw), raw).toBeNull()
    }
  })
})

describe('pageIsLoopbackOrigin', () => {
  it('is true when the page itself was served from a loopback host', () => {
    // 服务端与客户端同机：地址栏里的 127.0.0.1 对两边是同一个东西，不建映射。
    expect(pageIsLoopbackOrigin({ hostname: 'localhost' })).toBe(true)
    expect(pageIsLoopbackOrigin({ hostname: '127.0.0.1' })).toBe(true)
  })

  it('is false for a remote server address and for a missing hostname', () => {
    expect(pageIsLoopbackOrigin({ hostname: 'clawbench.example.com' })).toBe(false)
    expect(pageIsLoopbackOrigin({ hostname: '192.168.1.20' })).toBe(false)
    expect(pageIsLoopbackOrigin({})).toBe(false)
    expect(pageIsLoopbackOrigin()).toBe(false)
  })
})

describe('rewriteUrlToLocalPort', () => {
  it('moves the URL onto the local port, keeping the rest', () => {
    expect(rewriteUrlToLocalPort('http://127.0.0.1:3000/a/b?x=1#frag', 13000))
      .toBe('http://localhost:13000/a/b?x=1#frag')
    expect(rewriteUrlToLocalPort('https://127.0.0.1:8443/', 18443))
      .toBe('https://localhost:18443/')
    expect(rewriteUrlToLocalPort('http://[::1]:5173/x', 15173))
      .toBe('http://localhost:15173/x')
  })

  it('still rewrites the host when the port number is unchanged', () => {
    // 改写的另一半意义是把 127.0.0.1 换成 localhost —— 那才是客户端本地监听
    // 的那一端，写死在 127.0.0.1 上的地址未必是同一个东西。
    expect(rewriteUrlToLocalPort('http://127.0.0.1:3000/', 3000)).toBe('http://localhost:3000/')
  })
})
