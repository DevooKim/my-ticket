import { useEffect, useLayoutEffect, useRef, useState, type ComponentProps, type KeyboardEvent } from 'react'
import { Link, useNavigate, useParams, useRouter } from '@tanstack/react-router'
import { ChevronLeft, Pencil, Signal, Tag, Trash2, User, UserCheck } from 'lucide-react'
import { AssignFields, AssignOverrides } from './assign-fields'
import { Button } from './components/ui/button'
import { actorChoices, labelChoices, priorityChoices, projectChoices, statusChoices, useLabelLinks } from './issue-list'
import { ActorName, Dot, Picker, ProjectName, Sheet, StatusIcon, priorities, statuses, usePhone, type Choice } from './issue-ui'
import { AttachButton, useImageField } from './image-field'
import { Markdown } from './markdown'
import { BlockedNotice, Relations } from './relations'
import { useAfterSheets } from './sheet-history'
import { ParentLink, SubIssues, useSubIssues } from './sub-issues'
import { ReviewGlyph } from './glyphs'
import { ReviewActions, RetryButton, RunNoticeActions, useInbox } from './inbox'
import { inTerminal } from './notices'
import { ciLabel, type InboxItem } from './notices'
import { RunBlock, useNow } from './run-block'
import { botBlank, formatDuration, latestRun } from './runs'
import { store, useActivities, useComments, useIssueByRef, useIssueRuns, useIssues, useRows } from './store/hooks'
import { issueNumber, issueRef, uuid7, type Comment, type Issue, type Project, type Row } from './store/model'
import { insertAt } from './attachments'
import { clearIfSent, useSaving } from './draft'
import { buildTimeline, describeActivity, stamp } from './timeline'
import { markAppBack, nameTitleRow } from './transitions'

function AutoTextarea({ value, ref, ...props }: ComponentProps<'textarea'> & { value: string }) {
  const area = useRef<HTMLTextAreaElement | null>(null)
  useLayoutEffect(() => {
    const element = area.current
    if (!element) return
    element.style.height = 'auto'
    element.style.height = `${element.scrollHeight + element.offsetHeight - element.clientHeight}px`
  }, [value])
  return <textarea ref={node => {
    area.current = node
    if (typeof ref === 'function') ref(node)
    else if (ref) ref.current = node
  }} value={value} {...props} />
}

const submitKey = (event: KeyboardEvent) => event.key === 'Enter' && (event.metaKey || event.ctrlKey)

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

