import { useEffect } from 'react'

const key = 'my-ticket:recent-issues'
const limit = 8

// Per-device convenience only: storage can be blocked or empty, and nothing depends on it.
export function readRecent(): string[] {
  try {
    const value: unknown = JSON.parse(localStorage.getItem(key) ?? '[]')
    return Array.isArray(value) ? value.filter((id): id is string => typeof id === 'string').slice(0, limit) : []
  } catch {
    return []
  }
}

export function pushRecent(id: string) {
  try {
    localStorage.setItem(key, JSON.stringify([id, ...readRecent().filter(other => other !== id)].slice(0, limit)))
  } catch {
    // Remembering is optional.
  }
}

// Logging out leaves nothing on the device that says which issues were opened.
export function clearRecent() {
  try {
    localStorage.removeItem(key)
  } catch {
    // Nothing was stored that could be removed.
  }
}

export function useRecordRecent(id: string | undefined) {
  useEffect(() => {
    if (id !== undefined) pushRecent(id)
  }, [id])
}
