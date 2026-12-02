import { useCallback, useEffect, useId, useRef } from 'react'
import { useRouter } from '@tanstack/react-router'

// An open sheet owns one history entry, so the browser back button (or the iOS back gesture) closes it before leaving the page.
type Entry = { state: { __TSR_index?: number; sheet?: string } }

export const entryIndex = (location: Entry) => location.state.__TSR_index ?? 0
export const entrySheet = (location: Entry) => location.state.sheet

// A sheet closes when history moves below the entry it pushed. Nested sheets push higher entries, so a parent stays open.
export const poppedBelow = (location: Entry, own: number) => entryIndex(location) < own

// Closing from the UI removes the entry only when it is still the top one; after a navigation it is buried and must stay.
export const ownsTop = (location: Entry, id: string, own: number) => entrySheet(location) === id && entryIndex(location) === own

export function useSheetHistory(open: boolean, close: () => void) {
  const history = useRouter().history
  const id = useId()
  const closeRef = useRef(close)
  useEffect(() => { closeRef.current = close })
  useEffect(() => {
    if (!open) return
    history.push(history.location.href, { sheet: id })
    const own = entryIndex(history.location)
    const stop = history.subscribe(({ location }) => { if (poppedBelow(location, own)) closeRef.current() })
    return () => {
      stop()
      if (ownsTop(history.location, id, own)) history.back()
    }
  }, [open, history, id])
}

// Navigating while a sheet is open would bury its entry, so wait until it has been popped.
export function useAfterSheets() {
  const history = useRouter().history
  return useCallback(() => new Promise<void>(resolve => {
    if (entrySheet(history.location) === undefined) { resolve(); return }
    const done = () => { stop(); window.clearTimeout(timer); resolve() }
    const stop = history.subscribe(({ location }) => { if (entrySheet(location) === undefined) done() })
    const timer = window.setTimeout(done, 500)
  }), [history])
}
