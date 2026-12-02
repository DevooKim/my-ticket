import { Link } from '@tanstack/react-router'
import { CircleDot, Pause, X } from 'lucide-react'
import { ActorName, ProjectName } from './issue-ui'
import { useIssues, useRows } from './store/hooks'
import { issueNumber, issueRef } from './store/model'

const kinds = {
  review: { label: '리뷰 요청', Icon: CircleDot, style: 'text-brand' },
  question: { label: '질문', Icon: Pause, style: 'text-status-ask' },
  failed: { label: '실패', Icon: X, style: 'text-destructive' },
}

export function Inbox() {
  return <p className="glass-panel rounded-xl p-4 text-muted-foreground">확인할 것이 없습니다</p>
}

export function NoticeList() {
  const notices = useRows('notices').filter(notice => notice.resolved_at == null)
  const issues = useIssues()
  const projects = useRows('projects')
  const actors = useRows('actors')
  const runs = useRows('runs')
  if (!notices.length) return <Inbox />
  const issueMap = new Map(issues.map(issue => [issue.id, issue]))
  const projectMap = new Map(projects.map(project => [project.id, project]))
  const actorMap = new Map(actors.map(actor => [actor.id, actor]))
  const runMap = new Map(runs.map(run => [run.id, run]))
  return <div className="grid max-w-2xl gap-3">{notices.map(notice => {
    const kind = kinds[notice.type as keyof typeof kinds]
    const issue = typeof notice.issue_id === 'string' ? issueMap.get(notice.issue_id) : undefined
    if (!kind || !issue) return null
    const project = projectMap.get(issue.project_id)
    const run = runMap.get(notice.run_id)
    const actor = actorMap.get(run?.bot_id)
    const summary = run?.error || run?.summary
    return <article className="glass-panel project-card" key={String(notice.id)}>
      <div className="flex flex-wrap items-center gap-2 text-[13px] text-muted-foreground">
        <kind.Icon className={kind.style} />{kind.label}{project && <ProjectName project={project} />}
        <span className="issue-key">{issueNumber(issue, project)}</span>{actor && <ActorName actor={actor} badge />}
      </div>
      <h2 className="text-base font-medium"><Link to="/issue/$ref" params={{ ref: issueRef(issue, project) }}>{issue.title}</Link></h2>
      {typeof summary === 'string' && <p className="text-muted-foreground">{summary}</p>}
    </article>
  })}</div>
}
