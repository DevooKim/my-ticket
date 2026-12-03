import { expect, test } from 'vitest'
import { inviteExpiry, readAccounts, readMe, withAccount } from './account'

test('me keeps an empty login apart from a missing answer', () => {
  expect(readMe({ id: 'a', login: null, name: '나', admin: true, inbox: 2 })).toEqual({ id: 'a', login: null, name: '나', admin: true, inbox: 2 })
  expect(readMe({ id: 'a', login: 'minji', name: '민지', admin: false })?.inbox).toBe(0)
  expect(readMe({ id: 'a', name: '나', admin: true })).toBeUndefined()
  expect(readMe(null)).toBeUndefined()
})

test('without a stored account the path is left alone', () => {
  expect(withAccount('/api/sync/ws?since=3')).toBe('/api/sync/ws?since=3')
})

test('invite expiry counts whole days left', () => {
  const now = Date.parse('2026-12-03T09:00:00Z')
  expect(inviteExpiry('2026-12-10T09:00:00.000Z', now)).toBe('7일 뒤 만료 · 한 번만 쓸 수 있습니다')
  expect(inviteExpiry('2026-12-10T08:59:00.000Z', now)).toBe('6일 뒤 만료 · 한 번만 쓸 수 있습니다')
  expect(inviteExpiry('2026-12-04T08:00:00.000Z', now)).toBe('오늘 만료 · 한 번만 쓸 수 있습니다')
})

test('the account list reads only what the server sends', () => {
  const list = readAccounts({
    accounts: [{ id: 'a', login: null, name: '나', admin: true, disabled: false, created_at: 'x' }, { id: 'b', login: 'minji', name: '민지', admin: false, disabled: true }],
    invites: [{ id: 'i', created_at: 'x', expires_at: '2026-12-10T09:00:00.000Z' }],
  })
  expect(list.accounts.map(item => [item.login, item.admin, item.disabled])).toEqual([[null, true, false], ['minji', false, true]])
  expect(list.invites).toEqual([{ id: 'i', expires_at: '2026-12-10T09:00:00.000Z' }])
  expect(() => readAccounts({ accounts: [] })).toThrow()
})
