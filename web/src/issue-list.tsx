import { useMemo, useRef, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { CircleUserRound, Folder, ListFilter, Lock, Settings, Signal, Tag } from 'lucide-react'
import { currentAccount } from './account'
import { botPlaces } from './bot-runners'
import { Confirm } from './confirm'
import { useSwipe, type SwipeAction } from './swipe-row'
import { nameTitleRow } from './transitions'
import { Button } from './components/ui/button'
import { ActorName, Dot, Picker, ProjectName, Sheet, StatusIcon, priorities, statusKeys, statuses, type Choice } from './issue-ui'
import { useIsSelected, select } from './selection'
import { useAfterSheets } from './sheet-history'
import { AskGlyph, FailGlyph } from './glyphs'
import { RunMark, StartRunButton, runMarkKind, useLatestRuns } from './run-marks'
import { assigneeLockReason, cancelEffects, ownerMustStart, ownerMustStartText, reassignConfirm, type ReassignPrompt } from './runs'
import { store, useBlockers, useIssues, useRows } from './store/hooks'
import { blockedText, issueNumber, issueRef, relativeTime, uuid7, type Issue, type Project, type Row } from './store/model'

const pageSize = 60
const all = { id: '*', label: '전체' }
const unassigned = { id: '', label: '담당자 없음' }
const unlabelled = { id: '', label: '라벨 없음' }
export const statusChoices = statusKeys.map(id => ({ id, label: statuses[id], content: <><StatusIcon status={id} />{statuses[id]}</> }))
export const priorityChoices = priorities.map((label, id) => ({ id: String(id), label, content: <><Signal />{label}</> }))
export const projectChoices = (projects: readonly Project[]): Choice[] => projects.map(project => ({ id: project.id, label: project.name, content: <ProjectName project={project} /> }))
// Picking a bot picks the machine it runs on, so with two runners or more a bot carries its runner's name (`places`, from useBotPlaces).
export function actorChoice(actor: Row, places?: ReadonlyMap<string, string>): Choice {
  const place = places?.get(String(actor.id))
  return { id: String(actor.id), label: place ? `${String(actor.name)} ${place}` : String(actor.name), content: <><ActorName actor={actor} />{place && <span className="actor-place text-faint">{place}</span>}</> }
}
// Who an issue may be assigned to (SPEC §10.2): the project's members with me
// first, then my own bots. Another member's bot is not offered. Without a
// project the members of all my projects are offered, as the filter does.
export function assigneeChoices(actors: readonly Row[], members: readonly Row[], me: string, project?: string, places?: ReadonlyMap<string, string>): Choice[] {
  const memberIds = new Set(members.filter(member => project === undefined || member.project_id === project).map(member => String(member.actor_id)))
  const people = actors.filter(actor => actor.kind === 'human' && memberIds.has(String(actor.id)))
    .sort((a, b) => Number(b.id === me) - Number(a.id === me) || String(a.name).localeCompare(String(b.name), 'ko'))
  const bots = actors.filter(actor => actor.kind === 'bot' && actor.owner_id === me)
  return [
    unassigned,
    ...people.map(actor => ({ id: String(actor.id), label: String(actor.name), group: '멤버',
      content: <><ActorName actor={actor} />{actor.id === me && <span className="text-faint">(나)</span>}</> })),
    ...bots.map(actor => ({ ...actorChoice(actor, places), group: '내 봇' })),
  ]
}
// The choices for an issue in a project, or for the filter without one.
export function useAssigneeChoices(project?: string) {
  const actors = useRows('actors')
  const members = useRows('project_members')
  const places = useBotPlaces()
  const me = currentAccount() ?? ''
  return useMemo(() => assigneeChoices(actors, members, me, project, places), [actors, members, me, project, places])
}
// Who may review an issue in a project: its members and their bots (SPEC §6.2).
export function reviewerChoices(actors: readonly Row[], members: readonly Row[], project: string): Choice[] {
  const memberIds = new Set(members.filter(member => member.project_id === project).map(member => String(member.actor_id)))
  return actors.filter(actor => memberIds.has(String(actor.kind === 'bot' ? actor.owner_id : actor.id)))
    .map(actor => ({ id: String(actor.id), label: String(actor.name), content: <ActorName actor={actor} /> }))
}
export function useBotPlaces() {
  const bots = useRows('bots')
  const runners = useRows('runners')
  return useMemo(() => botPlaces(bots, runners), [bots, runners])
}
export const labelChoices = (labels: readonly Row[]): Choice[] => labels.map(label => ({ id: String(label.id), label: String(label.name), content: <><Dot color={label.color} />{String(label.name)}</> }))
// Each project has its own labels, often with the same names, so the filter
// picks a name and matches it in every project (SPEC §10.2).
export const labelNameChoices = (labels: readonly Row[]): Choice[] => {
  const seen = new Map<string, Row>()
  for (const label of labels) if (!seen.has(String(label.name))) seen.set(String(label.name), label)
  return [...seen.values()].map(label => ({ id: String(label.name), label: String(label.name), content: <><Dot color={label.color} />{String(label.name)}</> }))
}
export const updateIssue = (issue: Issue, fields: Row) => { void store.request('issue.update', { id: issue.id, patch: fields }) }

const noLabels: Choice[] = []

type Filters = { project: string; actor: string; label: string; priority: string }
const noFilters: Filters = { project: '*', actor: '*', label: '*', priority: '*' }

// A person's issues are those assigned to them or to one of their bots (SPEC §10.2).
export function assignedTo(issue: Issue, person: string, actors: ReadonlyMap<unknown, Row>): boolean {
  const id = issue.assignee_id
  if (typeof id !== 'string' || !id) return false
  if (id === person) return true
  const actor = actors.get(id)
  return actor?.kind === 'bot' && actor.owner_id === person
}

// "내 이슈" shows issues assigned to me or my own bots (SPEC §10.2).
export const isMyIssue = (issue: Issue, actors: ReadonlyMap<unknown, Row>, me: string) => assignedTo(issue, me, actors)

// Picking a member in the assignee filter also finds their bots' issues; picking a bot finds only its own (SPEC §10.2).
function matchesActor(issue: Issue, actor: string, actors?: ReadonlyMap<unknown, Row>): boolean {
  if (actor === '*') return true
  if (actor === '' || actors?.get(actor)?.kind !== 'human') return String(issue.assignee_id ?? '') === actor
  return assignedTo(issue, actor, actors)
}

// labels are the issue's label links by label id; names gives each label's name.
export function matchesFilters(issue: Issue, filters: Filters, labels: ReadonlyMap<string, Row> | undefined, names: ReadonlyMap<string, string>, actors?: ReadonlyMap<unknown, Row>) {
  return (filters.project === '*' || issue.project_id === filters.project)
    && matchesActor(issue, filters.actor, actors)
    && (filters.priority === '*' || String(issue.priority ?? 0) === filters.priority)
    && (filters.label === '*' || (filters.label === '' ? !labels?.size : [...(labels?.keys() ?? [])].some(id => names.get(id) === filters.label)))
}

export function useLabelLinks() {
  const links = useRows('issue_labels')
  const labels = useRows('labels')
  return useMemo(() => {
    const live = new Set(labels.map(label => label.id))
    const grouped = new Map<string, Map<string, Row>>()
    for (const link of links) {
      if (!live.has(link.label_id)) continue
      const id = String(link.issue_id)
      const group = grouped.get(id) ?? new Map<string, Row>()
      grouped.set(id, group)
      group.set(String(link.label_id), link)
    }
    return grouped
  }, [links, labels])
}

type SubIssues = { done: number; total: number }

function IssueRow({ issue, project, actor, labels, actors, allActors, labelOptions, subIssues, blocked, run, onReassign }: {
  issue: Issue; project?: Project; actor?: Row; labels?: ReadonlyMap<string, Row>; actors: readonly Choice[]; allActors: readonly Row[]; labelOptions: readonly Choice[]; subIssues?: SubIssues; blocked?: string; run?: Row
  onReassign: (issue: Issue, run: Row | undefined, id: string) => void
}) {
  const priority = Number(issue.priority ?? 0)
  const assigned = String(issue.assignee_id ?? '')
  const selected = [...(labels?.keys() ?? [])]
  const focused = useIsSelected(issue.id)
  const [choosing, setChoosing] = useState(false)
  const mark = runMarkKind(run, issue.status)
  const waits = ownerMustStart(issue, actor, run)
  const working = mark === 'working'
  const lockReason = assigneeLockReason(run, allActors, currentAccount())
  // Right finishes the issue (or reopens a closed one); left opens the status list. Same rule for every row.
  const closed = issue.status === 'done' || issue.status === 'canceled'
  const finish: SwipeAction = closed
    ? { label: statuses.todo, icon: <StatusIcon status="todo" />, run: () => updateIssue(issue, { status: 'todo' }) }
    : { label: statuses.done, icon: <StatusIcon status="done" />, tone: 'done', run: () => updateIssue(issue, { status: 'done' }) }
  const row = useRef<HTMLLIElement>(null)
  const swipe = useSwipe(row, { right: finish, left: { label: '상태', icon: <StatusIcon status={issue.status} />, run: () => setChoosing(true) } })
  return <li ref={row} {...swipe.bind} className="issue-row" data-issue-id={issue.id} data-selected={focused || undefined} data-working={working || undefined} onClickCapture={event => {
    // The click that ends a swipe is swallowed first and must not select the row either.
    swipe.bind.onClickCapture(event)
    if (!event.isPropagationStopped()) select(issue.id)
  }}>
    {swipe.reveal}
    <div className="row-surface swipe-surface">
    <Picker label={`${issue.title} 상태`} choices={statusChoices} selected={issue.status} className="row-control text-muted-foreground" trigger={mark === 'failed' ? <FailGlyph /> : mark === 'waiting' ? <AskGlyph /> : <StatusIcon status={issue.status} />} open={choosing} onOpenChange={setChoosing} onSelect={id => { if (id !== issue.status) updateIssue(issue, { status: id }) }} />
    <Link to="/issue/$ref" params={{ ref: issueRef(issue, project) }} className="issue-line" title={issue.title} onClick={() => nameTitleRow(issue.id)}>
      <span className="issue-id">{project && <Dot color={project.color} />}<span className="issue-key">{issueNumber(issue, project)}</span></span>
      <span className="issue-title">{issue.title}</span>
      {(subIssues || blocked || waits || (run && !(blocked && run.state === 'queued'))) && <span className="issue-note">
        <RunMark plain run={blocked && run?.state === 'queued' ? undefined : run} issueStatus={issue.status} />
        {waits && <span>{ownerMustStartText}</span>}
        {subIssues && <span>하위 이슈 {subIssues.done}/{subIssues.total}</span>}
        {blocked && <span>{blocked}</span>}
      </span>}
    </Link>
    <div className="issue-controls">
      <Picker label={`${issue.title} 우선순위`} choices={priorityChoices} selected={String(priority)} className="row-control priority-control" trigger={<><Signal />{priority > 0 && <span className="row-value">{priorities[priority]}</span>}</>} onSelect={id => { if (Number(id) !== priority) updateIssue(issue, { priority: Number(id) }) }} />
      <Picker label={`${issue.title} 라벨`} choices={labelOptions} selected={selected} className="row-control label-control" multiple trigger={<><Tag />{selected.length > 0 && <span>{selected.length}</span>}</>} onSelect={id => {
        const link = labels?.get(id)
        if (link) void store.request('label.detach', { id: link.id })
        else void store.request('label.attach', { id: uuid7(), label_id: id, issue_id: issue.id })
      }} />
      {lockReason
        ? <button type="button" className="row-control actor-control actor-locked" aria-label={`${issue.title} 담당자 (${lockReason})`} title={lockReason}
            onClick={() => store.notify(lockReason, true)}>
            <CircleUserRound className="actor-icon" /><span className="row-value"><ActorName actor={actor} badge /></span><Lock className="prop-lock-icon" aria-hidden />
          </button>
        : <Picker label={`${issue.title} 담당자`} choices={actors} selected={assigned} className="row-control actor-control" trigger={<><CircleUserRound className="actor-icon" /><span className="row-value"><ActorName actor={actor} badge /></span></>} onSelect={id => { if (id !== assigned) onReassign(issue, run, id) }} />}
      {waits && actor?.owner_id === currentAccount() ? <StartRunButton row issueId={issue.id} label={issue.title} />
        : <time className="issue-when" dateTime={issue.created_at} title={new Date(issue.created_at).toLocaleString('ko-KR')}>{relativeTime(issue.created_at)}</time>}
    </div>
    </div>
  </li>
}

export function IssueList({ projectId }: { projectId?: string }) {
  const projects = useRows('projects')
  const actors = useRows('actors')
  const labels = useRows('labels')
  const labelLinks = useLabelLinks()
  const latestRuns = useLatestRuns()
  const allRuns = useRows('runs')
  const issues = useIssues()
  const [grouping, setGrouping] = useState<'status' | 'project'>('status')
  const [filters, setFilters] = useState(noFilters)
  const [page, setPage] = useState(0)
  const [confirming, setConfirming] = useState<{ issue: Issue; id: string; prompt: ReassignPrompt }>()
  const afterSheets = useAfterSheets()
  const projectMap = useMemo(() => new Map(projects.map(project => [project.id, project])), [projects])
  const actorMap = useMemo(() => new Map(actors.map(actor => [actor.id, actor])), [actors])
  const places = useBotPlaces()
  const members = useRows('project_members')
  const me = currentAccount() ?? ''
  const actorOptions = useMemo(() => assigneeChoices(actors, members, me, undefined, places), [actors, members, me, places])
  const assigneesByProject = useMemo(() => new Map(projects.map(project => [project.id, assigneeChoices(actors, members, me, project.id, places)])), [actors, members, me, places, projects])
  const labelNames = useMemo(() => new Map(labels.map(label => [String(label.id), String(label.name)])), [labels])
  const labelsByProject = useMemo(() => {
    const byProject = new Map<string, Choice[]>()
    for (const label of labels) {
      const project = String(label.project_id)
      byProject.set(project, [...(byProject.get(project) ?? []), ...labelChoices([label])])
    }
    return byProject
  }, [labels])
  const subIssues = useMemo(() => {
    const counts = new Map<string, SubIssues>()
    for (const issue of issues) {
      if (typeof issue.parent_id !== 'string') continue
      const count = counts.get(issue.parent_id) ?? { done: 0, total: 0 }
      counts.set(issue.parent_id, count)
      count.total += 1
      if (issue.status === 'done') count.done += 1
    }
    return counts
  }, [issues])
  const blockers = useBlockers()
  const blocked = useMemo(() => {
    const texts = new Map<string, string>()
    for (const issue of issues) {
      const text = blockedText(issue, blockers.get(issue.id), projectMap)
      if (text) texts.set(issue.id, text)
    }
    return texts
  }, [blockers, issues, projectMap])
  // An archived project drops out of the filter once none of its issues are left to look for.
  const listedProjects = useMemo(() => projects.filter(project => project.archived_at == null || issues.some(issue => issue.project_id === project.id)), [issues, projects])
  const sorted = useMemo(() => [...issues].sort((a, b) => b.created_at.localeCompare(a.created_at) || b.id.localeCompare(a.id)), [issues])
  const filtered = useMemo(() => sorted.filter(issue => (projectId ? issue.project_id === projectId : (!me || isMyIssue(issue, actorMap, me)))
    && matchesFilters(issue, filters, labelLinks.get(issue.id), labelNames, actorMap)), [actorMap, filters, labelLinks, labelNames, me, projectId, sorted])
  const lastPage = Math.max(0, Math.ceil(filtered.length / pageSize) - 1)
  const current = Math.min(page, lastPage)
  const key = (issue: Issue) => grouping === 'status' ? issue.status : issue.project_id
  const counts = new Map<string, number>()
  for (const issue of filtered) counts.set(key(issue), (counts.get(key(issue)) ?? 0) + 1)
  const groups = new Map<string, Issue[]>()
  for (const issue of filtered.slice(current * pageSize, (current + 1) * pageSize)) {
    const id = key(issue)
    const group = groups.get(id) ?? []
    groups.set(id, group)
    group.push(issue)
  }
  const control = (field: keyof Filters, label: string, options: readonly Choice[], icon: React.ReactNode) => (
    <Picker label={label} choices={[all, ...options]} selected={filters[field]} trigger={<>{icon}{options.find(option => option.id === filters[field])?.label ?? label}</>} onSelect={id => { setFilters({ ...filters, [field]: id }); setPage(0) }} />
  )
  const handleReassign = (issue: Issue, run: Row | undefined, id: string) => {
    const nextActor = id ? actorMap.get(id) : undefined
    const childRuns = cancelEffects(issues, allRuns, issue.id).runs
    const prompt = reassignConfirm(run, nextActor, actors, childRuns, false, issue.status)
    if (prompt) void afterSheets().then(() => setConfirming({ issue, id, prompt }))
    else updateIssue(issue, { assignee_id: id || null })
  }
  return <div className="issue-list" data-scoped={projectId != null || undefined}>
    <div className="issue-toolbar">
      {!projectId && <div className="segmented" aria-label="묶기">
        <button type="button" aria-pressed={grouping === 'status'} onClick={() => { setGrouping('status'); setPage(0) }}>상태별</button>
        <button type="button" aria-pressed={grouping === 'project'} onClick={() => { setGrouping('project'); setPage(0) }}>프로젝트별</button>
      </div>}
      <Sheet title="필터" trigger={<Button variant="outline" className="mobile-control"><ListFilter />필터{Object.values(filters).filter(id => id !== '*').length || ''}</Button>}>
        <div className="flex flex-wrap items-center gap-2 py-2">
          {!projectId && control('project', '프로젝트', projectChoices(listedProjects), <Folder />)}
          {control('actor', '담당자', actorOptions, <CircleUserRound />)}
          {control('label', '라벨', [unlabelled, ...labelNameChoices(labels.filter(label => label.project_id === (projectId ?? (filters.project === '*' ? label.project_id : filters.project))))], <Tag />)}
          {control('priority', '우선순위', priorityChoices, <Signal />)}
        </div>
        <Button variant="ghost" className="mobile-control" onClick={() => { setFilters(noFilters); setPage(0) }}>필터 초기화</Button>
      </Sheet>
      {projectId && <Button variant="outline" className="max-lg:hidden" render={<Link to="/projects/$projectId/settings" params={{ projectId }} />} nativeButton={false}><Settings />프로젝트 설정</Button>}
    </div>
    <div className="glass-panel list-panel">
      {(grouping === 'status' ? statusKeys : projects.map(project => project.id)).map(id => {
        const rows = groups.get(id)
        if (!rows) return null
        const project = projectMap.get(id)
        return <section key={id} className="issue-group">
          <h2 className="group-heading">{grouping === 'status' ? <><StatusIcon status={id as keyof typeof statuses} />{statuses[id as keyof typeof statuses]}</> : project && <ProjectName project={project} />}<span className="font-mono text-faint">{counts.get(id)}</span></h2>
          <ul>{rows.map(issue => <IssueRow key={issue.id} issue={issue} project={projectMap.get(issue.project_id)} actor={actorMap.get(issue.assignee_id)} actors={assigneesByProject.get(issue.project_id) ?? actorOptions} allActors={actors} labels={labelLinks.get(issue.id)} labelOptions={labelsByProject.get(issue.project_id) ?? noLabels} subIssues={subIssues.get(issue.id)} blocked={blocked.get(issue.id)} run={latestRuns.get(issue.id)} onReassign={handleReassign} />)}</ul>
        </section>
      })}
      {!filtered.length && <p className="p-4 text-muted-foreground">이슈 없음</p>}
    </div>
    {lastPage > 0 && <nav aria-label="이슈 페이지" className="flex items-center justify-between gap-2 text-muted-foreground">
      <span className="font-mono text-[13px]">{current + 1} / {lastPage + 1} · {filtered.length}</span>
      <div className="flex gap-2"><Button variant="outline" className="mobile-control" disabled={current === 0} onClick={() => setPage(current - 1)}>이전</Button><Button variant="outline" className="mobile-control" disabled={current === lastPage} onClick={() => setPage(current + 1)}>다음</Button></div>
    </nav>}
    {confirming && <Confirm open title={confirming.prompt.title} confirmLabel="바꾸기" confirmVariant="default"
      onOpenChange={shown => { if (!shown) setConfirming(undefined) }}
      onConfirm={() => updateIssue(confirming.issue, { assignee_id: confirming.id || null })}>
      <p className="text-muted-foreground">{confirming.prompt.body}</p>
      {confirming.prompt.children && <p className="text-muted-foreground">{confirming.prompt.children}</p>}
    </Confirm>}
  </div>
}
