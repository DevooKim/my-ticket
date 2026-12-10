import { expect, test } from 'vitest'
import { canStartEdgeBack, EDGE_WIDTH, shouldCommitEdgeBack } from './edge-back'

const fakeEl = (tag: string, scroll?: { scrollWidth: number; clientWidth: number; scrollLeft: number }) => ({
  closest: (selector: string) => selector.split(',').some(part => part.trim() === tag) ? {} : null,
  parentElement: null,
  ...scroll,
})

test('starts only on sub-pages from the left edge without open popups', () => {
  const div = fakeEl('div')
  const btn = fakeEl('button')
  const input = fakeEl('input')
  const scroller = fakeEl('div', { scrollWidth: 600, clientWidth: 300, scrollLeft: 40 })

  expect(canStartEdgeBack({ x: 10, pathname: '/issue/WEB-1', hasOpenPopup: false, target: div })).toBe(true)
  expect(canStartEdgeBack({ x: EDGE_WIDTH + 1, pathname: '/issue/WEB-1', hasOpenPopup: false, target: div })).toBe(false)
  expect(canStartEdgeBack({ x: 10, pathname: '/issues', hasOpenPopup: false, target: div })).toBe(false)
  expect(canStartEdgeBack({ x: 10, pathname: '/issue/WEB-1', hasOpenPopup: true, target: div })).toBe(false)
  expect(canStartEdgeBack({ x: 10, pathname: '/issue/WEB-1', hasOpenPopup: false, target: input })).toBe(false)
  expect(canStartEdgeBack({ x: 20, pathname: '/issue/WEB-1', hasOpenPopup: false, target: btn })).toBe(false)
  expect(canStartEdgeBack({ x: 8, pathname: '/issue/WEB-1', hasOpenPopup: false, target: btn })).toBe(true)
  expect(canStartEdgeBack({ x: 10, pathname: '/issue/WEB-1', hasOpenPopup: false, target: scroller })).toBe(false)
})

test('commits on enough distance or a quick flick', () => {
  expect(shouldCommitEdgeBack(120, 0.1, 390)).toBe(true)
  expect(shouldCommitEdgeBack(48, 0.6, 390)).toBe(true)
  expect(shouldCommitEdgeBack(48, 0.2, 390)).toBe(false)
  expect(shouldCommitEdgeBack(20, 0.9, 390)).toBe(false)
})
