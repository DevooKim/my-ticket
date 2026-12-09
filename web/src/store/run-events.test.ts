import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { appendEvents, readRunEvent, RunEvents, uuid7Time, type RunEvent } from './run-events'

const event = (n: number, type = 'thought'): RunEvent => ({ n, type, body: `line ${n}`, at: '2026-12-03T00:00:00.000Z' })
const wireEvent = (n: number) => ({ id: 'x', run_id: 'r', n, type: 'thought', body: `line ${n}` })

beforeEach(() => { vi.useFakeTimers() })
afterEach(() => { vi.useRealTimers() })

test('reads the write time from a UUIDv7 id', () => {
  expect(uuid7Time('019374b8-5a40-7000-8000-000000000001')).toBe(new Date(0x019374b85a40).toISOString())
  expect(uuid7Time('not-an-id')).toBeUndefined()
  expect(uuid7Time(undefined)).toBeUndefined()
})

test('validates run events and falls back to arrival time without an id', () => {
  expect(readRunEvent({ n: 2, type: 'action', body: 'make test' }, () => 'now')).toEqual({ n: 2, type: 'action', body: 'make test', at: 'now' })
  expect(readRunEvent({ n: 0, type: 'action', body: '' })).toBeUndefined()
  expect(readRunEvent({ n: 1, type: 3, body: '' })).toBeUndefined()
  expect(readRunEvent('x')).toBeUndefined()
})

test('keeps lines in order and ignores replays', () => {
  const first = [event(1), event(2)]
  expect(appendEvents(first, [event(2), event(3), event(3), event(4)]).map(item => item.n)).toEqual([1, 2, 3, 4])
  expect(appendEvents(first, [event(1)])).toBe(first)
  expect(appendEvents([], [event(1)])).toHaveLength(1)
})

function setup(pages: Record<number, unknown[]>) {
  const sent: object[] = []
  const requested: number[] = []
  let open = true
  const events = new RunEvents({
    send: message => { if (open) sent.push(message); return open },
    page: async (_run, after) => { requested.push(after); return { events: pages[after] ?? [] } },
  })
  return { events, sent, requested, setOpen: (value: boolean) => { open = value } }
}

test('loads history, then watches after the last line it holds', async () => {
  const { events, sent } = setup({ 0: [wireEvent(1), wireEvent(2)] })
  const release = events.open('r', true)
  await vi.advanceTimersByTimeAsync(0)
  expect(events.get('r').events.map(item => item.n)).toEqual([1, 2])
  expect(events.get('r').loaded).toBe(true)
  expect(sent).toEqual([{ t: 'watch', run: 'r', after: 2 }])
  release()
  expect(sent.at(-1)).toEqual({ t: 'unwatch', run: 'r' })
})

test('pages through history 500 at a time', async () => {
  const full = Array.from({ length: 500 }, (_, i) => wireEvent(i + 1))
  const { events, requested } = setup({ 0: full, 500: [wireEvent(501)] })
  events.open('r', false)
  await vi.advanceTimersByTimeAsync(0)
  expect(requested).toEqual([0, 500])
  expect(events.get('r').events).toHaveLength(501)
})

test('does not watch a run that is not live', async () => {
  const { events, sent } = setup({ 0: [wireEvent(1)] })
  events.open('r', false)
  await vi.advanceTimersByTimeAsync(0)
  expect(sent).toEqual([])
})

test('appends watched lines in one batch and drops duplicates', async () => {
  const { events } = setup({ 0: [wireEvent(1)] })
  events.open('r', true)
  await vi.advanceTimersByTimeAsync(0)
  let renders = 0
  events.subscribe(() => { renders += 1 })
  for (const n of [2, 3, 3, 4]) events.message({ t: 'run_event', run: 'r', n, type: 'action', body: `line ${n}` })
  events.message({ t: 'run_event', run: 'other', n: 1, type: 'action', body: 'ignored' })
  events.message({ t: 'change', run: 'r' })
  expect(events.get('r').events).toHaveLength(1)
  await vi.advanceTimersByTimeAsync(20)
  expect(events.get('r').events.map(item => item.n)).toEqual([1, 2, 3, 4])
  expect(renders).toBe(1)
})

