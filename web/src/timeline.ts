import { priorities, statuses } from './issue-ui'
import type { Comment, Row } from './store/model'
import { uuid7Time } from './store/run-events'

export type TimelineItem =
  | { kind: 'comment'; id: string; at: string; comment: Comment }
  | { kind: 'activity'; id: string; at: string; activity: Row }
  | { kind: 'run'; id: string; at: string; run: Row }

const text = (value: unknown) => typeof value === 'string' ? value : ''

// The server stamps a run with the start of the write that made it and an
// activity with its insert, so one write can show them out of order. Both
// get time-ordered IDs from the server, which keep the real order.
const order = (item: TimelineItem) => item.kind === 'comment' ? item.at : uuid7Time(item.id) ?? item.at

const compare = (a: string, b: string) => a < b ? -1 : a > b ? 1 : 0

export function buildTimeline(comments: readonly Comment[], activities: readonly Row[], runs: readonly Row[] = []): TimelineItem[] {
  const items: TimelineItem[] = [
    ...comments.map((comment): TimelineItem => ({ kind: 'comment', id: comment.id, at: text(comment.created_at), comment })),
    ...activities.map((activity): TimelineItem => ({ kind: 'activity', id: text(activity.id), at: text(activity.created_at), activity })),
    ...runs.map((run): TimelineItem => ({ kind: 'run', id: text(run.id), at: text(run.created_at), run })),
  ]
  return items.sort((a, b) => compare(order(a), order(b)) || compare(a.id, b.id))
}

// 로/으로 follows the last syllable; non-Hangul endings (bot names) take 로.
export function toward(word: string): string {
  const syllable = word.charCodeAt(word.length - 1) - 0xac00
  const batchim = syllable % 28
  return syllable >= 0 && syllable <= 11171 && batchim !== 0 && batchim !== 8 ? '으로' : '로'
}

// "누가"는 호출한 쪽이 이름표로 그리고, 여기서는 "무엇을 무엇에서 무엇으로"만 만든다.
export function describeActivity(activity: Row, actorName: (id: string) => string, issueKey: (id: string) => string = id => id): string {
  const from = typeof activity.from_value === 'string' ? activity.from_value : undefined
  const to = typeof activity.to_value === 'string' ? activity.to_value : undefined
  const change = (label: string, show: (value: string | undefined) => string, quote = '') => {
    const after = show(to)
    return `${label} ${quote}${show(from)}${quote}에서 ${quote}${after}${quote}${toward(after)} 변경`
  }
  switch (activity.type) {
    case 'status': return change('상태를', value => (value && statuses[value as keyof typeof statuses]) || value || '')
    case 'priority': return change('우선순위를', value => priorities[Number(value)] ?? value ?? '')
    case 'assignee_id': return change('담당자를', value => value ? actorName(value) : '담당자 없음')
    case 'reviewer_id': return change('확인자를', value => value ? actorName(value) : '없음')
    case 'title': return change('제목을', value => value ?? '', '"')
    // Who changed what the bot reads stays; the text itself is in the description (SPEC §8.7).
    case 'description': return '설명을 고침'
    // On the parent: a sub-issue (to_value) was approved or sent back with the note in from_value.
    case 'child_approve': return `하위 이슈 ${issueKey(to ?? '')} 승인`
    case 'child_rework': return `하위 이슈 ${issueKey(to ?? '')} 수정 요청${from ? `: ${from}` : ''}`
    default: return `${text(activity.type)} 변경`
  }
}

// Clock time for today, then month and day, then the full date.
export function stamp(iso: string, now = new Date()): string {
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return ''
  if (date.toDateString() === now.toDateString()) {
    return `${String(date.getHours()).padStart(2, '0')}:${String(date.getMinutes()).padStart(2, '0')}`
  }
  const day = `${date.getMonth() + 1}월 ${date.getDate()}일`
  return date.getFullYear() === now.getFullYear() ? day : `${date.getFullYear()}년 ${day}`
}
