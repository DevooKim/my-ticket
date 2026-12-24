import { useEffect, useMemo, useRef, useState, type FormEvent, type ReactElement } from 'react'
import { Link } from '@tanstack/react-router'
import { ArrowDown, ArrowUp, AtSign, Check, CircleSlash, CornerDownLeft, FolderPlus, GitBranch, RotateCcw, UserRoundCheck } from 'lucide-react'
import { api } from './api'
import type { components } from './generated/api'
import { Button } from './components/ui/button'
import { clearIfSent, useSaving } from './draft'
import { ActorName, Dot, ProjectName, Sheet, usePhone } from './issue-ui'
import { isEditable } from './keys'
import { cardSummary, ciLabel, ciState, inboxItems, inTerminal, isPersonNotice, noticeMeta, noticeSummary, pullRequest, reviewFacts, type InboxItem, type NoticeKind } from './notices'
import { ChildSummary } from './child-summary'
import { AskGlyph, FailGlyph, ReviewGlyph } from './glyphs'
import { CopyCommand, PullStatus, useNow } from './run-block'
import { useSwipe } from './swipe-row'
import { store, useIssues, useRows } from './store/hooks'
import { issueNumber, issueRef, myRunSettings, relativeTime, type Row } from './store/model'
import { currentAccount } from './account'
import { menuChoices, splitScreen, terminalQuestion, type MenuChoice } from './terminal'
import { approvalLine, approvalOf } from './finish-steps'

const kindLabels: Record<NoticeKind, string> = {
  review: '리뷰 요청',
  question: '질문',
  failed: '실패',
  assigned: '할당됨',
  mention: '멘션',
  added: '프로젝트에 추가됨',
  canceled: '실행 취소됨',
}

export function Inbox() {
  return <p className="glass-panel rounded-xl p-4 text-muted-foreground">확인할 것이 없습니다</p>
}

export function useInbox(): InboxItem[] {
  const notices = useRows('notices')
  const issues = useIssues()
  const projects = useRows('projects')
  const actors = useRows('actors')
  const runs = useRows('runs')
  return useMemo(() => inboxItems(notices, issues, projects, actors, runs), [notices, issues, projects, actors, runs])
}

function NoticeGlyph({ type }: { type: NoticeKind }) {
  if (type === 'review') return <ReviewGlyph />
  if (type === 'question') return <AskGlyph />
  if (type === 'failed') return <FailGlyph />
  if (type === 'assigned') return <UserRoundCheck />
  if (type === 'mention') return <AtSign />
  if (type === 'canceled') return <CircleSlash />
  return <FolderPlus />
}

const resolveNotice = (item: InboxItem) => { void store.request('notice.resolve', { id: item.notice.id }) }

// The project shows by name in a card or detail, by its dot in a compact list row.
function NoticeHead({ item, compact = false }: { item: InboxItem; compact?: boolean }) {
  return <div className="notice-head">
    <NoticeGlyph type={item.notice.type} /><span>{kindLabels[item.notice.type]}</span>
    {item.project && (compact ? <Dot color={item.project.color} /> : <ProjectName project={item.project} />)}
    {item.issue && <span className="issue-key">{issueNumber(item.issue, item.project)}</span>}
    {item.bot && <span className="notice-bot"><ActorName actor={item.bot} badge /></span>}
  </div>
}

function IssueLink({ item, className }: { item: InboxItem; className: string }) {
  if (!item.issue) return null
  return <Link to="/issue/$ref" params={{ ref: issueRef(item.issue, item.project) }} className={className}>{item.issue.title}</Link>
}

// The issue a review action is about; a sub-issue under review has no inbox item, only its issue and run.
type Target = Pick<InboxItem, 'issue' | 'project' | 'run'>

// The runner merges a pull request when it is approved (SPEC §8.8), so it is the usual request.
export const approve = (item: Target) => { if (item.issue) void store.request('issue.approve', { id: item.issue.id }) }

// Next to 승인: the checks of a pull request that have not passed. Approving is still the person's call.
function CiNote({ run }: { run?: Row }) {
  const state = ciState(run)
  if (state !== 'pending' && state !== 'failing') return null
  return <span role="status" className={state === 'failing' ? 'text-destructive' : 'text-muted-foreground'}>{ciLabel(run)}</span>
}

