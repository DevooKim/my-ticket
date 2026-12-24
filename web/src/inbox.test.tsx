import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'
import { Inbox, NoticeActions, RetryButton, ReviewActions, RunNoticeActions } from './inbox'
import type { InboxItem } from './notices'

const runners = vi.hoisted(() => ({ rows: [{ id: 'm1', name: 'mac' }] }))
vi.mock('./store/hooks', () => ({ useRows: () => runners.rows }))
vi.mock('./sheet-history', () => ({ useSheetHistory: () => undefined }))

const item = (notice: Partial<InboxItem['notice']>): InboxItem => ({
  notice: { id: 'n1', type: 'question', ...notice },
  issue: { id: 'i1', project_id: 'p1', title: '알림 시간 설정', number: 17, status: 'in_progress', created_at: '' },
  run: { id: 'r1', runner_id: 'm1', tool: 'tern', terminal: '4294967299', state: 'waiting' },
})

test('renders the empty inbox', () => {
  const html = renderToStaticMarkup(<Inbox />)
  expect(html).toContain('>확인할 것이 없습니다</p>')
})

test('an mt ask gets an answer field; a terminal dialog gets the screen and keys in both views', () => {
  const ask = renderToStaticMarkup(<NoticeActions item={item({ in_terminal: false })} />)
  expect(ask).toContain('placeholder="답변 입력"')
  expect(ask).not.toContain('터미널에서 확인 필요')
  const prompt = item({ in_terminal: true, body: '터미널에서 확인 필요\n\n  Trust this folder?\n> No' })
  const dialog = renderToStaticMarkup(<NoticeActions item={prompt} />)
  expect(dialog).toContain('터미널 명령 복사: tern focus 4294967299')
  expect(dialog).toContain('title="tern focus 4294967299"')
  const run = renderToStaticMarkup(<RunNoticeActions item={prompt} />)
  expect(run).not.toContain('터미널 명령 복사')
  for (const html of [dialog, run]) {
    expect(html).toContain('터미널에서 확인 필요')
    expect(html).toMatch(/<pre[^>]*> {2}Trust this folder\?/)
    for (const label of ['위', '아래', '터미널 입력']) expect(html).toContain(`aria-label="${label}"`)
    expect(html).toContain('Enter')
    expect(html).toContain('Esc')
    expect(html).not.toContain('답변 입력')
  }
})

test('a numbered menu gets a button for each choice', () => {
  const menu = renderToStaticMarkup(<NoticeActions item={item({ in_terminal: true, body: '터미널에서 확인 필요\n\n❯ 1. Yes\n  2. No' })} />)
  expect(menu).toMatch(/<button[^>]*><span[^>]*>1<\/span>Yes<\/button>/)
  expect(menu).toMatch(/<button[^>]*><span[^>]*>2<\/span>No<\/button>/)
})

test('with more than one runner the terminal command names its machine', () => {
  runners.rows = [{ id: 'm1', name: 'mac' }, { id: 's1', name: 'server' }]
  const dialog = renderToStaticMarkup(<NoticeActions item={item({ in_terminal: true })} />)
  expect(dialog).toContain('title="tern focus 4294967299 (mac에서 실행)"')
})

test('a failure offers 재실행 and 닫기', () => {
  const failed = renderToStaticMarkup(<NoticeActions item={item({ type: 'failed' })} />)
  expect(failed).toContain('재실행')
  expect(failed).toContain('닫기')
})

test('a sub-issue under review needs no inbox item to be approved or sent back', () => {
  const html = renderToStaticMarkup(<ReviewActions item={{ issue: item({}).issue }} size="default" />)
  expect(html).toContain('승인')
  expect(html).toContain('수정 요청')
  expect(renderToStaticMarkup(<RetryButton run={{ id: 'r1' }} size="default" />)).toContain('재실행')
})
