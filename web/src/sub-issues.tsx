import { useState, type FormEvent } from 'react'
import { Link } from '@tanstack/react-router'
import { Plus } from 'lucide-react'
import { Button } from './components/ui/button'
import { StatusIcon } from './issue-ui'
import { store, useIssues, useRows } from './store/hooks'
import { issueNumber, issueRef, uuid7, type Issue } from './store/model'

export function useSubIssues(issue: Issue) {
  const issues = useIssues()
  return issues.filter(item => item.parent_id === issue.id).sort((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id))
}

// Only the parent line is shown on a sub-issue: nesting stops at one level.
export function ParentLink({ issue }: { issue: Issue }) {
  const issues = useIssues()
  const projects = useRows('projects')
  const parent = typeof issue.parent_id === 'string' ? issues.find(item => item.id === issue.parent_id) : undefined
  if (!parent) return null
  const project = projects.find(item => item.id === parent.project_id)
  return <Link to="/issue/$ref" params={{ ref: issueRef(parent, project) }} className="detail-parent">
    <span className="text-faint">상위 이슈</span><span className="issue-key">{issueNumber(parent, project)}</span><span className="truncate">{parent.title}</span>
  </Link>
}

function AddSubIssue({ parent }: { parent: Issue }) {
  const [open, setOpen] = useState(false)
  const [title, setTitle] = useState('')
  async function submit(event: FormEvent) {
    event.preventDefault()
    const text = title.trim()
    if (!text) return
    setTitle('')
    // Created in the parent's project; the server rejects anything else.
    await store.request('issue.create', { id: uuid7(), title: text, project_id: parent.project_id, parent_id: parent.id, status: 'backlog' })
  }
  if (!open) {
    return <button type="button" className="detail-empty detail-add" onClick={() => setOpen(true)}><Plus />하위 이슈 추가</button>
  }
  return <form className="sub-issue-form" onSubmit={event => void submit(event)}>
    <input className="field" aria-label="하위 이슈 제목" placeholder="제목" autoComplete="off" autoFocus value={title}
      onChange={event => setTitle(event.target.value)}
      onKeyDown={event => { if (event.key === 'Escape') { setTitle(''); setOpen(false) } }} />
    <Button type="submit" className="mobile-control" disabled={!title.trim()}>등록</Button>
    <Button type="button" variant="ghost" className="mobile-control" onClick={() => { setTitle(''); setOpen(false) }}>닫기</Button>
  </form>
}

export function SubIssues({ issue }: { issue: Issue }) {
  const children = useSubIssues(issue)
  const projects = useRows('projects')
  if (typeof issue.parent_id === 'string') return null
  const projectMap = new Map(projects.map(project => [project.id, project]))
  const done = children.filter(item => item.status === 'done').length
  return <section className="sub-issues">
    {children.length > 0 && <>
      <h2 className="text-[13px] text-faint">하위 이슈 <span className="font-mono">{done}/{children.length}</span></h2>
      <ul>{children.map(item => {
        const project = projectMap.get(item.project_id)
        return <li key={item.id}><Link to="/issue/$ref" params={{ ref: issueRef(item, project) }}>
          <StatusIcon status={item.status} /><span className="issue-key">{issueNumber(item, project)}</span><span className="truncate">{item.title}</span>
        </Link></li>
      })}</ul>
    </>}
    <AddSubIssue parent={issue} />
  </section>
}