function ReworkSheet({ item, open, onOpenChange, trigger }: { item: Target; open: boolean; onOpenChange: (open: boolean) => void; trigger: ReactElement }) {
  const [body, setBody] = useState('')
  const saving = useSaving()
  const submit = async (event: FormEvent) => {
    event.preventDefault()
    const sent = body
    if (!sent.trim()) return
    // The comment stays in the sheet until the store has it.
    await saving(async () => {
      if (!item.issue) return false
      const kept = await store.request('issue.rework', { id: item.issue.id, body: sent.trim() })
      if (kept) {
        setBody(clearIfSent(sent, ''))
        onOpenChange(false)
      }
      return kept
    })
  }
  return <Sheet title="수정 요청" open={open} onOpenChange={onOpenChange} trigger={trigger}>
    <form className="grid gap-3" onSubmit={event => void submit(event)}>
      {item.issue && <p className="text-muted-foreground"><span className="issue-key mr-2">{issueNumber(item.issue, item.project)}</span>{item.issue.title}</p>}
      <textarea className="field rework-field" aria-label="의견" autoFocus value={body} onChange={event => setBody(event.target.value)}
        onKeyDown={event => { if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) void submit(event) }} />
      <div className="flex justify-end gap-2">
        <Button type="button" variant="outline" className="mobile-control" onClick={() => onOpenChange(false)}>취소</Button>
        <Button type="submit" className="mobile-control" disabled={!body.trim()}>수정 요청</Button>
      </div>
    </form>
  </Sheet>
}

// 승인 and 수정 요청. With `keys`, E and R do the same (desktop detail).
export function ReviewActions({ item, keys = false, note = true, reworking, onReworking, size = 'lg' }: {
  item: Target; keys?: boolean; note?: boolean; reworking?: boolean; onReworking?: (open: boolean) => void; size?: 'default' | 'lg'
}) {
  const [own, setOwn] = useState(false)
  const open = reworking ?? own
  const setOpen = onReworking ?? setOwn
  const latest = useRef({ item, setOpen })
  useEffect(() => { latest.current = { item, setOpen } })
  useEffect(() => {
    if (!keys) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey || event.isComposing || isEditable(event.target)) return
      if (document.querySelector('[role="dialog"]')) return
      if (event.code === 'KeyE') { event.preventDefault(); approve(latest.current.item) }
      if (event.code === 'KeyR') { event.preventDefault(); latest.current.setOpen(true) }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [keys])
  return <div className="notice-actions">
    <Button size={size} className="mobile-control" onClick={() => approve(item)}><Check />승인{keys && <kbd className="kbd notice-kbd">E</kbd>}</Button>
    {note && <CiNote run={item.run} />}
    <ReworkSheet item={item} open={open} onOpenChange={setOpen}
      trigger={<Button size={size} variant="outline" className="mobile-control"><RotateCcw />수정 요청{keys && <kbd className="kbd">R</kbd>}</Button>} />
  </div>
}

export function AnswerForm({ run }: { run: Row }) {
  const [body, setBody] = useState('')
  const saving = useSaving()
  const submit = async (event: FormEvent) => {
    event.preventDefault()
    const sent = body
    if (!sent.trim()) return
    await saving(async () => {
      const kept = await store.request('run.answer', { id: run.id, body: sent.trim() })
      if (kept) setBody(clearIfSent(sent, ''))
      return kept
    })
  }
  return <form className="notice-answer" onSubmit={event => void submit(event)}>
    <input className="field" aria-label="답변 입력" placeholder="답변 입력" value={body} onChange={event => setBody(event.target.value)} />
    <Button type="submit" size="icon-lg" className="mobile-control" aria-label="보내기" disabled={!body.trim()}><ArrowUp /></Button>
  </form>
}

type KeyInput = components['schemas']['TerminalInput']

function TerminalInput({ notice, choices }: { notice: string; choices: readonly MenuChoice[] }) {
  const [text, setText] = useState('')
  const [pending, setPending] = useState(false)
  const [failed, setFailed] = useState(false)
  const saving = useSaving()
  const send = (input: KeyInput) => saving(async () => {
    setPending(true)
    setFailed(false)
    try {
      await api('POST', `/api/notices/${encodeURIComponent(notice)}/terminal-input`, input)
      if (input.text !== undefined) setText(clearIfSent(input.text, ''))
      return true
    } catch {
      setFailed(true)
      return false
    } finally {
      setPending(false)
    }
  })
  const submit = (event: FormEvent) => {
    event.preventDefault()
    if (text.trim()) void send({ key: 'text', text })
  }
  return <>
    {choices.length > 0 && <div className="terminal-choices">
      {choices.map(({ key, label }) => <Button key={key} type="button" variant="outline" size="lg" className="mobile-control terminal-choice"
        disabled={pending} onClick={() => void send({ key: 'text', text: key })}><span className="font-mono text-faint">{key}</span>{label}</Button>)}
    </div>}
    <div className="terminal-keys">
      <Button type="button" variant="outline" size="icon-lg" className="mobile-control" aria-label="위" disabled={pending} onClick={() => void send({ key: 'up' })}><ArrowUp /></Button>
      <Button type="button" variant="outline" size="icon-lg" className="mobile-control" aria-label="아래" disabled={pending} onClick={() => void send({ key: 'down' })}><ArrowDown /></Button>
      <Button type="button" variant="outline" size="lg" className="mobile-control" disabled={pending} onClick={() => void send({ key: 'enter' })}><CornerDownLeft />Enter</Button>
      <Button type="button" variant="outline" size="lg" className="mobile-control" disabled={pending} onClick={() => void send({ key: 'esc' })}>Esc</Button>
    </div>
    <form className="notice-answer" onSubmit={submit}>
      <label className="terminal-field"><input className="field" aria-label="터미널 입력" placeholder="터미널 입력" maxLength={200} value={text} onChange={event => setText(event.target.value)} /></label>
      <Button type="submit" size="icon-lg" className="mobile-control" aria-label="보내기" disabled={pending || !text.trim()}><ArrowUp /></Button>
    </form>
    {failed && <p role="alert" className="text-destructive">터미널 입력 전송을 확인하지 못했습니다</p>}
  </>
}

