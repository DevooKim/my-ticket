import { useMemo, useState, type FormEvent } from 'react'
import { Link } from '@tanstack/react-router'
import { Lock, Plus } from 'lucide-react'
import { currentAccount } from './account'
import { Button } from './components/ui/button'
import { Confirm } from './confirm'
import { clearIfSent, useSaving } from './draft'
import { ReviewActions, RetryButton } from './inbox'
import { actorChoice, useBotPlaces } from './issue-list'
import { ActorName, Picker, StatusIcon, statuses, type Choice } from './issue-ui'
import { RunLine, RunMark, useLatestRuns } from './run-marks'
import { assigneeLockReason, reassignConfirm, type ReassignPrompt } from './runs'
import { useAfterSheets } from './sheet-history'
import { store, useBlockers, useIssues, useRows } from './store/hooks'
import { issueNumber, issueRef, uuid7, type Issue, type Project, type Row } from './store/model'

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
  const saving = useSaving()
  async function submit(event: FormEvent) {
    event.preventDefault()
    const sent = title
    const text = sent.trim()
    if (!text) return
    await saving(async () => {
      // Created in the parent's project; the server rejects anything else. The title stays until the store has it.
      const kept = await store.request('issue.create', { id: uuid7(), title: text, project_id: parent.project_id, parent_id: parent.id, status: 'backlog' })
      if (kept) setTitle(clearIfSent(sent, ''))
      return kept
    })
  }
  if (!open) {
    return <button type="button" className="detail-empty detail-add" onClick={() => setOpen(true)}><Plus />하위 이슈 추가</button>
  }
  return <form className="sub-issue-form" onSubmit={event => void submit(event)}>
    <input className="field" aria-label="하위 이슈 제목" placeholder="제목" autoComplete="off" autoFocus value={title}
      onChange={event => setTitle(event.target.value)}
      onKeyDown={event => { if (event.key === 'Escape') { setTitle(''); setOpen(false) } }} />
    <Button type="submit" className="mobile-control" disabled={!title.trim()}>등록</Button>
    <Button type="button" variant="ghost" className="mobile-control" onClick={() => { setTitle(''); setOpen(false) }}>취소</Button>
  </form>
}

const openStatuses = new Set(['todo', 'in_progress', 'in_review'])

// What the person can do to a sub-issue from its row: the bot's own work is reviewed by the orchestrator, but the person may step in.
function ChildActions({ issue, project, run }: { issue: Issue; project?: Project; run?: Row }) {
  if (run?.state === 'reviewing') return <ReviewActions item={{ issue, project, run }} size="default" />
  if (run?.state === 'failed' && openStatuses.has(issue.status)) return <RetryButton run={run} size="default" />
  return null
}

function reassign(issue: Issue, assignee: string) {
  if (assignee === issue.assignee_id) return
  // A run starts only for an issue that is todo, so work in progress goes back there with its new bot.
  const patch: Row = { assignee_id: assignee, ...(issue.status === 'in_progress' || issue.status === 'in_review' ? { status: 'todo' } : {}) }
  void store.request('issue.update', { id: issue.id, patch })
}

function ChildRow({ issue, project, run, assignee, actors, blockers, botChoices, onReassign }: {
  issue: Issue; project?: Project; run?: Row; assignee?: Row; actors: readonly Row[]; blockers: readonly string[]; botChoices: readonly Choice[]
  onReassign: (issue: Issue, run: Row | undefined, id: string) => void
}) {
  const key = issueNumber(issue, project)
  const waiting = blockers.length > 0 && run === undefined
  const lockReason = assigneeLockReason(run, actors, currentAccount())
  return <li className="child" data-run={run ? String(run.state) : undefined}>
    <Link to="/issue/$ref" params={{ ref: issueRef(issue, project) }} className="child-link">
      <StatusIcon status={issue.status} /><span className="issue-key">{key}</span><span className="truncate" title={issue.title}>{issue.title}</span>
      <RunMark run={run} issueStatus={issue.status} />
      {run && <RunLine run={run} />}
    </Link>
    <div className="child-meta">
      {lockReason
        ? <button type="button" className="property-badge prop-locked-badge" title={lockReason} onClick={() => store.notify(lockReason, true)}>
            <ActorName actor={assignee} /><Lock className="prop-lock-icon" aria-hidden />
          </button>
        : <Picker label="담당자" className="property-badge" choices={botChoices} selected={String(issue.assignee_id ?? '')}
            trigger={<ActorName actor={assignee} />} onSelect={id => onReassign(issue, run, id)} />}
      {issue.status !== 'in_progress' && <span className="text-faint">{statuses[issue.status]}</span>}
      {waiting && <span className="text-faint">선행 이슈 {blockers.join(', ')}</span>}
      <ChildActions issue={issue} project={project} run={run} />
    </div>
  </li>
}

export function SubIssues({ issue }: { issue: Issue }) {
  const children = useSubIssues(issue)
  const projects = useRows('projects')
  const actors = useRows('actors')
  const bots = useRows('bots')
  const places = useBotPlaces()
  const latest = useLatestRuns()
  const blockers = useBlockers()
  const [confirming, setConfirming] = useState<{ issue: Issue; id: string; prompt: ReassignPrompt }>()
  const afterSheets = useAfterSheets()
  const botChoices = useMemo<Choice[]>(() => {
    // Sub-issues go to workers: an orchestrator could not split them further (depth is one).
    const enabled = new Set(bots.filter(bot => bot.enabled !== false && bot.role !== 'orchestrator').map(bot => String(bot.actor_id)))
    return actors.filter(actor => enabled.has(String(actor.id))).map(actor => actorChoice(actor, places))
  }, [actors, bots, places])
  if (typeof issue.parent_id === 'string') return null
  const projectMap = new Map(projects.map(project => [project.id, project]))
  const actorMap = new Map(actors.map(actor => [String(actor.id), actor]))
  const done = children.filter(item => item.status === 'done').length
  const pickAssignee = (child: Issue, run: Row | undefined, id: string) => {
    if (id === child.assignee_id) return
    const nextActor = id ? actorMap.get(id) : undefined
    const startsOnSwap = child.status === 'in_progress' || child.status === 'in_review'
    const prompt = reassignConfirm(run, nextActor, actors, 0, startsOnSwap, child.status)
    if (prompt) void afterSheets().then(() => setConfirming({ issue: child, id, prompt }))
    else reassign(child, id)
  }
  return <section className="sub-issues">
    {children.length > 0 && <>
      <h2 className="text-[13px] text-faint">하위 이슈 <span className="font-mono">{done}/{children.length}</span></h2>
      <ul className="child-tree">{children.map(item => <ChildRow key={item.id} issue={item} project={projectMap.get(item.project_id)} run={latest.get(item.id)}
        assignee={actorMap.get(String(item.assignee_id))} actors={actors} botChoices={botChoices} onReassign={pickAssignee}
        blockers={(blockers.get(item.id) ?? []).map(blocker => issueNumber(blocker, projectMap.get(blocker.project_id)))} />)}</ul>
    </>}
    <AddSubIssue parent={issue} />
    {confirming && <Confirm open title={confirming.prompt.title} confirmLabel="바꾸기" confirmVariant="default"
      onOpenChange={shown => { if (!shown) setConfirming(undefined) }}
      onConfirm={() => reassign(confirming.issue, confirming.id)}>
      <p className="text-muted-foreground">{confirming.prompt.body}</p>
    </Confirm>}
  </section>
}
