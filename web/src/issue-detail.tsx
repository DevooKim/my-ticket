import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ComponentProps, type RefObject } from 'react'
import { Link, useNavigate, useParams, useRouter } from '@tanstack/react-router'
import { ChevronLeft, Hand, Lock, Pencil, Signal, Tag, Trash2, User, UserCheck } from 'lucide-react'
import { currentAccount, useMe } from './account'
import { AssignFields, AssignOverrides } from './assign-fields'
import { Confirm } from './confirm'
import { Button } from './components/ui/button'
import { labelChoices, reviewerChoices, useAssigneeChoices, priorityChoices, projectChoices, statusChoices, useLabelLinks } from './issue-list'
import { ActorName, Dot, Picker, ProjectName, Sheet, StatusIcon, priorities, statuses, usePhone, type Choice } from './issue-ui'
import { AutoTextarea, submitKey } from './auto-textarea'
import { AttachButton, useImageField } from './image-field'
import { Markdown } from './markdown'
import { activeMentionQuery, applyMention, filterMentionMembers, ownBotMentions, projectMentionMembers, type MentionMember } from './mentions'
import { BlockedNotice, Relations } from './relations'
import { useAfterSheets } from './sheet-history'
import { ParentLink, SubIssues, useSubIssues } from './sub-issues'
import { ReviewGlyph } from './glyphs'
import { ApproveLine, ReviewActions, RetryButton, RunNoticeActions, useInbox } from './inbox'
import { inTerminal } from './notices'
import { ciLabel, type InboxItem } from './notices'
import { RunBlock, useNow } from './run-block'
import { assigneeLockReason, botBlank, cancelEffects, formatDuration, isOpenRun, latestRun, ownerMustStart, ownerMustStartText, reassignConfirm, runRunner, type ReassignPrompt } from './runs'
import { StartRunButton } from './run-marks'
import { store, useActivities, useComments, useIssueByRef, useIssueRuns, useIssues, useRows } from './store/hooks'
import { issueNumber, issueRef, uuid7, type Comment, type Issue, type Project, type Row } from './store/model'
import { insertAt } from './attachments'
import { clearIfSent, useSaving } from './draft'
import { buildTimeline, describeActivity, stamp } from './timeline'
import { markAppBack, nameTitleRow } from './transitions'

function Title({ issue }: { issue: Issue }) {
  const [draft, setDraft] = useState<string>()
  const cancelled = useRef(false)
  async function commit() {
    const shown = draft ?? issue.title
    const next = shown.trim()
    if (cancelled.current) cancelled.current = false
    else if (next && next !== issue.title) {
      // The typing stays on screen until the store has it, so a failed write does not lose it.
      if (await store.request('issue.update', { id: issue.id, patch: { title: next } })) setDraft(clearIfSent(shown, undefined))
      return
    }
    setDraft(undefined)
  }
  return <AutoTextarea className="detail-title" aria-label="제목" rows={1} spellCheck={false} value={draft ?? issue.title}
    onFocus={() => setDraft(current => current ?? issue.title)} onChange={event => setDraft(event.target.value.replace(/\n/g, ' '))} onBlur={() => void commit()}
    onKeyDown={event => {
      if (event.key === 'Escape') cancelled.current = true
      if (event.key === 'Enter' || event.key === 'Escape') { event.preventDefault(); event.currentTarget.blur() }
    }} />
}

