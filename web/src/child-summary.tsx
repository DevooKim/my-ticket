import { useMemo } from 'react'
import { StatusIcon } from './issue-ui'
import { useLatestRuns } from './run-marks'
import { useIssues, useRows } from './store/hooks'
import { issueNumber, type Issue } from './store/model'

// Inbox: the sub-issues of a parent under review, how many and one line each.
export function ChildSummary({ issue }: { issue: Issue }) {
  const issues = useIssues()
  const projects = useRows('projects')
  const latest = useLatestRuns()
  const children = useMemo(() => issues.filter(item => item.parent_id === issue.id)
    .sort((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id)), [issues, issue.id])
  if (!children.length) return null
  const done = children.filter(item => item.status === 'done').length
  return <section className="child-summary" aria-label="하위 이슈">
    <h3>하위 이슈 <span className="font-mono">{done}/{children.length}</span></h3>
    <ul>{children.map(item => {
      const run = latest.get(item.id)
      const text = run?.state === 'succeeded' || run?.state === 'reviewing' ? String(run.summary ?? '') : ''
      return <li key={item.id}>
        <StatusIcon status={item.status} /><span className="issue-key">{issueNumber(item, projects.find(project => project.id === item.project_id))}</span>
        <span className="truncate" title={item.title}>{item.title}</span>
        {text && <span className="child-summary-line" title={text}>{text}</span>}
      </li>
    })}</ul>
  </section>
}
