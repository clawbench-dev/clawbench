import { describe, expect, it } from 'vitest'

/**
 * The port-mapping dock tab is always available.
 *
 * Bridges and bridge mappings do not ride any tunnel (the server binds the
 * port itself and pushes the stream over the device channel), so tunnel
 * availability must no longer hide the tab. Tunnel-dependent pieces inside the
 * panel hide themselves instead.
 */

async function proxyPlugin() {
  return (await import('@/plugins/proxy/plugin')).default
}

describe('proxy dock plugin availability', () => {
  it('keeps the tab regardless of tunnel state', async () => {
    const plugin = await proxyPlugin()
    expect(plugin.available()).toBe(true)
  })

  it('declares no unavailable reason (the tab never disappears)', async () => {
    const plugin = await proxyPlugin()
    expect(plugin.unavailableReasonKey).toBeUndefined()
  })

  it('still exposes the mappings panel loader', async () => {
    const plugin = await proxyPlugin()
    expect(typeof plugin.panel?.load).toBe('function')
  })
})
