import { expect, test } from 'vitest'
import { applyChanges, findIssue, isResync, issueNumber, issueRef, live, makeRows, openBlockers, pingCursor, myRunSettings, rebase, rejectionText, relativeTime, replay, runByAfter, settle, toastPatch, uuid7, type Issue, type Pending } from './model'

const issue: Issue = {
  id: 'issue', project_id: 'project', title: '처음', number: 10, status: 'backlog', created_at: '2026-01-01',
}
const pending = (id: string, name: string, args: Pending['request']['args']): Pending => ({
  request: { id, name, args }, at: '2026-01-02',
})

test('apply server puts and tombstones without mutating the old snapshot', () => {
  const base = makeRows({ issues: [issue], bots: [{ actor_id: 'bot' }], settings: [{ id: 'setting', account_id: 'me', key: 'max_running', value: 2 }] })
  const rows = applyChanges(base, [
    { seq: 3, entity: 'issues', id: issue.id, op: 'put', row: { ...issue, title: '서버 수정' } },
    { seq: 4, entity: 'issues', id: issue.id, op: 'delete', row: { ...issue, title: '서버 수정', deleted_at: '2026-01-02' } },
  ])
  expect(base.issues.get(issue.id)).toEqual(issue)
  expect(rows.issues.get(issue.id)?.title).toBe('서버 수정')
  expect(live(rows.issues.get(issue.id))).toBe(false)
  expect(rows.bots.get('bot')).toEqual({ actor_id: 'bot' })
  expect(rows.settings.get('setting')?.value).toBe(2)
  expect(rows.settings).toBe(base.settings)
})

