import { HardDriveDownload } from 'lucide-vue-next'
import type { CategoryEntry } from '@/components/settings/settingsFieldMap'

/**
 * Settings category id.
 *
 * Same as the plugin directory (`webdav`) — no historical renaming reason
 * applies here, and the docs say not to invent new exceptions.
 */
export const category = 'webdav'

export const settingsIcon = HardDriveDownload

/**
 * Settings page for the WebDAV share.
 *
 * The master switch is a Dock feature switch (`webdav.enabled`) and therefore
 * lives in the feature manager, not here: it decides whether the endpoint exists
 * at all. This page only describes how an ENABLED share behaves, and starts with
 * a status row so "the switch is on but nothing is being served" (empty root,
 * half credentials) is visible instead of silently broken.
 */
export default [
  {
    type: 'item',
    spec: {
      labelKey: 'settings.items.featureStatusWebDAV',
      descriptionKey: 'settings.items.webdavStatusDesc',
      key: 'webdavStatus',
      type: 'info',
      source: 'server',
      statusFeature: 'webdav.enabled',
      sectionHeader: 'settings.items.featureStatusSection',
    },
  },
  {
    // The card body is a picker, not a field list: `webdav.root` can only be
    // chosen through the shared directory dialog (see WebDAVRootSetting.vue).
    // An ordinary text field would let a typo publish a directory nobody meant
    // to publish.
    type: 'item',
    spec: {
      labelKey: 'settings.items.webdavRoot',
      descriptionKey: 'settings.items.webdavRootDesc',
      key: 'webdavRoot',
      type: 'info',
      source: 'server',
      sectionHeader: 'settings.items.webdavShareSection',
      cardBody: { load: () => import('./WebDAVRootSetting.vue') },
    },
  },
  {
    // Address, username and password in ONE card: the three values a user copies
    // into Finder / Explorer, and the only place a password can be changed.
    // They used to be split (credentials echoed inside the root card, an editable
    // username + password under a separate section), which made the same password
    // appear in two places with different rules.
    type: 'item',
    spec: {
      labelKey: 'settings.items.webdavConnection',
      descriptionKey: 'settings.items.webdavConnectionDesc',
      key: 'webdavConnection',
      type: 'info',
      source: 'server',
      sectionHeader: 'settings.items.webdavConnSection',
      cardBody: { load: () => import('./WebDAVConnectionSetting.vue') },
    },
  },
  {
    // Defaults to OFF (writable). A mounted drive that cannot create or rename
    // files reads as broken; a user who wants a read-only share turns this on.
    type: 'item',
    spec: {
      labelKey: 'settings.items.webdavReadOnly',
      descriptionKey: 'settings.items.webdavReadOnlyDesc',
      key: 'webdav.read_only',
      type: 'switch',
      source: 'server',
      defaultValue: false,
      sectionHeader: 'settings.items.webdavWriteSection',
    },
  },
  {
    // A comma-separated text field, not an array editor: the settings renderer
    // has no array control, and building one for a single field would be the
    // only one of its kind. Hand-written config.yaml can still use a real YAML
    // list — both shapes are accepted (see webdav.hide in the backend).
    type: 'item',
    spec: {
      labelKey: 'settings.items.webdavHide',
      descriptionKey: 'settings.items.webdavHideDesc',
      key: 'webdav.hide',
      type: 'text',
      source: 'server',
      // The server stores a real list; the row is a single comma-separated
      // text field (see the comment above). Render it the way it is edited.
      displayTransform: (value: unknown) => (Array.isArray(value) ? value.join(', ') : value),
      sectionHeader: 'settings.items.webdavHideSection',
    },
  },
] satisfies CategoryEntry[]