function Description({ issue }: { issue: Issue }) {
  const [draft, setDraft] = useState<string>()
  const cancelled = useRef(false)
  const area = useRef<HTMLTextAreaElement>(null)
  const text = String(issue.description ?? '')
  // An upload can finish after the editor closed (a phone's photo picker blurs the field), so it falls back to saving directly.
  const images = useImageField(issue.id, area, (markdown, caret) => {
    if (draft !== undefined) setDraft(insertAt(draft, caret, markdown).value)
    else {
      const next = insertAt(text, text.length, markdown).value
      // If the store refuses, the editor opens with the image in it rather than losing the upload.
      void store.request('issue.update', { id: issue.id, patch: { description: next } }).then(ok => { if (!ok) setDraft(next) })
    }
  })
  async function commit() {
    const shown = draft ?? text
    if (cancelled.current) cancelled.current = false
    else if (shown !== text) {
      if (await store.request('issue.update', { id: issue.id, patch: { description: shown } })) setDraft(clearIfSent(shown, undefined))
      return
    }
    setDraft(undefined)
  }
  if (draft !== undefined) {
    return <div className="grid gap-2">
      <AutoTextarea ref={area} className="field detail-text" aria-label="설명" autoFocus value={draft} onChange={event => setDraft(event.target.value)} onBlur={() => void commit()}
        onFocus={event => event.currentTarget.setSelectionRange(draft.length, draft.length)} {...images.bind}
        onKeyDown={event => {
          if (event.key === 'Escape') { cancelled.current = true; event.currentTarget.blur() }
          else if (submitKey(event)) { event.preventDefault(); event.currentTarget.blur() }
        }} />
      <div className="attach-bar"><AttachButton busy={images.busy} onFiles={files => void images.upload(files)} /></div>
    </div>
  }
  const edit = () => setDraft(text)
  return text.trim()
    ? <div className="detail-description">
      {/* The image viewer renders in a portal; its clicks bubble here through React but are not inside this element. */}
      <div onClick={event => {
        if (event.target instanceof Element && event.currentTarget.contains(event.target) && !event.target.closest('a, img')) edit()
      }}><Markdown source={text} /></div>
      <button type="button" className="row-control" aria-label="설명 편집" onClick={edit}><Pencil /></button>
    </div>
    : <button type="button" className="detail-empty" onClick={edit}>설명 추가</button>
}

function MentionTextarea({
  area, value, onValue, members, onKeyDown, ...props
}: {
  area: RefObject<HTMLTextAreaElement | null>
  value: string
  onValue: (next: string) => void
  members: readonly MentionMember[]
} & Omit<ComponentProps<typeof AutoTextarea>, 'ref' | 'value' | 'onChange'>) {
  const [caret, setCaret] = useState<number>(value.length)
  const [dismissed, setDismissed] = useState<number>()
  const [active, setActive] = useState(0)
  const query = activeMentionQuery(value, caret)
  const matches = useMemo(() => (query && dismissed !== query.start ? filterMentionMembers(members, query.query) : []), [dismissed, members, query])
  const open = query !== undefined && matches.length > 0
  const index = open ? Math.min(active, matches.length - 1) : 0

  function pick(member: MentionMember) {
    if (!query) return
    const next = applyMention(value, query.start, query.end, member.login)
    onValue(next.value)
    setCaret(next.caret)
    setDismissed(undefined)
    requestAnimationFrame(() => {
      area.current?.focus()
      area.current?.setSelectionRange(next.caret, next.caret)
    })
  }

  return <div className="mention-field">
    <AutoTextarea ref={area} {...props} value={value}
      onChange={event => {
        setDismissed(undefined)
        setActive(0)
        setCaret(event.target.selectionStart ?? event.target.value.length)
        onValue(event.target.value)
      }}
      onClick={event => setCaret(event.currentTarget.selectionStart ?? value.length)}
      onKeyUp={event => {
        if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp' && event.key !== 'Escape') {
          setCaret(event.currentTarget.selectionStart ?? value.length)
        }
      }}
      onKeyDown={event => {
        if (open) {
          if (event.key === 'ArrowDown') { event.preventDefault(); setActive(current => (current + 1) % matches.length); return }
          if (event.key === 'ArrowUp') { event.preventDefault(); setActive(current => (current - 1 + matches.length) % matches.length); return }
          if ((event.key === 'Enter' || event.key === 'Tab') && !event.metaKey && !event.ctrlKey && !event.nativeEvent.isComposing) {
            event.preventDefault()
            const chosen = matches[index]
            if (chosen) pick(chosen)
            return
          }
          if (event.key === 'Escape') { event.preventDefault(); setDismissed(query.start); return }
        }
        onKeyDown?.(event)
      }} />
    {open && <div className="mention-menu" role="listbox" aria-label="멤버">
      {matches.map((member, i) => <button key={member.id} type="button" role="option" aria-selected={i === index} className="mention-option"
        onMouseDown={event => { event.preventDefault(); pick(member) }}>
        <span className="mention-avatar" aria-hidden="true">{member.name.slice(0, 1)}</span>
        <span className="truncate">{member.name}</span>
        <span className="font-mono text-faint">@{member.login}</span>
      </button>)}
    </div>}
  </div>
}

