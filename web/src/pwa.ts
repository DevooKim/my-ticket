import { useSyncExternalStore } from 'react'
import { registerSW } from 'virtual:pwa-register'

const hour = 60 * 60 * 1000
const listeners = new Set<() => void>()
let updateReady = false
let applyUpdate: ((reloadPage?: boolean) => Promise<void>) | undefined
let registered: ServiceWorkerRegistration | undefined

function setUpdateReady() {
  updateReady = true
  for (const listener of listeners) listener()
}

export function registerServiceWorker() {
  if (!('serviceWorker' in navigator)) return
  applyUpdate = registerSW({
    onNeedRefresh: setUpdateReady,
    onRegisteredSW(_url, registration) {
      if (!registration) return
      registered = registration
      // An installed app can stay open for days, so look for a new version on a timer and when it comes back to the front.
      const check = () => { if (navigator.onLine) void registration.update().catch(() => undefined) }
      setInterval(check, hour)
      document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'visible') check() })
    },
  })
}

// Looks for a new service worker now, for when the server says it is newer than this page.
export function checkForUpdate() {
  if (navigator.onLine) void registered?.update().catch(() => undefined)
}

export async function reopenWithUpdate() {
  if (updateReady && applyUpdate) {
    await applyUpdate(true)
    return
  }
  // The new shell has not arrived yet. A plain reload would be answered by the old worker's cache and
  // bring this same page back, so drop the worker and its caches first (saved data is not touched).
  try {
    await registered?.unregister()
    for (const key of await caches.keys()) await caches.delete(key)
  } catch {
    // Reload anyway.
  }
  location.reload()
}

export function useUpdateReady() {
  return useSyncExternalStore(
    listener => { listeners.add(listener); return () => { listeners.delete(listener) } },
    () => updateReady,
  )
}
