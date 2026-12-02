import { useMemo, useSyncExternalStore } from 'react'
import { LocalStore } from './client'
import { live, type Comment, type Issue, type Project, type Row, type Table } from './model'

export const store = new LocalStore()

export function useStore() {
  return useSyncExternalStore(store.subscribe, store.getSnapshot)
}

type TableRow<T extends Table> = T extends 'issues' ? Issue : T extends 'comments' ? Comment : T extends 'projects' ? Project : Row

function useTable<T extends Table>(table: T) {
  // The table selects the server row schema; optimistic rows keep the same display fields.
  return useSyncExternalStore(store.subscribe, () => store.getSnapshot().rows[table]) as ReadonlyMap<string, TableRow<T>>
}

export function useRows<T extends Table>(table: T) {
  const rows = useTable(table)
  return useMemo(() => Array.from(rows.values()).filter(live), [rows])
}

export function useIssue(id: string) {
  const row = useTable('issues').get(id)
  return live(row) ? row : undefined
}

export function useIssues() {
  return useRows('issues')
}

export function useComments(issueID: string) {
  const comments = useRows('comments')
  return useMemo(() => comments.filter(comment => comment.issue_id === issueID), [comments, issueID])
}
