import { useEffect, useMemo } from 'react'
import { Link } from '@tanstack/react-router'
import { ChevronRight } from 'lucide-react'
import { ActorName, Dot, StatusIcon } from './issue-ui'
import { botGroups } from './bot-runners'
import { BotSwitch, NewBotButton, RunnerTitle, botRoleName } from './settings-bots'
import { RunStateIcon, useNow } from './run-block'
import { RunLine, RunMark, StartRunButton, useLatestRuns } from './run-marks'
import { adeName, botSpec, eventLabel, formatDuration, isOpenRun, maxRunning, ownerMustStart, ownerMustStartText, runDuration, runnerADEs, runnerConnected, runnerState, runnerStateText } from './runs'
import { useBlockers, useMySettings, useRunLog, useRows } from './store/hooks'
import { issueNumber, issueRef, type Issue, type Project, type Row } from './store/model'
import { toolName } from './terminal'

const doing = new Set(['starting', 'running', 'waiting', 'waiting_children', 'finishing'])

// The newest line a running or waiting run wrote, so the card says what the bot is doing now.
function LastLine({ run }: { run: Row }) {
  const state = String(run.state)
  // Only working runs are followed live (at most the concurrent limit); waiting ones just read once.
  const log = useRunLog(String(run.id), state !== 'waiting_children', state === 'running' || state === 'starting')
  const last = state === 'waiting' ? [...log.events].reverse().find(event => event.type === 'question') : log.events.at(-1)
  if (!last) return null
  const text = last.body.split('\n').find(line => line.trim()) ?? ''
  return <p className="bot-last" title={last.body}>{eventLabel(last.type)}: {text}</p>
}

function IssueKey({ issue, project }: { issue: Issue; project?: Project }) {
  return <span className="inline-flex flex-none items-center gap-2">{project && <Dot color={project.color} />}<span className="issue-key">{issueNumber(issue, project)}</span></span>
}

// A sub-issue under its parent's run: its own run's state and newest line, or its status while it has no run.
function ChildRun({ issue, project, run, actor, blockers }: { issue: Issue; project?: Project; run?: Row; actor?: Row; blockers: readonly string[] }) {
  const now = useNow()
  // A failed run still speaks for the sub-issue: it is what the person has to act on.
  const open = run !== undefined && (isOpenRun(run) || run.state === 'failed')
  const duration = open && isOpenRun(run) ? runDuration(run, now) : undefined
  return <li>
    <Link to="/issue/$ref" params={{ ref: issueRef(issue, project) }}>
      {open ? <RunStateIcon state={String(run.state)} /> : <StatusIcon status={issue.status} />}
      <IssueKey issue={issue} project={project} />
      <span className="truncate text-muted-foreground">{issue.title}</span>
      <span className="ml-auto flex flex-none items-center gap-2">{actor && <ActorName actor={actor} badge />}{duration && <span className="issue-key">{duration}</span>}</span>
    </Link>
    {open ? <RunLine run={run} /> : blockers.length > 0 && <p className="run-line">선행 이슈 {blockers.join(', ')}</p>}
  </li>
}

function RunCard({ run, issue, project, bot, kids, actors, projects, latest, blockers }: {
  run: Row; issue?: Issue; project?: Project; bot?: Row; kids: readonly Issue[]; actors: ReadonlyMap<string, Row>; projects: ReadonlyMap<string, Project>
  latest: ReadonlyMap<string, Row>; blockers: ReadonlyMap<string, readonly Issue[]>
}) {
  const now = useNow()
  if (!issue) return null
  const state = String(run.state)
  const duration = runDuration(run, now)
  return <article className="glass-panel bot-card">
    <Link to="/issue/$ref" params={{ ref: issueRef(issue, project) }} className="bot-card-line">
      <RunStateIcon state={state} />
      <IssueKey issue={issue} project={project} />
      <span className="truncate font-medium">{issue.title}</span>
      <span className="ml-auto flex items-center gap-2">{bot && <ActorName actor={bot} badge />}{duration && <span className="issue-key">{duration}</span>}</span>
    </Link>
    {state === 'waiting_children' && <p className="bot-hint">하위 이슈 대기</p>}
    {state !== 'waiting_children' && <LastLine run={run} />}
    {kids.length > 0 && <ul className="bot-kids">{kids.map(kid => <ChildRun key={kid.id} issue={kid} project={projects.get(kid.project_id)} run={latest.get(kid.id)}
      actor={actors.get(String(kid.assignee_id))} blockers={(blockers.get(kid.id) ?? []).map(item => issueNumber(item, projects.get(item.project_id)))} />)}</ul>}
  </article>
}

