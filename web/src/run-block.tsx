import { memo, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from 'react'
import { Check, ChevronRight, GitBranch, Terminal, Monitor } from 'lucide-react'
import { Button } from './components/ui/button'
import { copyText } from './clipboard'
import { Confirm } from './confirm'
import { AskGlyph, BacklogGlyph, CanceledGlyph, DoneGlyph, FailGlyph, ReviewGlyph, TodoGlyph } from './glyphs'
import { ActorName } from './issue-ui'
import {
  cancelEffects, clock, eventLabel, isOpenRun, runDuration, runnerAway, runSpec, runStateLabel,
} from './runs'
import { ciLabel, pullRequest } from './notices'
import { currentAccount } from './account'
import { store, useIssues, useRows, useRunLog } from './store/hooks'
import type { RunEvent } from './store/run-events'
import type { Row } from './store/model'
import { attachCommand, splitScreen, terminalStays } from './terminal'
import { stamp } from './timeline'

// One shared clock: connection checks and elapsed times re-render together instead of each running a timer.
const tickMs = 10_000
let clockNow = Date.now()
let clockTimer: ReturnType<typeof setInterval> | undefined
const clockListeners = new Set<() => void>()
function subscribeClock(listener: () => void) {
  clockListeners.add(listener)
  if (clockListeners.size === 1) {
    clockNow = Date.now()
    clockTimer = setInterval(() => {
      clockNow = Date.now()
      for (const notify of clockListeners) notify()
    }, tickMs)
  }
  return () => {
    clockListeners.delete(listener)
    if (!clockListeners.size) clearInterval(clockTimer)
  }
}
const clockSnapshot = () => clockNow
export const useNow = () => useSyncExternalStore(subscribeClock, clockSnapshot)

export function RunDots() {
  return <span className="run-dots" role="img" aria-label="실행 중"><i /><i /><i /></span>
}

export function RunStateIcon({ state }: { state: string }) {
  if (state === 'running' || state === 'starting' || state === 'finishing') return <RunDots />
  if (state === 'waiting') return <AskGlyph />
  if (state === 'reviewing') return <ReviewGlyph />
  if (state === 'succeeded') return <DoneGlyph />
  if (state === 'failed') return <FailGlyph />
  if (state === 'canceled') return <CanceledGlyph />
  return state === 'waiting_children' ? <BacklogGlyph /> : <TodoGlyph />
}

// The run's pull request on GitHub, in a new tab.
export function PullLink({ run, short = false }: { run?: Row; short?: boolean }) {
  const pull = pullRequest(run)
  return pull && <a href={pull.url} target="_blank" rel="noreferrer noopener" className="underline decoration-faint underline-offset-4">{short ? '' : 'PR '}#{pull.number}</a>
}

// The pull request with its checks: `PR #12 · CI 통과`.
export function PullStatus({ run, short = false }: { run?: Row; short?: boolean }) {
  const ci = ciLabel(run)
  return pullRequest(run) && <span><PullLink run={run} short={short} />{ci && ` · ${ci}`}</span>
}

// With more than one runner the copied command says which machine to run it on: another machine's tool may have
// a terminal under the same number.
export function CopyCommand({ run }: { run: Row }) {
  const [state, setState] = useState<'idle' | 'copied' | 'failed'>('idle')
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  const runners = useRows('runners')
  const command = attachCommand(run)
  if (!command) return null
  const place = runners.length > 1 ? runners.find(runner => runner.id === run.runner_id)?.name : undefined
  const where = typeof place === 'string' && place ? `${place}에서 실행` : ''
  async function copy(text: string) {
    setState(await copyText(text) ? 'copied' : 'failed')
    clearTimeout(timer.current)
    timer.current = setTimeout(() => setState('idle'), where ? 4000 : 2000)
  }
  return <>
    <Button type="button" variant="outline" className="mobile-control" aria-label={`터미널 명령 복사: ${command}`}
      title={where ? `${command} (${where})` : command} onClick={() => void copy(command)}>
      {state === 'copied' ? <Check /> : <Terminal />}{state === 'copied' ? ['복사됨', where].filter(Boolean).join(' · ') : '터미널 명령 복사'}
    </Button>
    {state === 'failed' && <code className="run-command">{command}</code>}
  </>
}

// A run's issue, and the owner of the project it is in.
function useIssueOf(run: Row): { issue?: Row; owner: unknown } {
  const issues = useIssues()
  const projects = useRows('projects')
  const issue = issues.find(item => item.id === run.issue_id)
  return { issue, owner: projects.find(item => item.id === issue?.project_id)?.owner_id }
}

function useCancelEffects(run: Row) {
  const issues = useIssues()
  const runs = useRows('runs')
  return useMemo(() => cancelEffects(issues, runs, run.issue_id), [issues, runs, run.issue_id])
}

function CancelRun({ run, label }: { run: Row; label: string }) {
  const effects = useCancelEffects(run)
  return <Confirm title="실행을 취소할까요?" confirmLabel="실행 취소" onConfirm={() => { void store.request('run.cancel', { id: run.id }) }}
    trigger={<Button type="button" variant="ghost" className="mobile-control">실행 취소</Button>}>
    <p className="text-muted-foreground">{label} · 시도 {String(run.attempt)}</p>
    {effects.runs > 0 && <p className="text-muted-foreground">하위 이슈 실행 {effects.runs}개도 함께 취소됩니다</p>}
    {effects.held > 0 && <p className="text-muted-foreground">시작 전인 하위 이슈 {effects.held}개는 백로그로 옮겨집니다</p>}
  </Confirm>
}

type Line = { key: string; label: string; kind: string; at: string; body: string }

// A screen that came with a question or an error keeps the terminal's columns. A question's is folded: the open one
// stands above the record, and an answered one is history.
const EventRow = memo(function EventRow({ line }: { line: Line }) {
  const { head, screen } = splitScreen(line.body)
  return <li className="run-event" data-kind={line.kind}>
    <time className="font-mono text-faint" dateTime={line.at} title={line.at ? new Date(line.at).toLocaleString('ko-KR') : undefined}>{clock(line.at)}</time>
    <span className="run-event-label">{line.label}</span>
    {screen
      ? <details className="run-event-body" open={line.kind === 'error'}>
          <summary><ChevronRight className="run-chevron" aria-hidden="true" />{head}</summary>
          <pre className="terminal-screen" tabIndex={0} aria-label="터미널 화면">{screen}</pre>
        </details>
      : <span className="run-event-body">{line.body}</span>}
  </li>
})

function EventList({ lines, follow }: { lines: readonly Line[]; follow: boolean }) {
  const list = useRef<HTMLOListElement>(null)
  const stuck = useRef(follow)
  // Keep the newest line in view while the reader is at the bottom; scrolling up stops it.
  useLayoutEffect(() => {
    const element = list.current
    if (element && stuck.current) element.scrollTop = element.scrollHeight
  }, [lines.length])
  return <ol ref={list} className="run-events" aria-label="실행 기록"
    onScroll={event => {
      const element = event.currentTarget
      stuck.current = element.scrollHeight - element.scrollTop - element.clientHeight < 48
    }}>
    {lines.map(line => <EventRow key={line.key} line={line} />)}
  </ol>
}

// The terminal as the runner last read it, shown on top of the history while the reader asks for it. It sticks to the bottom like the terminal does.
function LiveScreen({ screen }: { screen: string }) {
  const element = useRef<HTMLPreElement>(null)
  useLayoutEffect(() => {
    if (element.current) element.current.scrollTop = element.current.scrollHeight
  }, [screen])
  return <div className="run-screen">
    {screen
      ? <pre ref={element} className="terminal-screen" tabIndex={0} aria-label="터미널 화면">{screen}</pre>
      : <p className="run-note">화면을 기다리는 중</p>}
  </div>
}

function linesOf(run: Row, events: readonly RunEvent[], runner: Row | undefined): Line[] {
  const lines: Line[] = []
  if (typeof run.started_at === 'string') {
    const where = [runner?.name, run.branch].filter(part => typeof part === 'string' && part).join(' · ')
    lines.push({ key: 'start', label: '시작', kind: 'start', at: run.started_at, body: where })
  }
  for (const event of events) lines.push({ key: String(event.n), label: eventLabel(event.type), kind: event.type, at: event.at, body: event.body })
  // A run that failed before any tool wrote an error line still says why.
  if (typeof run.error === 'string' && run.error && !events.some(event => event.type === 'error')) {
    lines.push({ key: 'error', label: eventLabel('error'), kind: 'error', at: typeof run.ended_at === 'string' ? run.ended_at : '', body: run.error })
  }
  return lines
}

// The latest run of an issue starts open.
export function RunBlock({ run, bot, runner, latest, terminalPrompt, actions }: { run: Row; bot?: Row; runner?: Row; latest: boolean; terminalPrompt?: ReactNode; actions?: ReactNode }) {
  const now = useNow()
  const [open, setOpen] = useState(latest)
  const [screenOn, setScreenOn] = useState(false)
  const live = isOpenRun(run)
  // Another member's bot shows its state, summary and PR only: its log and terminal are its owner's (SPEC §7.6).
  // Canceling it is its owner's or the project owner's (SPEC §13.3).
  const me = currentAccount() ?? ''
  const mine = bot === undefined || bot.owner_id === me
  const { issue, owner } = useIssueOf(run)
  const owns = owner === me
  const log = useRunLog(String(run.id), open && mine, live)
  const state = String(run.state)
  const duration = runDuration(run, now)
  const away = runnerAway(run, runner, now)
  const summary = typeof run.error === 'string' && run.error ? run.error : typeof run.summary === 'string' ? run.summary : ''
  const spec = runSpec(run)
  const lines = open && mine ? linesOf(run, log.events, runner) : []
  const label = bot ? String(bot.name) : '봇'
  return <section className="glass-panel run-block" data-state={state}>
    <h3>
      <button type="button" className="run-head" aria-expanded={open} onClick={() => setOpen(!open)}>
        <ChevronRight className="run-chevron" />
        {bot ? <ActorName actor={bot} badge /> : <span className="text-faint">{label}</span>}
        <span className="text-muted-foreground">시도 {String(run.attempt)}</span>
        {spec && <span className="issue-key run-spec">{spec}</span>}
        <span className="run-state">
          {duration && <span className="issue-key">{duration}</span>}
          <RunStateIcon state={state} /><span>{runStateLabel(state)}</span>
        </span>
      </button>
    </h3>
    {away && <p className="run-away">러너 연결 끊김</p>}
    {!open && summary && <p className="run-summary" data-failed={state === 'failed' || undefined}>{summary}</p>}
    {open && <>
      {typeof run.feedback === 'string' && run.feedback && <p className="run-feedback"><span>수정 요청</span>{run.feedback}</p>}
      {terminalPrompt && <div className="run-notice">{terminalPrompt}</div>}
      {!mine && summary && <p className="run-summary" data-failed={state === 'failed' || undefined}>{summary}</p>}
      {mine && !log.loaded && !log.failed && !lines.length && <p className="run-note">불러오는 중</p>}
      {mine && log.failed && <p className="run-note" role="alert">기록을 불러오지 못했습니다</p>}
      {mine && log.loaded && !lines.length && <p className="run-note">기록 없음</p>}
      {screenOn && live && mine && <LiveScreen screen={log.screen} />}
      {lines.length > 0 && <EventList lines={lines} follow={live} />}
      {actions && <div className="run-notice">{actions}</div>}
      <div className="run-foot">
        {typeof run.branch === 'string' && run.branch && <span className="run-branch"><GitBranch /><span className="font-mono">{run.branch}</span></span>}
        {run.pr_number != null && (pullRequest(run) ? <PullStatus run={run} /> : <span>PR #{String(run.pr_number)}</span>)}
        {typeof run.started_at === 'string' && <time dateTime={run.started_at} className="text-faint">{stamp(run.started_at)}</time>}
        <span className="run-actions">
          {live && mine && <Button type="button" variant="outline" className="mobile-control" aria-pressed={screenOn} onClick={() => setScreenOn(!screenOn)}>
            <Monitor />터미널 화면 보기
          </Button>}
          {mine && terminalStays(run, latest, issue) && <CopyCommand run={run} />}
          {live && (mine || owns) && <CancelRun run={run} label={label} />}
        </span>
      </div>
    </>}
  </section>
}
