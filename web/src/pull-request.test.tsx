import { renderToStaticMarkup } from 'react-dom/server'
import { afterEach, expect, test, vi } from 'vitest'
import { approve } from './inbox'
import type { InboxItem } from './notices'
import { PullLink } from './run-block'

const { request, notify } = vi.hoisted(() => ({ request: vi.fn(), notify: vi.fn() }))
vi.mock('./store/hooks', () => ({ store: { request, notify } }))

const item = (run: InboxItem['run']): InboxItem => ({
  notice: { id: 'n1', type: 'review' },
  issue: { id: 'i1', project_id: 'p1', title: '목록 이미지 늦게 뜸', number: 41, status: 'in_review', created_at: '' },
  run,
})

afterEach(() => { vi.unstubAllGlobals(); vi.clearAllMocks() })

test('approving a pull request opens it and says to merge there, without a request', () => {
  const open = vi.fn()
  vi.stubGlobal('window', { open })
  approve(item({ id: 'r1', pr_number: 12, pr_url: 'https://github.com/acme/web-app/pull/12' }))
  expect(open).toHaveBeenCalledWith('https://github.com/acme/web-app/pull/12', '_blank', 'noopener,noreferrer')
  expect(notify).toHaveBeenCalledWith('GitHub에서 머지하세요', true)
  expect(request).not.toHaveBeenCalled()
})

test('approving without a pull request is the usual request', () => {
  approve(item({ id: 'r1' }))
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
