import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'
import { connectionLabel, UpdatePrompt } from './session-ui'

const pwa = vi.hoisted(() => ({ ready: false }))
vi.mock('./store/hooks', () => ({}))
vi.mock('./store/client', () => ({}))
vi.mock('./pwa', () => ({ reopenWithUpdate: () => undefined, useUpdateReady: () => pwa.ready }))

test.each([
  [true, true, '온라인'],
  [false, true, '다시 연결 중'],
  [false, false, '오프라인'],
])('connection label for socket %s, device %s', (socket, device, label) => {
  expect(connectionLabel(socket, device)).toBe(label)
})

test('update prompt shows only when a new version is waiting', () => {
  pwa.ready = false
  expect(renderToStaticMarkup(<UpdatePrompt />)).toBe('')
  pwa.ready = true
  const html = renderToStaticMarkup(<UpdatePrompt />)
  expect(html).toContain('새 버전이 있습니다.')
  expect(html).toContain('다시 열기')
})
