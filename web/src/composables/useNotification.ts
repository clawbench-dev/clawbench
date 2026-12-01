import { ref } from 'vue'
import { appLog } from '@/utils/appLog'
import { getNative } from '@/utils/clawbenchNative'
import type { NotificationNav } from '@/utils/clawbenchNative'
import { localConfig } from '@/composables/useSettingsConfig'

const TAG = 'Notification'

// Browser notification permission state
const permission = ref<NotificationPermission>('default')

// Track active notifications for cleanup
const activeNotifications = new Set<Notification>()

/** Capability checks run on every notify attempt; explain the miss once. */
let unsupportedLogged = false

/**
 * Request notification permission
 */
export async function requestNotificationPermission(): Promise<NotificationPermission> {
  if (!('Notification' in window)) {
    if (!unsupportedLogged) {
      unsupportedLogged = true
      appLog.w(TAG, 'This browser does not support desktop notifications')
    }
    return 'denied'
  }

  if (Notification.permission === 'granted') {
    permission.value = 'granted'
    return 'granted'
  }

  if (Notification.permission !== 'denied') {
    const result = await Notification.requestPermission()
    permission.value = result
    return result
  }

  permission.value = 'denied'
  return 'denied'
}

/**
 * Show browser notification.
 * In a native host with a nativeNotify bridge (Electron), routes to the main
 * process so the OS notification still appears when the window is hidden/minimized.
 *
 * Gated by the local `desktopNotification` setting (设置 → 推送通知 → 桌面端通知).
 * That switch is independent of the server-side `push_mode`: push_mode picks the
 * mobile/IM channel, this picks whether THIS desktop surfaces system
 * notifications. Checked here rather than at each call site so every producer
 * (session/task/forge) honors it uniformly.
 */
export function showBrowserNotification(
  title: string,
  options?: {
    body?: string
    icon?: string
    badge?: string
    tag?: string
    onClick?: () => void
    nav?: NotificationNav
  }
): void {
  // Respect the desktop-notification setting — skip entirely when disabled
  if (localConfig.desktopNotification === false) return

  // Don't show notifications when page is visible and focused
  if (document.visibilityState === 'visible' && document.hasFocus()) {
    return
  }

  // Electron native path: main-process Notification (reliable when window hidden)
  const native = getNative()
  if (native?.nativeNotify) {
    void native.nativeNotify(title, options?.body || '', options?.nav).catch(() => {})
    return
  }

  // Check permission
  if (!('Notification' in window)) {
    appLog.w(TAG, 'Notifications not supported')
    return
  }

  if (Notification.permission !== 'granted') {
    appLog.w(TAG, 'Notification permission not granted')
    return
  }

  // Create notification with unique tag to avoid replacement
  const notification = new Notification(title, {
    body: options?.body || '',
    icon: options?.icon || '/assets/favicon.png',
    badge: options?.badge || '/assets/favicon.png',
    tag: options?.tag || `clawbench-${Date.now()}`,
    requireInteraction: false,
    silent: false,
  })

  // Track for cleanup
  activeNotifications.add(notification)
  notification.onclose = () => {
    activeNotifications.delete(notification)
  }

  // Handle click
  if (options?.onClick) {
    notification.onclick = () => {
      window.focus()
      options.onClick?.()
      notification.close()
    }
  }
}

/**
 * Close all active notifications
 */
export function closeAllNotifications(): void {
  for (const n of activeNotifications) {
    n.close()
  }
  activeNotifications.clear()
}

/**
 * useNotification()
 *
 * Composable for browser notifications
 */
export function useNotification() {
  return {
    permission,
    requestPermission: requestNotificationPermission,
    show: showBrowserNotification,
    closeAll: closeAllNotifications,
  }
}
