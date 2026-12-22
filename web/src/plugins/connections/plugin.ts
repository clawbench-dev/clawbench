import { Network } from 'lucide-vue-next'
import type { DockPlugin } from '@/composables/dockPluginTypes'

/**
 * 设备与服务：按“网络 → 设备 → 服务”查看已登记设备、连接器与 SSH 服务。
 *
 * 旧端口映射页签保持原样（全局映射表、正向/反向语义不变）；本页是新的
 * 设备级资源，数据来自 /api/connections/*，与 forwarded_ports 不是同一张表。
 */
export default {
  id: 'connections',
  order: 121,
  titleKey: 'nav.connections',
  descriptionKey: 'settings.dockPlugins.desc.connections',
  group: 'project',
  closable: true,
  icon: Network,
  panel: {
    load: () => import('@/components/connections/ConnectionsPanelContent.vue'),
  },
} satisfies DockPlugin