function CommentCard({ comment, author, own, members, mentionLogins }: { comment: Comment; author?: Row; own: boolean; members: readonly MentionMember[]; mentionLogins: ReadonlySet<string> }) {
  const [draft, setDraft] = useState<string>()
  const [confirming, setConfirming] = useState(false)
  const area = useRef<HTMLTextAreaElement>(null)
  const images = useImageField(comment.issue_id, area, (markdown, caret) => {
    if (draft !== undefined) setDraft(insertAt(draft, caret, markdown).value)
  })
  const saving = useSaving()
  const at = String(comment.created_at ?? '')
  // The editor closes only once the store has the text. While an upload runs, leaving would drop the image it returns.
  async function save() {
    const sent = draft ?? ''
    const body = sent.trim()
    if (!body || images.busy) return
    await saving(async () => {
      const kept = body === comment.body || await store.request('comment.update', { id: comment.id, patch: { body } })
      if (kept) setDraft(clearIfSent(sent, undefined))
      return kept
    })
  }
  return <article className="glass-panel comment-card">
    <header>
      {author && <ActorName actor={author} badge />}
      <time className="font-mono text-faint" dateTime={at} title={new Date(at).toLocaleString('ko-KR')}>{stamp(at)}</time>
      {comment.edited_at != null && <span className="text-faint">수정됨</span>}
      <span className="ml-auto flex items-center">
        {confirming ? <>
          <Button variant="destructive" size="sm" className="mobile-control" onClick={() => void store.request('comment.delete', { id: comment.id })}>삭제</Button>
          <Button variant="ghost" size="sm" className="mobile-control" onClick={() => setConfirming(false)}>취소</Button>
        </> : <>
          {own && draft === undefined && <button type="button" className="row-control" aria-label="댓글 수정" onClick={() => setDraft(comment.body)}><Pencil /></button>}
          {/* Only what I or my bots wrote can go (SPEC §13.3). */}
          {author !== undefined && (author.id === currentAccount() || author.owner_id === currentAccount()) && <button type="button" className="row-control" aria-label="댓글 삭제" onClick={() => setConfirming(true)}><Trash2 /></button>}
        </>}
      </span>
    </header>
    {draft === undefined ? <Markdown source={comment.body} mentions={mentionLogins} /> : <>
      <MentionTextarea area={area} className="field detail-text" aria-label="댓글 수정" autoFocus value={draft} onValue={setDraft} members={members} {...images.bind}
        onKeyDown={event => {
          if (event.key === 'Escape') { if (!images.busy) setDraft(undefined) }
          else if (submitKey(event)) { event.preventDefault(); void save() }
        }} />
      <div className="attach-bar">
        <AttachButton busy={images.busy} onFiles={files => void images.upload(files)} />
        <Button variant="outline" className="mobile-control ml-auto" disabled={images.busy} onClick={() => setDraft(undefined)}>취소</Button>
        <Button className="mobile-control" disabled={!draft.trim() || images.busy} onClick={() => void save()}>저장</Button>
      </div>
    </>}
  </article>
}

function CommentBox({ issue, members }: { issue: Issue; members: readonly MentionMember[] }) {
  const [body, setBody] = useState('')
  const area = useRef<HTMLTextAreaElement>(null)
  const images = useImageField(issue.id, area, (markdown, caret) => setBody(insertAt(body, caret, markdown).value))
  async function submit() {
    const text = body.trim()
    if (!text) return
    setBody('')
    if (!await store.request('comment.create', { id: uuid7(), issue_id: issue.id, body: text })) setBody(text)
  }
  return <form className="comment-box" onSubmit={event => { event.preventDefault(); void submit() }}>
    <MentionTextarea area={area} className="field detail-text" aria-label="댓글 쓰기" placeholder="댓글 쓰기" value={body} onValue={setBody} members={members} {...images.bind}
      onKeyDown={event => { if (submitKey(event)) { event.preventDefault(); void submit() } }} />
    <div className="attach-bar">
      <AttachButton busy={images.busy} onFiles={files => void images.upload(files)} />
      <Button type="submit" size="lg" className="mobile-control ml-auto" disabled={!body.trim() || images.busy}>등록</Button>
    </div>
  </form>
}