export function Bots() {
  const runs = useRows('runs')
  const issues = useRows('issues')
  const projects = useRows('projects')
  const actors = useRows('actors')
  const bots = useRows('bots')
  const runners = useRows('runners')
  const blockers = useBlockers()
  const settings = useMySettings()
  const now = useNow()
  const issueMap = useMemo(() => new Map(issues.map(issue => [issue.id, issue])), [issues])
  const projectMap = useMemo(() => new Map(projects.map(project => [project.id, project])), [projects])
  const actorMap = useMemo(() => new Map(actors.map(actor => [String(actor.id), actor])), [actors])
  const botMap = useMemo(() => new Map(bots.map(bot => [String(bot.actor_id), bot])), [bots])
  // Only my bots' runs: the tab is about my bots and my slots (SPEC §10.2).
  const mine = runs.filter(run => botMap.has(String(run.bot_id)))
  const running = mine.filter(run => doing.has(String(run.state))).sort((a, b) => String(a.created_at).localeCompare(String(b.created_at)))
  const queued = mine.filter(run => run.state === 'queued').sort((a, b) => String(a.created_at).localeCompare(String(b.created_at)))
  // Issues that wait on a blocker have no run yet (SPEC §8.2), so they are found by their bot and status.
  const blocked = useMemo(() => issues.filter(issue => issue.status === 'todo' && typeof issue.assignee_id === 'string'
    && botMap.get(issue.assignee_id)?.enabled !== false && botMap.has(issue.assignee_id)
    && !runs.some(run => run.issue_id === issue.id && run.state !== 'succeeded' && run.state !== 'failed' && run.state !== 'canceled')
    && blockers.has(issue.id)), [botMap, blockers, issues, runs])
  const latest = useLatestRuns()
  // My bots' todo issues another member moved or edited: they wait for my "실행" (SPEC §8.2).
  const unallowed = useMemo(() => issues.filter(issue => typeof issue.assignee_id === 'string' && botMap.has(issue.assignee_id)
    && !blockers.has(issue.id) && ownerMustStart(issue, actorMap.get(issue.assignee_id), latest.get(issue.id))), [actorMap, botMap, blockers, issues, latest])
  const limit = maxRunning(settings)
  const sorted = [...bots].sort((a, b) => String(actorMap.get(String(a.actor_id))?.name).localeCompare(String(actorMap.get(String(b.actor_id))?.name)))
  // Bots under the runner they run on; a runner without bots has no line here (settings offers to make one).
  const groups = botGroups(sorted, runners).filter(group => group.bots.length > 0)
  const named = runners.length > 1
  const anyRunner = runners.length > 0
  const connected = runners.some(runner => runnerConnected(runner, now))
  const kidsOf = (issue: Issue) => issues.filter(item => item.parent_id === issue.id).sort((a, b) => String(a.created_at).localeCompare(String(b.created_at)) || a.id.localeCompare(b.id))
  // A sub-issue's run is written under its parent's run when that one is going too; otherwise it stands alone.
  const parents = new Set(running.map(run => String(run.issue_id)))
  const standing = running.filter(run => {
    const parent = issueMap.get(String(run.issue_id))?.parent_id
    return typeof parent !== 'string' || !parents.has(parent)
  })
  useEffect(() => { document.title = 'my-ticket' }, [])
  return <div className="bots-layout">
    {anyRunner && !connected && <p role="alert" className="bots-away">러너 연결 끊김</p>}
    <div className="bots-col">
      <h2 className="bots-label">실행 중 <span className="font-mono">{running.length}</span></h2>
      {standing.map(run => <RunCard key={String(run.id)} run={run} issue={issueMap.get(String(run.issue_id))} project={projectMap.get(String(issueMap.get(String(run.issue_id))?.project_id))}
        bot={actorMap.get(String(run.bot_id))} kids={kidsOf(issueMap.get(String(run.issue_id)) as Issue)} actors={actorMap} projects={projectMap} latest={latest} blockers={blockers} />)}
      {!running.length && <p className="text-muted-foreground">실행 중인 봇 없음</p>}
      <h2 className="bots-label">대기 중 <span className="font-mono">{queued.length + blocked.length + unallowed.length}</span></h2>
      {queued.map(run => {
        const issue = issueMap.get(String(run.issue_id))
        const project = projectMap.get(String(issue?.project_id))
        return issue && <article key={String(run.id)} className="glass-panel bot-card">
          <Link to="/issue/$ref" params={{ ref: issueRef(issue, project) }} className="bot-card-line">
            <StatusIcon status="todo" /><IssueKey issue={issue} project={project} /><span className="truncate font-medium">{issue.title}</span>
            <span className="ml-auto">{actorMap.get(String(run.bot_id)) && <ActorName actor={actorMap.get(String(run.bot_id))} badge />}</span>
          </Link>
          {blockers.has(issue.id) && <p className="bot-hint">선행 이슈 {blockers.get(issue.id)?.map(item => issueNumber(item, projectMap.get(item.project_id))).join(', ')}</p>}
        </article>
      })}
      {blocked.map(issue => {
        const project = projectMap.get(issue.project_id)
        const open = blockers.get(issue.id) ?? []
        return <article key={issue.id} className="glass-panel bot-card">
          <Link to="/issue/$ref" params={{ ref: issueRef(issue, project) }} className="bot-card-line">
            <StatusIcon status="todo" /><IssueKey issue={issue} project={project} /><span className="truncate font-medium">{issue.title}</span>
            <span className="ml-auto">{actorMap.get(String(issue.assignee_id)) && <ActorName actor={actorMap.get(String(issue.assignee_id))} badge />}</span>
          </Link>
          <p className="bot-hint">선행 이슈 {open.map(item => issueNumber(item, projectMap.get(item.project_id))).join(', ')}</p>
        </article>
      })}
      {unallowed.map(issue => {
        const project = projectMap.get(issue.project_id)
        return <article key={issue.id} className="glass-panel bot-card">
          <Link to="/issue/$ref" params={{ ref: issueRef(issue, project) }} className="bot-card-line">
            <StatusIcon status="todo" /><IssueKey issue={issue} project={project} /><span className="truncate font-medium">{issue.title}</span>
            <span className="ml-auto">{actorMap.get(String(issue.assignee_id)) && <ActorName actor={actorMap.get(String(issue.assignee_id))} badge />}</span>
          </Link>
          <div className="bot-hint flex items-center justify-between gap-2">{ownerMustStartText}<StartRunButton issueId={issue.id} label={issue.title} /></div>
        </article>
      })}
      {!queued.length && !blocked.length && !unallowed.length && <p className="text-muted-foreground">대기 중인 이슈 없음</p>}
    </div>
    <div className="bots-col">
      <h2 className="bots-label">봇 <span className="font-mono">{bots.length}</span><NewBotButton variant="outline" to="/bots/new" /></h2>
      <div className="glass-panel bots-list">
        {bots.length > 0 && <div className="bots-row bots-head" aria-hidden="true"><span /><div className="bots-link"><span>봇</span><span>역할</span><span /></div></div>}
        {groups.map(group => [
          named && group.runner && <div key={`runner-${String(group.runner.id)}`} className="bots-group"><RunnerTitle runner={group.runner} now={now} /></div>,
          ...group.bots.map(bot => {
            const actor = actorMap.get(String(bot.actor_id))
            const run = running.find(item => item.bot_id === bot.actor_id)
            return <div key={String(bot.actor_id)} className="bots-row">
              <BotSwitch bot={bot} actor={actor} />
              <Link to="/bots/$botId" params={{ botId: String(bot.actor_id) }} className="bots-link">
                <div className="bots-id">
                  {actor && <ActorName actor={actor} badge />}
                  <span className="bots-spec">{botSpec(bot)}</span>
                  {run && <RunMark run={run} issueStatus="in_progress" />}
                </div>
                <span className="text-muted-foreground">{botRoleName(bot)}</span>
                <ChevronRight className="text-faint" aria-hidden="true" />
              </Link>
            </div>
          })])}
        {!bots.length && <p className="p-4 text-muted-foreground">봇 없음</p>}
      </div>
      <h2 className="bots-label">러너</h2>
      {runners.map(runner => {
        const on = runnerConnected(runner, now)
        const ades = runnerADEs(runner)
        const lastSeen = typeof runner.last_seen_at === 'string' ? Date.parse(runner.last_seen_at) : Number.NaN
        return <article key={String(runner.id)} className="glass-panel bot-card" data-connected={on || undefined}>
          <div className="bot-card-line">
            <span className="led" data-on={on || undefined} aria-hidden="true" /><span className="font-medium">{String(runner.name)}</span>
            <span className="ml-auto text-faint">{runnerStateText[runnerState(runner, now)]}</span>
          </div>
          <p className="bot-hint">{[runner.tool ? toolName(runner.tool) : '', `동시 실행 ${limit}`].filter(Boolean).join(' · ')}</p>
          <p className="bot-hint">{ades.length ? ades.map(adeName).join(', ') : '설치된 ADE 없음'}{!on && !Number.isNaN(lastSeen) ? ` · 마지막 연결 ${formatDuration(now - lastSeen)} 전` : ''}</p>
        </article>
      })}
      {!anyRunner && <p className="text-muted-foreground">러너 없음 <Link className="underline decoration-faint underline-offset-4" to="/settings/runners">러너 추가</Link></p>}
    </div>
  </div>
}
