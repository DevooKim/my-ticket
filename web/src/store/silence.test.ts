import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { abandon, SilenceWatch, silenceLimit } from './silence'

beforeEach(() => { vi.useFakeTimers() })
afterEach(() => { vi.useRealTimers() })

test('goes off after 45 seconds of silence, inside the one-minute budget', () => {
  expect(silenceLimit).toBeLessThan(60_000)
  const lost = vi.fn()
  const watch = new SilenceWatch(lost)
  watch.touch()
  vi.advanceTimersByTime(silenceLimit - 1)
  expect(lost).not.toHaveBeenCalled()
  vi.advanceTimersByTime(1)
  expect(lost).toHaveBeenCalledOnce()
})

test('stays quiet while the server keeps pinging, even for more than five minutes', () => {
  const lost = vi.fn()
  const watch = new SilenceWatch(lost)
  watch.touch()
  for (let elapsed = 0; elapsed < 6 * 60_000; elapsed += 20_000) {
    vi.advanceTimersByTime(20_000)
    watch.touch()
  }
  expect(lost).not.toHaveBeenCalled()
  vi.advanceTimersByTime(silenceLimit)
  expect(lost).toHaveBeenCalledOnce()
})

test('does nothing once stopped', () => {
  const lost = vi.fn()
  const watch = new SilenceWatch(lost)
  watch.touch()
  watch.stop()
  vi.advanceTimersByTime(10 * silenceLimit)
  expect(lost).not.toHaveBeenCalled()
})

test('abandons a socket whose close never reports back', () => {
  const late = vi.fn()
  // A dead connection accepts close() and then stays silent.
  const dead = { onopen: late, onmessage: late, onclose: late, onerror: late, close: vi.fn() }
  abandon(dead)
  expect(dead.close).toHaveBeenCalledOnce()
  expect([dead.onopen, dead.onmessage, dead.onclose, dead.onerror]).toEqual([null, null, null, null])
})

test('abandoning still detaches handlers when close throws', () => {
  const dead = { onopen: vi.fn(), onmessage: vi.fn(), onclose: vi.fn(), onerror: vi.fn(), close: () => { throw new Error('gone') } }
  expect(() => abandon(dead)).not.toThrow()
  expect(dead.onclose).toBeNull()
})