test('a setting changed offline lands on the account row, found by key (SPEC §6.1)', () => {
  const base = makeRows({ settings: [{ id: 'setting', account_id: 'me', key: 'max_running', value: 2 }] })
  const rows = replay(base, [pending('set', 'setting.set', { key: 'max_running', value: 4 }), pending('push', 'setting.set', { key: 'push_failed', value: false })])
  expect(rows.settings.get('setting')).toMatchObject({ key: 'max_running', value: 4, account_id: 'me' })
  expect(rows.settings.get('push')).toMatchObject({ key: 'push_failed', value: false })
  expect(rows.settings.size).toBe(2)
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

test('an issue created offline with a description shows it right away and keeps it when the server row arrives', () => {
  const description = '재현 순서\n1. 로그인\n2. 비밀번호 틀림'
  const outbox = [pending('create', 'issue.create', { id: issue.id, title: issue.title, project_id: issue.project_id, description })]
  expect(replay(makeRows(), outbox).issues.get(issue.id)).toMatchObject({ description, status: 'backlog', number: null })
  const canonical = applyChanges(makeRows(), [{ seq: 2, entity: 'issues', id: issue.id, op: 'put', row: { ...issue, description } }])
  expect(replay(canonical, outbox).issues.get(issue.id)).toMatchObject({ description, number: 10 })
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

test('resolves issues by key and number or by id, and falls back to the id without a number', () => {
  const project = { id: 'project', name: '웹 앱', key: 'WEB' }
  const other = { id: 'other', name: '서버', key: 'API' }
  const issues = [issue, { ...issue, id: 'unnumbered', number: null }, { ...issue, id: 'api', project_id: 'other', number: 10 }]
  expect(findIssue(issues, [project, other], 'WEB-10')?.id).toBe('issue')
  expect(findIssue(issues, [project, other], 'api-10')?.id).toBe('api')
  expect(findIssue(issues, [project, other], 'unnumbered')?.id).toBe('unnumbered')
  for (const ref of ['WEB-11', 'WEB-', 'WEB', '-10', 'OPS-10', 'WEB-1.5']) expect(findIssue(issues, [project, other], ref)).toBeUndefined()
  expect(issueRef(issue, project)).toBe('WEB-10')
  expect(issueRef({ ...issue, number: null }, project)).toBe('issue')
})

test('formats list row times like the mockup', () => {
  const now = Date.parse('2026-12-10T12:00:00Z')
  const ago = (ms: number) => relativeTime(new Date(now - ms).toISOString(), now)
  expect([30_000, 2 * 60_000, 59 * 60_000, 3_600_000, 23 * 3_600_000, 30 * 3_600_000, 3 * 86_400_000, 8 * 86_400_000, 45 * 86_400_000]
    .map(ago)).toEqual(['방금', '2분', '59분', '1시간', '23시간', '어제', '3일', '1주', '1개월'])
  expect(relativeTime('not a date', now)).toBe('')
})

const task = (id: string, status: Issue['status'], extra: Record<string, unknown> = {}): Issue => ({ ...issue, id, status, ...extra })
const blocks = (id: string, from: string, to: string) => ({ id, issue_id: from, other_id: to, type: 'blocks' as const })

test('an issue stays blocked until every blocker is done, and deleted issues stop blocking', () => {
  const issues = [task('a', 'in_progress'), task('b', 'todo'), task('c', 'canceled'), task('d', 'todo')]
  const relations = [blocks('r1', 'a', 'b'), blocks('r2', 'c', 'b'), blocks('r3', 'a', 'd'), { id: 'r4', issue_id: 'c', other_id: 'd', type: 'related' as const }]
  const blockers = openBlockers(relations, issues)
  expect(blockers.get('b')?.map(item => item.id)).toEqual(['a', 'c'])
  expect(blockers.get('d')?.map(item => item.id)).toEqual(['a'])
  const finished = openBlockers(relations, [task('a', 'done'), ...issues.slice(1)])
  expect(finished.get('b')?.map(item => item.id)).toEqual(['c'])
  expect(finished.has('d')).toBe(false)
  expect(openBlockers(relations, issues.filter(item => item.id !== 'a')).get('b')?.map(item => item.id)).toEqual(['c'])
})

test('replay applies relations and removes sub-issues together with their parent', () => {
  const base = makeRows({ issues: [task('parent', 'todo'), task('child', 'todo', { parent_id: 'parent' }), task('other', 'todo')] })
  const linked = replay(base, [pending('link', 'relation.create', { id: 'r', issue_id: 'other', other_id: 'parent', type: 'blocks' })])
  expect(linked.relations.get('r')).toMatchObject({ issue_id: 'other', type: 'blocks' })
  const unlinked = replay(linked, [pending('unlink', 'relation.delete', { id: 'r' })])
  expect(live(unlinked.relations.get('r'))).toBe(false)
  const removed = replay(base, [pending('delete', 'issue.delete', { id: 'parent' })])
  expect(live(removed.issues.get('parent'))).toBe(false)
  expect(live(removed.issues.get('child'))).toBe(false)
  expect(live(removed.issues.get('other'))).toBe(true)
})

test('replay shows a bot toggled, renamed, created and deleted before the server answers', () => {
  const base = makeRows({
    actors: [{ id: 'bot', kind: 'bot', name: 'claude-opus' }],
    bots: [{ actor_id: 'bot', ade: 'claude', model: 'opus', enabled: true }],
  })
  const edited = replay(base, [pending('off', 'bot.update', { id: 'bot', patch: { enabled: false, name: 'renamed', model: null } })])
  expect(edited.bots.get('bot')).toMatchObject({ ade: 'claude', model: null, enabled: false })
  expect(edited.bots.get('bot')).not.toHaveProperty('name')
  expect(edited.actors.get('bot')).toMatchObject({ kind: 'bot', name: 'renamed' })
  const created = replay(base, [pending('new', 'bot.create', { id: 'copy', name: 'claude-opus-2', ade: 'claude', role: 'worker', scope: 'commit', instructions: '', enabled: true })])
  expect(created.actors.get('copy')).toMatchObject({ id: 'copy', kind: 'bot', name: 'claude-opus-2' })
  expect(created.bots.get('copy')).toMatchObject({ actor_id: 'copy', ade: 'claude', model: null, effort: null, enabled: true })
  // Once the server's row has arrived the request no longer overwrites it.
  const synced = replay(created, [pending('new', 'bot.create', { id: 'copy', name: 'other', ade: 'pi', role: 'worker', scope: 'commit', instructions: '' })])
  expect(synced.bots.get('copy')).toMatchObject({ ade: 'claude' })
  const deleted = replay(base, [pending('del', 'bot.delete', { id: 'bot' })])
  expect(live(deleted.bots.get('bot'))).toBe(false)
  expect(live(deleted.actors.get('bot'))).toBe(false)
})

test('server rejection reasons read in Korean and unknown ones never show their English text', () => {
  expect(rejectionText('blocking relation would create a cycle')).toBe('서로 막는 관계는 만들 수 없습니다')
  expect(rejectionText("sub-issue bot runs on another runner: server-opus is on home, the parent issue's orchestrator is on mac"))
    .toBe('하위 이슈는 상위 이슈 담당 봇과 같은 러너의 봇에게만 맡길 수 있습니다')
  expect(rejectionText('runner has no ADE: codex is not on mac')).toBe('러너에 ADE 없음: codex')
  expect(rejectionText('cannot move a bot with an open run')).toBe('실행이 끝나지 않은 봇은 러너를 바꿀 수 없습니다')
  // An unknown finish mode from a 0.3.0 device reads like any other bad value (SPEC §10.6).
  expect(rejectionText('invalid finish')).toBe('값이 올바르지 않습니다')
  expect(rejectionText('invalid login')).toBe('아이디는 영문 소문자, 숫자, - 2~31자입니다')
  expect(rejectionText('invalid name')).toBe('값이 올바르지 않습니다')
  expect(rejectionText('login is already in use')).toBe('이미 있는 아이디')
  expect(rejectionText('account not found')).toBe('계정을 찾을 수 없습니다')
  expect(rejectionText('only the project owner can archive')).toBe('소유자만 할 수 있습니다')
  expect(rejectionText('notice not found')).toBe('확인함 항목이 없습니다')
  expect(rejectionText('relation not found')).toBe('대상을 찾을 수 없습니다')
  expect(rejectionText('run not found')).toBe('대상을 찾을 수 없습니다')
  expect(rejectionText('bot not found')).toBe('대상을 찾을 수 없습니다')
  // Server messages may one day carry internal detail; none of it reaches the screen.
  for (const unknown of ['sub-issues are not done: TEST-1', 'something else', '']) expect(rejectionText(unknown)).toBe('서버가 거절했습니다')
})

test('inbox requests close their items before the server answers', () => {
  const notices = [
    { id: 'review', type: 'review', issue_id: 'issue', run_id: 'run', resolved_at: null },
    { id: 'ask', type: 'question', issue_id: 'issue', run_id: 'run', in_terminal: false, resolved_at: null },
    { id: 'dialog', type: 'question', issue_id: 'issue', run_id: 'run', in_terminal: true, resolved_at: null },
    { id: 'failed', type: 'failed', issue_id: 'other', run_id: 'old', resolved_at: null },
  ]
  const open = (rows: ReturnType<typeof makeRows>) => [...rows.notices.values()].filter(notice => notice.resolved_at == null).map(notice => notice.id)
  const base = makeRows({ notices })
  expect(open(replay(base, [pending('a', 'issue.approve', { id: 'issue' })]))).toEqual(['ask', 'dialog', 'failed'])
  expect(open(replay(base, [pending('a', 'issue.rework', { id: 'issue', body: '다시' })]))).toEqual(['ask', 'dialog', 'failed'])
  expect(open(replay(base, [pending('a', 'run.answer', { id: 'run', body: '네' })]))).toEqual(['review', 'dialog', 'failed'])
  expect(open(replay(base, [pending('a', 'run.retry', { id: 'old' })]))).toEqual(['review', 'ask', 'dialog'])
  expect(open(replay(base, [pending('a', 'notice.resolve', { id: 'failed' })]))).toEqual(['review', 'ask', 'dialog'])
  expect(rejectionText('only the reviewer can approve')).toBe('확인자만 할 수 있습니다')
})

test('a failure toast after an info toast is not drawn as info', () => {
  expect(toastPatch({ toast: 'GitHub에서 머지하세요', toastInfo: true })).toEqual({ toast: 'GitHub에서 머지하세요', toastInfo: true })
  expect(toastPatch({ toast: '확인자만 할 수 있습니다' })).toEqual({ toast: '확인자만 할 수 있습니다', toastInfo: false })
  expect(toastPatch({ toast: undefined, toastInfo: false })).toEqual({ toast: undefined, toastInfo: false })
  expect(toastPatch({})).toEqual({})
})

test('repository paths keep or drop trust results like the server, and a trust request shows as pending', () => {
  const trusted = '[{"ade":"claude","result":"registered"}]'
  const repo = { id: 'repo', project_id: 'project', runner_id: 'runner', path: '/work/a', trust: trusted, trust_at: '2026-01-01', trust_request: null, deleted_at: null }
  const base = makeRows({ project_repos: [repo] })
  const set = (id: string, path: string, trust?: boolean) => pending(id, 'project.repo.set', { id: 'other', project_id: 'project', runner_id: 'runner', path, ...(trust && { trust }) })
  expect(replay(base, [set('same', '/work/a')]).project_repos.get('repo')).toEqual(repo)
  const moved = replay(base, [set('move', '/work/b', true)]).project_repos.get('repo')
  expect(moved).toMatchObject({ path: '/work/b', trust: null, trust_at: null, trust_request: 'move' })
  expect(moved).not.toHaveProperty('trust', true)
  expect(replay(base, [set('plain', '/work/b')]).project_repos.get('repo')).toMatchObject({ trust: null, trust_request: null })
  expect(replay(base, [pending('again', 'project.repo.trust', { id: 'repo' })]).project_repos.get('repo')).toMatchObject({ trust: trusted, trust_request: 'again' })
  expect(replay(makeRows(), [set('new', '/work/c', true)]).project_repos.get('other')).toMatchObject({ path: '/work/c', trust: null, trust_request: 'new' })
})

test('a resync drops the rows of a deleted project and keeps what waits to be sent (SPEC §7.7)', () => {
  const gone = { id: 'gone', name: '지운 프로젝트', key: 'OLD', deleted_at: null }
  const kept = { id: 'project', name: '웹 앱', key: 'WEB', deleted_at: null }
  const old = { ...issue, id: 'old', project_id: 'gone' }
  const comment = { id: 'comment', issue_id: 'old', body: '지운 프로젝트의 댓글' }
  const before = makeRows({ projects: [gone, kept], issues: [old, issue], comments: [comment] })
  expect(before.projects.has('gone')).toBe(true)
  expect(isResync({ t: 'resync' })).toBe(true)
  expect(isResync({ t: 'ping' })).toBe(false)
  expect(isResync({ t: 'change', seq: 1 })).toBe(false)

  // The delete itself was accepted at seq 9; its change never arrives, since the project is out of view.
  const outbox = new Map([
    ['delete', pending('delete', 'project.delete', { id: 'gone' })],
    ['edit', pending('edit', 'issue.update', { id: issue.id, patch: { title: '보낼 것' } })],
  ])
  const accepted = new Map([['delete', 9]])
  const { base, settled } = rebase({ projects: [kept], issues: [issue] }, 12, outbox, accepted)
  expect(settled).toEqual(['delete'])
  expect([...outbox.keys()]).toEqual(['edit'])
  expect(accepted.size).toBe(0)
  const rows = replay(base, outbox.values())
  expect(rows.projects.has('gone')).toBe(false)
  expect(rows.issues.has('old')).toBe(false)
  expect(rows.comments.size).toBe(0)
  expect(rows.issues.get(issue.id)?.title).toBe('보낼 것')
})

test('a ping carries the cursor past changes the account does not see (SPEC §7.2)', () => {
  expect(pingCursor({ t: 'ping', seq: 42 })).toBe(42)
  expect(pingCursor({ t: 'ping' })).toBeUndefined()
  expect(pingCursor({ t: 'ping', seq: -1 })).toBeUndefined()
  expect(pingCursor({ t: 'change', seq: 42 })).toBeUndefined()
})

test('run settings are shown at once: a new row from the defaults, then the patch on top of it', () => {
  const rows = replay(makeRows(), [
    pending('first', 'run_setting.set', { project_id: 'project', patch: { approve: false, test_cmd: 'make test' } }),
    pending('second', 'run_setting.set', { project_id: 'project', patch: { push_after_merge: true } }),
  ])
  expect([...rows.run_settings.values()]).toHaveLength(1)
  expect(myRunSettings([...rows.run_settings.values()], 'project', null)).toMatchObject({
    id: 'first', project_id: 'project', approve: false, test_cmd: 'make test', deploy_cmd: null, push_after_merge: true, deleted_at: null,
  })
  // A row the server deleted (the member left) comes back from the defaults, not from its old values.
  const gone = makeRows({ run_settings: [{ id: 'old', project_id: 'project', account_id: 'me', approve: false, deploy_cmd: 'make ship', push_after_merge: false, deleted_at: '2026-01-01' }] })
  expect(replay(gone, [pending('again', 'run_setting.set', { project_id: 'project', patch: { test_cmd: 'make test' } })]).run_settings.get('old'))
    .toMatchObject({ approve: true, test_cmd: 'make test', deploy_cmd: null, deleted_at: null })
})

// SPEC §8.2: the device mirrors who allowed a bot to start, as the server sets it.
test('mirrors issues.run_by: the bot owner allows, another member takes it back', () => {
  const actors = new Map([
    ['me', { id: 'me', kind: 'human' }], ['minji', { id: 'minji', kind: 'human' }],
    ['my-bot', { id: 'my-bot', kind: 'bot', owner_id: 'me' }], ['her-bot', { id: 'her-bot', kind: 'bot', owner_id: 'minji' }],
  ])
  const issue: Record<string, unknown> = { id: 'i', title: 't', description: '', status: 'backlog', assignee_id: 'my-bot', run_by: null }
  const after = (prior: Record<string, unknown> | undefined, sent: Record<string, unknown>, me: string) =>
    runByAfter(prior, { ...(prior ?? issue), ...sent }, sent, actors, me)
  expect(after(undefined, { status: 'todo' }, 'me')).toBe('me')
  expect(after(undefined, { status: 'todo' }, 'minji')).toBe(null)
  expect(after(issue, { status: 'todo' }, 'minji')).toBe(null)
  expect(after(issue, { status: 'todo' }, 'me')).toBe('me')
  const allowed = { ...issue, status: 'todo', run_by: 'me' }
  expect(after(allowed, { priority: 2 }, 'minji')).toBe('me')
  expect(after(allowed, { title: 'B가 바꿈' }, 'minji')).toBe(null)
  expect(after(allowed, { assign_effort: 'high' }, 'minji')).toBe(null)
  expect(after(allowed, { title: '내가 바꿈' }, 'me')).toBe('me')
  expect(after({ ...allowed, assignee_id: 'her-bot', run_by: 'minji' }, { status: 'todo' }, 'minji')).toBe('minji')
})
