import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'
import { Inbox, NoticeActions } from './inbox'
import type { InboxItem } from './notices'

vi.mock('./store/hooks', () => ({}))

const item = (notice: Partial<InboxItem['notice']>): InboxItem => ({
  notice: { id: 'n1', type: 'question', ...notice },
  issue: { id: 'i1', project_id: 'p1', title: '알림 시간 설정', number: 17, status: 'in_progress', created_at: '' },
  run: { id: 'r1', terminal: 't9s', state: 'waiting' },
})

test('renders the empty inbox', () => {
  const html = renderToStaticMarkup(<Inbox />)
  expect(html).toContain('>확인할 것이 없습니다</p>')
})

test('an mt ask gets an answer field; a terminal dialog only the attach command', () => {
  const ask = renderToStaticMarkup(<NoticeActions item={item({ in_terminal: false })} />)
  expect(ask).toContain('placeholder="답변 입력"')
  expect(ask).not.toContain('터미널에서 확인 필요')
  const dialog = renderToStaticMarkup(<NoticeActions item={item({ in_terminal: true })} />)
  expect(dialog).toContain('터미널에서 확인 필요')
  expect(dialog).toContain('터미널 명령 복사: hc attach t9s')
  expect(dialog).not.toContain('답변 입력')
})

test('a failure offers 재실행 and 닫기', () => {
  const failed = renderToStaticMarkup(<NoticeActions item={item({ type: 'failed' })} />)
  expect(failed).toContain('재실행')
  expect(failed).toContain('닫기')
})
