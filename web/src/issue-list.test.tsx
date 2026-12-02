import { expect, test, vi } from 'vitest'
import { matchesFilters } from './issue-list'
import type { Issue } from './store/model'

vi.mock('./store/hooks', () => ({}))

test('combines project, actor, label and priority filters', () => {
  const issue: Issue = { id: 'issue', title: '알림 시간 설정', number: 1, status: 'todo', created_at: '', project_id: 'p', priority: 1, assignee_id: 'a' }
  const filters = { project: 'p', actor: 'a', label: 'l', priority: '1' }
  const links = new Map([['l', { id: 'link' }]])
  expect(matchesFilters(issue, filters, links)).toBe(true)
  for (const field of ['project', 'actor', 'label', 'priority'] as const) {
    expect(matchesFilters(issue, { ...filters, [field]: 'wrong' }, links)).toBe(false)
  }
  expect(matchesFilters(issue, { ...filters, label: '' }, links)).toBe(false)
  expect(matchesFilters({ ...issue, assignee_id: null }, { ...filters, actor: '', label: '' }, undefined)).toBe(true)
})
