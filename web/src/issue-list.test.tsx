import { expect, test, vi } from 'vitest'
import { assigneeChoices, isMyIssue, matchesFilters, reviewerChoices } from './issue-list'
import { actorLabel } from './issue-ui'
import type { Issue } from './store/model'

vi.mock('./store/hooks', () => ({}))

test('combines project, actor, label and priority filters', () => {
  const issue: Issue = { id: 'issue', title: '알림 시간 설정', number: 1, status: 'todo', created_at: '', project_id: 'p', priority: 1, assignee_id: 'a' }
  const filters = { project: 'p', actor: 'a', label: 'l', priority: '1' }
  // The label filter is a name: the same name in every project matches.
  const links = new Map([['l2', { id: 'link' }]])
  const names = new Map([['l1', 'l'], ['l2', 'l']])
  expect(matchesFilters(issue, filters, links, names)).toBe(true)
  for (const field of ['project', 'actor', 'label', 'priority'] as const) {
    expect(matchesFilters(issue, { ...filters, [field]: 'wrong' }, links, names)).toBe(false)
  }
  expect(matchesFilters(issue, { ...filters, label: '' }, links, names)).toBe(false)
  expect(matchesFilters({ ...issue, assignee_id: null }, { ...filters, actor: '', label: '' }, undefined, names)).toBe(true)
})

// SPEC §10.2: members of the issue's project with me first, then my own bots; never another member's bot.
test('offers members and my bots as assignees', () => {
  const actors = [
    { id: 'minji', kind: 'human', name: '민지' }, { id: 'me', kind: 'human', name: '서연' }, { id: 'junho', kind: 'human', name: '준호' },
    { id: 'outsider', kind: 'human', name: '가람' },
    { id: 'opus', kind: 'bot', name: 'claude-opus', owner_id: 'me' }, { id: 'sonnet', kind: 'bot', name: 'sonnet', owner_id: 'minji' },
  ]
  const members = [
    { id: 'm1', project_id: 'web', actor_id: 'me' }, { id: 'm2', project_id: 'web', actor_id: 'minji' },
    { id: 'm3', project_id: 'app', actor_id: 'me' }, { id: 'm4', project_id: 'app', actor_id: 'junho' },
  ]
  const ids = (project?: string) => assigneeChoices(actors, members, 'me', project).map(choice => `${choice.group ?? ''}:${choice.id}`)
  expect(ids('web')).toEqual([':', '멤버:me', '멤버:minji', '내 봇:opus'])
  // The filter has no project: the members of all my projects.
  expect(ids()).toEqual([':', '멤버:me', '멤버:minji', '멤버:junho', '내 봇:opus'])
  expect(reviewerChoices(actors, members, 'web').map(choice => choice.id)).toEqual(['minji', 'me', 'opus', 'sonnet'])
  expect(actorLabel(actors[5]!, actors[0], 'me')).toBe('sonnet · 민지')
  expect(actorLabel(actors[4]!, actors[1], 'me')).toBe('claude-opus')
})

test('내 이슈 matches only issues assigned to me or my own bots (SPEC §10.2)', () => {
  const actors = new Map([
    ['me', { id: 'me', kind: 'human', name: '서연' }],
    ['minji', { id: 'minji', kind: 'human', name: '민지' }],
    ['my-bot', { id: 'my-bot', kind: 'bot', name: 'claude-opus', owner_id: 'me' }],
    ['her-bot', { id: 'her-bot', kind: 'bot', name: 'sonnet', owner_id: 'minji' }],
  ])
  const make = (assignee_id: string | null): Issue => ({ id: 'i', project_id: 'p', number: 1, title: 't', status: 'todo', created_at: '', assignee_id })
  expect(isMyIssue(make('me'), actors, 'me')).toBe(true)
  expect(isMyIssue(make('my-bot'), actors, 'me')).toBe(true)
  expect(isMyIssue(make('minji'), actors, 'me')).toBe(false)
  expect(isMyIssue(make('her-bot'), actors, 'me')).toBe(false)
  expect(isMyIssue(make(null), actors, 'me')).toBe(false)
})

test('the assignee filter finds a member with their bots, and a bot alone (SPEC §10.2)', () => {
  const actors = new Map([
    ['me', { id: 'me', kind: 'human', name: '서연' }],
    ['minji', { id: 'minji', kind: 'human', name: '민지' }],
    ['my-bot', { id: 'my-bot', kind: 'bot', name: 'claude-opus', owner_id: 'me' }],
    ['her-bot', { id: 'her-bot', kind: 'bot', name: 'sonnet', owner_id: 'minji' }],
  ])
  const make = (assignee_id: string | null): Issue => ({ id: 'i', project_id: 'p', number: 1, title: 't', status: 'todo', created_at: '', assignee_id })
  const shown = (actor: string) => ['me', 'minji', 'my-bot', 'her-bot', null]
    .filter(id => matchesFilters(make(id), { project: '*', actor, label: '*', priority: '*' }, undefined, new Map(), actors))
  expect(shown('minji')).toEqual(['minji', 'her-bot'])
  expect(shown('me')).toEqual(['me', 'my-bot'])
  expect(shown('my-bot')).toEqual(['my-bot'])
  expect(shown('')).toEqual([null])
})
