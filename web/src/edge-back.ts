import { useEffect, useRef, type RefObject } from 'react'
import { phoneQuery } from './issue-ui'
import { isTabRoot, skipNextTransition } from './transitions'

export const EDGE_WIDTH = 28
const INTERACTIVE_EDGE = 14
const SNAP_MS = 190

type EdgeTarget = {
  closest: (selector: string) => unknown
  parentElement: EdgeTarget | null
  scrollWidth?: number
  clientWidth?: number
  scrollLeft?: number
}

type StartCheck = {
  x: number
  pathname: string
  hasOpenPopup: boolean
  target: EventTarget | EdgeTarget | null
}

function asEdgeTarget(target: EventTarget | EdgeTarget | null): EdgeTarget | null {
  if (!target || typeof target !== 'object' || !('closest' in target) || typeof target.closest !== 'function') return null
  return target as EdgeTarget
}

function isHorizontallyScrollable(node: EdgeTarget | null): boolean {
  let current = node
  while (current) {
    if (typeof current.scrollWidth === 'number' && typeof current.clientWidth === 'number' && typeof current.scrollLeft === 'number') {
      if (current.scrollWidth > current.clientWidth + 1 && current.scrollLeft > 0) return true
    }
    current = current.parentElement
  }
  return false
}

export function canStartEdgeBack({ x, pathname, hasOpenPopup, target }: StartCheck): boolean {
  if (isTabRoot(pathname) || hasOpenPopup) return false
  if (x < 0 || x > EDGE_WIDTH) return false
  const element = asEdgeTarget(target)
  if (element) {
    if (element.closest('input, textarea, select, [contenteditable="true"]')) return false
    if (x > INTERACTIVE_EDGE && element.closest('a, button, label, [role="button"]')) return false
    if (isHorizontallyScrollable(element)) return false
  }
  return true
}

export function shouldCommitEdgeBack(dx: number, velocity: number, width: number): boolean {
  const distanceThreshold = Math.min(width * 0.3, 110)
  return dx >= distanceThreshold || (dx >= 32 && velocity >= 0.45)
}

function hasOpenPopup(): boolean {
  return document.querySelector('[data-popup-open], [role="dialog"], [role="alertdialog"]') !== null
}

function clearEdge(el: HTMLElement | null) {
  if (!el) return
  delete el.dataset.edgeBack
  el.style.removeProperty('--edge-x')
  el.style.removeProperty('--edge-progress')
}

export function useEdgeBack(pathname: string, targetRef: RefObject<HTMLElement | null>, onBack: () => void) {
  const onBackRef = useRef(onBack)
  useEffect(() => { onBackRef.current = onBack })

  useEffect(() => {
    if (typeof window === 'undefined' || isTabRoot(pathname)) return
    const targetEl = targetRef.current
    let phase: 'idle' | 'armed' | 'dragging' = 'idle'
    let startX = 0
    let startY = 0
    let lastX = 0
    let lastTime = 0
    let velocity = 0
    let timer: number | undefined

    const cancelTimer = () => {
      if (timer !== undefined) {
        window.clearTimeout(timer)
        timer = undefined
      }
    }

    const onTouchStart = (event: TouchEvent) => {
      if (!matchMedia(phoneQuery).matches || event.touches.length !== 1) return
      const touch = event.touches[0]
      if (!touch || !canStartEdgeBack({ x: touch.clientX, pathname, hasOpenPopup: hasOpenPopup(), target: event.target })) return
      cancelTimer()
      clearEdge(targetRef.current)
      // Block iOS Safari's native edge-swipe snapshot so our interactive drag drives the transition.
      if (event.cancelable) event.preventDefault()
      phase = 'armed'
      startX = touch.clientX
      startY = touch.clientY
      lastX = startX
      lastTime = performance.now()
      velocity = 0
    }

    const onTouchMove = (event: TouchEvent) => {
      if (phase === 'idle' || event.touches.length !== 1) return
      const touch = event.touches[0]
      if (!touch) return
      const dx = touch.clientX - startX
      const dy = touch.clientY - startY
      const el = targetRef.current
      if (!el) return

      if (phase === 'armed') {
        if (Math.abs(dy) > 10 && Math.abs(dy) > Math.abs(dx)) {
          phase = 'idle'
          return
        }
        if (dx <= 6 || dx < Math.abs(dy) * 1.15) return
        phase = 'dragging'
        el.dataset.edgeBack = 'dragging'
      }

      if (event.cancelable) event.preventDefault()
      const width = Math.max(window.innerWidth, 1)
      const clamped = Math.max(0, Math.min(width, dx))
      const now = performance.now()
      const dt = now - lastTime
      if (dt > 0) velocity = (touch.clientX - lastX) / dt
      lastX = touch.clientX
      lastTime = now
      el.style.setProperty('--edge-x', `${clamped}px`)
      el.style.setProperty('--edge-progress', (clamped / width).toFixed(4))
    }

    const finish = (cancelled: boolean) => {
      if (phase !== 'dragging') {
        phase = 'idle'
        return
      }
      phase = 'idle'
      const el = targetRef.current
      if (!el) return
      const width = Math.max(window.innerWidth, 1)
      const dx = Math.max(0, lastX - startX)
      const reduced = matchMedia('(prefers-reduced-motion: reduce)').matches
      const duration = reduced ? 0 : SNAP_MS

      if (!cancelled && shouldCommitEdgeBack(dx, velocity, width)) {
        el.dataset.edgeBack = 'leaving'
        el.style.setProperty('--edge-x', `${width}px`)
        el.style.setProperty('--edge-progress', '1')
        timer = window.setTimeout(() => {
          timer = undefined
          skipNextTransition()
          onBackRef.current()
          clearEdge(el)
        }, duration)
      } else {
        el.dataset.edgeBack = 'returning'
        el.style.setProperty('--edge-x', '0px')
        el.style.setProperty('--edge-progress', '0')
        timer = window.setTimeout(() => {
          timer = undefined
          clearEdge(el)
        }, duration)
      }
    }

    const onTouchEnd = () => finish(false)
    const onTouchCancel = () => finish(true)

    window.addEventListener('touchstart', onTouchStart, { passive: false })
    window.addEventListener('touchmove', onTouchMove, { passive: false })
    window.addEventListener('touchend', onTouchEnd, { passive: true })
    window.addEventListener('touchcancel', onTouchCancel, { passive: true })
    return () => {
      cancelTimer()
      clearEdge(targetEl)
      window.removeEventListener('touchstart', onTouchStart)
      window.removeEventListener('touchmove', onTouchMove)
      window.removeEventListener('touchend', onTouchEnd)
      window.removeEventListener('touchcancel', onTouchCancel)
    }
  }, [pathname, targetRef])
}
