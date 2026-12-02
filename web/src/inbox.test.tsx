import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test } from 'vitest'
import { Inbox } from './inbox'

test('renders the empty inbox', () => {
  const html = renderToStaticMarkup(<Inbox />)
  expect(html).toContain('>확인함</h1>')
  expect(html).toContain('>확인할 것이 없습니다</p>')
})
