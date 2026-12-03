import { useMemo } from 'react'
import { Play } from 'lucide-react'
import { Button } from './components/ui/button'
import { runnerLines } from './bot-runners'
import { FailGlyph } from './glyphs'
import { RunDots, RunStateIcon, useNow } from './run-block'
import { eventLabel, isWorkingRun, runStateLabel, runSummary } from './runs'
import { store, useRows, useRunLog } from './store/hooks'
import type { Row } from './store/model'

// The newest run of each issue by attempt, so a retried issue shows its current state, not an old failure.
export function useLatestRuns(): ReadonlyMap<string, Row> {
  const runs = useRows('runs')
  return useMemo(() => {
    const latest = new Map<string, Row>()
    for (const run of runs) {
      const issue = String(run.issue_id)
      const prior = latest.get(issue)
      if (!prior || Number(run.attempt) > Number(prior.attempt) || (Number(run.attempt) === Number(prior.attempt) && String(run.created_at) > String(prior.created_at))) latest.set(issue, run)
    }
    return latest
  }, [runs])
}

// What a bot is doing with an issue that a row should show: working, waiting on me, failed, or queued.
export type RunMarkKind = 'working' | 'waiting' | 'failed' | 'queued'
export function runMarkKind(run: Row | undefined, issueStatus: string): RunMarkKind | undefined {
  if (!run) return undefined
  const state = String(run.state)
  if (isWorkingRun(run)) return 'working'
  if (state === 'waiting') return 'waiting'
  if (state === 'queued') return 'queued'
  return state === 'failed' && (issueStatus === 'todo' || issueStatus === 'in_progress') ? 'failed' : undefined
}

// Row marker for issues a bot is working on, waiting on me for, or has failed.
// In a list row (plain) the glyph of a failed or waiting run replaces the status glyph, so only the word stays.
export function RunMark({ run, issueStatus, plain = false }: { run?: Row; issueStatus: string; plain?: boolean }) {
  const kind = runMarkKind(run, issueStatus)
  if (!run || !kind) return null
  const state = String(run.state)
  if (plain && kind === 'working') return <span className="run-mark" data-state={state}><RunDots /></span>
  return <span className="run-mark" data-state={state}>
    {plain || kind === 'queued' ? null : kind === 'failed' ? <FailGlyph /> : kind === 'working' ? <RunDots /> : <RunStateIcon state={state} />}
    {runStateLabel(state)}
  </span>
}

// One line on what a run is doing or did last: the newest log line while it works, its question while it waits,
// otherwise its summary or why it failed. Only runs at work are followed live.
export function RunLine({ run }: { run: Row }) {
  const state = String(run.state)
  const working = state === 'starting' || state === 'running'
  // Another member's bot's log is its owner's (SPEC §7.6): its summary is all there is.
  const mine = useRows('bots').some(bot => bot.actor_id === run.bot_id)
  const log = useRunLog(String(run.id), mine && (working || state === 'waiting'), working)
  let text = runSummary(run)
  if (mine && (working || state === 'waiting')) {
    const last = state === 'waiting' ? [...log.events].reverse().find(event => event.type === 'question') : log.events.at(-1)
    text = last ? `${eventLabel(last.type)}: ${last.body.split('\n').find(line => line.trim()) ?? ''}` : ''
    // A fresh attempt with no log yet still shows what it was asked to fix.
    if (!text && typeof run.feedback === 'string' && run.feedback) text = `수정 요청 · ${run.feedback}`
  }
  return text ? <p className="run-line" title={text} data-failed={state === 'failed' || undefined}>{text}</p> : null
}

// Runner connection for the sidebar footer: a line per runner, or one summing them up when there are many (SPEC §10.6).
export function RunnerStatus() {
  const runners = useRows('runners')
  const now = useNow()
  const lines = runnerLines(runners, now)
  if (!lines.length) return null
  return <div className="runner-list">
    {lines.map(line => <p key={line.key} role="status" className="runner-status" data-state={line.state} title={line.detail}>
      <span className="led" data-on={line.state === 'connected' || undefined} data-state={line.state} aria-hidden="true" />
      <span className="truncate">{line.name}{line.tool ? ` · ${toolName(line.tool)}` : ''}</span>
      <span className="runner-state">{line.text}</span>
    </p>)}
  </div>
}

export const toolName = (tool: unknown) => String(tool) === 'herdr' ? 'Herdr' : String(tool ?? '')

// The bot owner's "실행": todo again, which allows the start (SPEC §8.2). In a list row it is a row control in the time's place.
export function StartRunButton({ issueId, label, row = false }: { issueId: string; label?: string; row?: boolean }) {
  const start = (event: React.MouseEvent) => { event.stopPropagation(); void store.request('issue.update', { id: issueId, patch: { status: 'todo' } }) }
  if (row) return <button type="button" className="row-control row-start" aria-label={label ? `${label} 실행` : undefined} onClick={start}><Play />실행</button>
  return <Button type="button" variant="outline" size="sm" className="mobile-control" aria-label={label ? `${label} 실행` : undefined} onClick={start}>
    <Play />실행
  </Button>
}
