import { useSyncExternalStore } from 'react'

// The account this browser acts for. Every request names it, because a browser that has
// logged in to two accounts holds a session cookie for each (SPEC §13.1).
const accountKey = 'mt.account'
export const accountHeader = 'X-MT-Account'

export function currentAccount(): string | undefined {
  try {
    return localStorage.getItem(accountKey) ?? undefined
  } catch {
    return undefined
  }
}

export function setCurrentAccount(id: string) {
  try {
    localStorage.setItem(accountKey, id)
  } catch {
    // Without storage the only session cookie still picks the account.
  }
}

export function accountHeaders(): Record<string, string> {
  const id = currentAccount()
  return id ? { [accountHeader]: id } : {}
}

// WebSockets and <img> cannot send headers, so they name the account in the query.
export function withAccount(path: string): string {
  const id = currentAccount()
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

export async function loadMe(): Promise<Me | undefined> {
  const response = await fetch('/api/me', { cache: 'no-store', headers: accountHeaders(), signal: AbortSignal.timeout(15_000) })
  if (!response.ok) throw new Error(`HTTP ${response.status}`)
  const me = readMe(await response.json())
  if (!me) throw new Error('Invalid account')
  // A browser that upgraded from 0.1.0 learns its account here, from the one cookie it has.
  if (currentAccount() === undefined) setCurrentAccount(me.id)
  meStore.set(me)
  return me
}

const isObject = (value: unknown): value is Record<string, unknown> => typeof value === 'object' && value !== null && !Array.isArray(value)

// GET /api/accounts, the admin's list (SPEC §13.1).
export type Account = { id: string; login: string | null; name: string; admin: boolean; disabled: boolean }
export type Invite = { id: string; expires_at: string }
export type AccountList = { accounts: Account[]; invites: Invite[] }

export function readAccounts(data: unknown): AccountList {
  if (!isObject(data) || !Array.isArray(data.accounts) || !Array.isArray(data.invites)) throw new Error('Invalid accounts')
  return {
    accounts: data.accounts.filter(isObject).map(item => ({
      id: String(item.id), login: typeof item.login === 'string' ? item.login : null, name: String(item.name),
      admin: item.admin === true, disabled: item.disabled === true,
    })),
    invites: data.invites.filter(isObject).map(item => ({ id: String(item.id), expires_at: String(item.expires_at) })),
  }
}

const day = 24 * 60 * 60 * 1000

// "6일 뒤 만료" counts whole days left, so a fresh 7-day link reads 6; within a day it is "오늘 만료".
export function inviteExpiry(expiresAt: string, now: number): string {
  const left = Math.floor((Date.parse(expiresAt) - now) / day)
  return `${left >= 1 ? `${left}일 뒤 만료` : '오늘 만료'} · 한 번만 쓸 수 있습니다`
}

