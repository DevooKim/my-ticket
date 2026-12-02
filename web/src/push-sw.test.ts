import { readFileSync } from 'node:fs'
import { expect, test, vi } from 'vitest'

type Handler = (event: unknown) => void
type Shown = { title: string; options: { body: string; tag: string; data: { url: string } } }

// Runs the plain worker script against a fake worker scope.
function load(windows: { url: string; postMessage: ReturnType<typeof vi.fn>; focus: ReturnType<typeof vi.fn> }[] = []) {
  const handlers = new Map<string, Handler>()
  const shown: Shown[] = []
  const badge = { set: vi.fn(() => Promise.resolve()), clear: vi.fn(() => Promise.resolve()) }
  const opened: string[] = []
  const scope = {
    addEventListener: (type: string, handler: Handler) => handlers.set(type, handler),
    location: { origin: 'https://app.example.invalid' },
    registration: { showNotification: (title: string, options: Shown['options']) => { shown.push({ title, options }); return Promise.resolve() } },
    navigator: { setAppBadge: badge.set, clearAppBadge: badge.clear },
    clients: { matchAll: () => Promise.resolve(windows), openWindow: (url: string) => { opened.push(url); return Promise.resolve() } },
  }
  new Function('self', 'URL', readFileSync('public/push-sw.js', 'utf8'))(scope, URL)
  const dispatch = async (type: string, event: Record<string, unknown>) => {
    const waits: Promise<unknown>[] = []
    handlers.get(type)?.({ ...event, waitUntil: (promise: Promise<unknown>) => waits.push(promise) })
    await Promise.all(waits)
  }
  return { dispatch, shown, badge, opened }
}

const payload = (data: unknown) => ({ data: { json: () => data } })

test('shows the notice and sets the badge', async () => {
  const worker = load()
  await worker.dispatch('push', payload({ title: '리뷰 요청 · WEB-43', body: '목록 이미지 늦게 뜸\n변경 3건', url: '/issue/WEB-43', tag: 'notice-1', count: 3 }))
  expect(worker.shown).toEqual([{ title: '리뷰 요청 · WEB-43', options: { body: '목록 이미지 늦게 뜸\n변경 3건', tag: 'notice-1', icon: '/icons/icon-192.png', data: { url: '/issue/WEB-43' } } }])
  expect(worker.badge.set).toHaveBeenCalledWith(3)
})

test('clears the badge at zero', async () => {
  const worker = load()
  await worker.dispatch('push', payload({ title: 't', count: 0 }))
  expect(worker.badge.clear).toHaveBeenCalled()
  expect(worker.badge.set).not.toHaveBeenCalled()
})

test.each([
  ['no data', {}],
  ['text that is not JSON', { data: { json: () => { throw new SyntaxError('bad') } } }],
])('still shows a notification for %s', async (_name, event) => {
  const worker = load()
  await worker.dispatch('push', event)
  expect(worker.shown).toHaveLength(1)
  expect(worker.shown[0]?.title).toBe('my-ticket')
  expect(worker.badge.set).not.toHaveBeenCalled()
})

test.each(['https://evil.example.invalid/x', '//evil.example.invalid/x', 'issue/WEB-1'])('does not open %s', async url => {
  const worker = load()
  await worker.dispatch('push', payload({ title: 't', url }))
  expect(worker.shown[0]?.options.data.url).toBe('/')
})

test('a click opens the issue in a running window', async () => {
  const window = { url: 'https://app.example.invalid/', postMessage: vi.fn(), focus: vi.fn(() => Promise.resolve()) }
  const other = { url: 'https://other.example.invalid/', postMessage: vi.fn(), focus: vi.fn(() => Promise.resolve()) }
  const worker = load([other, window])
  const close = vi.fn()
  await worker.dispatch('notificationclick', { notification: { close, data: { url: '/issue/WEB-43' } } })
  expect(close).toHaveBeenCalled()
  expect(window.postMessage).toHaveBeenCalledWith({ type: 'open-url', url: '/issue/WEB-43' })
  expect(window.focus).toHaveBeenCalled()
  expect(other.postMessage).not.toHaveBeenCalled()
  expect(worker.opened).toEqual([])
})

test('a click opens a window when the app is closed', async () => {
  const worker = load()
  await worker.dispatch('notificationclick', { notification: { close: vi.fn(), data: { url: '/issue/WEB-43' } } })
  expect(worker.opened).toEqual(['/issue/WEB-43'])
})
