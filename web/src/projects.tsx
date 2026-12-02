import { useMemo } from 'react'
import { Link } from '@tanstack/react-router'
import { ChevronRight, Settings } from 'lucide-react'
import { Button } from './components/ui/button'
import { IssueList } from './issue-list'
import { ProjectName, StatusIcon, finishText, statusKeys, statuses } from './issue-ui'
import { useIssues, useRows } from './store/hooks'
import type { Project, Status } from './store/model'

const barColors: Record<Status, string> = {
  in_progress: 'var(--foreground)', in_review: 'var(--brand)', todo: 'var(--muted-foreground)',
  backlog: 'var(--backlog-bar)', done: 'var(--status-done)', canceled: 'var(--faint)',
}

function useProjectCounts() {
  const issues = useIssues()
  return useMemo(() => {
    const totals = new Map<string, Partial<Record<Status, number>>>()
    for (const issue of issues) {
      const counts = totals.get(issue.project_id) ?? {}
      totals.set(issue.project_id, counts)
      counts[issue.status] = (counts[issue.status] ?? 0) + 1
    }
    return totals
  }, [issues])
}

function Counts({ counts }: { counts?: Partial<Record<Status, number>> }) {
  const populated = statusKeys.filter(status => counts?.[status])
  if (!populated.length) return <span className="text-faint text-[13px]">이슈 없음</span>
  return <>
    <div className="status-bar" aria-hidden="true">{populated.map(status => <i key={status} style={{ flex: `${counts?.[status]} 1 0`, background: barColors[status] }} />)}</div>
    <div className="status-counts">{populated.map(status => <span key={status}><StatusIcon status={status} />{statuses[status]}<b>{counts?.[status]}</b></span>)}</div>
  </>
}

export function Projects() {
  const projects = useRows('projects')
  const totals = useProjectCounts()
  return <div className="project-cards">
    {projects.map(project => <Link key={project.id} to="/projects/$projectId" params={{ projectId: project.id }} className="glass-panel project-card">
      <div className="flex items-center gap-2">
        <h2 className="min-w-0 text-base font-medium"><ProjectName project={project} /></h2>
        <span className="issue-key">{project.key}</span>
        <span className="ml-auto issue-key">{Object.values(totals.get(project.id) ?? {}).reduce((sum, n) => sum + n, 0)}</span><ChevronRight />
      </div>
      <Counts counts={totals.get(project.id)} />
    </Link>)}
    {!projects.length && <p className="text-muted-foreground">프로젝트 없음</p>}
    <Button render={<Link to="/settings" />} nativeButton={false} size="lg" className="justify-self-start">프로젝트 만들기</Button>
  </div>
}

export function ProjectView({ project }: { project: Project }) {
  const repos = useRows('project_repos')
  const totals = useProjectCounts()
  const paths = repos.filter(repo => repo.project_id === project.id).map(repo => String(repo.path))
  return <div className="project-layout">
    <div className="project-issues">
      <div className="glass-panel project-card"><Counts counts={totals.get(project.id)} /></div>
      <IssueList key={project.id} projectId={project.id} />
    </div>
    <aside className="glass-panel project-info">
      <dl>
        <div><dt>저장소</dt><dd className="font-mono">{String(project.github_repo || paths.join(', ') || '없음')}</dd></div>
        <div><dt>브랜치</dt><dd className="font-mono">{String(project.default_branch ?? 'main')}</dd></div>
        <div><dt>머지</dt><dd>{project.merge_via === 'github' ? 'GitHub PR' : '로컬'}</dd></div>
        <div><dt>완료 시</dt><dd>{finishText.get(String(project.finish)) ?? '리뷰 요청'}</dd></div>
      </dl>
      <Button variant="outline" className="mobile-control" render={<Link to="/settings/$projectId" params={{ projectId: project.id }} />} nativeButton={false}><Settings />설정</Button>
    </aside>
  </div>
}
