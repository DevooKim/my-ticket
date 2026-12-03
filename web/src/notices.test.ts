import { expect, test } from 'vitest'
import { cardSummary, ciLabel, inboxItems, inTerminal, noticeMeta, noticeSummary, pullRequest, reviewFacts } from './notices'
import type { Issue } from './store/model'

const issue: Issue = { id: 'i1', project_id: 'p1', title: '목록 이미지 늦게 뜸', number: 41, status: 'in_review', created_at: '2026-12-01T00:00:00Z' }
const run = { id: 'r1', bot_id: 'b1', attempt: 2, branch: 'mt/web-41', ade: 'claude', model: 'opus', started_at: '2026-12-03T10:00:00Z', ended_at: '2026-12-03T10:06:00Z', summary: '썸네일 320px로 변경' }
const notice = (id: string, type: string, created: string, extra = {}) => ({ id, type, issue_id: 'i1', run_id: 'r1', body: '', created_at: created, resolved_at: null, ...extra })

test('inbox lists open items of live issues, newest first, with project, run and bot', () => {
  const items = inboxItems([
    notice('n1', 'review', '2026-12-03T10:17:00Z'),
    notice('n2', 'question', '2026-12-03T10:20:00Z', { body: '기본 알림 시간?' }),
    notice('n3', 'failed', '2026-12-03T10:30:00Z', { resolved_at: '2026-12-03T10:31:00Z' }),
    notice('n4', 'failed', '2026-12-03T10:40:00Z', { issue_id: 'gone' }),
    notice('n5', 'other', '2026-12-03T10:50:00Z'),
  ], [issue], [{ id: 'p1', name: '웹 앱', key: 'WEB' }], [{ id: 'b1', kind: 'bot', name: 'claude-opus' }], [run])
  expect(items.map(item => item.notice.id)).toEqual(['n2', 'n1'])
  expect(items[1]?.project?.key).toBe('WEB')
  expect(items[1]?.bot?.name).toBe('claude-opus')
  expect(items.map(noticeSummary)).toEqual(['기본 알림 시간?', '썸네일 320px로 변경'])
})

test('meta lines follow the mockup: branch and time, wait time, attempt and time', () => {
  const [review, question, failed, dialog] = inboxItems([
    notice('a', 'review', '2026-12-03T10:17:00Z'),
    notice('b', 'question', '2026-12-03T10:12:00Z', { body: '?' }),
    notice('c', 'failed', '2026-12-03T10:06:00Z', { body: '테스트 실패' }),
    notice('d', 'question', '2026-12-03T10:01:00Z', { body: 'Trust this folder?', in_terminal: true }),
  ], [issue], [], [], [run])
  const now = Date.parse('2026-12-03T10:20:00Z')
  expect(review && noticeMeta(review, now)).toBe('mt/web-41 · 17분')
  expect(review && reviewFacts(review)).toEqual(['Claude Code · opus', '17분'])
  expect(question && noticeMeta(question, now)).toBe('8분 대기 중')
  expect(failed && noticeMeta(failed, now)).toBe('시도 2 · 6분')
  expect([review, question, failed, dialog].map(item => item !== undefined && inTerminal(item))).toEqual([false, false, false, true])
})

test('phone cards keep a failure reason and the last lines of its output', () => {
  const output = Array.from({ length: 20 }, (_, i) => `case ${i + 1}`).join('\n')
  const long = `완료 단계 실패: 테스트 실패: make test (종료 코드 2)\n${output}`
  const question = `첫 질문\n${output}`
  const [failed, asked, short] = inboxItems([
    notice('a', 'failed', '2026-12-03T10:03:00Z', { body: long }),
    notice('b', 'question', '2026-12-03T10:02:00Z', { body: question }),
    notice('c', 'failed', '2026-12-03T10:01:00Z', { body: '테스트 실패\nFAIL x' }),
  ], [issue], [], [], [run])
  expect(cardSummary(failed!)).toBe('완료 단계 실패: 테스트 실패: make test (종료 코드 2)\n…\ncase 18\ncase 19\ncase 20')
  expect(cardSummary(asked!)).toBe(question)
  expect(cardSummary(short!)).toBe('테스트 실패\nFAIL x')
})

