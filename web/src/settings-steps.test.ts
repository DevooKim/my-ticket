import { expect, test } from 'vitest'
import { setupSteps, setupVisible } from './settings-steps'
import { runnerState } from './runs'

const off = { kind: 'ready', on: false, busy: false } as const

test('setup steps finish one by one and the list leaves when all are done', () => {
  const empty = setupSteps([], [], [], off)
  expect(empty.map(step => [step.id, step.done])).toEqual([['runner', false], ['project', false], ['repo', false], ['push', false]])
  expect(setupVisible(empty, off)).toBe(true)

  const runners = [{ id: 'r', last_seen_at: '2026-12-03T00:00:00Z' }]
  const projects = [{ id: 'p', archived_at: null }, { id: 'q', archived_at: null }]
  const repos = [{ id: 'x', project_id: 'p', path: '/repo' }]
  const half = setupSteps(runners, projects, repos, off)
  expect(half.map(step => step.done)).toEqual([true, true, true, false])
  // The repository step points at a project that still has none.
  expect(half.find(step => step.id === 'repo')?.projectId).toBe('q')

  const on = { kind: 'ready', on: true, busy: false } as const
  expect(setupVisible(setupSteps(runners, projects, repos, on), on)).toBe(false)
})

test('a device that cannot get notifications drops that step', () => {
  const runners = [{ id: 'r', last_seen_at: '2026-12-03T00:00:00Z' }]
  const steps = setupSteps(runners, [{ id: 'p' }], [{ project_id: 'p', path: '/repo' }], { kind: 'unsupported' })
  expect(steps.map(step => step.id)).toEqual(['runner', 'project', 'repo'])
  expect(setupVisible(steps, { kind: 'unsupported' })).toBe(false)
  expect(setupVisible(steps, { kind: 'loading' })).toBe(false)
})

test('archived projects and deleted repositories do not count', () => {
  const steps = setupSteps([], [{ id: 'p', archived_at: '2026-12-01T00:00:00Z' }], [{ project_id: 'p', path: '/repo', deleted_at: '2026-12-02T00:00:00Z' }], off)
  expect(steps.map(step => step.done)).toEqual([false, false, false, false])
})

test.each([
  [{ last_seen_at: null }, 'waiting'],
  [{ last_seen_at: '2026-12-03T00:00:00Z' }, 'disconnected'],
  [{ last_seen_at: '2026-12-03T00:09:30Z' }, 'connected'],
])('runner %o is %s', (runner, state) => {
  expect(runnerState(runner, Date.parse('2026-12-03T00:10:00Z'))).toBe(state)
})
