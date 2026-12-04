import { expect, test, vi } from 'vitest'
import { dropSubscription, keyBytes, pushKindOn, type PushWorker } from './push'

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

function worker(subscription: { endpoint: string; unsubscribe: () => Promise<boolean> } | null): PushWorker {
  return { pushManager: { getSubscription: async () => subscription } }
}

test('leaving push at logout tells the server first, then the browser', async () => {
  const calls: string[] = []
  const subscription = { endpoint: 'https://push.example/abc', unsubscribe: async () => { calls.push('browser'); return true } }
  const ok = await dropSubscription(worker(subscription), async (method, path, body) => { calls.push(`${method} ${path} ${JSON.stringify(body)}`) })
  expect(ok).toBe(true)
  expect(calls).toEqual(['POST /api/push/unsubscribe {"endpoint":"https://push.example/abc"}', 'browser'])
})

test('leaving one of several workspaces keeps the browser endpoint', async () => {
  const unsubscribe = vi.fn(async () => true)
  const call = vi.fn(async () => undefined)
  expect(await dropSubscription(worker({ endpoint: 'https://push.example/abc', unsubscribe }), call, true)).toBe(true)
  expect(call).toHaveBeenCalledWith('POST', '/api/push/unsubscribe', { endpoint: 'https://push.example/abc' })
  expect(unsubscribe).not.toHaveBeenCalled()
})

test('a device with no subscription, or no worker, has nothing to leave', async () => {
  const never = async () => { throw new Error('no call expected') }
  expect(await dropSubscription(worker(null), never)).toBe(true)
  expect(await dropSubscription(undefined, never)).toBe(true)
})

test('a server that cannot be told stops the logout, a browser that will not unsubscribe does not', async () => {
  const calls: string[] = []
  const subscription = { endpoint: 'https://push.example/abc', unsubscribe: async () => { calls.push('browser'); return true } }
  expect(await dropSubscription(worker(subscription), async () => { throw new Error('offline') })).toBe(false)
  // The server still sends to a subscription it was not told about, so the browser one stays untouched too.
  expect(calls).toEqual([])
  const stuck = { endpoint: 'https://push.example/abc', unsubscribe: async () => false }
  expect(await dropSubscription(worker(stuck), async () => undefined)).toBe(true)
  const broken = { endpoint: 'https://push.example/abc', unsubscribe: async () => { throw new Error('blocked') } }
  expect(await dropSubscription(worker(broken), async () => undefined)).toBe(true)
})
