import { useSyncExternalStore } from 'react'

export const accountKey = 'mt.account'
export const accountHeader = 'X-MT-Account'

// A document never changes accounts. Old async handlers cannot pick up a new workspace's session.
let account: string | undefined
export const currentAccount = () => account

export function pinAccount(id: string) {
  if (account !== undefined && account !== id) throw new Error('Account already selected')
  account = id
}

export function accountHeaders(id = currentAccount()): Record<string, string> {
  return id ? { [accountHeader]: id } : {}
}

// WebSockets and <img> cannot send headers, so they name the account in the query.
export function withAccount(path: string, id = currentAccount()): string {
  if (!id) return path
  return `${path}${path.includes('?') ? '&' : '?'}account=${encodeURIComponent(id)}`
}

export type Me = { id: string; login: string | null; name: string; admin: boolean; inbox: number }

export function readMe(data: unknown): Me | undefined {
  if (typeof data !== 'object' || data === null) return undefined
  const value = data as Record<string, unknown>
  if (typeof value.id !== 'string' || typeof value.name !== 'string' || typeof value.admin !== 'boolean') return undefined
  if (value.login !== null && typeof value.login !== 'string') return undefined
  return { id: value.id, login: value.login, name: value.name, admin: value.admin, inbox: typeof value.inbox === 'number' ? value.inbox : 0 }
}

// GET /api/me, kept for the screens that need the login and the admin flag. Its rows are not synced.
class MeStore {
  private me: Me | undefined
  private listeners = new Set<() => void>()
  get = () => this.me
  subscribe = (listener: () => void) => {
    this.listeners.add(listener)
    return () => { this.listeners.delete(listener) }
  }
  set(me: Me | undefined) {
    this.me = me
    for (const listener of this.listeners) listener()
  }
}

export const meStore = new MeStore()

export function useMe(): Me | undefined {
  return useSyncExternalStore(meStore.subscribe, meStore.get, meStore.get)
}

// null means the session ended, while a network failure must leave the workspace alone.
export async function readSession(id = currentAccount()): Promise<Me | null> {
  const response = await fetch('/api/me', { cache: 'no-store', headers: accountHeaders(id), signal: AbortSignal.timeout(15_000) })
  if (response.status === 401) return null
  if (!response.ok) throw new Error(`HTTP ${response.status}`)
  const me = readMe(await response.json())
  if (!me || (id && me.id !== id)) throw new Error('Invalid account')
  return me
}
