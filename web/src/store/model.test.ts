import { expect, test } from 'vitest'
import { applyChanges, issueNumber, live, makeRows, replay, settle, uuid7, type Issue, type Pending } from './model'

const issue: Issue = {
  id: 'issue', project_id: 'project', title: '처음', number: 10, status: 'backlog', created_at: '2026-01-01',
}
const pending = (id: string, name: string, args: Pending['request']['args']): Pending => ({
  request: { id, name, args }, at: '2026-01-02',
})

test('apply server puts and tombstones without mutating the old snapshot', () => {
  const base = makeRows({ issues: [issue], bots: [{ actor_id: 'bot' }], settings: [{ key: 'max_running', value: 2 }] })
  const rows = applyChanges(base, [
    { seq: 3, entity: 'issues', id: issue.id, op: 'put', row: { ...issue, title: '서버 수정' } },
    { seq: 4, entity: 'issues', id: issue.id, op: 'delete', row: { ...issue, title: '서버 수정', deleted_at: '2026-01-02' } },
  ])
  expect(base.issues.get(issue.id)).toEqual(issue)
  expect(rows.issues.get(issue.id)?.title).toBe('서버 수정')
  expect(live(rows.issues.get(issue.id))).toBe(false)
  expect(rows.bots.get('bot')).toEqual({ actor_id: 'bot' })
  expect(rows.settings.get('max_running')?.value).toBe(2)
  expect(rows.settings).toBe(base.settings)
})

test('replay offline create and edits in order, then preserve the assigned server number and unrelated fields', () => {
  const outbox = [
    pending('create', 'issue.create', { id: issue.id, title: issue.title, project_id: issue.project_id }),
    pending('edit', 'issue.update', { id: issue.id, patch: { status: 'todo' } }),
    pending('edit2', 'issue.update', { id: issue.id, patch: { title: '로컬 수정' } }),
  ]
  const offline = replay(makeRows(), outbox).issues.get(issue.id) as Issue
  expect(offline).toMatchObject({ title: '로컬 수정', status: 'todo', number: null })
  expect(issueNumber(offline)).toBe('LIB-…')
  const canonical = applyChanges(makeRows(), [{ seq: 2, entity: 'issues', id: issue.id, op: 'put', row: { ...issue, priority: 2 } }])
  expect(replay(canonical, outbox).issues.get(issue.id)).toMatchObject({ title: '로컬 수정', status: 'todo', number: 10, priority: 2 })
  expect(canonical.issues.get(issue.id)?.status).toBe('backlog')
})

test('rejection strips just its patch, and a successful edit remains until the canonical stream catches up', () => {
  const base = makeRows({ issues: [issue] })
  const title = pending('title', 'issue.update', { id: issue.id, patch: { title: '거절될 제목' } })
  const status = pending('status', 'issue.update', { id: issue.id, patch: { status: 'done' } })
  const outbox = new Map([['title', title], ['status', status]])
  const accepted = new Map<string, number>()
  expect(settle(outbox, accepted, 1, { id: 'title', ok: false, error: '거절 사유' })).toBe('거절 사유')
  settle(outbox, accepted, 1, { id: 'status', ok: true, seq: 3 })
  expect(replay(base, outbox.values()).issues.get(issue.id)).toMatchObject({ title: issue.title, status: 'done' })
  settle(outbox, accepted, 2)
  expect(outbox.size).toBe(1)
  settle(outbox, accepted, 3)
  expect(outbox.size).toBe(0)
})

test('generate canonical RFC UUIDv7 IDs', () => {
  const ids = Array.from({ length: 64 }, uuid7)
  expect(new Set(ids).size).toBe(ids.length)
  for (const id of ids) expect(id).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/)
})
