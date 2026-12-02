import { expect, test } from 'vitest'
import { buildTimeline, describeActivity, stamp, toward } from './timeline'

const names: Record<string, string> = { me: '나', bot: 'claude-opus' }
const activity = (type: string, from: string | null, to: string | null) => ({ id: type, type, from_value: from, to_value: to })
const describe = (type: string, from: string | null, to: string | null) => describeActivity(activity(type, from, to), id => names[id] ?? id)

test('says what changed from what to what', () => {
  expect(describe('status', 'todo', 'in_progress')).toBe('상태를 할 일에서 진행 중으로 변경')
  expect(describe('status', 'in_progress', 'in_review')).toBe('상태를 진행 중에서 확인 필요로 변경')
  expect(describe('status', 'todo', 'done')).toBe('상태를 할 일에서 완료로 변경')
  expect(describe('priority', '0', '1')).toBe('우선순위를 없음에서 긴급으로 변경')
  expect(describe('priority', '3', '2')).toBe('우선순위를 보통에서 높음으로 변경')
  expect(describe('assignee_id', null, 'bot')).toBe('담당자를 담당자 없음에서 claude-opus로 변경')
  expect(describe('assignee_id', 'me', null)).toBe('담당자를 나에서 담당자 없음으로 변경')
  expect(describe('title', '이전', '새 제목')).toBe('제목을 "이전"에서 "새 제목"으로 변경')
  expect(describe('labels', null, null)).toBe('labels 변경')
})

test('says which sub-issue the orchestrator approved or sent back', () => {
  const key = (id: string) => ({ child: 'WEB-43' })[id] ?? id
  const sub = (type: string, from: string | null) => describeActivity(activity(type, from, 'child'), id => names[id] ?? id, key)
  expect(sub('child_approve', null)).toBe('하위 이슈 WEB-43 승인')
  expect(sub('child_rework', '빈 목록도')).toBe('하위 이슈 WEB-43 수정 요청: 빈 목록도')
  expect(sub('child_rework', null)).toBe('하위 이슈 WEB-43 수정 요청')
})

test('picks 로 or 으로 by the last syllable', () => {
  expect([toward('완료'), toward('할 일'), toward('높음'), toward('claude-opus'), toward('나'), toward('')]).toEqual(['로', '로', '으로', '로', '로', '로'])
})

test('merges comments and activity by time, then id', () => {
  const comment = (id: string, created_at: string) => ({ id, issue_id: 'i', body: id, created_at })
  const items = buildTimeline(
    [comment('b', '2026-12-03T10:00:00Z'), comment('d', '2026-12-03T12:00:00Z')],
    [{ id: 'a', created_at: '2026-12-03T09:00:00Z' }, { id: 'c', created_at: '2026-12-03T10:00:00Z' }, { id: 'e', created_at: '2026-12-03T11:00:00Z' }],
  )
  expect(items.map(item => `${item.kind}:${item.id}`)).toEqual(['activity:a', 'comment:b', 'activity:c', 'activity:e', 'comment:d'])
})

test('stamps by distance from today', () => {
  const now = new Date(2026, 11, 3, 23, 0)
  expect(stamp(new Date(2026, 11, 3, 9, 5).toISOString(), now)).toBe('09:05')
  expect(stamp(new Date(2026, 10, 30, 9, 5).toISOString(), now)).toBe('11월 30일')
  expect(stamp(new Date(2025, 0, 2, 9, 5).toISOString(), now)).toBe('2025년 1월 2일')
  expect(stamp('nope', now)).toBe('')
})

test('mixes runs into the timeline by creation time', () => {
  const comment = { id: 'c', issue_id: 'i', body: 'x', created_at: '2026-01-01T00:00:02Z' }
  const activity = { id: 'a', created_at: '2026-01-01T00:00:01Z' }
  const run = { id: 'r', created_at: '2026-01-01T00:00:03Z' }
  expect(buildTimeline([comment], [activity], [run]).map(item => item.kind)).toEqual(['activity', 'comment', 'run'])
  expect(buildTimeline([comment], [activity]).map(item => item.kind)).toEqual(['activity', 'comment'])
})
