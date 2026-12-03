import { expect, test } from 'vitest'
import { runnerLine, setupSteps, setupVisible } from './settings-steps'
import { runnerState } from './runs'

const off = { kind: 'ready', on: false, busy: false } as const

test('setup steps finish one by one and the list leaves when all are done', () => {
  const empty = setupSteps([], [], [], off)
  expect(empty.map(step => [step.id, step.done])).toEqual([['runner', false], ['project', false], ['repo', false], ['push', false]])
  expect(setupVisible(empty)).toBe(true)

  const runners = [{ id: 'r', last_seen_at: '2026-12-03T00:00:00Z' }]
  const projects = [{ id: 'p', archived_at: null }, { id: 'q', archived_at: null }]
  const repos = [{ id: 'x', project_id: 'p', path: '/repo' }]
  const half = setupSteps(runners, projects, repos, off)
  expect(half.map(step => step.done)).toEqual([true, true, true, false])
  // The repository step points at a project that still has none.
  expect(half.find(step => step.id === 'repo')?.projectId).toBe('q')

  const on = { kind: 'ready', on: true, busy: false } as const
  expect(setupVisible(setupSteps(runners, projects, repos, on))).toBe(false)
})

test('a device that cannot get notifications drops that step', () => {
  const runners = [{ id: 'r', last_seen_at: '2026-12-03T00:00:00Z' }]
  const steps = setupSteps(runners, [{ id: 'p' }], [{ project_id: 'p', path: '/repo' }], { kind: 'unsupported' })
  expect(steps.map(step => step.id)).toEqual(['runner', 'project', 'repo'])
  expect(setupVisible(steps)).toBe(false)
  expect(setupVisible(setupSteps(runners, [{ id: 'p' }], [{ project_id: 'p', path: '/repo' }], { kind: 'loading' }))).toBe(false)
  expect(setupSteps([], [], [], { kind: 'denied' }).map(step => step.id)).toContain('push')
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

test('a runner line says its state, then what it reported', () => {
  const now = Date.parse('2026-12-03T10:00:00Z')
  const models = JSON.stringify([
    { ade: 'pi', models: [{ id: 'acme/fast-1' }, { id: 'acme/slow-2' }], efforts: [] },
    { ade: 'claude', models: [], efforts: [], error: 'claude: not found' },
  ])
  const runner = { tool: 'herdr', ades: '["pi","claude"]', models, last_seen_at: '2026-12-03T09:59:50Z' }
  expect(runnerLine(runner, now)).toBe('연결됨 · Herdr · ADE 2개 · 모델 2개 · Claude Code 감지 실패')
  expect(runnerLine({ ...runner, last_seen_at: '2026-12-03T09:55:00Z' }, now)).toBe('연결 끊김 · 마지막 연결 5분 전 · Herdr · ADE 2개 · 모델 2개 · Claude Code 감지 실패')
  expect(runnerLine({ name: 'new', last_seen_at: null }, now)).toBe('연결 대기')
})
