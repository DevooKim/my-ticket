// Pure geometry for zooming the enlarged image; the pointer plumbing lives in zoom-image.tsx.
// Points are measured from the centre of the viewer, and the image is drawn as translate(x, y) scale(s) around it.
export const maxScale = 5
export const tapScale = 2.5

export type Point = { x: number; y: number }
export type View = { scale: number; x: number; y: number }

export const fit: View = { scale: 1, x: 0, y: 0 }

const clamp = (value: number, low: number, high: number) => Math.min(high, Math.max(low, value))

export const clampScale = (scale: number) => clamp(scale, 1, maxScale)

export const distance = (a: Point, b: Point) => Math.hypot(a.x - b.x, a.y - b.y)

export const midpoint = (a: Point, b: Point): Point => ({ x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 })

// Keeps the image point that was under `from` under `to`, so a pinch grows around the fingers and a two-finger drag also pans.
export function zoomAround(view: View, scale: number, from: Point, to: Point): View {
  const next = clampScale(scale)
  const ratio = next / view.scale
  return { scale: next, x: to.x - (from.x - view.x) * ratio, y: to.y - (from.y - view.y) * ratio }
}

// The image may not be dragged until its edge leaves the screen; a smaller-than-screen axis stays centred.
export function clampView(view: View, image: { width: number; height: number }, screen: { width: number; height: number }): View {
  const reachX = Math.max(0, (image.width * view.scale - screen.width) / 2)
  const reachY = Math.max(0, (image.height * view.scale - screen.height) / 2)
  return { scale: view.scale, x: clamp(view.x, -reachX, reachX), y: clamp(view.y, -reachY, reachY) }
}

// A double tap zooms in on the tapped spot, or back out when already zoomed.
export const doubleTap = (view: View, at: Point): View => (view.scale > 1 ? fit : zoomAround(fit, tapScale, at, at))

export const tapSlop = 10
export const tapGap = 300
// Whether a finger-up counts as a tap, and whether the tap before it was close enough in time and place to make a double tap.
export const isTap = (moved: number, held: number) => moved < tapSlop && held < tapGap
export const isDoubleTap = (earlier: { at: Point; time: number } | undefined, at: Point, time: number) =>
  earlier !== undefined && time - earlier.time < tapGap && distance(earlier.at, at) < 30
