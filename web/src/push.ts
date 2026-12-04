import { useCallback, useEffect, useState } from 'react'
import { api } from './api'
import { currentAccount } from './account'
import { listWorkspaces } from './workspaces'
import { object, type Row } from './store/model'

// Notice kinds that can be pushed, in the order the settings screen lists them (SPEC §11).
export const pushKinds = [
  { kind: 'review', label: '리뷰 요청' },
  { kind: 'question', label: '질문' },
  { kind: 'failed', label: '실패' },
  { kind: 'canceled', label: '실행 취소됨' },
  { kind: 'assigned', label: '할당됨' },
  { kind: 'mention', label: '멘션' },
  { kind: 'added', label: '프로젝트에 추가됨' },
] as const
export type PushKind = (typeof pushKinds)[number]['kind']

// A kind with no stored value is on. The server stores JSON text; an optimistic row carries the boolean itself.
export function pushKindOn(settings: readonly Row[], kind: PushKind): boolean {
  const value = settings.find(setting => setting.key === `push_${kind}`)?.value
  return !(value === false || value === 'false')
}

export function keyBytes(key: string): Uint8Array<ArrayBuffer> {
  const base64 = key.replaceAll('-', '+').replaceAll('_', '/').padEnd(Math.ceil(key.length / 4) * 4, '=')
  return Uint8Array.from(atob(base64), char => char.charCodeAt(0))
}

export type PushState =
  | { kind: 'loading' }
  // No service worker or push support, as in a Safari tab on iPhone before the app is added to the home screen.
  | { kind: 'unsupported' }
  // The server has no VAPID keys.
  | { kind: 'server-off' }
  | { kind: 'denied' }
  | { kind: 'ready'; on: boolean; busy: boolean }

type Page = { enabled: boolean; key: string }

function supported() {
  return 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window
}

// A dev server never registers the worker, so waiting forever would leave the screen loading.
async function registration() {
  const timeout = new Promise<undefined>(resolve => setTimeout(resolve, 4000))
  return Promise.race([navigator.serviceWorker.ready, timeout])
}

function readPage(data: unknown): Page | undefined {
  return object(data) && typeof data.enabled === 'boolean' && typeof data.public_key === 'string' ? { enabled: data.enabled, key: data.public_key } : undefined
}

async function inspect(): Promise<{ state: PushState; key: string }> {
  if (!supported()) return { state: { kind: 'unsupported' }, key: '' }
  const worker = await registration()
  if (!worker) return { state: { kind: 'unsupported' }, key: '' }
  const page = readPage(await api('GET', '/api/push'))
  if (!page) throw new Error('Invalid push response')
  if (!page.enabled) return { state: { kind: 'server-off' }, key: '' }
  if (Notification.permission === 'denied') return { state: { kind: 'denied' }, key: page.key }
  const subscription = await worker.pushManager.getSubscription()
  const status = subscription ? await api('POST', '/api/push/status', { endpoint: subscription.endpoint }) : undefined
  return { state: { kind: 'ready', on: object(status) && status.subscribed === true, busy: false }, key: page.key }
}

// The permission prompt only opens from a tap on the switch, never on load (iOS refuses a prompt without a gesture).
export function usePush() {
  const [state, setState] = useState<PushState>({ kind: 'loading' })
  const [key, setKey] = useState('')
  useEffect(() => {
    let live = true
    inspect().then(result => {
      if (!live) return
      setState(result.state)
      setKey(result.key)
    }, () => {
      // Offline or a server error: the screen cannot tell, so it behaves as unavailable.
      if (live) setState({ kind: 'unsupported' })
    })
    return () => { live = false }
  }, [])

  const busy = useCallback((value: boolean) => setState(current => current.kind === 'ready' ? { ...current, busy: value } : current), [])

  // Both actions resolve to false when they fail, so the caller can say so.
  const enable = useCallback(async () => {
    // The first await is the prompt itself, so the tap still counts as the user gesture.
    const permission = await Notification.requestPermission()
    if (permission === 'denied') { setState({ kind: 'denied' }); return true }
    if (permission !== 'granted') return true
    busy(true)
    try {
      const worker = await registration()
      if (!worker) throw new Error('No service worker')
      const subscription = await worker.pushManager.getSubscription() ?? await worker.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: keyBytes(key) })
      const { endpoint, keys } = subscription.toJSON()
      if (!endpoint || !keys?.p256dh || !keys.auth) throw new Error('Incomplete subscription')
      await api('POST', '/api/push/subscribe', { endpoint, p256dh: keys.p256dh, auth: keys.auth })
      setState({ kind: 'ready', on: true, busy: false })
      return true
    } catch {
      setState({ kind: 'ready', on: false, busy: false })
      return false
    }
  }, [busy, key])

  const disable = useCallback(async () => {
    busy(true)
    try {
      const worker = await registration()
      const subscription = await worker?.pushManager.getSubscription()
      if (subscription) {
        // Tell the server first: a failed unsubscribe in the browser must not leave the server sending.
        await api('POST', '/api/push/unsubscribe', { endpoint: subscription.endpoint })
        if (!(await listWorkspaces()).some(workspace => workspace.id !== currentAccount())) await subscription.unsubscribe()
      }
      setState({ kind: 'ready', on: false, busy: false })
      return true
    } catch {
      busy(false)
      return false
    }
  }, [busy])

  return { state, enable, disable }
}

type Subscription = { endpoint: string; unsubscribe: () => Promise<boolean> }
export type PushWorker = { pushManager: { getSubscription: () => Promise<Subscription | null> } }

// Ends this device's push subscription before a logout. After the session is gone the server can no longer be asked,
// and a subscription left behind would keep showing issue titles on a device nobody is signed in on.
export async function dropSubscription(worker: PushWorker | undefined, call: typeof api = api, shared = false): Promise<boolean> {
  try {
    const subscription = await worker?.pushManager.getSubscription()
    if (!subscription) return true
    // Server first, as in disable(): once it has forgotten the endpoint nothing is sent, whatever the browser does next.
    await call('POST', '/api/push/unsubscribe', { endpoint: subscription.endpoint })
    if (!shared) await subscription.unsubscribe().catch(() => false)
    return true
  } catch {
    return false
  }
}

// A page without a worker (dev server, unsupported browser) has no subscription, and must not wait for one.
export async function leavePush(): Promise<boolean> {
  if (!supported()) return true
  try {
    const shared = (await listWorkspaces()).some(workspace => workspace.id !== currentAccount())
    return await dropSubscription(await navigator.serviceWorker.getRegistration(), api, shared)
  } catch {
    return false
  }
}

// A worker can restart at any time, so ask the live document which account it serves.
export function watchOpenUrl(account: () => string | undefined, go: (path: string) => void) {
  if (!('serviceWorker' in navigator)) return
  navigator.serviceWorker.addEventListener('message', event => {
    const data: unknown = event.data
    if (!object(data)) return
    if (data.type === 'which-account') event.ports[0]?.postMessage(account())
    if (data.type === 'open-url' && (data.account === undefined || data.account === account()) &&
      typeof data.url === 'string' && data.url.startsWith('/') && new URL(data.url, location.href).origin === location.origin) go(data.url)
  })
}
