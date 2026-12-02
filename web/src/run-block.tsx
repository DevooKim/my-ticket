import { memo, useLayoutEffect, useRef, useState, useSyncExternalStore, type ReactNode } from 'react'
import { Check, ChevronRight, CircleCheck, CircleDot, CircleX, Circle, CircleDashed, GitBranch, Terminal } from 'lucide-react'
import { Button } from './components/ui/button'
import { copyText } from './clipboard'
import { Confirm } from './confirm'
import { ActorName } from './issue-ui'
import {
  attachCommand, clock, eventLabel, isOpenRun, isWorkingRun, runDuration, runnerConnected, runSpec, runStateLabel,
} from './runs'
import { store, useRunLog } from './store/hooks'
import type { RunEvent } from './store/run-events'
import type { Row } from './store/model'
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

export function AskGlyph() {
  return <svg className="status-glyph text-status-ask" viewBox="0 0 16 16" fill="none" aria-hidden="true"><circle cx="8" cy="8" r="6" stroke="currentColor" strokeWidth="1.5" /><path d="M6.4 5.6v4.8M9.6 5.6v4.8" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" /></svg>
}

export function RunStateIcon({ state }: { state: string }) {
  if (state === 'running' || state === 'starting' || state === 'finishing') return <RunDots />
  if (state === 'waiting') return <AskGlyph />
  if (state === 'reviewing') return <CircleDot className="text-brand" />
  if (state === 'succeeded') return <CircleCheck className="text-status-done" />
  if (state === 'failed') return <CircleX className="text-destructive" />
  if (state === 'canceled') return <CircleX />
  return state === 'waiting_children' ? <CircleDashed /> : <Circle />
}

export function CopyCommand({ command }: { command: string }) {
  const [state, setState] = useState<'idle' | 'copied' | 'failed'>('idle')
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  async function copy() {
    setState(await copyText(command) ? 'copied' : 'failed')
    clearTimeout(timer.current)
    timer.current = setTimeout(() => setState('idle'), 2000)
  }
  return <>
    <Button type="button" variant="outline" className="mobile-control" aria-label={`터미널 명령 복사: ${command}`} title={command} onClick={() => void copy()}>
      {state === 'copied' ? <Check /> : <Terminal />}{state === 'copied' ? '복사됨' : '터미널 명령 복사'}
    </Button>
    {state === 'failed' && <code className="run-command">{command}</code>}
  </>
}

function CancelRun({ run, label }: { run: Row; label: string }) {
  return <Confirm title="실행을 취소할까요?" confirmLabel="실행 취소" onConfirm={() => { void store.request('run.cancel', { id: run.id }) }}
    trigger={<Button type="button" variant="ghost" className="mobile-control">실행 취소</Button>}>
    <p className="text-muted-foreground">{label} · 시도 {String(run.attempt)}</p>
  </Confirm>
}

type Line = { key: string; label: string; kind: string; at: string; body: string }

const EventRow = memo(function EventRow({ line }: { line: Line }) {
  return <li className="run-event" data-kind={line.kind}>
    <time className="font-mono text-faint" dateTime={line.at} title={line.at ? new Date(line.at).toLocaleString('ko-KR') : undefined}>{clock(line.at)}</time>
    <span className="run-event-label">{line.label}</span>
    <span className="run-event-body">{line.body}</span>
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

export function RunBlock({ run, bot, runner, defaultOpen, actions }: { run: Row; bot?: Row; runner?: Row; defaultOpen: boolean; actions?: ReactNode }) {
  const now = useNow()
  const [open, setOpen] = useState(defaultOpen)
  const live = isOpenRun(run)
  const log = useRunLog(String(run.id), open, live)
  const state = String(run.state)
  const duration = runDuration(run, now)
  const command = live ? attachCommand(run) : undefined
  const away = runner !== undefined && (isWorkingRun(run) || state === 'waiting') && !runnerConnected(runner, now)
  const summary = typeof run.error === 'string' && run.error ? run.error : typeof run.summary === 'string' ? run.summary : ''
  const spec = runSpec(run)
  const lines = open ? linesOf(run, log.events, runner) : []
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
      {!log.loaded && !log.failed && !lines.length && <p className="run-note">불러오는 중</p>}
      {log.failed && <p className="run-note" role="alert">기록을 불러오지 못했습니다</p>}
      {log.loaded && !lines.length && <p className="run-note">기록 없음</p>}
      {lines.length > 0 && <EventList lines={lines} follow={live} />}
      {actions && <div className="run-notice">{actions}</div>}
      <div className="run-foot">
        {typeof run.branch === 'string' && run.branch && <span className="run-branch"><GitBranch /><span className="font-mono">{run.branch}</span></span>}
        {run.pr_number != null && (typeof run.pr_url === 'string' && run.pr_url
          ? <a href={run.pr_url} target="_blank" rel="noreferrer noopener" className="underline decoration-faint underline-offset-4">PR #{String(run.pr_number)}</a>
          : <span>PR #{String(run.pr_number)}</span>)}
        {typeof run.started_at === 'string' && <time dateTime={run.started_at} className="text-faint">{stamp(run.started_at)}</time>}
        <span className="run-actions">
          {command && <CopyCommand command={command} />}
          {live && <CancelRun run={run} label={label} />}
        </span>
      </div>
    </>}
  </section>
}
