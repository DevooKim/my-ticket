import { useMemo } from 'react'
import { Link } from '@tanstack/react-router'
import { ChevronRight, Settings } from 'lucide-react'
import { Button } from './components/ui/button'
import { IssueList } from './issue-list'
import { NewProject } from './project-settings'
import { AskGlyph, FailGlyph } from './glyphs'
import { useInbox } from './inbox'
import { ActorName, ProjectName, actorLabel, StatusIcon, finishText, statusKeys, statuses } from './issue-ui'
import { ciLabel, pullRequest } from './notices'
import { PullLink, RunDots, RunStateIcon } from './run-block'
import { runStateLabel } from './runs'
import { useIssues, useRows } from './store/hooks'
import { issueNumber, issueRef, myRunSettings, type Project, type Row, type Status } from './store/model'
import { currentAccount } from './account'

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

const onTheJob = new Set(['starting', 'running', 'waiting', 'waiting_children', 'finishing'])

// Runs that belong to a project's issues, newest attempt of each issue only.
function useProjectRuns() {
  const runs = useRows('runs')
  const issues = useIssues()
  return useMemo(() => {
    const projectOf = new Map(issues.map(issue => [issue.id, issue.project_id]))
    const latest = new Map<string, Row>()
    for (const run of runs) {
      const prior = latest.get(String(run.issue_id))
      if (projectOf.has(String(run.issue_id)) && (!prior || Number(run.attempt) > Number(prior.attempt))) latest.set(String(run.issue_id), run)
    }
    const byProject = new Map<string, Row[]>()
    for (const run of latest.values()) {
      const id = projectOf.get(String(run.issue_id)) ?? ''
      byProject.set(id, [...(byProject.get(id) ?? []), run])
    }
    return byProject
  }, [runs, issues])
}

// Which bots are working in a project, and what waits on me there (phone card, SPEC §10.2).
function ProjectNow({ project, runs }: { project: Project; runs: readonly Row[] }) {
  const items = useInbox().filter(item => item.project?.id === project.id)
  const actors = useRows('actors')
  const names = [...new Set(runs.filter(run => String(run.state) === 'running' || String(run.state) === 'starting' || String(run.state) === 'finishing')
    .map(run => {
      // Another member's bot goes by "봇 · 주인" here too (SPEC §10.2).
      const bot = actors.find(actor => actor.id === run.bot_id)
      return bot ? actorLabel(bot, actors.find(actor => actor.id === bot.owner_id), currentAccount() ?? '') : ''
    }).filter(Boolean))]
  const asks = items.filter(item => item.notice.type === 'question').length
  const failed = items.filter(item => item.notice.type === 'failed').length
  if (!names.length && !asks && !failed) return null
  return <div className="project-now">
    {names.length > 0 && <span><RunDots />{names.join(', ')}</span>}
    {asks > 0 && <span><AskGlyph />질문 {asks}</span>}
    {failed > 0 && <span><FailGlyph />실패 {failed}</span>}
  </div>
}

export function Projects() {
  const projects = useRows('projects').filter(project => project.archived_at == null)
  const totals = useProjectCounts()
  const projectRuns = useProjectRuns()
  return <div className="project-cards">
    {projects.map(project => <Link key={project.id} to="/projects/$projectId" params={{ projectId: project.id }} className="glass-panel project-card">
      <div className="flex items-center gap-2">
        <h2 className="min-w-0 text-base font-medium"><ProjectName project={project} /></h2>
        <span className="issue-key">{project.key}</span>
        <span className="ml-auto issue-key">{Object.values(totals.get(project.id) ?? {}).reduce((sum, n) => sum + n, 0)}</span><ChevronRight />
      </div>
      <Counts counts={totals.get(project.id)} />
      <ProjectNow project={project} runs={projectRuns.get(project.id) ?? []} />
    </Link>)}
    {!projects.length && <p className="text-muted-foreground">프로젝트 없음</p>}
    <NewProject to="/projects/$projectId/settings" trigger={<Button size="lg" className="justify-self-start">프로젝트 만들기</Button>} />
  </div>
}

