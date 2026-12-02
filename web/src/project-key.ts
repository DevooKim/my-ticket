import type { Row } from './store/model'

// The server accepts 2 to 5 letters A-Z and the key must be unique, archived projects included (SQL CHECK and UNIQUE
// in 00001_schema.sql). The form uppercases what the user types, so lowercase input is fine; digits and non-ASCII are not.
export function projectKeyProblem(input: string, projects: readonly Row[], selfId?: string): string | undefined {
  const typed = input.trim()
  if (!/^[A-Za-z]{2,5}$/.test(typed)) return '키는 영문 2~5자'
  const key = typed.toUpperCase()
  if (projects.some(project => project.id !== selfId && String(project.key).toUpperCase() === key)) return '이미 있는 키'
  return undefined
}
