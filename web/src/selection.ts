import { useSyncExternalStore } from 'react'

// Which list row the keyboard acts on. One selection for the whole window, like the store.
let selected: string | undefined
const listeners = new Set<() => void>()

export function select(id: string | undefined) {
  if (selected === id) return
  selected = id
  for (const listener of listeners) listener()
}

export const selectedId = () => selected

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

export function useIsSelected(id: string) {
  return useSyncExternalStore(subscribe, () => selected === id)
}
