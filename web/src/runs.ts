import type { Row } from './store/model'

export const adeNames: Readonly<Record<string, string>> = { claude: 'Claude Code', pi: 'pi', agy: 'Antigravity', codex: 'Codex' }
export const adeName = (ade: unknown) => adeNames[String(ade)] ?? String(ade ?? '')

export const runStateLabels: Readonly<Record<string, string>> = {
  queued: '대기 중', starting: '시작 중', running: '실행 중', waiting: '답변 대기', waiting_children: '하위 이슈 대기',
  reviewing: '확인 대기', finishing: '마무리 중', succeeded: '완료', failed: '실패', canceled: '취소',
}
export const runStateLabel = (state: unknown) => runStateLabels[String(state)] ?? String(state ?? '')

export const eventLabels: Readonly<Record<string, string>> = {
  thought: '생각', action: '실행', question: '질문', answer: '답', result: '결과', error: '오류',
}
export const eventLabel = (type: string) => eventLabels[type] ?? type

const closed = new Set(['succeeded', 'failed', 'canceled'])
const working = new Set(['starting', 'running', 'finishing'])
// Runs that are not finished still need attention; terminal ones are history.
export const isOpenRun = (run: Row) => !closed.has(String(run.state))
// starting, running and finishing are the states that count toward the concurrent run limit (SPEC §8.3).
export const isWorkingRun = (run: Row) => working.has(String(run.state))

// What canceling an issue's run does to its sub-issues (SPEC §9): their open runs end too, and those not yet started go to the backlog.
export function cancelEffects(issues: readonly Row[], runs: readonly Row[], issueId: unknown): { runs: number; held: number } {
  const children = issues.filter(issue => issue.parent_id === issueId)
  const ids = new Set(children.map(issue => String(issue.id)))
  return {
    runs: runs.filter(run => ids.has(String(run.issue_id)) && isOpenRun(run)).length,
    held: children.filter(issue => issue.status === 'todo').length,
  }
}

export const runnerQuietMs = 90_000

export function runnerConnected(runner: Row, now: number): boolean {
  const seen = typeof runner.last_seen_at === 'string' ? Date.parse(runner.last_seen_at) : Number.NaN
  return !Number.isNaN(seen) && now - seen <= runnerQuietMs
}

// The runner a run is on, or for a run no runner has taken yet, the runner its bot waits for (SPEC §8.2).
export function runRunner(run: Row, bots: readonly Row[], runners: readonly Row[]): Row | undefined {
  const id = run.runner_id ?? bots.find(bot => bot.actor_id === run.bot_id)?.runner_id
  return runners.find(runner => runner.id === id)
}

// An open run whose runner went quiet. A queued one waits for that runner, not for a free slot.
export function runnerAway(run: Row, runner: Row | undefined, now: number): boolean {
  const state = String(run.state)
  return runner !== undefined && (isWorkingRun(run) || state === 'waiting' || state === 'queued') && !runnerConnected(runner, now)
}

// A runner that never reported is waiting to be connected; only one that went quiet is disconnected (SPEC §10.6).
export type RunnerState = 'connected' | 'waiting' | 'disconnected'
export const runnerStateText: Readonly<Record<RunnerState, string>> = { connected: '연결됨', waiting: '연결 대기', disconnected: '연결 끊김' }
export function runnerState(runner: Row, now: number): RunnerState {
  if (runnerConnected(runner, now)) return 'connected'
  return typeof runner.last_seen_at === 'string' && runner.last_seen_at ? 'disconnected' : 'waiting'
}

// `ades` is a JSON array stored as text; a runner that never connected has an empty string.
export function runnerADEs(runner: Row): string[] {
  try {
    const value: unknown = JSON.parse(String(runner.ades || '[]'))
    return Array.isArray(value) ? value.filter(item => typeof item === 'string') : []
  } catch {
    return []
  }
}

