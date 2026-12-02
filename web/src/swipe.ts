// Pure decisions for horizontal row swipes; the pointer plumbing lives in swipe-row.tsx.
export const slop = 10
// Safari's back swipe starts at the screen edge, so a drag that begins there is not ours.
export const edge = 16

export type Axis = 'x' | 'y' | undefined

// Vertical wins unless the finger is clearly horizontal, so a slightly diagonal scroll never moves a row.
export function lockAxis(dx: number, dy: number): Axis {
  const ax = Math.abs(dx)
  const ay = Math.abs(dy)
  if (Math.max(ax, ay) < slop) return undefined
  return ax > ay * 1.5 ? 'x' : 'y'
}

export type Side = 'right' | 'left'

export const commitDistance = (width: number) => width * 0.4

// A short fast flick counts as well, but only after a minimum distance so a twitch does nothing.
export function swipeOutcome(dx: number, velocity: number, width: number): Side | undefined {
  const distance = Math.abs(dx)
  const fling = Math.abs(velocity) > 0.6 && distance >= 64 && Math.sign(velocity) === Math.sign(dx)
  if (distance < commitDistance(width) && !fling) return undefined
  return dx > 0 ? 'right' : 'left'
}

// The row only follows the finger toward a side that has an action.
export function clampOffset(dx: number, width: number, sides: { right: boolean; left: boolean }) {
  if (dx > 0) return sides.right ? Math.min(dx, width) : 0
  return sides.left ? Math.max(dx, -width) : 0
}
