// Web push for notices (SPEC §11). The generated service worker pulls this in
// with importScripts, so it stays a plain script with no imports.

const fallback = { title: 'my-ticket', body: '', url: '/', tag: 'my-ticket', count: -1 }

function readPayload(event) {
  try {
    const data = event.data ? event.data.json() : {}
    return {
      title: typeof data.title === 'string' && data.title ? data.title : fallback.title,
      body: typeof data.body === 'string' ? data.body : fallback.body,
      // Only in-app paths: a pushed URL must never send the app to another site.
      url: typeof data.url === 'string' && data.url.startsWith('/') && !data.url.startsWith('//') ? data.url : fallback.url,
      tag: typeof data.tag === 'string' && data.tag ? data.tag : fallback.tag,
      count: Number.isInteger(data.count) && data.count >= 0 ? data.count : fallback.count,
    }
  } catch {
    return fallback
  }
}

function setBadge(count) {
  const nav = self.navigator
  if (count < 0 || !nav || !nav.setAppBadge) return Promise.resolve()
  return (count > 0 ? nav.setAppBadge(count) : nav.clearAppBadge()).catch(() => undefined)
}

self.addEventListener('push', event => {
  const message = readPayload(event)
  // Always show something: Safari drops the subscription of a site that receives silent pushes.
  event.waitUntil(Promise.all([
    self.registration.showNotification(message.title, {
      body: message.body,
      tag: message.tag,
      icon: '/icons/icon-192.png',
      data: { url: message.url },
    }),
    setBadge(message.count),
  ]))
})

async function openApp(path) {
  const windows = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
  const open = windows.find(client => new URL(client.url).origin === self.location.origin)
  if (open) {
    // The app routes in place, so an open draft is not lost to a reload.
    open.postMessage({ type: 'open-url', url: path })
    await open.focus()
    return
  }
  await self.clients.openWindow(path)
}

self.addEventListener('notificationclick', event => {
  event.notification.close()
  const data = event.notification.data
  event.waitUntil(openApp(data && typeof data.url === 'string' ? data.url : '/'))
})
