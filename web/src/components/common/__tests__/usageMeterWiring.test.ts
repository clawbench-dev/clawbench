import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

function stripComments(src: string): string {
  return src
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/\/\/.*$/gm, '')
}

const header = stripComments(readWebFile('src/components/common/AppHeader.vue'))
const popover = stripComments(readWebFile('src/components/common/UsageMeterPopover.vue'))

describe('usage monitor — first-paint dependency guard', () => {
  it('AppHeader and the popover do not pull in ECharts', () => {
    expect(header).not.toMatch(/from ['"]echarts/)
    expect(header).not.toMatch(/from ['"]@\/components\/stats\/statsChart/)
    expect(popover).not.toMatch(/from ['"]echarts/)
    expect(popover).not.toMatch(/from ['"]@\/components\/stats\/statsChart/)
  })
})

describe('usage monitor — capsule wiring', () => {
  it('the capsule is gated on header space and loaded monitors', () => {
    expect(header).toMatch(/const showUsageMeter = computed\(\(\) => hasHeaderUsageSpace\.value && usageMonitors\.loaded\.value\)/)
    expect(header).toMatch(/v-if="showUsageMeter"/)
    expect(header).toMatch(/'header--has-meter': showUsageMeter/)
  })

  it('the capsule sits between the tips ticker and the theme button', () => {
    const capsule = header.indexOf('<UsageMeterPopover')
    const ticker = header.indexOf('<ShortcutTipTicker')
    const theme = header.indexOf('class="theme-quick-toggle"')
    expect(capsule).toBeGreaterThan(-1)
    expect(ticker).toBeGreaterThan(-1)
    expect(theme).toBeGreaterThan(-1)
    expect(ticker).toBeLessThan(capsule)
    expect(capsule).toBeLessThan(theme)
  })

  it('the popover reacts to the open request (notification tap)', () => {
    expect(popover).toMatch(/watch\(\s*openRequest/)
  })

  it('App.vue forwards the notification tap to the monitor', () => {
    const app = stripComments(readWebFile('src/App.vue'))
    expect(app).toContain("addEventListener('clawbench-open-usage-meter'")
    expect(app).toMatch(/function handleOpenUsageMeter/)
    expect(app).toMatch(/setPendingSettingsCategory\('usageMeter'\)/)
  })
})

describe('usage monitor — notification channels', () => {
  it('the browser/system notification path handles usage_meter_update', () => {
    const src = stripComments(readWebFile('src/composables/useGlobalEvents.ts'))
    const at = src.indexOf("event === 'usage_meter_update'")
    expect(at).toBeGreaterThan(-1)
    const body = src.slice(at, at + 600)
    expect(body).toContain('data.title')
    expect(body).toContain('data.body')
    expect(body).toContain('clawbench-open-usage-meter')
  })

  it('the notification nav carries a usageMeter discriminator for the native shell', () => {
    const src = stripComments(readWebFile('src/composables/useGlobalEvents.ts'))
    expect(src).toMatch(/usageMeter:\s*event === 'usage_meter_update'/)
    const native = stripComments(readWebFile('src/utils/clawbenchNative.ts'))
    expect(native).toMatch(/usageMeter\?:/)
  })
})

describe('usage monitor — live updates and mobile entry', () => {
  it('the composable subscribes to usage_monitor_update', () => {
    const src = stripComments(readWebFile('src/composables/useUsageMonitors.ts'))
    expect(src).toContain("event !== 'usage_monitor_update'")
    expect(src).toContain('/api/usage/monitors')
  })

  it('the phone row is the entry point to the settings category', () => {
    expect(header).toContain('@open-usage-settings="handleOpenUsageSettings"')
    expect(header).toMatch(/function handleOpenUsageSettings/)
    const at = header.indexOf('function handleOpenUsageSettings')
    const body = header.slice(at, at + 400)
    expect(body).toContain("setPendingSettingsCategory('usageMeter')")
    expect(body).toContain("switchTab?.('settings')")
    const panel = stripComments(readWebFile('src/components/common/SystemResourcesPanel.vue'))
    expect(panel).toContain("$emit('open-usage-settings')")
    expect(panel).toContain("defineEmits(['switch-server', 'open-usage-settings'])")
  })
})

describe('usage monitor — settings page', () => {
  it('settings mounts the custom monitor manager card', () => {
    const map = stripComments(readWebFile('src/components/settings/settingsFieldMap.ts'))
    expect(map).toContain('UsageMonitorsSetting.vue')
    const comp = stripComments(readWebFile('src/components/settings/UsageMonitorsSetting.vue'))
    expect(comp).toContain("from '@/composables/useUsageMonitors'")
    expect(comp).toContain('data-action="add-usage-monitor"')
  })

  it('both locales define the monitor copy', () => {
    for (const loc of ['zh', 'en']) {
      const src = readWebFile(`src/i18n/locales/${loc}.ts`)
      for (const key of ['title', 'addMonitor', 'notProvided', 'window5h', 'windowWeek', 'windowMonth', 'test']) {
        expect(src, `${loc} missing usageMonitor.${key}`).toMatch(new RegExp(`\\b${key}:\\s*'[^']+'`))
      }
    }
  })
})
