import { afterEach, expect, test, vi } from 'vitest'
import { clearRecent, pushRecent, readRecent } from './recent'

function stubStorage() {
  const data = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => data.get(key) ?? null,
    setItem: (key: string, value: string) => { data.set(key, value) },
    removeItem: (key: string) => { data.delete(key) },
  })
  return data
}

afterEach(() => { vi.unstubAllGlobals() })

test('remembers the newest issues first and keeps eight', () => {
  stubStorage()
  for (let index = 0; index < 10; index += 1) pushRecent(`issue-${index}`, 'a')
  pushRecent('issue-5', 'a')
  expect(readRecent('a')).toEqual(['issue-5', 'issue-9', 'issue-8', 'issue-7', 'issue-6', 'issue-4', 'issue-3', 'issue-2'])
})

test('logging out forgets which issues were opened on this device', () => {
  stubStorage()
  pushRecent('issue-1', 'a')
  pushRecent('issue-2', 'b')
  clearRecent('a')
  expect(readRecent('a')).toEqual([])
  expect(readRecent('b')).toEqual(['issue-2'])
})

test('blocked storage is not an error', () => {
  vi.stubGlobal('localStorage', { getItem: () => { throw new Error('blocked') }, setItem: () => { throw new Error('blocked') }, removeItem: () => { throw new Error('blocked') } })
  expect(() => { pushRecent('x', 'a'); clearRecent('a') }).not.toThrow()
  expect(readRecent()).toEqual([])
})
