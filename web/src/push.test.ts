import { expect, test } from 'vitest'
import { keyBytes, pushKindOn } from './push'

test('a kind is on unless its setting says false', () => {
  expect(pushKindOn([], 'review')).toBe(true)
  expect(pushKindOn([{ key: 'push_review', value: 'false' }], 'review')).toBe(false)
  expect(pushKindOn([{ key: 'push_review', value: false }], 'review')).toBe(false)
  expect(pushKindOn([{ key: 'push_review', value: 'true' }], 'review')).toBe(true)
  expect(pushKindOn([{ key: 'push_review', value: 'false' }], 'failed')).toBe(true)
})

test('decodes a URL-safe application server key', () => {
  // 0xfb 0xff 0xbe encodes to "-_--" in base64url and "+/++" in base64.
  expect(Array.from(keyBytes('-_--'))).toEqual([0xfb, 0xff, 0xbe])
  expect(Array.from(keyBytes('AQI'))).toEqual([1, 2])
})