function CommentCard({ comment, author, own }: { comment: Comment; author?: Row; own: boolean }) {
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
          <button type="button" className="row-control" aria-label="댓글 삭제" onClick={() => setConfirming(true)}><Trash2 /></button>
        </>}
      </span>
    </header>
    {draft === undefined ? <Markdown source={comment.body} /> : <>
      <AutoTextarea ref={area} className="field detail-text" aria-label="댓글 수정" autoFocus value={draft} onChange={event => setDraft(event.target.value)} {...images.bind}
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

function CommentBox({ issue }: { issue: Issue }) {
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
    <AutoTextarea ref={area} className="field detail-text" aria-label="댓글 쓰기" placeholder="댓글 쓰기" value={body} onChange={event => setBody(event.target.value)} {...images.bind}
      onKeyDown={event => { if (submitKey(event)) { event.preventDefault(); void submit() } }} />
    <div className="attach-bar">
      <AttachButton busy={images.busy} onFiles={files => void images.upload(files)} />
      <Button type="submit" size="lg" className="mobile-control ml-auto" disabled={!body.trim() || images.busy}>등록</Button>
    </div>
  </form>
}

// Phone: the review request stays at the bottom of the issue, as in the mockup.
function ReviewBar({ item }: { item: InboxItem }) {
  const now = useNow()
  const asked = typeof item.notice.created_at === 'string' ? Date.parse(item.notice.created_at) : Number.NaN
  return <div className="glass-panel review-bar">
    <ReviewGlyph /><span>{['리뷰 요청', Number.isNaN(asked) ? '' : formatDuration(now - asked), ciLabel(item.run)].filter(Boolean).join(' · ')}</span>
    <ReviewActions item={item} note={false} />
  </div>
}

function Timeline({ issue, actors, stickyReview }: { issue: Issue; actors: readonly Row[]; stickyReview: boolean }) {
  const comments = useComments(issue.id)
  const activities = useActivities(issue.id)
  // Offline comments carry no author until the server fills it in; only the human writes from the web.
  const human = actors.find(actor => actor.kind === 'human')
  const actorMap = new Map(actors.map(actor => [String(actor.id), actor]))
  const name = (id: string) => String(actorMap.get(id)?.name ?? id)
  const runs = useIssueRuns(issue.id)
  const runners = useRows('runners')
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
        return <li key={item.id}><CommentCard comment={item.comment} author={author} own={author === human} /></li>
      }
      if (item.kind === 'run') {
        const open = inbox.find(entry => entry.run?.id === item.run.id && !inTerminal(entry))
        const dialog = inbox.find(entry => entry.run?.id === item.run.id && inTerminal(entry))
        const actions = open ? !(stickyReview && open.notice.type === 'review') && <RunNoticeActions item={open} /> : stepIn(item.run)
        return <li key={item.id}><RunBlock run={item.run} bot={actorMap.get(String(item.run.bot_id))} defaultOpen={item.run === latest}
          runner={runners.find(runner => runner.id === item.run.runner_id)} actions={actions}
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
  const projects = useRows('projects')
  const labels = useRows('labels')
  const bots = useRows('bots')
  const [pending, setPending] = useState<{ id: string; model: string; effort: string }>()
  const attached = useLabelLinks().get(issue.id)
  const save = (fields: Row) => store.request('issue.update', { id: issue.id, patch: fields })
  const update = (fields: Row) => { void save(fields) }
  const assignee = actors.find(actor => actor.id === issue.assignee_id)
  const bot = bots.find(item => item.actor_id === issue.assignee_id)
  const open = (item: Row | undefined) => item !== undefined && (botBlank(item, 'model') || botBlank(item, 'effort'))
  const pendingBot = bots.find(item => item.actor_id === pending?.id)
  const reviewer = actors.find(actor => actor.id === issue.reviewer_id)
  const priority = Number(issue.priority ?? 0)
  const labelNames = labels.filter(label => attached?.has(String(label.id))).map(label => String(label.name))
  const className = phone ? 'property-badge' : 'prop-value'
  const reviewers: Choice[] = actors.map(actor => ({ id: String(actor.id), label: String(actor.name), content: <ActorName actor={actor} /> }))
  const labelTrigger = <><Tag />{labelNames.length ? <span className="truncate">{labelNames.join(', ')}</span> : <span className="text-faint">라벨 없음</span>}</>
  const pick = {
    status: <Picker key="status" label="상태" className={className} choices={statusChoices} selected={issue.status}
      trigger={<><StatusIcon status={issue.status} />{statuses[issue.status]}</>}
      onSelect={id => { if (id !== issue.status) update({ status: id }) }} />,
    project: <Picker key="project" label="프로젝트" className={className} choices={projectChoices(projects.filter(item => item.archived_at == null || item.id === issue.project_id))}
      selected={issue.project_id} trigger={project ? <ProjectName project={project} /> : '프로젝트'}
      onSelect={id => { if (id !== issue.project_id) update({ project_id: id }) }} />,
    assignee: <Picker key="assignee" label="담당자" className={className} choices={actorChoices(actors)} selected={String(issue.assignee_id ?? '')}
      trigger={phone ? (assignee ? <ActorName actor={assignee} /> : <><User />담당자 없음</>) : <ActorName actor={assignee} badge />}
      onSelect={id => {
        if (id === String(issue.assignee_id ?? '')) return
        // A todo issue starts its run the moment a bot is assigned, so ask for the model and effort first.
        if (issue.status === 'todo' && open(bots.find(item => item.actor_id === id))) setPending({ id, model: '', effort: '' })
        else update({ assignee_id: id || null })
      }} />,
    reviewer: <Picker key="reviewer" label="확인자" className={className} choices={reviewers} selected={String(issue.reviewer_id ?? '')}
      trigger={phone ? <><UserCheck /><span className={`truncate ${reviewer?.kind === 'bot' ? 'font-mono' : ''}`}>{String(reviewer?.name ?? '확인자')}</span></> : <ActorName actor={reviewer} badge />}
      onSelect={id => { if (id !== issue.reviewer_id) update({ reviewer_id: id }) }} />,
    priority: <Picker key="priority" label="우선순위" className={className} choices={priorityChoices} selected={String(priority)}
      trigger={<><Signal />{priorities[priority]}</>} onSelect={id => { if (Number(id) !== priority) update({ priority: Number(id) }) }} />,
    labels: <Picker key="labels" label="라벨" className={className} multiple choices={labelChoices(labels)} selected={[...(attached?.keys() ?? [])]}
      trigger={labelTrigger} onSelect={id => {
        const link = attached?.get(id)
        if (link) void store.request('label.detach', { id: link.id })
        else void store.request('label.attach', { id: uuid7(), label_id: id, issue_id: issue.id })
      }} />,
  }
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
  if (phone) return <><div className="detail-badges">{[pick.status, pick.assignee, pick.priority, pick.project, pick.reviewer, pick.labels]}</div>{overrides && <div className="assign-fields">{overrides}</div>}{panel}</>
  return <>
    <dl className="glass-panel detail-props">
      {([['상태', pick.status], ['프로젝트', pick.project], ['담당자', pick.assignee], ['확인자', pick.reviewer], ['우선순위', pick.priority], ['라벨', pick.labels]] as const)
        .map(([label, picker]) => <div key={label}><dt>{label}</dt><dd>{picker}</dd></div>)}
      {overrides}
    </dl>
    {panel}
  </>
}

function Detail({ issue, urlRef, onRemoved }: { issue: Issue; urlRef: string; onRemoved: () => void }) {
  const projects = useRows('projects')
  const actors = useRows('actors')
  const navigate = useNavigate()
  const router = useRouter()
  const phone = usePhone()
  const afterSheets = useAfterSheets()
  const [confirming, setConfirming] = useState(false)
  const subIssues = useSubIssues(issue).length
  const review = useInbox().find(item => item.issue.id === issue.id && item.notice.type === 'review')
  const project = projects.find(item => item.id === issue.project_id)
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
      {phone && <Properties issue={issue} project={project} actors={actors} />}
      <Description issue={issue} />
      <SubIssues issue={issue} />
      <Relations issue={issue} />
      <Timeline issue={issue} actors={actors} stickyReview={phone && review !== undefined} />
      <CommentBox issue={issue} />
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
