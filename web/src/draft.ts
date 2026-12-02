import { useCallback, useRef } from 'react'

// After a save lands, empty the field only if the person has not typed more since it was sent.
export function clearIfSent<T, E>(sent: T, empty: E) {
  return (current: T | E): T | E => current === sent ? empty : current
}

// Lets one save run at a time, so a second Enter while the store is writing does not send the text twice.
export function useSaving() {
  const busy = useRef(false)
  return useCallback(async (save: () => Promise<boolean>) => {
    if (busy.current) return false
    busy.current = true
    try {
      return await save()
    } finally {
      busy.current = false
    }
  }, [])
}
