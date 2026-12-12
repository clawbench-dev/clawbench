import type { HostApp } from '@/composables/useHostApps'

/**
 * The welcome module one agent declared, resolved against the installed apps.
 *
 * The manifest key (`sourceKey`) is part of the lookup on purpose: an app may
 * ship several agents with different welcome pages, and taking the app's first
 * declaration would show agent A's page to agent B.
 */
export interface AgentWelcomeRef {
  appId: string
  /** Path relative to the app directory, e.g. "welcome.js". */
  entry: string
  /** The manifest key of the agent (agents[].id). */
  agentKey: string
  /** "hosted" or "frontend" — decides which transport the module can use. */
  kind: string
  /** The app's declared capabilities; the module bridge enforces them. */
  capabilities: string[]
  /** App version, used to bust the module cache after an upgrade. */
  version: string
}

/** The part of an agent row this resolver needs. */
export interface WelcomeAgentSource {
  sourceApp?: string
  sourceKey?: string
}

/**
 * Resolves the welcome module for the current agent, or null when the agent is
 * not from an app, the app is not installed, or that agent declared none.
 *
 * `apps` is the installed-app list. It is read at render time rather than
 * cached per agent: uninstalling or reinstalling the app must turn the custom
 * page on or off without a reload.
 */
export function resolveAgentWelcome(
  agent: WelcomeAgentSource | null | undefined,
  apps: readonly HostApp[] | null | undefined,
): AgentWelcomeRef | null {
  const appId = String(agent?.sourceApp || '').trim()
  const agentKey = String(agent?.sourceKey || '').trim()
  if (!appId || !agentKey) return null
  const app = (apps || []).find((a) => a.id === appId)
  if (!app) return null
  const declared = (app.agents || []).find((a) => a.id === agentKey)
  const entry = String(declared?.welcome || '').trim()
  if (!entry) return null
  return {
    appId,
    entry,
    agentKey,
    kind: String(app.kind || ''),
    capabilities: Array.isArray(app.capabilities) ? app.capabilities : [],
    version: String(app.version || ''),
  }
}