// Open pull requests and the bots on the job, under the project facts (SPEC §10.2).
function ProjectAside({ project }: { project: Project }) {
  const issues = useIssues()
  const projects = useRows('projects')
  const actors = useRows('actors')
  const runs = useProjectRuns().get(project.id) ?? []
  const issueOf = (run: Row) => issues.find(issue => issue.id === run.issue_id)
  const pulls = runs.filter(run => run.pr_number != null && run.state !== 'succeeded' && run.pr_state !== 'merged' && run.pr_state !== 'closed')
  const working = runs.filter(run => onTheJob.has(String(run.state)))
  const link = (run: Row) => { const issue = issueOf(run); return issue && { to: '/issue/$ref' as const, params: { ref: issueRef(issue, projects.find(item => item.id === issue.project_id)) } } }
  return <>
    {pulls.length > 0 && <>
      <h2 className="project-aside-label">PR <span className="font-mono">{pulls.length}</span></h2>
      {pulls.map(run => { const issue = issueOf(run); const target = link(run); return issue && target && <div key={String(run.id)} className="glass-panel project-run">
        <span className="flex min-w-0 items-center gap-2">
          <span className="issue-key">{pullRequest(run) ? <PullLink run={run} short /> : `#${String(run.pr_number)}`}</span>
          <Link {...target} className="truncate font-medium">{issue.title}</Link>
        </span>
        <span className="text-[13px] leading-4 text-muted-foreground">{[ciLabel(run), runStateLabel(run.state)].filter(Boolean).join(' · ')}</span>
      </div> })}
    </>}
    {working.length > 0 && <>
      <h2 className="project-aside-label">실행 중 <span className="font-mono">{working.length}</span></h2>
      <div className="glass-panel project-run">
        {working.map(run => { const issue = issueOf(run); const target = link(run); return issue && target && <Link key={String(run.id)} {...target} className="project-run-line">
          <RunStateIcon state={String(run.state)} /><span className="issue-key">{issueNumber(issue, project)}</span>
          <span className="ml-auto"><ActorName actor={actors.find(actor => actor.id === run.bot_id)} badge /></span>
        </Link> })}
      </div>
    </>}
  </>
}

export function ProjectView({ project }: { project: Project }) {
  const repos = useRows('project_repos')
  // When done is each member's own (SPEC §6.1): this shows mine.
  const settings = myRunSettings(useRows('run_settings'), project.id, currentAccount())
  const totals = useProjectCounts()
  const paths = repos.filter(repo => repo.project_id === project.id).map(repo => String(repo.path))
  return <div className="project-layout">
    <div className="project-issues">
      <div className="glass-panel project-card"><Counts counts={totals.get(project.id)} /></div>
      <IssueList key={project.id} projectId={project.id} />
    </div>
    <div className="project-side">
    <aside className="glass-panel project-info">
      <dl>
        <div><dt>저장소</dt><dd className="font-mono">{String(project.github_repo || paths.join(', ') || '없음')}</dd></div>
        <div><dt>브랜치</dt><dd className="font-mono">{String(project.default_branch ?? 'main')}</dd></div>
        <div><dt>머지</dt><dd>{project.merge_via === 'github' ? 'GitHub PR' : '로컬'}</dd></div>
        <div><dt>완료 시</dt><dd>{finishText.get(String(settings?.finish ?? 'review')) ?? '리뷰 요청'}</dd></div>
      </dl>
      <Button variant="outline" className="mobile-control lg:hidden" render={<Link to="/projects/$projectId/settings" params={{ projectId: project.id }} />} nativeButton={false}><Settings />프로젝트 설정</Button>
    </aside>
    <ProjectAside project={project} />
    </div>
  </div>
}
