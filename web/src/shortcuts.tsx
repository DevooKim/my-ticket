import { useEffect, useRef } from 'react'
import { useLocation, useNavigate } from '@tanstack/react-router'
import { shortcutFor } from './keys'
import { select, selectedId } from './selection'

export type PaletteMode = 'root' | 'status' | 'assignee' | 'priority'

const rowSelector = '.issue-row[data-issue-id]'
// Rows of a list that is mounted but hidden (narrow desktop with a detail open) must be skipped.
const visibleRows = () => [...document.querySelectorAll<HTMLElement>(rowSelector)].filter(row => row.getClientRects().length > 0)
const overlayOpen = () => document.querySelector('[role="dialog"]') !== null

type Actions = {
  paletteOpen: boolean
  // The issue the keyboard acts on: the selected row, else the open issue. Undefined if neither exists.
  target: () => string | undefined
  onCreate: () => void
  onPalette: (mode: PaletteMode | undefined) => void
  onHelp: () => void
}

function move(step: 1 | -1) {
  const rows = visibleRows()
  if (!rows.length) return
  const at = rows.findIndex(row => row.dataset.issueId === selectedId())
  const next = rows[at < 0 ? 0 : Math.min(rows.length - 1, Math.max(0, at + step))]
  if (!next?.dataset.issueId) return
  // A button left focused by a closed dialog would otherwise swallow the next Enter.
  if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
  select(next.dataset.issueId)
  next.scrollIntoView({ block: 'nearest' })
}

export function Shortcuts(actions: Actions) {
  const navigate = useNavigate()
  const { pathname } = useLocation()
  // The listener is attached once; it reads the latest props through the ref.
  const latest = useRef({ actions, pathname })
  useEffect(() => { latest.current = { actions, pathname } })
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      const action = shortcutFor(event)
      if (!action) return
      const { actions: now, pathname: path } = latest.current
      if (action === 'palette') {
        event.preventDefault()
        if (now.paletteOpen) now.onPalette(undefined)
        else if (!overlayOpen()) now.onPalette('root')
        return
      }
      if (overlayOpen()) return
      const target = now.target()
      switch (action) {
        case 'create': event.preventDefault(); now.onCreate(); break
        case 'help': event.preventDefault(); now.onHelp(); break
        case 'search': event.preventDefault(); void navigate({ to: '/search' }); break
        case 'status': case 'assignee': case 'priority':
          if (target) { event.preventDefault(); now.onPalette(action) }
          break
        case 'down': case 'up': event.preventDefault(); move(action === 'down' ? 1 : -1); break
        case 'open': {
          const id = selectedId()
          const link = id ? visibleRows().find(row => row.dataset.issueId === id)?.querySelector<HTMLAnchorElement>('a.issue-line') : undefined
          if (link) { event.preventDefault(); link.click() }
          break
        }
        case 'close':
          if (path.startsWith('/issue/')) void navigate({ to: '/issues' })
          else select(undefined)
          break
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [navigate])
  return null
}