// "봇 주인이 시작해야 함" under the title, with "실행" for the bot's owner (SPEC §8.2, §10.2).
function OwnerStart({ issue, actors }: { issue: Issue; actors: readonly Row[] }) {
  const runs = useIssueRuns(issue.id)
  const assignee = actors.find(actor => actor.id === issue.assignee_id)
  if (!ownerMustStart(issue, assignee, latestRun(runs))) return null
  return <div className="detail-blocked detail-start"><Hand /><span>{ownerMustStartText}</span>
    {assignee?.owner_id === currentAccount() && <StartRunButton issueId={issue.id} />}
  </div>
}

// Phone: the review request stays at the bottom of the issue, as in the mockup.
function ReviewBar({ item }: { item: InboxItem }) {
  const now = useNow()
  const asked = typeof item.notice.created_at === 'string' ? Date.parse(item.notice.created_at) : Number.NaN
  if (!item.issue) return null
  return <div className="glass-panel review-bar">
    <ReviewGlyph /><span className="review-bar-text"><span>{['리뷰 요청', Number.isNaN(asked) ? '' : formatDuration(now - asked), ciLabel(item.run)].filter(Boolean).join(' · ')}</span>
      <ApproveLine item={{ issue: item.issue, project: item.project, run: item.run }} className="review-bar-line" /></span>
    <ReviewActions item={{ issue: item.issue, project: item.project, run: item.run }} note={false} />
  </div>
}

function Timeline({ issue, actors, stickyReview, members, mentionLogins }: { issue: Issue; actors: readonly Row[]; stickyReview: boolean; members: readonly MentionMember[]; mentionLogins: ReadonlySet<string> }) {
  const comments = useComments(issue.id)
  const activities = useActivities(issue.id)
  // Offline comments carry no author until the server fills it in; only the human writes from the web.
  const meId = useMe()?.id
  const human = actors.find(actor => actor.id === meId) ?? actors.find(actor => actor.kind === 'human')
  const actorMap = new Map(actors.map(actor => [String(actor.id), actor]))
  const name = (id: string) => String(actorMap.get(id)?.name ?? id)
  const runs = useIssueRuns(issue.id)
  const runners = useRows('runners')
  const bots = useRows('bots')
  const latest = latestRun(runs)
  const inbox = useInbox()
  const issues = useIssues()
  const projects = useRows('projects')
  const project = projects.find(item => item.id === issue.project_id)
  const items = buildTimeline(comments, activities, runs)
  if (!items.length) return null
  const keyOf = (id: string) => {
    const other = issues.find(item => item.id === id)
    return other ? issueNumber(other, projects.find(item => item.id === other.project_id)) : id
  }
  // A sub-issue that a bot reviews has no inbox item; the person may still step in on its latest run.
  const botReviewed = actorMap.get(String(issue.reviewer_id))?.kind === 'bot'
  const stepIn = (run: Row) => {
    if (!botReviewed || run !== latest) return undefined
    if (run.state === 'reviewing') return <ReviewActions item={{ issue, project, run }} />
    return run.state === 'failed' ? <div className="notice-actions"><RetryButton run={run} /></div> : undefined
  }
  return <ol className="timeline" aria-label="활동">
    {items.map(item => {
      if (item.kind === 'comment') {
        const author = actorMap.get(String(item.comment.author_id ?? '')) ?? human
        return <li key={item.id}><CommentCard comment={item.comment} author={author} own={author === human} members={members} mentionLogins={mentionLogins} /></li>
      }
      if (item.kind === 'run') {
        const open = inbox.find(entry => entry.run?.id === item.run.id && !inTerminal(entry))
        const dialog = inbox.find(entry => entry.run?.id === item.run.id && inTerminal(entry))
        const actions = open ? !(stickyReview && open.notice.type === 'review') && <RunNoticeActions item={open} /> : stepIn(item.run)
        return <li key={item.id}><RunBlock run={item.run} bot={actorMap.get(String(item.run.bot_id))} defaultOpen={item.run === latest}
          runner={runRunner(item.run, bots, runners)} actions={actions}
          terminalPrompt={dialog && <RunNoticeActions key={dialog.notice.id} item={dialog} />} /></li>
      }
      const actor = actorMap.get(String(item.activity.actor_id ?? '')) ?? human
      return <li key={item.id} className="activity">
        <time className="font-mono text-faint" dateTime={item.at} title={new Date(item.at).toLocaleString('ko-KR')}>{stamp(item.at)}</time>
        <span>{actor && <ActorName actor={actor} badge />} {describeActivity(item.activity, name, keyOf)}</span>
      </li>
    })}
  </ol>
}

