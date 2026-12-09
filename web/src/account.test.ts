import { expect, test } from 'vitest'
import { readMe, withAccount } from './account'

test('me keeps an empty login apart from a missing answer', () => {
  expect(readMe({ id: 'a', login: null, name: '나', admin: true, inbox: 2 })).toEqual({ id: 'a', login: null, name: '나', admin: true, inbox: 2 })
  expect(readMe({ id: 'a', login: 'minji', name: '민지', admin: false })?.inbox).toBe(0)
  expect(readMe({ id: 'a', name: '나', admin: true })).toBeUndefined()
  expect(readMe(null)).toBeUndefined()
})

test('without a stored account the path is left alone', () => {
  expect(withAccount('/api/sync/ws?since=3')).toBe('/api/sync/ws?since=3')
})
