import { expect, test } from 'vitest'
import { trustResults, trustText } from './repo-trust'

test('trust results read per ADE in the settings words', () => {
  const results = trustResults({ trust: '[{"ade":"claude","result":"registered"},{"ade":"codex","result":"trusted"},{"ade":"agy","result":"unsupported"},{"ade":"codex","result":"failed","reason":"설정 파일 형식이 다름"},{"bad":1}]' })
  expect(results?.map(trustText)).toEqual(['Claude Code 등록됨', 'Codex 이미 신뢰됨', 'Antigravity 지원 안 함', 'Codex 실패: 설정 파일 형식이 다름'])
  expect(trustResults({ trust: null })).toBeUndefined()
  expect(trustResults({ trust: 'not json' })).toBeUndefined()
})
