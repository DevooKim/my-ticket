import { useSyncExternalStore } from 'react'
import { accountKey, currentAccount, meStore, pinAccount, readSession, type Me } from './account'
import { committed, result } from './store/cache'

export type Workspace = {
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

export const workspaceColors = ['--workspace-mint', '--workspace-blue', '--workspace-amber', '--workspace-violet', '--workspace-rose', '--workspace-teal'] as const
export const workspaceName = (workspace: Workspace) => workspace.label ?? workspace.name
export const logoutKey = (id: string) => `my-ticket:logged-out:${id}`

async function workspacesDB() {
  const request = indexedDB.open('my-ticket-workspaces', 1)
  request.onupgradeneeded = () => request.result.createObjectStore('workspaces', { keyPath: 'id' })
  return result(request)
}

export async function listWorkspaces(): Promise<Workspace[]> {
  const db = await workspacesDB()
  try {
    const workspaces: Workspace[] = await result(db.transaction('workspaces').objectStore('workspaces').getAll())
    return workspaces.sort((a, b) => b.last_used_at - a.last_used_at)
  } finally { db.close() }
}

async function update(id: string, change: (old: Workspace | undefined, workspaces: Workspace[]) => Workspace | undefined) {
  const db = await workspacesDB()
  try {
    const tx = db.transaction('workspaces', 'readwrite')
    const store = tx.objectStore('workspaces')
    const all = store.getAll() as IDBRequest<Workspace[]>
    all.onsuccess = () => {
      const next = change(all.result.find(workspace => workspace.id === id), all.result)
      if (next) store.put(next)
      else store.delete(id)
    }
    await committed(tx)
  } finally { db.close() }
}

let snapshot: Workspace[] = []
const listeners = new Set<() => void>()
let channel: BroadcastChannel | undefined

async function publish() {
  snapshot = await listWorkspaces()
  for (const listener of listeners) listener()
}

async function publishChange() {
  channel?.postMessage('workspaces')
  await publish()
}

export function useWorkspaces() {
  return useSyncExternalStore(listener => {
    listeners.add(listener)
    return () => { listeners.delete(listener) }
  }, () => snapshot)
}

export function useCurrentWorkspace() {
  return useWorkspaces().find(workspace => workspace.id === currentAccount())
}

export async function saveWorkspace(id: string, label: string, color: string) {
  await update(id, old => old && { ...old, label: label.trim() || undefined, color })
  await publishChange()
}

export async function rememberWorkspace(me: Me) {
  await update(me.id, (old, workspaces) => ({
    ...old, ...me, expired: false, last_used_at: Date.now(),
    color: old?.color ?? workspaceColors.find(color => !workspaces.some(workspace => workspace.color === color)) ?? workspaceColors[workspaces.length % workspaceColors.length] ?? workspaceColors[0],
  }))
  localStorage.removeItem(logoutKey(me.id))
  await publishChange()
}

export function selectWorkspace(id?: string, path = '/') {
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

export async function initializeWorkspace(requested?: string) {
  channel = new BroadcastChannel('my-ticket-workspaces')
  channel.onmessage = () => { void publish().catch(() => {}) }
  await publish()
  const legacy = localStorage.getItem(accountKey) ?? undefined
  const id = requested ?? sessionStorage.getItem(accountKey) ?? snapshot[0]?.id ?? legacy
  if (id) {
    sessionStorage.setItem(accountKey, id)
    pinAccount(id)
  }
  const saved = snapshot.find(workspace => workspace.id === id)
  if (saved) {
    if (!saved.expired) meStore.set(saved)
    await touchWorkspace()
    return saved
  }
  if (id && localStorage.getItem(logoutKey(id))) return
  // An upgraded browser may only have the legacy, unnamed session cookie.
  const me = await readSession(id).catch(() => null)
  if (!me) return
  await rememberWorkspace(me)
  sessionStorage.setItem(accountKey, me.id)
  pinAccount(me.id)
  meStore.set(me)
  return snapshot.find(workspace => workspace.id === me.id)
}

export async function touchWorkspace() {
  const id = currentAccount()
  if (!id) return
  await update(id, old => old && { ...old, last_used_at: Date.now() })
  await publishChange()
}

export async function forgetWorkspace(id: string) {
  await update(id, () => undefined)
  await publishChange()
  await updateBadge()
}

async function updateBadge() {
  const count = (await listWorkspaces()).reduce((sum, workspace) => sum + (workspace.expired ? 0 : workspace.inbox), 0)
  const nav: Navigator & { setAppBadge?: (count: number) => Promise<void>; clearAppBadge?: () => Promise<void> } = navigator
  await (count ? nav.setAppBadge?.(count) : nav.clearAppBadge?.())?.catch(() => {})
}

export async function updateWorkspaceSession(id: string, me: Me | null) {
  await update(id, old => old && (me ? { ...old, ...me, expired: false } : { ...old, expired: true, inbox: 0 }))
}

let refreshing: Promise<void> | undefined

export function refreshWorkspaces() {
  return refreshing ??= (async () => {
    const active = currentAccount()
    await Promise.all((await listWorkspaces()).map(async workspace => {
      try {
        const me = await readSession(workspace.id)
        await updateWorkspaceSession(workspace.id, me)
        if (workspace.id === active) meStore.set(me ?? undefined)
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
