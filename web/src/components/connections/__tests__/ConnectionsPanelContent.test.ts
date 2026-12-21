import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * The 设备与服务 panel keeps the product rules that are easy to regress in a
 * template edit:
 *   - it never uses the legacy global port-mapping API;
 *   - every device action names its stable device ID (no "pick any online client");
 *   - connector pairing/revoke/scan go through the dedicated endpoints;
 *   - no invented language badge or implementation detail is shown.
 */
describe('ConnectionsPanelContent contract', () => {
  const src = readWebFile('src/components/connections/ConnectionsPanelContent.vue')

  it('uses only the device-centred connection endpoints', () => {
    expect(src).toContain('/api/connections/networks')
    expect(src).toContain('/api/connections/devices')
    expect(src).toContain('/api/connections/services')
    expect(src).toContain('/api/connections/test')
    expect(src).toContain('/api/connections/scan')
    expect(src).not.toContain('/api/proxy/ports')
  })

  it('always sends an explicit device_id for service, test and scan calls', () => {
    expect(src).toMatch(/device_id: deviceId/)
    expect(src).toMatch(/device_id: deviceId, service_id: svc\.id/)
    expect(src).toMatch(/device_id: deviceId \}/)
  })

  it('shows device kind without naming an implementation language', () => {
    expect(src).toContain("t('connections.kindConnector')")
    expect(src).not.toMatch(/Golang|Go 语言|Go 绿色/)
  })

  it('does not silently save scan results as services', () => {
    // Scan output is rendered as candidates; only the explicit form posts a
    // service. Slice to the END of the panel script: `onMounted` appears in
    // the import line near the top, so it is not a valid upper bound (a slice
    // to it is empty, which makes this assertion always true).
    const from = src.indexOf('async function scanDevice')
    const scanFn = src.slice(from, src.indexOf('async function refreshThisDevice', from))
    expect(scanFn.length).toBeGreaterThan(0)
    expect(scanFn).not.toContain('/api/connections/services')
  })
})

describe('scan candidates never auto-save', () => {
  const src = readWebFile('src/components/connections/ConnectionsPanelContent.vue')

  it('clicking a scan candidate only prefills the per-device form', () => {
    expect(src).toContain('@click="prefillService(dev.id, d.ip, p.port)"')
    const fn = src.slice(src.indexOf('function prefillService'), src.indexOf('async function addService'))
    expect(fn).not.toContain('/api/connections/services')
    expect(fn).toContain('d.host = ip')
  })

  it('ticking a candidate saves nothing until the explicit bulk button', () => {
    // toggleCandidate only flips the selection map — no POST. The POST lives
    // in addSelectedServices, which the bulk button calls.
    const toggle = src.slice(src.indexOf('function toggleCandidate'), src.indexOf('function selectedCandidatesFor'))
    expect(toggle).not.toContain('/api/connections/services')
    expect(toggle).toContain('selectedCandidates[key] = true')
    expect(src).toContain('@click="addSelectedServices(dev.id)"')
  })

  it('a fresh scan drops the previous selection', () => {
    // Slice to the END of the panel script: `onMounted` appears in the import
    // line near the top, so it is not a valid upper bound here.
    const from = src.indexOf('async function scanDevice')
    const scanFn = src.slice(from, src.indexOf('async function refreshThisDevice', from))
    expect(scanFn).toContain('delete selectedCandidates[key]')
  })

  it('service drafts are keyed by device so results cannot leak across devices', () => {
    expect(src).toContain('serviceDrafts')
    expect(src).toMatch(/function draftFor\(deviceId: string\)/)
    expect(src).toContain('draftFor(dev.id)')
  })
})

describe('audit filter', () => {
  const src = readWebFile('src/components/connections/ConnectionsPanelContent.vue')

  it('narrows recent activity to one device via ?device_id=', () => {
    expect(src).toContain("const auditDeviceId = ref('')")
    expect(src).toContain('device_id=')
    expect(src).toContain('auditDeviceId.value')
  })

  it('labels the channel up/down actions in both languages', () => {
    const zh = readWebFile('src/i18n/locales/zh.ts')
    const en = readWebFile('src/i18n/locales/en.ts')
    for (const [file, connect, disconnect] of [[zh, '设备上线', '设备下线'], [en, 'Device online', 'Device offline']]) {
      expect(file).toContain(connect)
      expect(file).toContain(disconnect)
    }
  })
})

describe('connector onboarding lives on the same page', () => {
  const src = readWebFile('src/components/connections/ConnectionsPanelContent.vue')

  it('issues a one-time pairing code for the chosen network', () => {
    expect(src).toContain("'/api/connections/pairing-codes'")
    expect(src).toContain('connectorNetworkId')
    expect(src).toContain('createConnectorCode')
  })

  it('shows a ready-to-run pair command and the hosted download page', () => {
    expect(src).toContain('connectorPairCommand')
    expect(src).toContain('clawbench-connector pair --server')
    expect(src).toContain("const connectorPageHref = '/connector/'")
  })

  it('never claims the browser itself pairs as a connector', () => {
    // The connector section must not call the native pairing bridge: a browser
    // cannot open raw sockets. Only the "this device" section does.
    const section = src.slice(src.indexOf('connections-connector'), src.indexOf('connections-this-device'))
    expect(section).not.toContain('pairNativeDevice')
  })
})
