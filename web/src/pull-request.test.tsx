import { renderToStaticMarkup } from 'react-dom/server'
import { afterEach, expect, test, vi } from 'vitest'
import { approve } from './inbox'
import type { InboxItem } from './notices'
import { PullLink, PullStatus } from './run-block'

const { request, notify } = vi.hoisted(() => ({ request: vi.fn(), notify: vi.fn() }))
vi.mock('./store/hooks', () => ({ store: { request, notify } }))

const item = (run: InboxItem['run']): InboxItem => ({
  notice: { id: 'n1', type: 'review' },
  issue: { id: 'i1', project_id: 'p1', title: '목록 이미지 늦게 뜸', number: 41, status: 'in_review', created_at: '' },
  run,
})

afterEach(() => { vi.unstubAllGlobals(); vi.clearAllMocks() })

test('approving a pull request is the usual request: the runner merges it', () => {
  approve(item({ id: 'r1', pr_number: 12, pr_url: 'https://github.com/acme/web-app/pull/12' }))
  expect(request).toHaveBeenCalledWith('issue.approve', { id: 'i1' })
  expect(notify).not.toHaveBeenCalled()
})

test('the link opens GitHub in a new tab', () => {
  const run = { pr_number: 12, pr_url: 'https://github.com/acme/web-app/pull/12' }
  expect(renderToStaticMarkup(<PullLink run={run} />)).toContain('href="https://github.com/acme/web-app/pull/12" target="_blank" rel="noreferrer noopener"')
  expect(renderToStaticMarkup(<PullLink run={run} />)).toContain('>PR #12</a>')
  expect(renderToStaticMarkup(<PullLink run={run} short />)).toContain('>#12</a>')
  expect(renderToStaticMarkup(<PullLink run={{ pr_number: 12 }} />)).toBe('')
})

test('the checks show beside the pull request link', () => {
  const run = { pr_number: 12, pr_url: 'https://github.com/acme/web-app/pull/12' }
  const text = (checks?: string) => renderToStaticMarkup(<PullStatus run={{ ...run, checks }} />).replace(/<[^>]+>/g, '')
  expect(text('pending')).toBe('PR #12 · CI 실행 중')
  expect(text('passing')).toBe('PR #12 · CI 통과')
  expect(text('failing')).toBe('PR #12 · CI 실패')
  expect(text('none')).toBe('PR #12')
  expect(text()).toBe('PR #12')
  expect(renderToStaticMarkup(<PullStatus run={{ checks: 'passing' }} />)).toBe('')
})