test('only an https pull request address is a link', () => {
  expect(pullRequest({ pr_number: 12, pr_url: 'https://github.com/acme/web-app/pull/12' })).toEqual({ number: 12, url: 'https://github.com/acme/web-app/pull/12' })
  expect(pullRequest({ pr_number: 12, pr_url: 'javascript:alert(1)' })).toBeUndefined()
  expect(pullRequest({ pr_number: 12 })).toBeUndefined()
  expect(pullRequest({ pr_url: 'https://github.com/acme/web-app/pull/12' })).toBeUndefined()
  expect(pullRequest(undefined)).toBeUndefined()
})

test('the checks of a pull request read as CI', () => {
  const pull = { pr_number: 12, pr_url: 'https://github.com/acme/web-app/pull/12' }
  expect(ciLabel({ ...pull, checks: 'pending' })).toBe('CI 실행 중')
  expect(ciLabel({ ...pull, checks: 'passing' })).toBe('CI 통과')
  expect(ciLabel({ ...pull, checks: 'failing' })).toBe('CI 실패')
  expect(ciLabel({ ...pull, checks: 'none' })).toBeUndefined()
  expect(ciLabel(pull)).toBeUndefined()
  expect(ciLabel({ checks: 'passing' })).toBeUndefined()
})

test('people notices (assigned, mention, added) format per SPEC §10.6 and added works without an issue', () => {
  const items = inboxItems([
    { id: 'n1', type: 'assigned', issue_id: 'i1', actor_id: 'u2', body: '', created_at: '2026-12-03T10:01:00Z', resolved_at: null },
    { id: 'n2', type: 'mention', issue_id: 'i1', actor_id: 'u3', body: '@seoyeon 배포 전에 확인 부탁', created_at: '2026-12-03T10:02:00Z', resolved_at: null },
    { id: 'n3', type: 'added', issue_id: null, project_id: 'p1', actor_id: 'u2', body: '', created_at: '2026-12-03T10:03:00Z', resolved_at: null },
    { id: 'n4', type: 'added', issue_id: null, project_id: 'gone', actor_id: 'u2', body: '', created_at: '2026-12-03T10:04:00Z', resolved_at: null },
  ], [issue], [{ id: 'p1', name: '디자인 시스템', key: 'DS' }], [
    { id: 'u2', kind: 'human', name: '민지' },
    { id: 'u3', kind: 'human', name: '준호' },
  ], [])
  expect(items.map(item => item.notice.id)).toEqual(['n3', 'n2', 'n1'])
  expect(items[0]?.issue).toBeUndefined()
  expect(items[0]?.project?.name).toBe('디자인 시스템')
  expect(items.map(noticeSummary)).toEqual([
    '민지 님이 프로젝트에 추가',
    '준호: @seoyeon 배포 전에 확인 부탁',
    '민지 님이 나에게 할당',
  ])
})

test('canceled notice formats actor and bot name per SPEC §10.6', () => {
  const items = inboxItems([
    { id: 'n1', type: 'canceled', issue_id: 'i1', run_id: 'r1', actor_id: 'u3', body: 'sonnet', created_at: '2026-12-03T10:05:00Z', resolved_at: null },
  ], [issue], [{ id: 'p1', name: '웹 앱', key: 'WEB' }], [
    { id: 'u3', kind: 'human', name: '준호' },
    { id: 'b2', kind: 'bot', name: 'sonnet' },
  ], [{ ...run, bot_id: 'b2' }])
  expect(items).toHaveLength(1)
  expect(noticeSummary(items[0]!)).toBe('준호 님이 sonnet의 실행을 취소')
})
