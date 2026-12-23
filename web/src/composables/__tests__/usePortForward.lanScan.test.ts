import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { ref } from 'vue'

// ── 与 usePortForward.test.ts 同一套依赖模拟（只留这里用得到的） ──

const mockApiGet = vi.fn()
const mockApiPost = vi.fn()
const mockApiPut = vi.fn()
const mockApiDelete = vi.fn()

vi.mock('@/utils/api', () => ({
    apiGet: (...args: any[]) => mockApiGet(...args),
    apiPost: (...args: any[]) => mockApiPost(...args),
    apiPut: (...args: any[]) => mockApiPut(...args),
    apiDelete: (...args: any[]) => mockApiDelete(...args),
}))

vi.mock('@/stores/app', () => ({ store: { state: {} as Record<string, unknown> } }))

const mockIsAppMode = ref(false)
vi.mock('@/composables/useAppMode', () => ({
    useAppMode: () => ({ isAppMode: mockIsAppMode, isDesktopApp: { value: false } }),
}))

vi.mock('@/composables/useSettingsConfig', () => ({
    useSettingsConfig: () => ({
        serverConfig: ref({}),
        getServerValue: () => undefined,
        getServerValueWithDefault: () => undefined,
    }),
}))

vi.mock('@/composables/useLocale', () => ({ gt: (key: string) => key }))
vi.mock('@/composables/useToast', () => ({
    useToast: () => ({
        show: vi.fn(), dismiss: vi.fn(), visible: ref(false), message: ref(''), icon: ref(''), type: ref('success'), onClick: ref(null),
    }),
}))
vi.mock('@/utils/portForwardUtils', () => ({
    tunnelStatusFromPorts: () => 'ok',
    buildPortUrl: (port: number) => `http://localhost:${port}/`,
    isReversePort: (p: { direction?: string }) => p.direction === 'reverse',
}))

interface LanInterface { name: string; ip: string; cidr: string; default: boolean }
interface LanScanResult { subnet: string; scanned: number; truncated: boolean; elapsed_ms: number; devices: Array<{ ip: string; ports: Array<{ port: number; protocol: string }> }> }

