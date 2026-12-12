import { describe, expect, it } from 'vitest'
import { resolveAgentWelcome } from '../appWelcome'
import type { HostApp } from '@/composables/useHostApps'

function app(overrides: Partial<HostApp> = {}): HostApp {
  return {
    id: 'todo-app',
    name: '待办',
    kind: 'hosted',
    runtime: { appId: 'todo-app', state: 'stopped' },
    capabilities: ['app.self'],
    version: '1.2.0',
    agents: [],
    ...overrides,
  } as HostApp
}

describe('resolveAgentWelcome', () => {
  it('matches the agent by app AND manifest key, not by app alone', () => {
    const apps = [
      app({
        agents: [
          { id: 'butler', agentId: 'app.todo-app.butler', name: '管家', welcome: 'welcome-butler.js' },
          { id: 'reviewer', agentId: 'app.todo-app.reviewer', name: '复盘', welcome: 'welcome-reviewer.js' },
        ],
      }),
    ]

    expect(resolveAgentWelcome({ sourceApp: 'todo-app', sourceKey: 'butler' }, apps)).toMatchObject({
      appId: 'todo-app',
      entry: 'welcome-butler.js',
      agentKey: 'butler',
    })
    expect(resolveAgentWelcome({ sourceApp: 'todo-app', sourceKey: 'reviewer' }, apps)).toMatchObject({
      entry: 'welcome-reviewer.js',
      agentKey: 'reviewer',
    })
  })

  it('returns null when that agent declared no welcome even if a sibling did', () => {
    const apps = [
      app({
        agents: [
          { id: 'butler', agentId: 'app.todo-app.butler', name: '管家', welcome: 'welcome.js' },
          { id: 'reviewer', agentId: 'app.todo-app.reviewer', name: '复盘' },
        ],
      }),
    ]
    expect(resolveAgentWelcome({ sourceApp: 'todo-app', sourceKey: 'reviewer' }, apps)).toBeNull()
  })

  it('returns null for non-app agents, uninstalled apps and incomplete ids', () => {
    const apps = [app({ agents: [{ id: 'butler', agentId: 'x', name: '管家', welcome: 'welcome.js' }] })]
    expect(resolveAgentWelcome({}, apps)).toBeNull()
    expect(resolveAgentWelcome({ sourceApp: 'todo-app' }, apps)).toBeNull()
    expect(resolveAgentWelcome({ sourceKey: 'butler' }, apps)).toBeNull()
    expect(resolveAgentWelcome({ sourceApp: 'gone', sourceKey: 'butler' }, apps)).toBeNull()
    expect(resolveAgentWelcome({ sourceApp: 'todo-app', sourceKey: 'butler' }, null)).toBeNull()
  })

  it('carries the app kind, capabilities and version the module needs', () => {
    const apps = [
      app({
        kind: 'frontend',
        capabilities: ['app.self', 'ai.ask'],
        version: '2.0.1',
        agents: [{ id: 'butler', agentId: 'x', name: '管家', welcome: 'welcome.js' }],
      }),
    ]
    expect(resolveAgentWelcome({ sourceApp: 'todo-app', sourceKey: 'butler' }, apps)).toEqual({
      appId: 'todo-app',
      entry: 'welcome.js',
      agentKey: 'butler',
      kind: 'frontend',
      capabilities: ['app.self', 'ai.ask'],
      version: '2.0.1',
    })
  })
})
