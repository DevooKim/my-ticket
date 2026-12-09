import type { Row } from './store/model'

export type MentionMember = {
  readonly id: string
  readonly name: string
  readonly login: string
}

export type MentionQuery = {
  readonly start: number
  readonly end: number
  readonly query: string
}

const preMention = /[a-zA-Z0-9._-]/
const loginPart = /^[a-z0-9-]*$/

// Members of a project that can be @mentioned (SPEC §10.2, §11).
export function projectMentionMembers(actors: readonly Row[], members: readonly Row[], projectId: string): MentionMember[] {
  const memberIds = new Set(members.filter(member => member.project_id === projectId).map(member => String(member.actor_id)))
  return actors
    .filter(actor => actor.kind === 'human' && memberIds.has(String(actor.id)) && typeof actor.login === 'string' && actor.login.length >= 2)
    .map(actor => ({ id: String(actor.id), name: String(actor.name ?? actor.login), login: String(actor.login) }))
    .sort((a, b) => a.name.localeCompare(b.name, 'ko') || a.login.localeCompare(b.login))
}

// My own enabled bots, which a comment can start by name (MY-112). A name the login grammar cannot hold is left out.
export function ownBotMentions(actors: readonly Row[], bots: readonly Row[]): MentionMember[] {
  const enabled = new Set(bots.filter(bot => bot.enabled !== false && bot.deleted_at == null).map(bot => String(bot.actor_id)))
  return actors
    .filter(actor => actor.kind === 'bot' && enabled.has(String(actor.id)) && typeof actor.name === 'string' && /^[a-z0-9-]{2,31}$/.test(actor.name))
    .map(actor => ({ id: String(actor.id), name: String(actor.name), login: String(actor.name) }))
}

// Finds an active @query immediately before the caret so the picker can open while typing.
export function activeMentionQuery(text: string, caret: number): MentionQuery | undefined {
  if (caret < 1 || caret > text.length) return undefined
  const before = text.slice(0, caret)
  const at = before.lastIndexOf('@')
  if (at < 0) return undefined
  if (at > 0 && preMention.test(before[at - 1] ?? '')) return undefined
  const query = before.slice(at + 1)
  if (query.length > 31 || !loginPart.test(query)) return undefined
  return { start: at, end: caret, query }
}

export function filterMentionMembers(members: readonly MentionMember[], query: string): MentionMember[] {
  const q = query.trim().toLowerCase()
  if (!q) return [...members]
  return members.filter(member => member.login.toLowerCase().includes(q) || member.name.toLowerCase().includes(q))
}

export function applyMention(text: string, start: number, end: number, login: string): { value: string; caret: number } {
  const inserted = `@${login} `
  return {
    value: text.slice(0, start) + inserted + text.slice(end),
    caret: start + inserted.length,
  }
}
