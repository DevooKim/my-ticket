import { expect, test } from 'vitest'
import { clearIfSent } from './draft'

test('a saved draft is cleared unless the person kept typing', () => {
  expect(clearIfSent('제목', undefined)('제목')).toBeUndefined()
  expect(clearIfSent('제목', undefined)('제목 수정')).toBe('제목 수정')
  expect(clearIfSent('하위 이슈', '')('하위 이슈')).toBe('')
  expect(clearIfSent('하위 이슈', '')('하위 이슈 둘')).toBe('하위 이슈 둘')
})
