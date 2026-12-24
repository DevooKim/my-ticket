import { expect, test } from 'vitest'
import { attachCommand, menuChoices, splitScreen, terminalStays, toolName } from './terminal'

test('copies the command of the tool a run was started with, only for a run with a terminal', () => {
  expect(attachCommand({ tool: 'tern', terminal: '4294967299' })).toBe('tern focus 4294967299')
  expect(attachCommand({ tool: 'tern', terminal: 'mt:4294967299' })).toBe('mt open 4294967299')
  expect(attachCommand({ tool: 'herdr', terminal: 't98' })).toBe('hc attach t98')
  expect(attachCommand({ tool: 'fake', terminal: 'fake/1' })).toBeUndefined()
  expect(attachCommand({ tool: 'tern', terminal: '' })).toBeUndefined()
  expect(attachCommand({ tool: 'tern', terminal: null })).toBeUndefined()
  expect([toolName('tern'), toolName('herdr'), toolName('other'), toolName(undefined)]).toEqual(['Tern', 'Herdr', 'other', ''])
})

test.each([
  ['an open run', { state: 'reviewing', tool: 'herdr' }, true, 'in_review', true],
  ['the last failed run', { state: 'failed', tool: 'tern' }, true, 'in_progress', true],
  ['a failed run another attempt followed', { state: 'failed', tool: 'tern' }, false, 'in_progress', false],
  ['a failed run of a closed issue', { state: 'failed', tool: 'tern' }, true, 'canceled', false],
  ['a failed run in Herdr', { state: 'failed', tool: 'herdr' }, true, 'in_progress', false],
  ['a canceled run', { state: 'canceled', tool: 'tern' }, true, 'todo', false],
])('%s: its terminal can still be opened', (_, run, latest, status, stays) => {
  expect(terminalStays(run, latest, { status })).toBe(stays)
})

test('finds the numbered menu an agent waits at', () => {
  const keys = (screen: string) => menuChoices(screen).map(choice => `${choice.key} ${choice.label}`)
  expect(keys('Hooks need review\n› 1. Review hooks\n  2. Trust all and continue\n  Press enter to confirm')).toEqual(['1 Review hooks', '2 Trust all and continue'])
  expect(keys('│ Do you want to proceed?   │\n│ ❯ 1. Yes                  │\n│   2. No                   │')).toEqual(['1 Yes', '2 No'])
  // The plan above the question is a list too; the menu is the one with the cursor.
  expect(keys('1. Read a\n2. Write b\n3. Test\nGo on?\n  1) Yes\n❯ 2) No')).toEqual(['1 Yes', '2 No'])
  expect(keys('1. Read a\n2. Write b\n> Yes, I trust this folder\n  No, exit')).toEqual([])
  expect(keys('❯ 1. Only one')).toEqual([])
  // A choice the terminal wrapped, or with a description under it, reads as one.
  expect(keys(" ❯ 1. Yes\n   2. Yes, and don't ask again for mkdir in\n      /tmp/web\n   3. No\n Esc to cancel")).toEqual(['1 Yes', "2 Yes, and don't ask again for mkdir in /tmp/web", '3 No'])
  // The person's own list further up is not what the terminal asks now.
  expect(keys('❯ 1. Fix a\n  2. Fix b\n⏺ Done\n⏺ Read x\n⏺ Wrote y\nTrust it?\n> Yes')).toEqual([])
  expect(keys(`❯ ${Array.from({ length: 10 }, (_, i) => `${i + 1}. x`).join('\n')}`)).toEqual([])
})

test('takes the screen off a question or a failure, and leaves other text whole', () => {
  expect(splitScreen('터미널에서 확인 필요\n\n  Trust it?\n\n> Yes')).toEqual({ head: '터미널에서 확인 필요', screen: '  Trust it?\n\n> Yes' })
  expect(splitScreen('에이전트가 시작하지 못함 (종료 코드 1)\n\nerror: no such model')).toEqual({ head: '에이전트가 시작하지 못함 (종료 코드 1)', screen: 'error: no such model' })
  expect(splitScreen('터미널에서 확인 필요')).toEqual({ head: '터미널에서 확인 필요', screen: '' })
  expect(splitScreen('색을 정해 주세요\n\n빨강과 파랑')).toEqual({ head: '색을 정해 주세요\n\n빨강과 파랑', screen: '' })
})
