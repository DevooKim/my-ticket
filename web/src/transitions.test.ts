import { beforeEach, expect, test, vi } from 'vitest'
import { isTabRoot, markAppBack, routeDepth, skipNextTransition, transitionTypes } from './transitions'

beforeEach(() => {
  vi.stubGlobal('matchMedia', () => ({ matches: true }))
})

test('recognizes tab roots and route depths', () => {
  expect(isTabRoot('/')).toBe(true)
  expect(isTabRoot('/issues/')).toBe(true)
  expect(isTabRoot('/issue/WEB-1')).toBe(false)
  expect(routeDepth('/issues')).toBe(0)
  expect(routeDepth('/issue/WEB-1')).toBe(1)
  expect(routeDepth('/projects/p1')).toBe(1)
  expect(routeDepth('/projects/p1/settings')).toBe(2)
  expect(routeDepth('/settings')).toBe(1)
  expect(routeDepth('/settings/projects')).toBe(2)
  expect(routeDepth('/settings/projects/p1')).toBe(3)
})

test('picks tab, forward, or back view transition types', () => {
  const later = performance.now() + 1000
  expect(transitionTypes({ pathChanged: false }, later)).toBe(false)
  expect(transitionTypes({
    pathChanged: true,
    fromLocation: { pathname: '/issues', state: { __TSR_index: 1 } },
    toLocation: { pathname: '/bots', state: { __TSR_index: 2 } },
  }, later)).toEqual(['tab'])
  expect(transitionTypes({
    pathChanged: true,
    fromLocation: { pathname: '/issues', state: { __TSR_index: 1 } },
    toLocation: { pathname: '/issue/WEB-1', state: { __TSR_index: 2 } },
  }, later)).toEqual(['forward'])
  expect(transitionTypes({
    pathChanged: true,
    fromLocation: { pathname: '/issue/WEB-1', state: { __TSR_index: 2 } },
    toLocation: { pathname: '/issues', state: { __TSR_index: 1 } },
  }, later)).toEqual(['back'])
})

test('markAppBack forces back and skipNextTransition suppresses transition', () => {
  markAppBack()
  expect(transitionTypes({
    pathChanged: true,
    fromLocation: { pathname: '/settings/projects', state: { __TSR_index: 1 } },
    toLocation: { pathname: '/settings', state: { __TSR_index: 2 } },
  })).toEqual(['back'])

  skipNextTransition()
  expect(transitionTypes({
    pathChanged: true,
    fromLocation: { pathname: '/issue/WEB-1', state: { __TSR_index: 2 } },
    toLocation: { pathname: '/issues', state: { __TSR_index: 1 } },
  })).toBe(false)
})
