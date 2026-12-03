import { useEffect } from 'react'
import { currentAccount } from './account'

const key = (account: string) => `my-ticket:recent-issues:${account}`
const limit = 8

// Per-device convenience only: storage can be blocked or empty, and nothing depends on it.
export function readRecent(account = currentAccount()): string[] {
  if (!account) return []
  try {
    const value: unknown = JSON.parse(localStorage.getItem(key(account)) ?? '[]')
    return Array.isArray(value) ? value.filter((id): id is string => typeof id === 'string').slice(0, limit) : []
  } catch {
    return []
  }
}

export function pushRecent(id: string, account = currentAccount()) {
  if (!account) return
  try {
    localStorage.setItem(key(account), JSON.stringify([id, ...readRecent(account).filter(other => other !== id)].slice(0, limit)))
  } catch {
    // Remembering is optional.
  }
}

// Logging out leaves nothing on the device that says which issues were opened.
export function clearRecent(account = currentAccount()) {
  if (!account) return
  try {
    localStorage.removeItem(key(account))
  } catch {
    // Nothing was stored that could be removed.
  }
}

export function useRecordRecent(id: string | undefined) {
  useEffect(() => {
    if (id !== undefined) pushRecent(id)
  }, [id])
}