function setNative(obj: unknown) {
    ;(window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative = obj
}

const INTERFACES: LanInterface[] = [
    { name: 'eth0', ip: '192.168.1.5', cidr: '192.168.1.0/24', default: true },
    { name: 'wg0', ip: '10.8.0.2', cidr: '10.8.0.0/24', default: false },
]

const SCAN_RESULT: LanScanResult = {
    subnet: '192.168.1.0/24',
    scanned: 254,
    truncated: false,
    elapsed_ms: 1200,
    devices: [{ ip: '192.168.1.10', ports: [{ port: 8080, protocol: 'http' }] }],
}

describe('usePortForward: 局域网扫描', () => {
    beforeEach(() => {
        vi.resetModules()
        mockApiGet.mockReset()
        mockApiPost.mockReset()
        mockApiPut.mockReset()
        mockApiDelete.mockReset()
        mockIsAppMode.value = false
        delete (window as any).ClawBenchNative
        delete (window as any).__clawbenchLanScanResult
    })

    afterEach(() => {
        delete (window as any).ClawBenchNative
        delete (window as any).__clawbenchLanScanResult
    })

    it('网页端（没有原生桥）不支持局域网扫描', async () => {
        const { usePortForward } = await import('@/composables/usePortForward')
        const { lanScanSupported } = usePortForward()
        expect(lanScanSupported.value).toBe(false)
    })

    it('原生宿主报 lanScan 能力位才算支持', async () => {
        setNative({ isNativeApp: () => true, getCapabilities: () => ({ lanScan: true }) })
        const { usePortForward } = await import('@/composables/usePortForward')
        expect(usePortForward().lanScanSupported.value).toBe(true)

        setNative({ isNativeApp: () => true, getCapabilities: () => ({ lanScan: false }) })
        vi.resetModules()
        const again = await import('@/composables/usePortForward')
        expect(again.usePortForward().lanScanSupported.value).toBe(false)
    })

    it('loadLanInterfaces 读出网卡，并默认选中标了 default 的那张', async () => {
        setNative({ isNativeApp: () => true, listLanInterfaces: async () => INTERFACES })
        const { usePortForward } = await import('@/composables/usePortForward')
        const pf = usePortForward()

        await pf.loadLanInterfaces()

        expect(pf.lanInterfaces.value).toHaveLength(2)
        expect(pf.lanSubnet.value).toBe('192.168.1.0/24')
    })

    it('用户选过的网段不会被默认值覆盖', async () => {
        setNative({ isNativeApp: () => true, listLanInterfaces: async () => INTERFACES })
        const { usePortForward } = await import('@/composables/usePortForward')
        const pf = usePortForward()

        pf.setLanSubnet('10.8.0.0/24')
        await pf.loadLanInterfaces()

        expect(pf.lanSubnet.value).toBe('10.8.0.0/24')
    })

    it('换 Wi-Fi 后原网段没了，就跟回默认那张', async () => {
        setNative({ isNativeApp: () => true, listLanInterfaces: async () => INTERFACES })
        const { usePortForward } = await import('@/composables/usePortForward')
        const pf = usePortForward()

        pf.setLanSubnet('172.16.0.0/24')
        await pf.loadLanInterfaces()

        expect(pf.lanSubnet.value).toBe('192.168.1.0/24')
    })

    it('scanLan 把结果放进状态（含 Devices 与 truncated）', async () => {
        const scan = vi.fn(async () => SCAN_RESULT)
        setNative({ isNativeApp: () => true, listLanInterfaces: async () => INTERFACES, scanLanDevices: scan })
        const { usePortForward } = await import('@/composables/usePortForward')
        const pf = usePortForward()

        await pf.scanLan()

        expect(pf.lanDevices.value).toEqual(SCAN_RESULT.devices)
        expect(pf.lanScanTruncated.value).toBe(false)
        expect(pf.lanScanError.value).toBe('')
        // 空串表示「让宿主自己挑网段」——没有网卡列表时不该瞎猜一个网段。
        expect(scan).toHaveBeenCalledWith('')
    })

    it('扫描失败只写 lanScanError，不抛出，并清掉旧结果', async () => {
        setNative({
            isNativeApp: () => true,
            listLanInterfaces: async () => INTERFACES,
            scanLanDevices: async () => { throw new Error('没有可扫描的网卡') },
        })
        const { usePortForward } = await import('@/composables/usePortForward')
        const pf = usePortForward()

        await pf.scanLan()

        expect(pf.lanScanError.value).toContain('没有可扫描的网卡')
        expect(pf.lanDevices.value).toEqual([])
    })

    it('installLanScanListener 收到 lan_scan_command 就扫自己这边并交回结果', async () => {
        const scan = vi.fn(async () => SCAN_RESULT)
        setNative({ isNativeApp: () => true, listLanInterfaces: async () => INTERFACES, scanLanDevices: scan })
        mockApiPost.mockResolvedValue({})
        const { installLanScanListener } = await import('@/composables/usePortForward')

        let handler: ((event: string, data: unknown) => void) | null = null
        installLanScanListener((cb) => {
            handler = cb
            return () => { handler = null }
        })

        handler!('lan_scan_command', { id: 'cmd-1', cidr: '192.168.1.0/24' })
        await vi.waitFor(() => expect(mockApiPost).toHaveBeenCalled())

        expect(scan).toHaveBeenCalledWith('192.168.1.0/24')
        expect(mockApiPost).toHaveBeenCalledWith('/api/proxy/lan-scan-result', {
            id: 'cmd-1', ok: true, result: SCAN_RESULT,
        })
    })

    it('代扫失败时把原因交回服务端（否则服务端只能等到超时）', async () => {
        setNative({
            isNativeApp: () => true,
            scanLanDevices: async () => { throw new Error('网段格式不对') },
        })
        mockApiPost.mockResolvedValue({})
        const { installLanScanListener } = await import('@/composables/usePortForward')

        let handler: ((event: string, data: unknown) => void) | null = null
        installLanScanListener((cb) => {
            handler = cb
            return () => { handler = null }
        })

        handler!('lan_scan_command', { id: 'cmd-2', cidr: 'nope' })
        await vi.waitFor(() => expect(mockApiPost).toHaveBeenCalled())

        expect(mockApiPost).toHaveBeenCalledWith('/api/proxy/lan-scan-result', {
            id: 'cmd-2', ok: false, error: '网段格式不对',
        })
    })

    it('只认 lan_scan_command，别的事件不碰', async () => {
        const scan = vi.fn(async () => SCAN_RESULT)
        setNative({ isNativeApp: () => true, scanLanDevices: scan })
        const { installLanScanListener } = await import('@/composables/usePortForward')

        let handler: ((event: string, data: unknown) => void) | null = null
        installLanScanListener((cb) => {
            handler = cb
            return () => { handler = null }
        })

        handler!('browser_command', { id: 'x' })
        await Promise.resolve()

        expect(scan).not.toHaveBeenCalled()
        expect(mockApiPost).not.toHaveBeenCalled()
    })
})
