import { expect, test } from 'vitest'
import { assigneeLockReason, attachCommand, botSpec, cancelEffects, formatDuration, latestRun, maxRunning, reassignConfirm, runDuration, runnerADEs, runnerAway, runnerConnected, runRunner, runSpec, runSummary } from './runs'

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

test('a run not taken yet waits on its bot\'s runner, and says so while that runner is away', () => {
  const now = Date.parse('2026-12-03T10:00:00Z')
  const mac = { id: 'r1', last_seen_at: '2026-12-03T09:59:50Z' }
  const home = { id: 'r2', last_seen_at: '2026-12-03T09:00:00Z' }
  const bots = [{ actor_id: 'b1', runner_id: 'r1' }, { actor_id: 'b2', runner_id: 'r2' }]
  expect(runRunner({ bot_id: 'b2', runner_id: null }, bots, [mac, home])).toBe(home)
  expect(runRunner({ bot_id: 'b2', runner_id: 'r1' }, bots, [mac, home])).toBe(mac)
  expect(runnerAway({ state: 'queued' }, home, now)).toBe(true)
  expect(runnerAway({ state: 'queued' }, mac, now)).toBe(false)
  expect(runnerAway({ state: 'running' }, home, now)).toBe(true)
  expect(runnerAway({ state: 'reviewing' }, home, now)).toBe(false)
  expect(runnerAway({ state: 'failed' }, home, now)).toBe(false)
  expect(runnerAway({ state: 'queued' }, undefined, now)).toBe(false)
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
  expect(botSpec({ ade: 'pi', model: null, effort: null })).toBe('pi · 맡길 때 선택')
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

test('summarizes a run by its failure, its summary, or the fix it was asked for', () => {
  expect(runSummary({ state: 'failed', error: '테스트 2개 실패', summary: '무시' })).toBe('테스트 2개 실패')
  expect(runSummary({ state: 'reviewing', error: null, summary: ' 목록 정렬 추가 ' })).toBe('목록 정렬 추가')
  expect(runSummary({ state: 'queued', feedback: '빈 목록도' })).toBe('수정 요청 · 빈 목록도')
  expect(runSummary({ state: 'queued', feedback: null })).toBe('')
  expect(runSummary({ state: 'running' })).toBe('')
})

test('canceling a run ends its sub-issues\' open runs and holds the ones not yet started', () => {
  const issues = [
    { id: 'p', parent_id: null, status: 'in_progress' },
    { id: 'a', parent_id: 'p', status: 'in_progress' },
    { id: 'b', parent_id: 'p', status: 'todo' },
    { id: 'c', parent_id: 'p', status: 'todo' },
    { id: 'd', parent_id: 'p', status: 'done' },
    { id: 'x', parent_id: 'other', status: 'todo' },
  ]
  const runs = [
    { id: 1, issue_id: 'a', state: 'running' },
    { id: 2, issue_id: 'd', state: 'succeeded' },
    { id: 3, issue_id: 'x', state: 'running' },
  ]
  expect(cancelEffects(issues, runs, 'p')).toEqual({ runs: 1, held: 2 })
  expect(cancelEffects(issues, runs, 'a')).toEqual({ runs: 0, held: 0 })
})

test('locks assignee while finishing or while another member\'s bot runs', () => {
  const actors = [
    { id: 'b1', kind: 'bot', name: 'claude-opus', owner_id: 'u1' },
    { id: 'b2', kind: 'bot', name: 'sonnet', owner_id: 'u2' },
  ]
  expect(assigneeLockReason({ state: 'running', bot_id: 'b2' }, actors, 'u1')).toBe('실행 중에는 봇 주인만 담당자를 바꿀 수 있습니다')
  expect(assigneeLockReason({ state: 'running', bot_id: 'b1' }, actors, 'u1')).toBeUndefined()
  expect(assigneeLockReason({ state: 'finishing', bot_id: 'b1' }, actors, 'u1')).toBe('머지 중에는 담당자를 바꿀 수 없습니다')
  expect(assigneeLockReason({ state: 'finishing', bot_id: 'b2' }, actors, 'u1')).toBe('머지 중에는 담당자를 바꿀 수 없습니다')
  expect(assigneeLockReason({ state: 'failed', bot_id: 'b2' }, actors, 'u1')).toBeUndefined()
  expect(assigneeLockReason(undefined, actors, 'u1')).toBeUndefined()
})

test('builds confirmation copy for reassigning an issue with an open run', () => {
  const actors = [
    { id: 'b1', kind: 'bot', name: 'claude-opus', owner_id: 'u1' },
    { id: 'b2', kind: 'bot', name: 'sonnet', owner_id: 'u1' },
    { id: 'u1', kind: 'human', name: '민지' },
  ]
  expect(reassignConfirm({ state: 'running', bot_id: 'b1' }, actors[1], actors, 0)).toEqual({
    title: '담당자를 sonnet으로 바꿀까요?',
    body: "claude-opus의 실행을 취소합니다. sonnet은 '할 일'로 옮기면 시작합니다.",
    children: undefined,
  })
  expect(reassignConfirm({ state: 'reviewing', bot_id: 'b1' }, actors[1], actors, 0)).toEqual({
    title: '담당자를 sonnet으로 바꿀까요?',
    body: 'claude-opus의 리뷰 요청을 닫습니다. sonnet이 같은 브랜치에서 다시 시작합니다.',
    children: undefined,
  })
  expect(reassignConfirm({ state: 'running', bot_id: 'b1' }, actors[2], actors, 2)).toEqual({
    title: '담당자를 민지로 바꿀까요?',
    body: 'claude-opus의 실행을 취소합니다.',
    children: '하위 이슈 실행 2개도 함께 취소됩니다.',
  })
  expect(reassignConfirm({ state: 'running', bot_id: 'b1' }, undefined, actors, 0)).toEqual({
    title: '담당자를 비울까요?',
    body: 'claude-opus의 실행을 취소합니다.',
    children: undefined,
  })
  // A queued run's issue is already '할 일': the new bot starts right away.
  expect(reassignConfirm({ state: 'queued', bot_id: 'b1' }, actors[1], actors, 0, false, 'todo')?.body).toBe('claude-opus의 실행을 취소합니다. sonnet이 바로 시작합니다.')
  expect(reassignConfirm({ state: 'queued', bot_id: 'b1' }, actors[1], actors, 0, false, 'in_progress')?.body).toBe("claude-opus의 실행을 취소합니다. sonnet은 '할 일'로 옮기면 시작합니다.")
  expect(reassignConfirm({ state: 'failed', bot_id: 'b1' }, actors[1], actors, 0)).toBeUndefined()
})
