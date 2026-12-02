import { expect, test } from 'vitest'
import { projectKeyProblem } from './project-key'

// The same cases the server answers in practice: 2-5 letters A-Z, unique, no digits, dashes, spaces or non-ASCII.
const projects = [{ id: 'web', key: 'WEB' }, { id: 'api', key: 'API' }]

test.each([
  ['WEB2', '키는 영문 2~5자'],
  ['W', '키는 영문 2~5자'],
  ['WEBSIT', '키는 영문 2~5자'],
  ['AB-C', '키는 영문 2~5자'],
  ['웹앱', '키는 영문 2~5자'],
  ['A B', '키는 영문 2~5자'],
  ['ß', '키는 영문 2~5자'],
  ['', '키는 영문 2~5자'],
  ['WEB', '이미 있는 키'],
  ['web', '이미 있는 키'],
  [' api ', '이미 있는 키'],
  ['OPS', undefined],
  ['ops', undefined],
  ['AB', undefined],
  ['ABCDE', undefined],
])('key %j', (input, expected) => {
  expect(projectKeyProblem(input, projects)).toBe(expected)
})

test('a project may keep its own key', () => {
  expect(projectKeyProblem('WEB', projects, 'web')).toBeUndefined()
  expect(projectKeyProblem('API', projects, 'web')).toBe('이미 있는 키')
})
