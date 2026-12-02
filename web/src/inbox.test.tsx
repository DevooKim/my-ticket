import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'
import { Inbox } from './inbox'

vi.mock('./store/hooks', () => ({}))

test('renders the empty inbox', () => {
  const html = renderToStaticMarkup(<Inbox />)
  expect(html).toContain('>확인할 것이 없습니다</p>')
})
