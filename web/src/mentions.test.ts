import { expect, test } from 'vitest'
import { activeMentionQuery, applyMention, filterMentionMembers, ownBotMentions, projectMentionMembers } from './mentions'

test('lists human members of the project with a login', () => {
  const actors = [
    { id: 'u1', kind: 'human', name: '서연', login: 'seoyeon' },
    { id: 'u2', kind: 'human', name: '민지', login: 'minji' },
    { id: 'u3', kind: 'human', name: '외부', login: 'outsider' },
    { id: 'u4', kind: 'human', name: '아이디없음', login: null },
    { id: 'b1', kind: 'bot', name: 'claude-opus', owner_id: 'u1' },
  ]
  const members = [
    { id: 'm1', project_id: 'p1', actor_id: 'u1' },
    { id: 'm2', project_id: 'p1', actor_id: 'u2' },
    { id: 'm3', project_id: 'p1', actor_id: 'u4' },
    { id: 'm4', project_id: 'p2', actor_id: 'u3' },
  ]
  expect(projectMentionMembers(actors, members, 'p1')).toEqual([
    { id: 'u2', name: '민지', login: 'minji' },
    { id: 'u1', name: '서연', login: 'seoyeon' },
  ])
})

test('detects @query at caret and ignores emails or spaces', () => {
  expect(activeMentionQuery('@', 1)).toEqual({ start: 0, end: 1, query: '' })
  expect(activeMentionQuery('안녕 @min', 7)).toEqual({ start: 3, end: 7, query: 'min' })
  expect(activeMentionQuery('user@min', 8)).toBeUndefined()
  expect(activeMentionQuery('@minji 확인', 9)).toBeUndefined()
  expect(applyMention('안녕 @min 확인', 3, 7, 'minji')).toEqual({ value: '안녕 @minji  확인', caret: 10 })
})

test('filters members by name or login', () => {
  const members = [
    { id: 'u1', name: '서연', login: 'seoyeon-work' },
    { id: 'u2', name: '민지', login: 'minji' },
  ]
  expect(filterMentionMembers(members, '').map(m => m.login)).toEqual(['seoyeon-work', 'minji'])
  expect(filterMentionMembers(members, 'min').map(m => m.login)).toEqual(['minji'])
  expect(filterMentionMembers(members, '서연').map(m => m.login)).toEqual(['seoyeon-work'])
})

test('offers my enabled bots whose name fits the login grammar', () => {
  const actors = [
    { id: 'b1', kind: 'bot', name: 'claude-opus' },
    { id: 'b2', kind: 'bot', name: 'Off Bot' },
    { id: 'b3', kind: 'bot', name: 'paused' },
    { id: 'b4', kind: 'bot', name: 'elsewhere' },
    { id: 'u1', kind: 'human', name: 'minji', login: 'minji' },
  ]
  const bots = [{ actor_id: 'b1', enabled: true }, { actor_id: 'b2', enabled: true }, { actor_id: 'b3', enabled: false }]
  expect(ownBotMentions(actors, bots)).toEqual([{ id: 'b1', name: 'claude-opus', login: 'claude-opus' }])
})
