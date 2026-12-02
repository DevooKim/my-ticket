import { useMemo } from 'react'
import { CircleX } from 'lucide-react'
import { RunDots, RunStateIcon, useNow } from './run-block'
import { isWorkingRun, runnerConnected, runStateLabel } from './runs'
import { useRows } from './store/hooks'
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

// Row marker for issues a bot is working on, waiting on me for, or has failed.
export function RunMark({ run, issueStatus }: { run?: Row; issueStatus: string }) {
  if (!run) return null
  const state = String(run.state)
  const failed = state === 'failed' && (issueStatus === 'todo' || issueStatus === 'in_progress')
  if (!isWorkingRun(run) && state !== 'waiting' && state !== 'queued' && !failed) return null
  return <span className="run-mark" data-state={state}>
    {state === 'queued' ? null : failed ? <CircleX className="text-destructive" /> : isWorkingRun(run) ? <RunDots /> : <RunStateIcon state={state} />}
    {runStateLabel(state)}
  </span>
}

// Runner connection for the sidebar footer: the first runner, because v1 has one.
export function RunnerStatus() {
  const runners = useRows('runners')
  const now = useNow()
  const runner = runners[0]
  if (!runner) return null
  const connected = runnerConnected(runner, now)
  return <p role="status" className="runner-status">
    <span className="led" data-on={connected || undefined} aria-hidden="true" />
    <span className="truncate">{String(runner.name)}{runner.tool ? ` · ${toolName(runner.tool)}` : ''}</span>
    <span className="ml-auto text-faint">{connected ? '연결됨' : '러너 연결 끊김'}</span>
  </p>
}

export const toolName = (tool: unknown) => String(tool) === 'herdr' ? 'Herdr' : String(tool ?? '')
