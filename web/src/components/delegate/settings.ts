import type { AgentConfig } from './api'
import { effortDisplayName } from '@/utils/optionDisplay'

export function settingsLabel(config: AgentConfig, models: (id: string) => { id: string; name: string }[],
  defaultName: (id: string) => string, t: (key: string) => string) {
  const name = models(config.agentId).find(m => m.id === config.model)?.name
    || config.model || defaultName(config.agentId) || t('delegate.default')
  const effort = config.thinkingEffort ? effortDisplayName({ id: config.thinkingEffort }) : t('delegate.defaultEffort')
  const approval = config.autoApprove == null ? '' : t(config.autoApprove ? 'chat.autoApprove.title' : 'delegate.leadApproves')
  const options = Object.entries(config.configOptions || {}).map(([key, value]) =>
    `${key} ${value === 'true' ? t('delegate.on') : value === 'false' ? t('delegate.off') : value}`)
  return [name, effort, config.modeId, ...options, approval].filter(Boolean).join(' · ')
}
