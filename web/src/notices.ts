import { formatDuration, runSpec } from './runs'
import type { Issue, Project, Row } from './store/model'

export type NoticeKind = 'review' | 'question' | 'failed' | 'assigned' | 'mention' | 'added' | 'canceled'
export type PersonNoticeKind = 'assigned' | 'mention' | 'added' | 'canceled'

export function isPersonNotice(type: NoticeKind): type is PersonNoticeKind {
  return type === 'assigned' || type === 'mention' || type === 'added' || type === 'canceled'
}

export type InboxItem = {
  notice: Row & { readonly id: string; readonly type: NoticeKind }
  issue?: Issue
  project?: Project
  run?: Row
  bot?: Row
  actor?: Row
}

const kinds = new Set<string>(['review', 'question', 'failed', 'assigned', 'mention', 'added', 'canceled'])
const time = (value: unknown) => typeof value === 'string' ? Date.parse(value) : Number.NaN
const text = (value: unknown) => typeof value === 'string' ? value : ''

// Open items whose issue (or project, for added) still exists, newest first.
export function inboxItems(notices: readonly Row[], issues: readonly Issue[], projects: readonly Project[], actors: readonly Row[], runs: readonly Row[]): InboxItem[] {
  const issueMap = new Map(issues.map(issue => [issue.id, issue]))
  const projectMap = new Map(projects.map(project => [project.id, project]))
  const actorMap = new Map(actors.map(actor => [actor.id, actor]))
  const runMap = new Map(runs.map(run => [run.id, run]))
  const items: InboxItem[] = []
  for (const notice of notices) {
    if (notice.resolved_at != null || typeof notice.id !== 'string' || !kinds.has(String(notice.type))) continue
    const actor = actorMap.get(notice.actor_id)
    if (notice.type === 'added') {
      const project = projectMap.get(String(notice.project_id))
      if (!project) continue
      items.push({ notice: notice as InboxItem['notice'], project, actor })
      continue
    }
    const issue = issueMap.get(String(notice.issue_id))
    if (!issue) continue
    const run = runMap.get(notice.run_id)
    items.push({ notice: notice as InboxItem['notice'], issue, project: projectMap.get(issue.project_id), run, bot: actorMap.get(run?.bot_id), actor })
  }
  return items.sort((a, b) => (time(b.notice.created_at) || 0) - (time(a.notice.created_at) || 0) || String(b.notice.id).localeCompare(String(a.notice.id)))
}

// The one-line text of an item: the bot's summary, the question, why it failed,
// or who assigned, mentioned or added me (SPEC §10.2, §10.6).
export function noticeSummary(item: InboxItem): string {
  const actor = text(item.actor?.name)
  if (item.notice.type === 'assigned') return actor ? `${actor} 님이 나에게 할당` : '나에게 할당'
  if (item.notice.type === 'added') return actor ? `${actor} 님이 프로젝트에 추가` : '프로젝트에 추가'
  if (item.notice.type === 'mention') {
    const body = text(item.notice.body)
    return actor && body ? `${actor}: ${body}` : body
  }
  if (item.notice.type === 'canceled') {
    const bot = text(item.bot?.name) || text(item.notice.body)
    if (actor && bot) return `${actor} 님이 ${bot}의 실행을 취소`
    if (actor) return `${actor} 님이 실행을 취소`
    if (bot) return `${bot}의 실행이 취소됨`
    return '실행이 취소됨'
  }
  return text(item.notice.body) || text(item.run?.summary) || text(item.run?.error)
}

// A failure reason can carry 20 lines of command output; a phone card keeps the reason and the last lines.
export function cardSummary(item: InboxItem): string {
  const summary = noticeSummary(item)
  const lines = summary.split('\n')
  if (item.notice.type !== 'failed' || lines.length <= 5) return summary
  return [lines[0], '…', ...lines.slice(-3)].join('\n')
}

// A question the terminal itself asks (a permission or trust dialog) can only be answered there.
export const inTerminal = (item: InboxItem) => item.notice.type === 'question' && item.notice.in_terminal === true

// Time the bot took until it asked for review: start to the review request.
export function reviewTime(item: InboxItem): string | undefined {
  const start = time(item.run?.started_at)
  const asked = time(item.notice.created_at)
  return Number.isNaN(start) || Number.isNaN(asked) ? undefined : formatDuration(asked - start)
}

// The small line under a phone card, as in the mockup: branch and time, wait time, attempt and time.
export function noticeMeta(item: InboxItem, now: number): string {
  const { notice, run } = item
  if (notice.type === 'review') return [text(run?.branch), reviewTime(item)].filter(Boolean).join(' · ')
  if (notice.type === 'question') {
    const asked = time(notice.created_at)
    return Number.isNaN(asked) ? '' : `${formatDuration(now - asked)} 대기 중`
  }
  const start = time(run?.started_at)
  const end = time(run?.ended_at)
  const took = Number.isNaN(start) || Number.isNaN(end) ? undefined : formatDuration(end - start)
  return [run ? `시도 ${String(run.attempt)}` : '', took].filter(Boolean).join(' · ')
}

// Details beside a review: what ran and how long it took (the branch and the PR link are drawn apart).
export function reviewFacts(item: InboxItem): string[] {
  const { run } = item
  return [run ? runSpec(run) : '', reviewTime(item) ?? ''].filter(Boolean)
}

// The pull request a run opened (SPEC §8.8). Only an https address is a link: the runner stores GitHub's own.
export function pullRequest(run?: Row): { number: number; url: string } | undefined {
  if (typeof run?.pr_number !== 'number' || typeof run.pr_url !== 'string' || !run.pr_url.startsWith('https://')) return undefined
  return { number: run.pr_number, url: run.pr_url }
}

export type CiState = 'pending' | 'passing' | 'failing'
export const ciLabels: Record<CiState, string> = { pending: 'CI 실행 중', passing: 'CI 통과', failing: 'CI 실패' }

// The checks of a run's pull request as the runner last read them from GitHub (SPEC §8.8).
// A pull request without checks shows nothing.
export function ciState(run?: Row): CiState | undefined {
  if (!pullRequest(run)) return undefined
  const checks = run?.checks
  return checks === 'pending' || checks === 'passing' || checks === 'failing' ? checks : undefined
}

export function ciLabel(run?: Row): string | undefined {
  const state = ciState(run)
  return state && ciLabels[state]
}
