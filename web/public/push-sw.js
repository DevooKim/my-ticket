// Web push for notices (SPEC §11). The generated service worker pulls this in
// with importScripts, so it stays a plain script with no imports.

const fallback = { title: 'my-ticket', body: '', url: '/', tag: 'my-ticket', count: -1 }

function safePath(path) {
  if (typeof path !== 'string' || !path.startsWith('/')) return '/'
  const url = new URL(path, self.location.origin)
  return url.origin === self.location.origin && !path.startsWith('//') ? url.pathname + url.search + url.hash : '/'
}

function readPayload(event) {
  try {
    const data = event.data ? event.data.json() : {}
    return {
      title: typeof data.title === 'string' && data.title ? data.title : fallback.title,
      body: typeof data.body === 'string' ? data.body : fallback.body,
      // Only in-app paths: a pushed URL must never send the app to another site.
      url: safePath(data.url),
      account: typeof data.account === 'string' && data.account ? data.account : undefined,
      accountName: typeof data.account_name === 'string' ? data.account_name : '',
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

// This schema is also opened by workspaces.ts. Update only the pushed account's count.
function readWorkspaces(message) {
  return new Promise((resolve, reject) => {
    const request = self.indexedDB.open('my-ticket-workspaces', 1)
    request.onupgradeneeded = () => request.result.createObjectStore('workspaces', { keyPath: 'id' })
    request.onerror = () => reject(request.error)
    request.onsuccess = () => {
      const db = request.result
      const tx = db.transaction('workspaces', 'readwrite')
      const store = tx.objectStore('workspaces')
      const all = store.getAll()
      all.onsuccess = () => {
        const workspace = all.result.find(item => item.id === message.account)
        if (workspace && !workspace.expired && message.count >= 0) {
          workspace.inbox = message.count
          store.put(workspace)
        }
      }
      tx.oncomplete = () => { db.close(); resolve(all.result) }
      tx.onabort = () => { db.close(); reject(tx.error) }
    }
  })
}

async function show(message) {
  const workspaces = message.account ? await readWorkspaces(message).catch(() => []) : []
  const workspace = workspaces.find(item => item.id === message.account)
  const name = workspace?.label ?? workspace?.name ?? message.accountName
  const title = workspaces.length > 1 && name ? `${name} · ${message.title}` : message.title
  const count = message.account ? workspaces.reduce((sum, item) => sum + (item.expired ? 0 : item.inbox), 0) : message.count
  // Always show something: Safari drops the subscription of a site that receives silent pushes.
  await Promise.all([
    self.registration.showNotification(title, {
      body: message.body,
      tag: message.tag,
      icon: '/icons/icon-192.png',
      data: { url: message.url, ...(message.account && { account: message.account }) },
    }),
    setBadge(count),
  ])
}

self.addEventListener('push', event => event.waitUntil(show(readPayload(event))))

function windowAccount(client) {
  return new Promise(resolve => {
    const channel = new self.MessageChannel()
    const finish = account => { self.clearTimeout(timeout); channel.port1.close(); resolve(account) }
    const timeout = self.setTimeout(() => finish(undefined), 300)
    channel.port1.onmessage = event => finish(event.data)
    try { client.postMessage({ type: 'which-account' }, [channel.port2]) } catch { finish(undefined) }
  })
}

async function openApp(path, account) {
  const windows = (await self.clients.matchAll({ type: 'window', includeUncontrolled: true }))
    .filter(client => new URL(client.url).origin === self.location.origin)
  const accounts = account ? await Promise.all(windows.map(windowAccount)) : []
  const open = account ? windows[accounts.indexOf(account)] : windows[0]
  if (open) {
    // The app routes in place, so an open draft is not lost to a reload.
    try {
      open.postMessage({ type: 'open-url', url: path, ...(account && { account }) })
      await open.focus()
      return
    } catch { /* The window closed after answering. */ }
  }
  const url = new URL(path, self.location.origin)
  if (account) url.searchParams.set('account', account)
  await self.clients.openWindow(url.pathname + url.search + url.hash)
}

self.addEventListener('notificationclick', event => {
  event.notification.close()
  const data = event.notification.data
  event.waitUntil(openApp(safePath(data?.url), typeof data?.account === 'string' ? data.account : undefined))
})
