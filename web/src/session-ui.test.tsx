import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'
import { connectionLabel, UpdatePrompt } from './session-ui'

const pwa = vi.hoisted(() => ({ ready: false }))
vi.mock('./store/hooks', () => ({}))
vi.mock('./store/client', () => ({}))
vi.mock('./pwa', () => ({ reopenWithUpdate: () => undefined, checkForUpdate: () => undefined, useUpdateReady: () => pwa.ready }))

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

test('an update prompt that names the new version, and a release notice that opens the notes', () => {
  pwa.ready = true
  expect(renderToStaticMarkup(<UpdatePrompt />)).not.toContain('→')
  pwa.ready = false
  const html = renderToStaticMarkup(<UpdatePrompt announce="1.2.3" />)
  expect(html).toContain('업데이트되었습니다.')
  expect(html).toContain('1.2.3')
  expect(html).toContain('변경 내용')
  expect(html).not.toContain('새 버전이 있습니다.')
})
