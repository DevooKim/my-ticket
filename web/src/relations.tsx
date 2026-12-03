import { useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { Ban, Plus, X } from 'lucide-react'
import { Picker, StatusIcon, type Choice } from './issue-ui'
import { store, useBlockers, useIssues, useRows } from './store/hooks'
import { blockedText, issueNumber, issueRef, uuid7, type Issue, type Project, type Relation } from './store/model'

export type Kind = 'blocked' | 'blocks' | 'related'
const kinds: readonly { id: Kind; label: string }[] = [{ id: 'blocked', label: '선행' }, { id: 'blocks', label: '후행' }, { id: 'related', label: '관련' }]

function kindOf(relation: Relation, me: string): Kind {
  if (relation.type === 'related') return 'related'
  return relation.other_id === me ? 'blocked' : 'blocks'
}

// "선행 이슈 LIB-24" under the title while an unfinished issue still blocks this one.
export function BlockedNotice({ issue }: { issue: Issue }) {
  const blockers = useBlockers()
  const projects = useRows('projects')
  const text = blockedText(issue, blockers.get(issue.id), new Map(projects.map(project => [project.id, project])))
  if (!text) return null
  return <p className="detail-blocked"><Ban />{text}</p>
}

// How many issues the add list draws before asking for a search.
export const relationListLimit = 50

// Every issue that could take this kind of relation, this project's first and
// newest first.
export function relationChoices(issue: Issue, issues: readonly Issue[], projects: readonly Project[], linked: readonly Relation[], kind: Kind): Choice[] {
  const taken = new Set(linked.filter(relation => kindOf(relation, issue.id) === kind).map(relation => relation.issue_id === issue.id ? relation.other_id : relation.issue_id))
  const projectMap = new Map(projects.map(project => [project.id, project]))
  return issues.filter(item => item.id !== issue.id && !taken.has(item.id))
    .sort((a, b) => Number(b.project_id === issue.project_id) - Number(a.project_id === issue.project_id) || b.created_at.localeCompare(a.created_at))
    .map((item): Choice => {
      const key = issueNumber(item, projectMap.get(item.project_id))
      return { id: item.id, label: `${key} ${item.title}`, content: <><StatusIcon status={item.status} /><span className="issue-key">{key}</span><span className="truncate">{item.title}</span></> }
    })
}

function AddRelation({ issue, linked, onDone }: { issue: Issue; linked: readonly Relation[]; onDone: () => void }) {
  const [kind, setKind] = useState<Kind>('blocked')
  const issues = useIssues()
  const projects = useRows('projects')
  const choices = useMemo(() => relationChoices(issue, issues, projects, linked, kind), [issue, issues, kind, linked, projects])
  function add(otherID: string) {
    const args = kind === 'blocked' ? { issue_id: otherID, other_id: issue.id, type: 'blocks' } : { issue_id: issue.id, other_id: otherID, type: kind === 'blocks' ? 'blocks' : 'related' }
    void store.request('relation.create', { id: uuid7(), ...args })
    onDone()
  }
  return <div className="relation-add">
    <div className="segmented" aria-label="관계 종류">
      {kinds.map(item => <button key={item.id} type="button" aria-pressed={kind === item.id} onClick={() => setKind(item.id)}>{item.label}</button>)}
    </div>
    <Picker label="이슈 선택" choices={choices} selected="" onSelect={add} trigger={<><Plus />이슈 선택</>} limit={relationListLimit} />
    <button type="button" className="property-badge" onClick={onDone}>취소</button>
  </div>
}

export function Relations({ issue }: { issue: Issue }) {
  const relations = useRows('relations')
  const issues = useIssues()
  const projects = useRows('projects')
  const [adding, setAdding] = useState(false)
  const projectMap = new Map<string, Project>(projects.map(project => [project.id, project]))
  const issueMap = new Map(issues.map(item => [item.id, item]))
  // A relation is hidden while either end is deleted, as on the server.
  const linked = relations.filter(relation => (relation.issue_id === issue.id || relation.other_id === issue.id)
    && issueMap.has(relation.issue_id) && issueMap.has(relation.other_id))
  const rows = kinds.flatMap(({ id }) => linked.filter(relation => kindOf(relation, issue.id) === id))
  return <section className="relations">
    {rows.length > 0 && <>
      <h2 className="text-[13px] text-faint">관계</h2>
      <ul>{rows.map(relation => {
        const other = issueMap.get(relation.issue_id === issue.id ? relation.other_id : relation.issue_id)
        if (!other) return null
        const project = projectMap.get(other.project_id)
        const label = kinds.find(item => item.id === kindOf(relation, issue.id))?.label
        return <li key={relation.id}>
          <span className="relation-kind">{label}</span>
          <Link to="/issue/$ref" params={{ ref: issueRef(other, project) }}>
            <StatusIcon status={other.status} /><span className="issue-key">{issueNumber(other, project)}</span><span className="truncate">{other.title}</span>
          </Link>
          <button type="button" className="row-control" aria-label={`${issueNumber(other, project)} 관계 삭제`} onClick={() => void store.request('relation.delete', { id: relation.id })}><X /></button>
        </li>
      })}</ul>
    </>}
    {adding ? <AddRelation issue={issue} linked={linked} onDone={() => setAdding(false)} />
      : <button type="button" className="detail-empty detail-add" onClick={() => setAdding(true)}><Plus />관계 추가</button>}
  </section>
}
