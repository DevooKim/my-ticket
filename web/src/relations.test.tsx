import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'
import { Picker, pickerResults } from './issue-ui'
import { relationChoices, relationListLimit } from './relations'
import type { Issue, Project, Relation } from './store/model'

vi.mock('./store/hooks', () => ({ useRows: () => [], useIssues: () => [], useBlockers: () => new Map(), store: { request: vi.fn() } }))

const project = { id: 'p1', key: 'WEB' } as Project
const issue = (n: number, extra: Partial<Issue> = {}) => ({
  id: `i${n}`, project_id: 'p1', number: n, title: `이슈 ${n}`, status: 'todo', created_at: `2026-12-03T10:00:${String(n % 60).padStart(2, '0')}Z`, ...extra,
}) as unknown as Issue

const all = Array.from({ length: 200 }, (_, i) => issue(i + 1))
const self = issue(1)
const choices = relationChoices(self, all, [project], [], 'blocked')

test('the add list holds every other issue but draws only the first 50 with a line to search for more', () => {
  expect(choices).toHaveLength(199)
  const { shown, more } = pickerResults(choices, '', relationListLimit)
  expect(shown).toHaveLength(50)
  expect(more).toBe(true)
})

test('searching reaches issues past the 50th', () => {
  const beyond = choices.at(-1)
  if (!beyond) throw new Error('no choices')
  expect(pickerResults(choices, '', relationListLimit).shown.map(c => c.id)).not.toContain(beyond.id)
  const found = pickerResults(choices, beyond.label, relationListLimit)
  expect(found.shown.map(c => c.id)).toEqual([beyond.id])
  expect(found.more).toBe(false)
  // A broad search that still matches over 50 stays cut.
  expect(pickerResults(choices, '이슈 1', relationListLimit)).toMatchObject({ more: true })
  expect(pickerResults(choices, '이슈 1', relationListLimit).shown).toHaveLength(50)
})

test('a picker without a limit draws every match', () => {
  expect(pickerResults(choices, '', undefined)).toMatchObject({ more: false })
  expect(pickerResults(choices, '', undefined).shown).toHaveLength(199)
  expect(pickerResults(choices.slice(0, 50), '', 50).more).toBe(false)
})

test('issues already linked the same way are not offered', () => {
  const linked = [{ id: 'r1', issue_id: 'i2', other_id: 'i1', type: 'blocks' } as Relation]
  expect(relationChoices(self, all, [project], linked, 'blocked').map(c => c.id)).not.toContain('i2')
  expect(relationChoices(self, all, [project], linked, 'related').map(c => c.id)).toContain('i2')
})

test('the picker renders without a portal when closed', () => {
  const html = renderToStaticMarkup(<Picker label="이슈 선택" choices={choices} selected="" onSelect={() => undefined} trigger="이슈 선택" limit={50} />)
  expect(html).toContain('이슈 선택')
  expect(html).not.toContain('검색해서 더 찾기')
})