function Properties({ issue, project, actors }: { issue: Issue; project?: Project; actors: readonly Row[] }) {
  const phone = usePhone()
  const afterSheets = useAfterSheets()
  const projects = useRows('projects')
  const labels = useRows('labels')
  const bots = useRows('bots')
  const members = useRows('project_members')
  const issues = useIssues()
  const allRuns = useRows('runs')
  const runs = useIssueRuns(issue.id)
  const [pending, setPending] = useState<{ id: string; model: string; effort: string }>()
  const [confirming, setConfirming] = useState<{ id: string; prompt: ReassignPrompt }>()
  const attached = useLabelLinks().get(issue.id)
  const save = (fields: Row) => store.request('issue.update', { id: issue.id, patch: fields })
  const update = (fields: Row) => { void save(fields) }
  const assignee = actors.find(actor => actor.id === issue.assignee_id)
  const bot = bots.find(item => item.actor_id === issue.assignee_id)
  const open = (item: Row | undefined) => item !== undefined && (botBlank(item, 'model') || botBlank(item, 'effort'))
  const pendingBot = bots.find(item => item.actor_id === pending?.id)
  const openRun = runs.find(isOpenRun)
  const lockReason = assigneeLockReason(openRun, actors, currentAccount())
  const reviewer = actors.find(actor => actor.id === issue.reviewer_id)
  const priority = Number(issue.priority ?? 0)
  const labelNames = labels.filter(label => attached?.has(String(label.id))).map(label => String(label.name))
  const className = phone ? 'property-badge' : 'prop-value'
  const assignees = useAssigneeChoices(issue.project_id)
  const reviewers: Choice[] = reviewerChoices(actors, members, issue.project_id)
  const labelTrigger = <><Tag />{labelNames.length ? <span className="truncate">{labelNames.join(', ')}</span> : <span className="text-faint">라벨 없음</span>}</>
  const applyAssignee = (id: string) => {
    // A todo issue starts its run the moment a bot is assigned, so ask for the model and effort first.
    if (issue.status === 'todo' && open(bots.find(item => item.actor_id === id))) setPending({ id, model: '', effort: '' })
    else update({ assignee_id: id || null })
  }
  const lockedAssignee = lockReason && (phone
    ? <span key="assignee" className="property-badge prop-locked-badge" aria-disabled="true">
        {assignee ? <ActorName actor={assignee} /> : <><User />담당자 없음</>}
        <Lock className="prop-lock-icon" aria-hidden />
      </span>
    : <div key="assignee" className="prop-locked">
        <span className="prop-locked-main"><ActorName actor={assignee} badge /><Lock className="prop-lock-icon" aria-hidden /></span>
        <span className="prop-lock-note">{lockReason}</span>
      </div>)
  const pick = {
    status: <Picker key="status" label="상태" className={className} choices={statusChoices} selected={issue.status}
      trigger={<><StatusIcon status={issue.status} />{statuses[issue.status]}</>}
      onSelect={id => { if (id !== issue.status) update({ status: id }) }} />,
    project: <Picker key="project" label="프로젝트" className={className} choices={projectChoices(projects.filter(item => item.archived_at == null || item.id === issue.project_id))}
      selected={issue.project_id} trigger={project ? <ProjectName project={project} /> : '프로젝트'}
      onSelect={id => { if (id !== issue.project_id) update({ project_id: id }) }} />,
    assignee: lockedAssignee || <Picker key="assignee" label="담당자" className={className} choices={assignees} selected={String(issue.assignee_id ?? '')}
      trigger={phone ? (assignee ? <ActorName actor={assignee} /> : <><User />담당자 없음</>) : <ActorName actor={assignee} badge />}
      onSelect={id => {
        if (id === String(issue.assignee_id ?? '')) return
        const nextActor = id ? actors.find(actor => actor.id === id) : undefined
        const childRuns = cancelEffects(issues, allRuns, issue.id).runs
        const prompt = reassignConfirm(openRun, nextActor, actors, childRuns, false, issue.status)
        if (prompt) void afterSheets().then(() => setConfirming({ id, prompt }))
        else applyAssignee(id)
      }} />,
    reviewer: <Picker key="reviewer" label="확인자" className={className} choices={reviewers} selected={String(issue.reviewer_id ?? '')}
      trigger={phone ? <><UserCheck /><span className={`truncate ${reviewer?.kind === 'bot' ? 'font-mono' : ''}`}>{String(reviewer?.name ?? '확인자')}</span></> : <ActorName actor={reviewer} badge />}
      onSelect={id => { if (id !== issue.reviewer_id) update({ reviewer_id: id }) }} />,
    priority: <Picker key="priority" label="우선순위" className={className} choices={priorityChoices} selected={String(priority)}
      trigger={<><Signal />{priorities[priority]}</>} onSelect={id => { if (Number(id) !== priority) update({ priority: Number(id) }) }} />,
    // Only the issue's own project's labels (SPEC §10.2).
    labels: <Picker key="labels" label="라벨" className={className} multiple choices={labelChoices(labels.filter(label => label.project_id === issue.project_id))} selected={[...(attached?.keys() ?? [])]}
      trigger={labelTrigger} onSelect={id => {
        const link = attached?.get(id)
        if (link) void store.request('label.detach', { id: link.id })
        else void store.request('label.attach', { id: uuid7(), label_id: id, issue_id: issue.id })
      }} />,
  }
  const confirmDialog = confirming && <Confirm open title={confirming.prompt.title} confirmLabel="바꾸기" confirmVariant="default"
    onOpenChange={shown => { if (!shown) setConfirming(undefined) }}
    onConfirm={() => applyAssignee(confirming.id)}>
    <p className="text-muted-foreground">{confirming.prompt.body}</p>
    {confirming.prompt.children && <p className="text-muted-foreground">{confirming.prompt.children}</p>}
  </Confirm>
  const panel = pending && pendingBot && <div className="glass-panel assign-panel" role="group" aria-label="담당자">
    <ActorName actor={actors.find(actor => actor.id === pending.id)} badge />
    <AssignFields bot={pendingBot} model={pending.model} effort={pending.effort} onModel={model => setPending({ ...pending, model })} onEffort={effort => setPending({ ...pending, effort })} />
    <div className="flex justify-end gap-2">
      <Button variant="outline" className="mobile-control" onClick={() => setPending(undefined)}>취소</Button>
      <Button className="mobile-control" onClick={async () => {
        const fields = { assignee_id: pending.id, ...(pending.model.trim() && { assign_model: pending.model.trim() }), ...(pending.effort.trim() && { assign_effort: pending.effort.trim() }) }
        if (await save(fields)) setPending(undefined)
      }}>지정</Button>
    </div>
  </div>
  const overrides = bot && open(bot) && <AssignOverrides issue={issue} bot={bot} update={update} pickerClass={className}
    wrap={phone ? (label, node) => <span key={label} className="assign-field">{node}</span> : (label, node) => <div key={label}><dt>{label}</dt><dd>{node}</dd></div>} />
  if (phone) return <><div className="detail-badges">{[pick.status, pick.assignee, pick.priority, pick.project, pick.reviewer, pick.labels]}</div>{lockReason && <p className="detail-lock-note">{lockReason}</p>}{overrides && <div className="assign-fields">{overrides}</div>}{panel}{confirmDialog}</>
  return <>
    <dl className="glass-panel detail-props">
      {([['상태', pick.status], ['프로젝트', pick.project], ['담당자', pick.assignee], ['확인자', pick.reviewer], ['우선순위', pick.priority], ['라벨', pick.labels]] as const)
        .map(([label, picker]) => <div key={label}><dt>{label}</dt><dd>{picker}</dd></div>)}
      {overrides}
    </dl>
    {panel}
    {confirmDialog}
  </>
}

