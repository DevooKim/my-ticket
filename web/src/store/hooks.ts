import { useEffect, useMemo, useState, useSyncExternalStore } from 'react'
import { LocalStore } from './client'
import { currentAccount } from '../account'
import { findIssue, live, mySettings, openBlockers, type Comment, type Issue, type Project, type Relation, type Row, type Table } from './model'

export const store = new LocalStore()

export function useStore() {
  return useSyncExternalStore(store.subscribe, store.getSnapshot)
}

type TableRow<T extends Table> = T extends 'issues' ? Issue : T extends 'comments' ? Comment : T extends 'projects' ? Project : T extends 'relations' ? Relation : Row

function useTable<T extends Table>(table: T) {
  // The table selects the server row schema; optimistic rows keep the same display fields.
  return useSyncExternalStore(store.subscribe, () => store.getSnapshot().rows[table]) as ReadonlyMap<string, TableRow<T>>
}

export function useRows<T extends Table>(table: T) {
  const rows = useTable(table)
  return useMemo(() => Array.from(rows.values()).filter(live), [rows])
}

// The settings of the account this tab acts for (SPEC §6.1).
export function useMySettings() {
  const rows = useRows('settings')
  const account = currentAccount()
  return useMemo(() => mySettings(rows, account), [rows, account])
}

export function useActor(id: string) {
  const row = useTable('actors').get(id)
  return live(row) ? row : undefined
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

// A project move changes the key under the open URL, so keep following the issue we already resolved.
export function useIssueByRef(ref: string) {
  const issues = useIssues()
  const projects = useRows('projects')
  const found = useMemo(() => findIssue(issues, projects, ref), [issues, projects, ref])
  const [pin, setPin] = useState<{ ref: string; id?: string }>({ ref })
  if (pin.ref !== ref || (found && pin.id !== found.id)) setPin({ ref, id: found?.id })
  return found ?? (pin.ref === ref ? issues.find(issue => issue.id === pin.id) : undefined)
}

export function useActivities(issueID: string) {
  const activities = useRows('activities')
  return useMemo(() => activities.filter(activity => activity.issue_id === issueID), [activities, issueID])
}

// Open blockers per blocked issue; an entry disappears once every blocker is done.
export function useBlockers() {
  const relations = useRows('relations')
  const issues = useIssues()
  return useMemo(() => openBlockers(relations, issues), [relations, issues])
}

// Run events are fetched while `enabled`, and followed live while `live` is also set.
export function useRunLog(run: string, enabled: boolean, live: boolean) {
  useEffect(() => enabled ? store.runEvents.open(run, live) : undefined, [run, enabled, live])
  return useSyncExternalStore(store.runEvents.subscribe, () => store.runEvents.get(run))
}

export function useIssueRuns(issueID: string) {
  const runs = useRows('runs')
  return useMemo(() => runs.filter(run => run.issue_id === issueID), [runs, issueID])
}