function TerminalNote({ item, copy = false }: { item: InboxItem; copy?: boolean }) {
  const { head, screen: below } = splitScreen(typeof item.notice.body === 'string' ? item.notice.body : '')
  const screen = below || (head === terminalQuestion ? '' : head)
  return <div className="terminal-note">
    <div className="notice-actions">
      <span className="text-status-ask">{terminalQuestion}</span>
      {copy && item.run && <CopyCommand run={item.run} />}
    </div>
    {screen && <pre className="terminal-screen" tabIndex={0} aria-label="터미널 화면">{screen}</pre>}
    {item.run?.state === 'waiting' && typeof item.run.terminal === 'string' && item.run.terminal && <TerminalInput notice={item.notice.id} choices={menuChoices(screen)} />}
  </div>
}

export function RetryButton({ run, size = 'lg' }: { run: Row; size?: 'default' | 'lg' }) {
  return <Button size={size} variant="outline" className="mobile-control" onClick={() => { void store.request('run.retry', { id: run.id }) }}><RotateCcw />재실행</Button>
}

function FailedActions({ item }: { item: InboxItem }) {
  return <div className="notice-actions">
    {item.run && <RetryButton run={item.run} />}
    <Button size="lg" variant="outline" className="mobile-control" onClick={() => { void store.request('notice.resolve', { id: item.notice.id }) }}>닫기</Button>
  </div>
}

// What 승인 sets off, in one line (SPEC §10.6). The run settings are mine: I review my bots' issues.
export function ApproveLine({ item, className = 'approve-line' }: { item: Target; className?: string }) {
  const bots = useRows('bots')
  const settings = myRunSettings(useRows('run_settings'), String(item.project?.id ?? ''), currentAccount())
  if (!item.run || !item.issue || !item.project) return null
  const bot = bots.find(row => row.actor_id === item.run?.bot_id)
  return <span className={className}>{approvalLine(approvalOf(item.run, item.issue, item.project, bot, settings))}</span>
}

export function NoticeActions({ item, keys, reworking, onReworking }: { item: InboxItem; keys?: boolean; reworking?: boolean; onReworking?: (open: boolean) => void }) {
  if (item.notice.type === 'review' && item.issue) {
    const target = { issue: item.issue, project: item.project, run: item.run }
    return <>
      <ApproveLine item={target} />
      <ReviewActions item={target} keys={keys} reworking={reworking} onReworking={onReworking} />
    </>
  }
  if (item.notice.type === 'failed') return <FailedActions item={item} />
  if (inTerminal(item)) return <TerminalNote item={item} copy />
  return item.run ? <AnswerForm run={item.run} /> : null
}

// What a run block in the issue offers for its open item; the attach command is already in the block.
export function RunNoticeActions({ item }: { item: InboxItem }) {
  return inTerminal(item) ? <TerminalNote item={item} /> : <NoticeActions item={item} />
}

function PersonNoticeContent({ item }: { item: InboxItem }) {
  const created = typeof item.notice.created_at === 'string' ? item.notice.created_at : ''
  return <>
    <div className="notice-person-head">
      <NoticeGlyph type={item.notice.type} />
      {item.notice.type === 'added' && item.project
        ? <><Dot color={item.project.color} /><span className="notice-row-title">{item.project.name}</span></>
        : item.issue && <><span className="issue-key">{issueNumber(item.issue, item.project)}</span><span className="notice-row-title">{item.issue.title}</span></>}
      {created && <time className="notice-time" dateTime={created} title={new Date(created).toLocaleString('ko-KR')}>{relativeTime(created)}</time>}
    </div>
    <span className="notice-row-summary">{noticeSummary(item)}</span>
  </>
}

function PersonNoticeLink({ item, className }: { item: InboxItem; className: string }) {
  if (item.notice.type === 'added' && item.project) {
    return <Link to="/projects/$projectId" params={{ projectId: item.project.id }} className={className} onClick={() => resolveNotice(item)}><PersonNoticeContent item={item} /></Link>
  }
  if (!item.issue) return null
  return <Link to="/issue/$ref" params={{ ref: issueRef(item.issue, item.project) }} className={className} onClick={() => resolveNotice(item)}><PersonNoticeContent item={item} /></Link>
}