function Detail({ issue, urlRef, onRemoved }: { issue: Issue; urlRef: string; onRemoved: () => void }) {
  const projects = useRows('projects')
  const actors = useRows('actors')
  const projectMembers = useRows('project_members')
  const navigate = useNavigate()
  const router = useRouter()
  const phone = usePhone()
  const afterSheets = useAfterSheets()
  const [confirming, setConfirming] = useState(false)
  const subIssues = useSubIssues(issue).length
  const review = useInbox().find(item => item.issue?.id === issue.id && item.notice.type === 'review')
  const project = projects.find(item => item.id === issue.project_id)
  const myBots = useRows('bots')
  const mentionMembers = useMemo(() => [...projectMentionMembers(actors, projectMembers, issue.project_id), ...ownBotMentions(actors, myBots)],
    [actors, projectMembers, issue.project_id, myBots])
  const mentionLogins = useMemo(() => new Set(mentionMembers.map(member => member.login)), [mentionMembers])
  const ref = issueRef(issue, project)
  // Land on the canonical address: lowercase keys, ids once a number exists, and the new key after a project move.
  useEffect(() => {
    if (ref !== urlRef) void navigate({ to: '/issue/$ref', params: { ref }, replace: true })
  }, [navigate, ref, urlRef])

  // So that going back finds the row this title grew from, even when the issue was opened from search or the inbox.
  useLayoutEffect(() => nameTitleRow(issue.id), [issue.id])

  function back() {
    markAppBack()
    if (router.history.canGoBack()) router.history.back()
    else void navigate(project ? { to: '/projects/$projectId', params: { projectId: project.id } } : { to: '/issues' })
  }
  async function remove() {
    // Close the sheet first: replacing the route while its history entry is open would leave that entry behind.
    setConfirming(false)
    await afterSheets()
    // Leave before deleting so the tombstone does not flash a not-found page.
    onRemoved()
    void navigate({ to: '/issues', replace: true })
    void store.request('issue.delete', { id: issue.id })
  }

  return <article className="issue-detail" data-review={phone && review ? '' : undefined}>
    <div className="detail-main">
      <nav className="detail-nav">
        <button type="button" className="detail-back" aria-label="뒤로" onClick={back}><ChevronLeft />{project?.name ?? '이슈'}</button>
        <span className="detail-key">{project && <Dot color={project.color} />}<span className="issue-key">{issueNumber(issue, project)}</span></span>
        <Sheet title="이슈를 삭제할까요?" open={confirming} onOpenChange={setConfirming}
          trigger={<Button variant="ghost" size="icon" className="detail-delete mobile-control" aria-label="이슈 삭제"><Trash2 /></Button>}>
          <p className="text-muted-foreground"><span className="issue-key">{issueNumber(issue, project)}</span> {issue.title}</p>
          {subIssues > 0 && <p className="text-muted-foreground">하위 이슈 {subIssues}개도 함께 삭제됩니다</p>}
          <div className="flex justify-end gap-2 pt-2">
            <Button variant="outline" className="mobile-control" onClick={() => setConfirming(false)}>취소</Button>
            <Button variant="destructive" className="mobile-control" onClick={() => void remove()}>삭제</Button>
          </div>
        </Sheet>
      </nav>
      <ParentLink issue={issue} />
      <Title issue={issue} />
      <BlockedNotice issue={issue} />
      <OwnerStart issue={issue} actors={actors} />
      {phone && <Properties issue={issue} project={project} actors={actors} />}
      <Description issue={issue} />
      <SubIssues issue={issue} />
      <Relations issue={issue} />
      <Timeline issue={issue} actors={actors} stickyReview={phone && review !== undefined} members={mentionMembers} mentionLogins={mentionLogins} />
      <CommentBox issue={issue} members={mentionMembers} />
    </div>
    {!phone && <aside><Properties issue={issue} project={project} actors={actors} /></aside>}
    {phone && review && <ReviewBar item={review} />}
  </article>
}

export function IssueDetail() {
  const { ref = '' } = useParams({ strict: false })
  const issue = useIssueByRef(ref)
  const [removed, setRemoved] = useState(false)
  if (removed) return null
  if (!issue) {
    return <div className="grid content-start gap-4">
      <nav className="detail-nav"><Link to="/issues" className="detail-back"><ChevronLeft />이슈</Link></nav>
      <p className="text-muted-foreground">이슈 없음</p>
    </div>
  }
  return <Detail key={issue.id} issue={issue} urlRef={ref} onRemoved={() => setRemoved(true)} />
}
