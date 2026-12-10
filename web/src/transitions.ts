const phone = '(width < 768px)'
const calm = '(prefers-reduced-motion: no-preference)'
const tabRoots = new Set(['/', '/projects', '/issues', '/bots'])

// The browser's own back gesture and our custom edge-swipe already animate, so only in-app navigation gets a view transition.
let nativePopUntil = 0
let appBackUntil = 0
let skipUntil = 0
if (typeof window !== 'undefined') {
  window.addEventListener('popstate', () => {
    const now = performance.now()
    if (now > appBackUntil && now > skipUntil) nativePopUntil = now + 400
  })
}

export function markAppBack() {
  appBackUntil = performance.now() + 400
}

export function skipNextTransition() {
  skipUntil = performance.now() + 400
}

const normalize = (pathname: string) => pathname.replace(/\/+$/, '') || '/'

export function isTabRoot(pathname: string): boolean {
  return tabRoots.has(normalize(pathname))
}

export function routeDepth(pathname: string): number {
  const path = normalize(pathname)
  if (tabRoots.has(path)) return 0
  const parts = path.split('/').filter(Boolean)
  if (parts[0] === 'issue') return 1
  if (parts[0] === 'search') return 1
  if (parts[0] === 'settings') return parts.length // /settings=1, /settings/projects=2, /settings/projects/$id=3
  if (parts[0] === 'projects') return parts.length - 1 // /projects/$id=1, /projects/$id/settings=2
  if (parts[0] === 'bots') return parts.length - 1 // /bots/$id=1, /bots/new=1
  return parts.length
}

type TransitionLocation = { pathname: string; state?: { __TSR_index?: number } }
export type TransitionChange = { fromLocation?: TransitionLocation; toLocation?: TransitionLocation; pathChanged: boolean }

export function animates(pathChanged: boolean, now = performance.now()) {
  return pathChanged && now > nativePopUntil && now > skipUntil && matchMedia(`${phone} and ${calm}`).matches
}

export function transitionTypes(change: TransitionChange, now = performance.now()): string[] | false {
  if (!animates(change.pathChanged, now)) return false
  const from = change.fromLocation?.pathname
  const to = change.toLocation?.pathname
  if (!from || !to) return ['tab']
  if (isTabRoot(from) && isTabRoot(to)) return ['tab']
  const fromIndex = change.fromLocation?.state?.__TSR_index
  const toIndex = change.toLocation?.state?.__TSR_index
  if (now <= appBackUntil || (fromIndex !== undefined && toIndex !== undefined && toIndex < fromIndex) || routeDepth(to) < routeDepth(from)) {
    return ['back']
  }
  return ['forward']
}

// Decided per navigation, so sheets (same path) and rotation or setting changes are covered.
export function viewTransition(): boolean | { types: (change: TransitionChange) => string[] | false } {
  if (typeof CSS === 'undefined' || !CSS.supports('selector(:active-view-transition-type(a))')) return matchMedia(`${phone} and ${calm}`).matches
  return { types: change => transitionTypes(change) }
}

// Only one title may carry the shared name at a time, or the browser skips the transition.
export function nameTitleRow(id: string) {
  for (const row of document.querySelectorAll('.issue-row[data-vt]')) {
    if (row instanceof HTMLElement && row.dataset.issueId !== id) delete row.dataset.vt
  }
  for (const row of document.querySelectorAll(`.issue-row[data-issue-id="${CSS.escape(id)}"]`)) {
    if (row instanceof HTMLElement) row.dataset.vt = ''
  }
}
