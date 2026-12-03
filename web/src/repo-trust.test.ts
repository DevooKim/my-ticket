import { expect, test } from 'vitest'
import { trustResults, trustSummary } from './repo-trust'

test('trust results read per ADE and skip what is not one', () => {
  const results = trustResults({ trust: '[{"ade":"claude","result":"registered"},{"ade":"codex","result":"trusted"},{"ade":"agy","result":"unsupported"},{"ade":"codex","result":"failed","reason":"설정 파일 형식이 다름"},{"bad":1}]' })
  expect(results?.map(item => `${item.ade} ${item.result}`)).toEqual(['claude registered', 'codex trusted', 'agy unsupported', 'codex failed'])
  expect(trustResults({ trust: null })).toBeUndefined()
  expect(trustResults({ trust: 'not json' })).toBeUndefined()
})

test('trust summary joins what registered and names what failed', () => {
  const read = (trust: string) => trustSummary(trustResults({ trust }) ?? [])
  expect(read('[{"ade":"claude","result":"registered"},{"ade":"codex","result":"trusted"}]')).toEqual({ text: 'Claude Code, Codex 폴더 신뢰 등록됨', failed: false })
  expect(read('[{"ade":"claude","result":"registered"},{"ade":"codex","result":"failed","reason":"설정 파일 없음"},{"ade":"agy","result":"unsupported"}]'))
    .toEqual({ text: 'Claude Code 폴더 신뢰 등록됨 · Codex 폴더 신뢰 실패: 설정 파일 없음 · Antigravity 지원 안 함', failed: true })
  expect(read('[]')).toEqual({ text: '', failed: false })
})
