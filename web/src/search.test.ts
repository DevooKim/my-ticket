import { expect, test } from 'vitest'
import { buildIndex, ranges, search, terms } from './search'
import type { Comment, Issue, Project } from './store/model'

const projects: Project[] = [{ id: 'p', name: '웹', key: 'WEB' }]
const issue = (number: number, title: string, extra: Partial<Issue> = {}): Issue => ({
  id: `i${number}`, project_id: 'p', number, title, status: 'todo', created_at: `2026-01-${String(number).padStart(2, '0')}T00:00:00Z`, ...extra,
})
const comment = (issueId: string, body: string): Comment => ({ id: `c${issueId}${body}`, issue_id: issueId, body })

const issues = [
  issue(1, '알림 시간 설정', { description: '매일 아침 알려 준다' }),
  issue(2, '목록 이미지 늦게 뜸', { description: '알림이 오면 같이 불러온다' }),
  issue(22, '로그인 오류'),
  issue(3, '알림 아이콘', { status: 'done' }),
  issue(4, '설정 화면', { status: 'canceled' }),
]
const index = buildIndex(issues, [comment('i22', '알림 설정을 바꾼 뒤에 생김'), comment('i4', 'Search 가능')], projects)
const numbers = (query: string, hideClosed = false) => search(index, query, { hideClosed }).map(hit => hit.issue.number)

test('matches issue numbers by key or digits only', () => {
  expect(numbers('WEB-22')).toEqual([22])
  expect(numbers('web-22')).toEqual([22])
  expect(numbers('22')).toEqual([22])
  expect(numbers('#22')).toEqual([22])
})

test('ranks title before body, newest first, with closed issues last', () => {
  expect(search(index, '알림').map(hit => [hit.issue.number, hit.tier])).toEqual([
    [1, 'title'], [22, 'body'], [2, 'body'], [3, 'title'],
  ])
})

test('puts a number match before title matches', () => {
  const mixed = buildIndex([issue(7, '버전 22 정리'), issue(22, '로그인')], [], projects)
  expect(search(mixed, '22').map(hit => [hit.issue.number, hit.tier])).toEqual([[22, 'number'], [7, 'title']])
})

test('matches Hangul partially and ignores case', () => {
  expect(numbers('림')).toEqual([1, 22, 2, 3])
  expect(numbers('SEARCH')).toEqual([4])
  expect(numbers('알림 설정')).toEqual([1, 22])
})

test('treats decomposed Hangul as the same text', () => {
  expect(numbers('알림'.normalize('NFD'))).toEqual(numbers('알림'))
})

test('hides closed issues on request and returns nothing for an empty query', () => {
  expect(numbers('알림', true)).toEqual([1, 22, 2])
  expect(search(index, '  ')).toEqual([])
})

test('shows where a body match was found', () => {
  const [, third, second] = search(index, '알림')
  expect(second?.snippet?.source).toBe('description')
  expect(third?.snippet).toMatchObject({ source: 'comment' })
  const text = third?.snippet?.text ?? ''
  expect(third?.snippet?.ranges.map(([from, to]) => text.slice(from, to))).toEqual(['알림'])
})

test('merges overlapping highlight ranges', () => {
  expect(ranges('abcabc', terms('ab bc'))).toEqual([[0, 6]])
})

test('searches 2,000 issues and 10,000 comments within 100ms per keystroke', () => {
  const many = Array.from({ length: 2000 }, (_, at) => issue(at + 1, `이슈 ${at} 목록 이미지 알림 설정`, { description: '설명 '.repeat(40) + at }))
  const notes = Array.from({ length: 10_000 }, (_, at) => comment(`i${(at % 2000) + 1}`, `댓글 ${at} 로그인 화면에서 알림이 늦게 옴 `.repeat(4)))
  const big = buildIndex(many, notes, projects)
  const typed = ['알', '알림', '알림 ', '알림 로', '알림 로그인', 'WEB-1999', '없는말']
  let worst = 0
  for (const query of typed) {
    const start = performance.now()
    search(big, query)
    worst = Math.max(worst, performance.now() - start)
  }
  expect(worst).toBeLessThan(100)
})
