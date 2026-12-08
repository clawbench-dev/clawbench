import { describe, expect, it } from 'vitest'
import { looksLikeAgentAuthError } from '../agentAuthError'

/**
 * The messages below are the VERBATIM strings the real CLIs returned in the probe
 * runs recorded in internal/ai/acp_model_report_probe_integration_test.go — not
 * invented examples. Each one is what the user would otherwise see as
 * "创建会话失败: <this>".
 */
describe('looksLikeAgentAuthError', () => {
  describe('recognises the real "not signed in" answers', () => {
    const realMessages = [
      // commandcode
      'Not authenticated. Run `cmd login` in a terminal first.',
      // minimax
      'Authentication required: Run `mcode login` and try again.',
      // kiro
      'Authentication required. Not logged in. Set the KIRO_API_KEY environment variable or run `kiro-cli login` first. Then reconnect to start the Kiro agent.',
      // qwen
      'Authentication required: Use /auth to sign in or configure a model first.',
      // antigravity
      'Authentication required',
      // grok
      'Authentication required: no auth method id provided',
      // ACP error envelope
      'acp: session/new: {"code":-32000,"data":{"errorName":"AUTH_REQUIRED"},"message":"Authentication required"}',
      // copilot-style token complaint
      'Unauthorized: bad credentials',
      // generic protocol wording
      'session/new failed: unauthenticated',
    ]

    for (const message of realMessages) {
      it(`matches: ${message.slice(0, 46)}…`, () => {
        expect(looksLikeAgentAuthError(message)).toBe(true)
      })
    }
  })

  describe('recognises Chinese wording', () => {
    for (const message of ['需要登录后再试', '账号未登录', '请先认证', '未授权访问', '鉴权失败']) {
      it(`matches: ${message}`, () => {
        expect(looksLikeAgentAuthError(message)).toBe(true)
      })
    }
  })

  describe('does NOT hijack unrelated failures', () => {
    // These are real failures from the same probe runs. Answering "go sign in"
    // for any of them would send the user chasing the wrong problem.
    const otherFailures = [
      'acp: session/new: {"code":-32603,"message":"Internal error: Internal service failure","data":{"errorName":"ServiceUnavailableError"}}',
      'acp: initialize: {"code":-32603,"message":"Internal error","data":{"error":"peer disconnected before response"}}',
      'acp: spawn: exec: "claude": executable file not found in $PATH',
      'context deadline exceeded',
      'no CodeBuddy model list found (runtime cache has no usable entry)',
      // "author" contains "auth" — a naive substring match would trip here
      'failed to read author metadata from package.json',
      // a token COUNT must not look like a token problem
      'response used 4012 tokens',
      'connection reset by peer',
    ]

    for (const message of otherFailures) {
      it(`ignores: ${message.slice(0, 46)}…`, () => {
        expect(looksLikeAgentAuthError(message)).toBe(false)
      })
    }

    it('ignores empty and non-string input', () => {
      expect(looksLikeAgentAuthError('')).toBe(false)
      expect(looksLikeAgentAuthError('   ')).toBe(false)
      expect(looksLikeAgentAuthError(undefined as unknown as string)).toBe(false)
      expect(looksLikeAgentAuthError(null as unknown as string)).toBe(false)
    })
  })
})

// The expired-credential family and the config-gap family are the two edges
// that decide whether the hint helps or misleads: the first is the most common
// thing a SIGNED-IN user sees, the second points at a fix that is not "log in".
describe('agentAuthError — edges the first pass missed', () => {
  it.each([
    ['请重新登录'],
    ['登录已过期，请重新认证'],
    ['凭证失效'],
    ['访问令牌已过期'],
    ['会话已失效，需要重新登录'],
  ])('treats the expired-session wording %s as an auth error', (text) => {
    expect(looksLikeAgentAuthError(text)).toBe(true)
  })

  it.each([
    // A missing credential in a config file is a configuration gap: telling the
    // user to sign the agent in sends them to the wrong place.
    ['Failed to start MCP server: missing credentials in config'],
    ['credentials file not found at ~/.config/foo.json'],
  ])('does NOT treat a missing-credentials config gap (%s) as a login problem', (text) => {
    expect(looksLikeAgentAuthError(text)).toBe(false)
  })

  it('treats auth_unavailable and "请运行 … 登录" as auth errors', () => {
    expect(looksLikeAgentAuthError('auth_unavailable: 设备注册失败：stage=3 error=11 net=0 http=0请运行 `doubao login` 后重试。')).toBe(true)
    expect(looksLikeAgentAuthError('请运行 claude 登录后重试')).toBe(true)
  })

  it('still treats a REJECTED credential as a login problem', () => {
    expect(looksLikeAgentAuthError('invalid credentials')).toBe(true)
    expect(looksLikeAgentAuthError('the access token is expired')).toBe(true)
  })
})