// A failure can carry the screen its agent left.
function NoticeBody({ text }: { text: string }) {
  const { head, screen } = splitScreen(text)
  return <>
    <p className="notice-body">{head}</p>
    {screen && <pre className="terminal-screen" tabIndex={0} aria-label="터미널 화면">{screen}</pre>}
  </>
}

function NoticeDetail({ item }: { item: InboxItem }) {
  if (!item.issue) return null
  const summary = noticeSummary(item)
  const description = item.issue.description
  return <article className="glass-panel notice-detail" aria-label={item.issue.title}>
    <NoticeHead item={item} />
    <h2><IssueLink item={item} className="notice-title" /></h2>
    {item.notice.type === 'review' ? <>
      {typeof description === 'string' && description.trim() && <section className="notice-qa"><h3>요청</h3><p>{description}</p></section>}
      <section className="notice-qa"><h3>결과</h3><p>{summary}</p></section>
      <ChildSummary issue={item.issue} />
      <p className="notice-facts">
        {typeof item.run?.branch === 'string' && <span className="run-branch"><GitBranch /><span className="font-mono">{item.run.branch}</span></span>}
        <PullStatus run={item.run} />
        {reviewFacts(item).map(fact => <span key={fact}>{fact}</span>)}
      </p>
    </> : !inTerminal(item) && <NoticeBody text={summary} />}
    <NoticeActions item={item} keys />
  </article>
}

function NoticeCard({ item, now }: { item: InboxItem; now: number }) {
  const row = useRef<HTMLElement>(null)
  const [reworking, setReworking] = useState(false)
  const person = isPersonNotice(item.notice.type)
  const review = item.notice.type === 'review'
  const dismiss = { label: '확인', icon: <Check />, tone: 'done' as const, run: () => resolveNotice(item) }
  const swipe = useSwipe(row, person
    ? { right: dismiss, left: dismiss }
    : review && item.issue
      ? {
          right: { label: '승인', icon: <Check />, tone: 'done', run: () => approve({ issue: item.issue!, project: item.project, run: item.run }) },
          left: { label: '수정 요청', icon: <RotateCcw />, run: () => setReworking(true) },
        }
      : {})
  if (person) {
    return <article ref={row} {...swipe.bind} className="glass-panel notice-card">
      {swipe.reveal}
      <div className="swipe-surface notice-card-body notice-person-card">
        <PersonNoticeLink item={item} className="notice-person" />
      </div>
    </article>
  }
  const meta = noticeMeta(item, now)
  return <article ref={row} {...swipe.bind} className="glass-panel notice-card" data-terminal={inTerminal(item) || undefined}>
    {swipe.reveal}
    <div className="swipe-surface notice-card-body">
      <NoticeHead item={item} />
      <h2><IssueLink item={item} className="notice-title" /></h2>
      {!inTerminal(item) && <p className="notice-body">{cardSummary(item)}</p>}
      {review && item.issue && <ChildSummary issue={item.issue} />}
      {(meta || pullRequest(item.run)) && <p className="issue-key">
        {pullRequest(item.run) && <><PullStatus run={item.run} />{meta && ' · '}</>}{meta}
      </p>}
      <NoticeActions item={item} reworking={reworking} onReworking={setReworking} />
    </div>
  </article>
}

export function NoticeList() {
  const items = useInbox()
  const phone = usePhone()
  const now = useNow()
  const [chosen, setChosen] = useState<string>()
  if (!items.length) return <Inbox />
  if (phone) return <div className="notice-cards">{items.map(item => <NoticeCard key={item.notice.id} item={item} now={now} />)}</div>
  const botItems = items.filter(item => !isPersonNotice(item.notice.type))
  const current = botItems.find(item => item.notice.id === chosen) ?? botItems[0]
  return <div className="notice-split" data-solo={current === undefined || undefined}>
    <div className="glass-panel notice-list" role="listbox" aria-label="확인함">
      {items.map(item => isPersonNotice(item.notice.type)
        ? <PersonNoticeLink key={item.notice.id} item={item} className="notice-row notice-person" />
        : <button key={item.notice.id} type="button" role="option" aria-selected={item === current} className="notice-row" onClick={() => setChosen(item.notice.id)}>
            <NoticeHead item={item} compact />
            <span className="notice-row-title">{item.issue?.title}</span>
            <span className="notice-row-summary">{inTerminal(item) ? terminalQuestion : splitScreen(noticeSummary(item)).head}</span>
          </button>)}
    </div>
    {current && <NoticeDetail key={current.notice.id} item={current} />}
  </div>
}
