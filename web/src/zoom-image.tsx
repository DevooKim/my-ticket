import { useRef, type PointerEvent } from 'react'
import { clampView, distance, doubleTap, fit, isDoubleTap, isTap, midpoint, zoomAround, type Point, type View } from './zoom'

type Tap = { at: Point; time: number }

// The page itself cannot be pinched (the viewport is locked), so the enlarged image zooms on its own: pinch, drag when
// zoomed, and double tap. State lives in refs and a CSS transform, not React state, so a gesture never re-renders.
export function ZoomImage({ src, alt }: { src: string; alt: string }) {
  const image = useRef<HTMLImageElement>(null)
  const view = useRef<View>(fit)
  const fingers = useRef(new Map<number, Point>())
  const pinch = useRef<{ view: View; gap: number; mid: Point }>(undefined)
  const down = useRef<{ id: number; at: Point; time: number; moved: number }>(undefined)
  const lastTap = useRef<Tap>(undefined)

  // Pointer positions measured from the centre of the viewer, the element the image is centred in.
  function local(event: PointerEvent<HTMLImageElement>): Point {
    const box = image.current?.parentElement?.getBoundingClientRect()
    return { x: event.clientX - (box ? box.left + box.width / 2 : 0), y: event.clientY - (box ? box.top + box.height / 2 : 0) }
  }

  function apply(next: View) {
    const element = image.current
    const screen = element?.parentElement
    if (!element || !screen) return
    // offsetWidth is the untransformed size, which is what the pan limit is measured against.
    view.current = clampView(next, { width: element.offsetWidth, height: element.offsetHeight }, { width: screen.clientWidth, height: screen.clientHeight })
    element.style.transform = `translate(${view.current.x}px, ${view.current.y}px) scale(${view.current.scale})`
  }

  function start(event: PointerEvent<HTMLImageElement>) {
    // A mouse has the browser's own zoom; only touch and pen need this, and the desktop viewer stays as it was.
    if (event.pointerType === 'mouse') return
    const at = local(event)
    event.currentTarget.setPointerCapture(event.pointerId)
    fingers.current.set(event.pointerId, at)
    if (fingers.current.size === 1) down.current = { id: event.pointerId, at, time: event.timeStamp, moved: 0 }
    else {
      down.current = undefined
      const [a, b] = [...fingers.current.values()]
      if (a && b) pinch.current = { view: view.current, gap: Math.max(1, distance(a, b)), mid: midpoint(a, b) }
    }
  }

  function move(event: PointerEvent<HTMLImageElement>) {
    const before = fingers.current.get(event.pointerId)
    if (!before) return
    const at = local(event)
    fingers.current.set(event.pointerId, at)
    const [a, b] = [...fingers.current.values()]
    if (a && b && pinch.current) {
      apply(zoomAround(pinch.current.view, pinch.current.view.scale * (distance(a, b) / pinch.current.gap), pinch.current.mid, midpoint(a, b)))
      return
    }
    if (down.current) down.current.moved += Math.abs(at.x - before.x) + Math.abs(at.y - before.y)
    if (view.current.scale > 1) apply({ ...view.current, x: view.current.x + at.x - before.x, y: view.current.y + at.y - before.y })
  }

  function end(event: PointerEvent<HTMLImageElement>) {
    const at = fingers.current.get(event.pointerId)
    fingers.current.delete(event.pointerId)
    pinch.current = undefined
    // The finger that stays after a pinch keeps panning instead of jumping back to the old gesture.
    const tap = down.current
    down.current = undefined
    if (!at || event.type === 'pointercancel' || !tap || tap.id !== event.pointerId || !isTap(tap.moved, event.timeStamp - tap.time)) return
    if (isDoubleTap(lastTap.current, at, event.timeStamp)) {
      lastTap.current = undefined
      apply(doubleTap(view.current, at))
    } else lastTap.current = { at, time: event.timeStamp }
  }

  return <img ref={image} className="zoom-image" src={src} alt={alt} draggable={false}
    onPointerDown={start} onPointerMove={move} onPointerUp={end} onPointerCancel={end} />
}