test('watches again from the last line after the socket reconnects', async () => {
  const { events, sent, setOpen } = setup({ 0: [wireEvent(1)] })
  events.open('r', true)
  await vi.advanceTimersByTimeAsync(0)
  events.message({ t: 'run_event', run: 'r', n: 2, type: 'action', body: 'two' })
  await vi.advanceTimersByTimeAsync(20)
  setOpen(false)
  events.socketClosed()
  setOpen(true)
  events.socketOpened()
  expect(sent.at(-1)).toEqual({ t: 'watch', run: 'r', after: 2 })
})

test('reopening a cached run fetches only the tail and keeps the cache', async () => {
  const { events, requested } = setup({ 0: [wireEvent(1), wireEvent(2)], 2: [wireEvent(3)] })
  events.open('r', false)()
  await vi.advanceTimersByTimeAsync(0)
  events.open('r', false)
  await vi.advanceTimersByTimeAsync(0)
  expect(requested).toEqual([0, 2])
  expect(events.get('r').events.map(item => item.n)).toEqual([1, 2, 3])
})

test('a failed fetch is reported and retried when the socket reopens', async () => {
  const sent: object[] = []
  let fail = true
  const events = new RunEvents({
    send: message => { sent.push(message); return true },
    page: async () => { if (fail) throw new Error('offline'); return { events: [wireEvent(1)] } },
  })
  events.open('r', true)
  await vi.advanceTimersByTimeAsync(0)
  expect(events.get('r').failed).toBe(true)
  fail = false
  events.socketOpened()
  await vi.advanceTimersByTimeAsync(0)
  expect(events.get('r').failed).toBe(false)
  expect(events.get('r').events).toHaveLength(1)
  expect(sent).toEqual([{ t: 'watch', run: 'r', after: 1 }])
})

test('closed logs are dropped once more than a few have piled up, but open ones stay', async () => {
  const pages: Record<string, unknown[]> = {}
  const events = new RunEvents({ send: () => true, page: async run => ({ events: pages[run] ?? [] }) })
  const names = Array.from({ length: 10 }, (_, index) => `run-${index}`)
  for (const name of names) pages[name] = [wireEvent(1)]
  const keep = events.open('open-run', false)
  for (const name of names) {
    events.open(name, false)()
    await vi.advanceTimersByTimeAsync(0)
  }
  await vi.advanceTimersByTimeAsync(0)
  expect(events.get('open-run').loaded).toBe(true)
  const held = names.filter(name => events.get(name).loaded)
  expect(held).toEqual(names.slice(-held.length))
  expect(held.length).toBeGreaterThan(0)
  expect(held.length).toBeLessThanOrEqual(5)
  keep()
})

test('a closed log that is opened again is no longer a candidate for dropping', async () => {
  const events = new RunEvents({ send: () => true, page: async () => ({ events: [wireEvent(1)] }) })
  events.open('first', false)()
  await vi.advanceTimersByTimeAsync(0)
  const again = events.open('first', false)
  for (let index = 0; index < 10; index += 1) {
    events.open(`other-${index}`, false)()
    await vi.advanceTimersByTimeAsync(0)
  }
  expect(events.get('first').loaded).toBe(true)
  again()
})

test('shows the newest terminal screen of a watched run only', async () => {
  const { events } = setup({})
  events.open('r', true)
  await vi.advanceTimersByTimeAsync(0)
  events.message({ t: 'screen', run: 'r', body: 'building' })
  events.message({ t: 'screen', run: 'other', body: 'ignored' })
  events.message({ t: 'screen', run: 'r', body: 3 })
  expect(events.get('r').screen).toBe('building')
  expect(events.get('other').screen).toBe('')
  events.message({ t: 'screen', run: 'r', body: '' })
  expect(events.get('r').screen).toBe('')
})
