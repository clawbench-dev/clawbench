/**
 * Wording for the editions a backend's own service offers.
 *
 * The option SET is the server's (it is part of the backend registration); only
 * the translation is the client's. An edition the client has no wording for
 * keeps its raw value rather than disappearing — that is how a newly registered
 * edition shows up before its label lands.
 */
const DEPLOYMENT_LABEL_KEYS: Record<string, string> = {
  '': 'settings.items.codebuddyDeploymentPublic',
  internal: 'settings.items.codebuddyDeploymentInternal',
  ioa: 'settings.items.codebuddyDeploymentIOA',
  cloudhosted: 'settings.items.codebuddyDeploymentDedicated',
  selfhosted: 'settings.items.codebuddyDeploymentSelfHosted',
}

/** Localized edition name. The empty value is the vendor's default edition. */
export function deploymentLabel(value: string, t: (key: string) => string): string {
  const key = DEPLOYMENT_LABEL_KEYS[value]
  return key ? t(key) : value
}
