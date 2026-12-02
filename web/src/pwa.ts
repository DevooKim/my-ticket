import { useSyncExternalStore } from 'react'
import { registerSW } from 'virtual:pwa-register'

const hour = 60 * 60 * 1000
const listeners = new Set<() => void>()
let updateReady = false
let applyUpdate: ((reloadPage?: boolean) => Promise<void>) | undefined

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
      // An installed app can stay open for days, so look for a new version on a timer and when it comes back to the front.
      const check = () => { if (navigator.onLine) void registration.update().catch(() => undefined) }
      setInterval(check, hour)
      document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'visible') check() })
    },
  })
}

export function reopenWithUpdate() {
  void applyUpdate?.(true)
}

export function useUpdateReady() {
  return useSyncExternalStore(
    listener => { listeners.add(listener); return () => { listeners.delete(listener) } },
    () => updateReady,
  )
}