export function formatDuration(ms: number): string {
  const seconds = Math.max(0, Math.floor(ms / 1000))
  if (seconds < 60) return `${seconds}초`
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${minutes}분`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return minutes % 60 ? `${hours}시간 ${minutes % 60}분` : `${hours}시간`
  const days = Math.floor(hours / 24)
  return hours % 24 ? `${days}일 ${hours % 24}시간` : `${days}일`
}

// Time spent on a run: start to end, or start to now while it is still going. Queued runs have none.
export function runDuration(run: Row, now: number): string | undefined {
  const start = typeof run.started_at === 'string' ? Date.parse(run.started_at) : Number.NaN
  if (Number.isNaN(start)) return undefined
  const end = typeof run.ended_at === 'string' ? Date.parse(run.ended_at) : Number.NaN
  return formatDuration((Number.isNaN(end) ? now : end) - start)
}

export const clock = (iso: string) => {
  const date = new Date(iso)
  return Number.isNaN(date.getTime()) ? '' : `${String(date.getHours()).padStart(2, '0')}:${String(date.getMinutes()).padStart(2, '0')}`
}

// What actually started, from the run row; a bot with blank model or effort shows only what was chosen.
export function runSpec(run: Row): string {
  return [adeName(run.ade), run.model, run.effort].filter(part => typeof part === 'string' && part !== '').join(' · ')
}

// What a bot leaves open (model or effort) is named the same wherever the bot is shown.
export const leftToAssigner = '맡길 때 선택'

export function botSpec(bot: Row): string {
  const model = typeof bot.model === 'string' && bot.model ? bot.model : leftToAssigner
  return [adeName(bot.ade), model, typeof bot.effort === 'string' && bot.effort ? bot.effort : undefined].filter(Boolean).join(' · ')
}

// What a finished or waiting run says about itself: why it failed, else its summary; a queued attempt says what it was asked to fix.
export function runSummary(run: Row): string {
  const text = (value: unknown) => typeof value === 'string' ? value.trim() : ''
  if (run.state === 'queued') return text(run.feedback) ? `수정 요청 · ${text(run.feedback)}` : ''
  return text(run.error) || text(run.summary)
}

export const attachCommand = (run: Row) => typeof run.terminal === 'string' && run.terminal ? `hc attach ${run.terminal}` : undefined

// A bot is autonomous for a field when it has no fixed value; the issue then picks one when assigning.
export const botBlank = (bot: Row | undefined, field: 'model' | 'effort') => bot !== undefined && !bot[field]

export function maxRunning(settings: readonly Row[]): number {
  const row = settings.find(setting => setting.key === 'max_running')
  // The server stores JSON text; an optimistic row carries the number itself.
  const value = typeof row?.value === 'string' ? Number(row.value) : row?.value
  return typeof value === 'number' && Number.isInteger(value) && value > 0 ? value : 2
}

// Newest first by attempt, then creation.
export function latestRun(runs: readonly Row[]): Row | undefined {
  return runs.reduce<Row | undefined>((best, run) => !best || Number(run.attempt) > Number(best.attempt)
    || (Number(run.attempt) === Number(best.attempt) && String(run.created_at) > String(best.created_at)) ? run : best, undefined)
}

// Without approval the work goes into the base branch once a bot is done, so a missing test command is the one
// thing to warn about; any bot of mine would merge untested (SPEC §8.6). A deploy left empty is simply off.
export function finishWarnings(approve: boolean, testCmd: string, bots: readonly Row[]): string[] {
  if (approve || testCmd.trim() || !bots.some(bot => bot.enabled !== false)) return []
  return ['테스트 명령이 없어 테스트 없이 머지합니다']
}

// A bot's todo issue that its owner has not allowed to start (SPEC §8.2): another member moved it to todo or changed
// what the bot reads. The owner's "실행" allows it. An open run is already going, so nothing waits on the owner then.
export function ownerMustStart(issue: Row, assignee: Row | undefined, run: Row | undefined): boolean {
  return assignee?.kind === 'bot' && issue.status === 'todo' && (issue.run_by ?? null) !== (assignee.owner_id ?? null)
    && !(run && isOpenRun(run))
}
export const ownerMustStartText = '봇 주인이 시작해야 함'

// Reason the assignee field is locked during an open run (SPEC §8.2, §10.6).
export function assigneeLockReason(run: Row | undefined, actors: readonly Row[], me: string | undefined): string | undefined {
  if (!run || !isOpenRun(run)) return undefined
  if (run.state === 'finishing') return '머지 중에는 담당자를 바꿀 수 없습니다'
  const bot = actors.find(actor => actor.id === run.bot_id)
  if (typeof bot?.owner_id === 'string' && bot.owner_id !== '' && bot.owner_id !== me) {
    return '실행 중에는 봇 주인만 담당자를 바꿀 수 있습니다'
  }
  return undefined
}

function hasFinalConsonant(word: string): boolean {
  if (!word) return false
  const last = word.charCodeAt(word.length - 1)
  if (last >= 0xac00 && last <= 0xd7a3) return (last - 0xac00) % 28 !== 0
  const ch = word[word.length - 1]?.toLowerCase() ?? ''
  return 'lmnr013678ptkbdg'.includes(ch)
}

function particleToward(word: string): string {
  if (!word) return '로'
  const last = word.charCodeAt(word.length - 1)
  if (last >= 0xac00 && last <= 0xd7a3) {
    const batchim = (last - 0xac00) % 28
    return batchim !== 0 && batchim !== 8 ? '으로' : '로'
  }
  const ch = word[word.length - 1]?.toLowerCase() ?? ''
  return 'mnptkbdg'.includes(ch) ? '으로' : '로'
}

export type ReassignPrompt = { title: string; body: string; children?: string }

// Confirmation copy when the bot's owner changes the assignee of an issue with
// an open run (SPEC §8.2, §10.6).
export function reassignConfirm(run: Row | undefined, nextActor: Row | undefined, actors: readonly Row[], childRuns = 0, startsOnSwap = false, issueStatus = ''): ReassignPrompt | undefined {
  if (!run || !isOpenRun(run)) return undefined
  const prevBot = String(actors.find(actor => actor.id === run.bot_id)?.name ?? '봇')
  const children = childRuns > 0 ? `하위 이슈 실행 ${childRuns}개도 함께 취소됩니다.` : undefined
  if (!nextActor) {
    return { title: '담당자를 비울까요?', body: `${prevBot}의 실행을 취소합니다.`, children }
  }
  const nextName = String(nextActor.name ?? '')
  const title = `담당자를 ${nextName}${particleToward(nextName)} 바꿀까요?`
  if (nextActor.kind === 'bot') {
    const subj = hasFinalConsonant(nextName) ? '이' : '가'
    const topic = hasFinalConsonant(nextName) ? '은' : '는'
    if (run.state === 'reviewing') {
      return { title, body: `${prevBot}의 리뷰 요청을 닫습니다. ${nextName}${subj} 같은 브랜치에서 다시 시작합니다.`, children }
    }
    if (startsOnSwap) {
      return { title, body: `${prevBot}의 실행을 취소합니다. ${nextName}${subj} 같은 브랜치에서 다시 시작합니다.`, children }
    }
    // A queued or starting run's issue is in '할 일' already, so the new bot starts.
    if (issueStatus === 'todo') {
      return { title, body: `${prevBot}의 실행을 취소합니다. ${nextName}${subj} 바로 시작합니다.`, children }
    }
    return { title, body: `${prevBot}의 실행을 취소합니다. ${nextName}${topic} '할 일'로 옮기면 시작합니다.`, children }
  }
  return { title, body: `${prevBot}의 실행을 취소합니다.`, children }
}
