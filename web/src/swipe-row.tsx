import { useCallback, useEffect, useRef, type PointerEvent, type ReactNode, type RefObject } from 'react'
import { clampOffset, commitDistance, edge, lockAxis, swipeOutcome, type Side } from './swipe'

export type SwipeAction = { label: string; icon: ReactNode; tone?: 'done'; run: () => void }
type Actions = Partial<Record<Side, SwipeAction>>

type Drag = { id: number; x: number; y: number; axis: 'x' | undefined; lastX: number; lastT: number; velocity: number; width: number }

const settle = 170
const reduced = () => matchMedia('(prefers-reduced-motion: reduce)').matches

// Touch-only horizontal swipe on a row. Give the row `ref` and spread `bind` on it, put `reveal` inside it before the content,
// and wrap the content in an element with class `swipe-surface`. Vertical drags are left to native scrolling
// (the row sets touch-action: pan-y), and the row follows the finger through a CSS variable, not React state.
export function useSwipe<T extends HTMLElement>(ref: RefObject<T | null>, actions: Actions) {
  const drag = useRef<Drag>(undefined)
  const latest = useRef(actions)
  const quiet = useRef(0)
  const timer = useRef(0)
  useEffect(() => {
    latest.current = actions
  })
  useEffect(() => () => window.clearTimeout(timer.current), [])

  const move = (element: HTMLElement, x: number) => element.style.setProperty('--swipe-x', `${x}px`)
  const finish = useCallback((element: HTMLElement) => {
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => {
      delete element.dataset.swiping
      delete element.dataset.swipe
      delete element.dataset.armed
    }, reduced() ? 0 : settle)
  }, [])

  const onPointerDown = useCallback((event: PointerEvent<T>) => {
    const element = ref.current
    const { right, left } = latest.current
    if (!element || event.pointerType !== 'touch' || !event.isPrimary || (!right && !left) || event.clientX < edge) return
    drag.current = { id: event.pointerId, x: event.clientX, y: event.clientY, axis: undefined, lastX: event.clientX, lastT: event.timeStamp, velocity: 0, width: element.offsetWidth }
  }, [ref])

  const onPointerMove = useCallback((event: PointerEvent<T>) => {
    const element = ref.current
    const current = drag.current
    if (!element || !current || current.id !== event.pointerId) return
    const dx = event.clientX - current.x
    if (!current.axis) {
      const axis = lockAxis(dx, event.clientY - current.y)
      if (axis === 'y') { drag.current = undefined; return }
      if (!axis) return
      current.axis = axis
      window.clearTimeout(timer.current)
      element.setPointerCapture(event.pointerId)
      element.dataset.swiping = ''
    }
    const { right, left } = latest.current
    const offset = clampOffset(dx, current.width, { right: !!right, left: !!left })
    const elapsed = event.timeStamp - current.lastT
    if (elapsed > 0) current.velocity = 0.7 * current.velocity + 0.3 * ((event.clientX - current.lastX) / elapsed)
    current.lastX = event.clientX
    current.lastT = event.timeStamp
    move(element, offset)
    if (offset === 0) { delete element.dataset.swipe; delete element.dataset.armed; return }
    element.dataset.swipe = offset > 0 ? 'right' : 'left'
    if (Math.abs(offset) >= commitDistance(current.width)) element.dataset.armed = ''
    else delete element.dataset.armed
  }, [ref])

  const release = useCallback((event: PointerEvent<T>, cancelled: boolean) => {
    const element = ref.current
    const current = drag.current
    if (!element || !current || current.id !== event.pointerId) return
    drag.current = undefined
    if (current.axis !== 'x') return
    // The click that ends a drag must not open the row or a control inside it.
    quiet.current = event.timeStamp
    delete element.dataset.swiping
    const dx = event.clientX - current.x
    const side = cancelled ? undefined : swipeOutcome(clampOffset(dx, current.width, { right: !!latest.current.right, left: !!latest.current.left }), current.velocity, current.width)
    const action = side && latest.current[side]
    if (!action || !side) {
      move(element, 0)
      finish(element)
      return
    }
    const run = () => {
      action.run()
      // The row may stay in the list (e.g. grouped by project), so bring it back instead of leaving it off screen.
      element.dataset.swiping = ''
      move(element, 0)
      requestAnimationFrame(() => finish(element))
    }
    if (reduced()) { run(); return }
    move(element, side === 'right' ? current.width : -current.width)
    timer.current = window.setTimeout(run, settle)
  }, [finish, ref])

  const onClickCapture = useCallback((event: React.MouseEvent<T>) => {
    if (quiet.current && performance.now() - quiet.current < 400) {
      event.preventDefault()
      event.stopPropagation()
    }
  }, [])

  const bind = {
    onPointerDown,
    onPointerMove,
    onPointerUp: (event: PointerEvent<T>) => release(event, false),
    onPointerCancel: (event: PointerEvent<T>) => release(event, true),
    onClickCapture,
  }
  const reveal = <>
    {actions.right && <SwipeReveal side="right" action={actions.right} />}
    {actions.left && <SwipeReveal side="left" action={actions.left} />}
  </>
  return { bind, reveal }
}

function SwipeReveal({ side, action }: { side: Side; action: SwipeAction }) {
  return <div className="swipe-reveal" data-side={side} data-tone={action.tone} aria-hidden="true">{action.icon}<span>{action.label}</span></div>
}
