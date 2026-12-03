import { expect, test } from 'vitest'
import { clampScale, clampView, doubleTap, fit, isDoubleTap, isTap, maxScale, tapScale, zoomAround } from './zoom'

const image = { width: 360, height: 240 }
const screen = { width: 390, height: 800 }

test('scale stays between fit and the maximum', () => {
  expect(clampScale(0.4)).toBe(1)
  expect(clampScale(2)).toBe(2)
  expect(clampScale(40)).toBe(maxScale)
})

test('a pinch keeps the image point under the fingers where it was', () => {
  const from = { x: 60, y: -20 }
  const next = zoomAround(fit, 2, from, from)
  // The image point under `from` before is (60, -20); after, it is drawn at x + 2 * 60.
  expect(next.x + next.scale * from.x).toBeCloseTo(from.x)
  expect(next.y + next.scale * from.y).toBeCloseTo(from.y)
  const dragged = zoomAround(fit, 2, from, { x: 80, y: -20 })
  expect(dragged.x + dragged.scale * from.x).toBeCloseTo(80)
})

test('zooming from an already zoomed view composes', () => {
  const once = zoomAround(fit, 2, { x: 30, y: 10 }, { x: 30, y: 10 })
  const twice = zoomAround(once, 4, { x: 30, y: 10 }, { x: 30, y: 10 })
  expect(twice).toEqual(zoomAround(fit, 4, { x: 30, y: 10 }, { x: 30, y: 10 }))
})

test.each([
  ['fit view is not moved', { scale: 1, x: 50, y: 50 }, { x: 0, y: 0 }],
  // 360 * 2 = 720 wide on a 390 screen: 165px of reach each way. 240 * 2 = 480 tall on 800: still centred.
  ['pans up to the edge', { scale: 2, x: 500, y: 90 }, { x: 165, y: 0 }],
  ['pans the other way too', { scale: 2, x: -500, y: -90 }, { x: -165, y: 0 }],
  ['inside the reach is kept', { scale: 2, x: 40, y: 0 }, { x: 40, y: 0 }],
])('%s', (_name, view, expected) => {
  const next = clampView(view, image, screen)
  expect(next.x).toBeCloseTo(expected.x)
  expect(next.y).toBeCloseTo(expected.y)
  expect(next.scale).toBe(view.scale)
})

test('double tap zooms in on the spot and back out', () => {
  const zoomed = doubleTap(fit, { x: 40, y: 0 })
  expect(zoomed.scale).toBe(tapScale)
  expect(zoomed.x + zoomed.scale * 40).toBeCloseTo(40)
  expect(doubleTap(zoomed, { x: 0, y: 0 })).toEqual(fit)
})

test.each([
  ['a still, quick touch', 2, 120, true],
  ['a drag is not a tap', 30, 120, false],
  ['a long press is not a tap', 2, 600, false],
])('%s', (_name, moved, held, tap) => {
  expect(isTap(moved, held)).toBe(tap)
})

test('two taps close in time and place make a double tap', () => {
  const first = { at: { x: 10, y: 10 }, time: 1000 }
  expect(isDoubleTap(first, { x: 14, y: 12 }, 1200)).toBe(true)
  expect(isDoubleTap(first, { x: 14, y: 12 }, 1400)).toBe(false)
  expect(isDoubleTap(first, { x: 200, y: 12 }, 1200)).toBe(false)
  expect(isDoubleTap(undefined, { x: 14, y: 12 }, 1200)).toBe(false)
})
