import { useSyncExternalStore } from 'react'
import { accountKey, currentAccount, meStore, pinAccount, readSession, type Me } from './account'
import { committed, result } from './store/cache'

export type Profile = {
  id: string
  login: string | null
  name: string
  label?: string
  color: string
  admin: boolean
  last_used_at: number
  expired: boolean
  inbox: number
}

export const profileColors = ['--profile-mint', '--profile-blue', '--profile-amber', '--profile-violet', '--profile-rose', '--profile-teal'] as const
export const profileName = (profile: Profile) => profile.label ?? profile.name
export const logoutKey = (id: string) => `my-ticket:logged-out:${id}`

async function profilesDB() {
  const request = indexedDB.open('my-ticket-profiles', 1)
  request.onupgradeneeded = () => request.result.createObjectStore('profiles', { keyPath: 'id' })
  return result(request)
}

export async function listProfiles(): Promise<Profile[]> {
  const db = await profilesDB()
  try {
    const profiles: Profile[] = await result(db.transaction('profiles').objectStore('profiles').getAll())
    return profiles.sort((a, b) => b.last_used_at - a.last_used_at)
  } finally { db.close() }
}

async function update(id: string, change: (old: Profile | undefined, profiles: Profile[]) => Profile | undefined) {
  const db = await profilesDB()
  try {
    const tx = db.transaction('profiles', 'readwrite')
    const store = tx.objectStore('profiles')
    const all = store.getAll() as IDBRequest<Profile[]>
    all.onsuccess = () => {
      const next = change(all.result.find(profile => profile.id === id), all.result)
      if (next) store.put(next)
      else store.delete(id)
    }
    await committed(tx)
  } finally { db.close() }
}

let snapshot: Profile[] = []
const listeners = new Set<() => void>()
let channel: BroadcastChannel | undefined

async function publish() {
  snapshot = await listProfiles()
  for (const listener of listeners) listener()
}

async function publishChange() {
  channel?.postMessage('profiles')
  await publish()
}

export function useProfiles() {
  return useSyncExternalStore(listener => {
    listeners.add(listener)
    return () => { listeners.delete(listener) }
  }, () => snapshot)
}

export function useCurrentProfile() {
  return useProfiles().find(profile => profile.id === currentAccount())
}

export async function saveProfile(id: string, label: string, color: string) {
  await update(id, old => old && { ...old, label: label.trim() || undefined, color })
  await publishChange()
}

export async function rememberProfile(me: Me) {
  await update(me.id, (old, profiles) => ({
    ...old, ...me, expired: false, last_used_at: Date.now(),
    color: old?.color ?? profileColors.find(color => !profiles.some(profile => profile.color === color)) ?? profileColors[profiles.length % profileColors.length] ?? profileColors[0],
  }))
  localStorage.removeItem(logoutKey(me.id))
  await publishChange()
}

export function selectProfile(id?: string, path = '/') {
  if (id) sessionStorage.setItem(accountKey, id)
  else sessionStorage.removeItem(accountKey)
  location.replace(path)
}

export function takeAccountQuery() {
  const url = new URL(location.href)
  const requested = url.searchParams.get('account') || undefined
  if (url.searchParams.has('account')) {
    url.searchParams.delete('account')
    history.replaceState(history.state, '', url)
  }
  return requested
}

export async function initializeProfile(requested?: string) {
  channel = new BroadcastChannel('my-ticket-profiles')
  channel.onmessage = () => { void publish().catch(() => {}) }
  await publish()
  const legacy = localStorage.getItem(accountKey) ?? undefined
  const id = requested ?? sessionStorage.getItem(accountKey) ?? snapshot[0]?.id ?? legacy
  if (id) {
    sessionStorage.setItem(accountKey, id)
    pinAccount(id)
  }
  const saved = snapshot.find(profile => profile.id === id)
  if (saved) {
    if (!saved.expired) meStore.set(saved)
    await touchProfile()
    return saved
  }
  if (id && localStorage.getItem(logoutKey(id))) return
  // An upgraded browser may only have the legacy, unnamed session cookie.
  const me = await readSession(id).catch(() => null)
  if (!me) return
  await rememberProfile(me)
  sessionStorage.setItem(accountKey, me.id)
  pinAccount(me.id)
  meStore.set(me)
  return snapshot.find(profile => profile.id === me.id)
}

export async function touchProfile() {
  const id = currentAccount()
  if (!id) return
  await update(id, old => old && { ...old, last_used_at: Date.now() })
  await publishChange()
}

export async function forgetProfile(id: string) {
  await update(id, () => undefined)
  await publishChange()
  await updateBadge()
}

async function updateBadge() {
  const count = (await listProfiles()).reduce((sum, profile) => sum + (profile.expired ? 0 : profile.inbox), 0)
  const nav: Navigator & { setAppBadge?: (count: number) => Promise<void>; clearAppBadge?: () => Promise<void> } = navigator
  await (count ? nav.setAppBadge?.(count) : nav.clearAppBadge?.())?.catch(() => {})
}

export async function updateProfileSession(id: string, me: Me | null) {
  await update(id, old => old && (me ? { ...old, ...me, expired: false } : { ...old, expired: true, inbox: 0 }))
}

let refreshing: Promise<void> | undefined

export function refreshProfiles() {
  return refreshing ??= (async () => {
    const active = currentAccount()
    await Promise.all((await listProfiles()).map(async profile => {
      try {
        const me = await readSession(profile.id)
        await updateProfileSession(profile.id, me)
        if (profile.id === active) meStore.set(me ?? undefined)
      } catch { /* Keep the last known state when offline. */ }
    }))
    await publishChange()
    await updateBadge()
  })().finally(() => { refreshing = undefined })
}

export async function updateInbox(id: string, inbox: number) {
  await update(id, old => old && !old.expired ? { ...old, inbox } : old)
  await updateBadge()
}
