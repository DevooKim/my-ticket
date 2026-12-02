import { expect, test } from 'vitest'
import { attachCommand, botSpec, formatDuration, latestRun, maxRunning, openBlockers, runDuration, runnerADEs, runnerConnected, runSpec } from './runs'

test('formats elapsed time in the largest units', () => {
  expect(formatDuration(0)).toBe('0초')
  expect(formatDuration(40_000)).toBe('40초')
  expect(formatDuration(17 * 60_000)).toBe('17분')
  expect(formatDuration(2 * 3_600_000)).toBe('2시간')
  expect(formatDuration(2 * 3_600_000 + 5 * 60_000)).toBe('2시간 5분')
  expect(formatDuration(27 * 3_600_000)).toBe('1일 3시간')
  expect(formatDuration(-5)).toBe('0초')
})

test('measures a run from its start to its end, or to now while it goes on', () => {
  const now = Date.parse('2026-12-03T10:20:00Z')
  expect(runDuration({ started_at: '2026-12-03T10:03:00Z', ended_at: '2026-12-03T10:10:00Z' }, now)).toBe('7분')
  expect(runDuration({ started_at: '2026-12-03T10:03:00Z', ended_at: null }, now)).toBe('17분')
  expect(runDuration({ started_at: null }, now)).toBeUndefined()
})

test('a runner is connected while its last sign of life is under 90 seconds old', () => {
  const now = Date.parse('2026-12-03T10:00:00Z')
  expect(runnerConnected({ last_seen_at: '2026-12-03T09:58:45Z' }, now)).toBe(true)
  expect(runnerConnected({ last_seen_at: '2026-12-03T09:58:30Z' }, now)).toBe(true)
  expect(runnerConnected({ last_seen_at: '2026-12-03T09:58:29Z' }, now)).toBe(false)
  expect(runnerConnected({ last_seen_at: null }, now)).toBe(false)
  expect(runnerConnected({}, now)).toBe(false)
})

test('reads the ADE list a runner reported', () => {
  expect(runnerADEs({ ades: '["claude","pi"]' })).toEqual(['claude', 'pi'])
  expect(runnerADEs({ ades: '' })).toEqual([])
  expect(runnerADEs({ ades: 'not json' })).toEqual([])
  expect(runnerADEs({ ades: '{"a":1}' })).toEqual([])
  expect(runnerADEs({ ades: '["claude",3]' })).toEqual(['claude'])
})

test('shows what actually started and what a bot leaves open', () => {
  expect(runSpec({ ade: 'claude', model: 'opus', effort: 'high' })).toBe('Claude Code · opus · high')
  expect(runSpec({ ade: 'pi', model: null, effort: '' })).toBe('pi')
  expect(botSpec({ ade: 'claude', model: 'opus', effort: null })).toBe('Claude Code · opus')
  expect(botSpec({ ade: 'pi', model: null, effort: null })).toBe('pi · 모델은 실행할 때 선택')
  expect(botSpec({ ade: 'agy', model: 'neon', effort: 'low' })).toBe('Antigravity · neon · low')
})

test('copies the attach command only for a run with a terminal', () => {
  expect(attachCommand({ terminal: 't98' })).toBe('hc attach t98')
  expect(attachCommand({ terminal: '' })).toBeUndefined()
  expect(attachCommand({ terminal: null })).toBeUndefined()
})

test('reads the concurrent run limit from the stored JSON or an optimistic number', () => {
  expect(maxRunning([])).toBe(2)
  expect(maxRunning([{ key: 'max_running', value: 4 }])).toBe(4)
  expect(maxRunning([{ key: 'max_running', value: '3' }])).toBe(3)
  expect(maxRunning([{ key: 'max_running', value: '0' }])).toBe(2)
  expect(maxRunning([{ key: 'max_running', value: 'x' }])).toBe(2)
})

test('picks the newest attempt', () => {
  const runs = [
    { id: 'a', attempt: 1, created_at: '2026-01-01' },
    { id: 'c', attempt: 2, created_at: '2026-01-03' },
    { id: 'b', attempt: 2, created_at: '2026-01-02' },
  ]
  expect(latestRun(runs)?.id).toBe('c')
  expect(latestRun([])).toBeUndefined()
})

test('lists blockers that are not done', () => {
  const issues = new Map([['x', { status: 'in_progress' }], ['y', { status: 'done' }], ['z', { status: 'todo' }]])
  const relations = [
    { issue_id: 'x', other_id: 'me', type: 'blocks' },
    { issue_id: 'y', other_id: 'me', type: 'blocks' },
    { issue_id: 'z', other_id: 'me', type: 'related' },
    { issue_id: 'me', other_id: 'z', type: 'blocks' },
  ]
  expect(openBlockers('me', relations, issues)).toEqual(['x'])
})
