import { expect, test } from 'vitest'
import { clampOffset, lockAxis, swipeOutcome } from './swipe'
import { entryIndex, ownsTop, poppedBelow } from './sheet-history'

test.each([
  [4, 3, undefined],
  [12, 2, 'x'],
  [-14, 3, 'x'],
  [3, 12, 'y'],
  // Diagonal drags are scrolls.
  [12, 10, 'y'],
  [15, 10, 'y'],
  [16, 10, 'x'],
])('axis lock for %i,%i is %s', (dx, dy, axis) => {
  expect(lockAxis(dx, dy)).toBe(axis)
})

test.each([
  ['short drag snaps back', 60, 0.1, undefined],
  ['past 40% commits right', 160, 0, 'right'],
  ['past 40% commits left', -160, 0, 'left'],
  ['fast flick commits', 80, 0.9, 'right'],
  ['fast flick too short does nothing', 40, 1.2, undefined],
  ['flick against the drag direction does nothing', 80, -0.9, undefined],
  ['drag pulled back before release does not commit', 100, 0, undefined],
] as const)('%s', (_name, dx, velocity, side) => {
  expect(swipeOutcome(dx, velocity, 390)).toBe(side)
})

test('rows follow the finger only toward sides with an action', () => {
  expect(clampOffset(50, 390, { right: true, left: false })).toBe(50)
  expect(clampOffset(-50, 390, { right: true, left: false })).toBe(0)
  expect(clampOffset(-500, 390, { right: false, left: true })).toBe(-390)
  expect(clampOffset(500, 390, { right: true, left: true })).toBe(390)
})

test('a sheet closes only when history moves below its own entry', () => {
  const at = (index: number, sheet?: string) => ({ state: { __TSR_index: index, sheet } })
  expect(poppedBelow(at(3), 4)).toBe(true)
  expect(poppedBelow(at(4, 'a'), 4)).toBe(false)
  // A child sheet pushed on top leaves the parent open.
  expect(poppedBelow(at(5, 'b'), 4)).toBe(false)
  expect(entryIndex({ state: {} })).toBe(0)
})

test('the entry is removed on UI close only while it is still the top one', () => {
  const at = (index: number, sheet?: string) => ({ state: { __TSR_index: index, sheet } })
  expect(ownsTop(at(4, 'a'), 'a', 4)).toBe(true)
  // Something navigated on top of it.
  expect(ownsTop(at(5), 'a', 4)).toBe(false)
  // A child sheet is on top.
  expect(ownsTop(at(5, 'b'), 'a', 4)).toBe(false)
})
