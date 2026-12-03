import { useMemo } from 'react'
import { FailGlyph } from './glyphs'
import { RunDots, RunStateIcon, useNow } from './run-block'
import { eventLabel, isWorkingRun, runnerState, runnerStateText, runStateLabel, runSummary } from './runs'
import { useRows, useRunLog } from './store/hooks'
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
  const log = useRunLog(String(run.id), working || state === 'waiting', working)
  let text = runSummary(run)
  if (working || state === 'waiting') {
    const last = state === 'waiting' ? [...log.events].reverse().find(event => event.type === 'question') : log.events.at(-1)
    text = last ? `${eventLabel(last.type)}: ${last.body.split('\n').find(line => line.trim()) ?? ''}` : ''
    // A fresh attempt with no log yet still shows what it was asked to fix.
    if (!text && typeof run.feedback === 'string' && run.feedback) text = `수정 요청 · ${run.feedback}`
  }
  return text ? <p className="run-line" title={text} data-failed={state === 'failed' || undefined}>{text}</p> : null
}

// Runner connection for the sidebar footer: the first runner, because v1 has one.
export function RunnerStatus() {
  const runners = useRows('runners')
  const now = useNow()
  const runner = runners[0]
  if (!runner) return null
  const state = runnerState(runner, now)
  return <p role="status" className="runner-status">
    <span className="led" data-on={state === 'connected' || undefined} data-state={state} aria-hidden="true" />
    <span className="truncate">{String(runner.name)}{runner.tool ? ` · ${toolName(runner.tool)}` : ''}</span>
    <span className="ml-auto text-faint">{runnerStateText[state]}</span>
  </p>
}

export const toolName = (tool: unknown) => String(tool) === 'herdr' ? 'Herdr' : String(tool ?? '')
