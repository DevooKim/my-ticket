const phone = '(width < 768px)'
const calm = '(prefers-reduced-motion: no-preference)'

// The browser's own back gesture already animates, so only in-app navigation gets a view transition.
let nativePopUntil = 0
let appBack = false
if (typeof window !== 'undefined') {
  window.addEventListener('popstate', () => {
    if (!appBack) nativePopUntil = performance.now() + 400
    appBack = false
  })
}
export function markAppBack() {
  appBack = true
}

export function animates(pathChanged: boolean, now = performance.now()) {
  return pathChanged && now > nativePopUntil && matchMedia(`${phone} and ${calm}`).matches
}

// Decided per navigation, so sheets (same path) and rotation or setting changes are covered.
export function viewTransition(): boolean | { types: (change: { pathChanged: boolean }) => string[] | false } {
  if (typeof CSS === 'undefined' || !CSS.supports('selector(:active-view-transition-type(a))')) return matchMedia(`${phone} and ${calm}`).matches
  return { types: ({ pathChanged }) => animates(pathChanged) ? ['page'] : false }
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
