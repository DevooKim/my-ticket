import { issueRef as issueAddress, type Comment, type Issue, type Project } from './store/model'

export type Tier = 'number' | 'title' | 'body'
export type Range = readonly [start: number, end: number]
export type Snippet = { source: 'description' | 'comment'; text: string; ranges: readonly Range[] }
export type Hit = { issue: Issue; tier: Tier; closed: boolean; snippet?: Snippet }

type Entry = {
  issue: Issue
  ref: string
  number: string
  title: string
  // Title and bodies joined, so a multi-word query can match across fields.
  hay: string
  bodies: readonly string[]
}

export type SearchIndex = readonly Entry[]

const tierOrder: Record<Tier, number> = { number: 0, title: 1, body: 2 }
const context = 28

// Hangul typed on macOS can arrive decomposed; compare everything composed and case-folded.
function fold(text: string) {
  return text.normalize('NFC').toLowerCase()
}

export function isClosed(issue: Issue) {
  return issue.status === 'done' || issue.status === 'canceled'
}

export function buildIndex(issues: readonly Issue[], comments: readonly Comment[], projects: readonly Project[]): SearchIndex {
  const keys = new Map(projects.map(project => [project.id, project]))
  const bodies = new Map<string, string[]>()
  for (const comment of comments) {
    const list = bodies.get(comment.issue_id)
    if (list) list.push(comment.body)
    else bodies.set(comment.issue_id, [comment.body])
  }
  return issues.map(issue => {
    const own = [typeof issue.description === 'string' ? issue.description : '', ...bodies.get(issue.id) ?? []]
    const project = keys.get(issue.project_id)
    return {
      issue,
      ref: issue.number != null && project ? fold(issueAddress(issue, project)) : '',
      number: issue.number != null ? String(issue.number) : '',
      title: fold(issue.title),
      hay: fold([issue.title, ...own].join('\n')),
      bodies: own,
    }
  })
}

export function terms(query: string): string[] {
  return fold(query).split(/\s+/).filter(Boolean)
}

function matchesNumber(entry: Entry, list: readonly string[]) {
  const [first] = list
  if (list.length !== 1 || first === undefined) return false
  const wanted = first.replace(/^#/, '')
  if (/^\d+$/.test(wanted)) return entry.number === wanted
  return entry.ref !== '' && entry.ref.startsWith(wanted)
}

export function ranges(text: string, list: readonly string[]): Range[] {
  const lower = fold(text)
  const found: [number, number][] = []
  for (const term of list) {
    for (let at = lower.indexOf(term); at >= 0; at = lower.indexOf(term, at + term.length)) found.push([at, at + term.length])
  }
  found.sort((a, b) => a[0] - b[0] || b[1] - a[1])
  const merged: [number, number][] = []
  for (const range of found) {
    const last = merged.at(-1)
    if (last && range[0] <= last[1]) last[1] = Math.max(last[1], range[1])
    else merged.push([range[0], range[1]])
  }
  return merged
}

function snippetOf(entry: Entry, list: readonly string[]): Snippet | undefined {
  for (const [index, body] of entry.bodies.entries()) {
    const found = ranges(body, list)
    const first = found[0]
    if (!first) continue
    const start = Math.max(0, first[0] - context)
    const prefix = start > 0 ? '…' : ''
    const text = body.slice(start, first[0] + context * 2 + (first[1] - first[0])).replace(/\s+/g, ' ')
    // Collapsing whitespace can shift offsets, so measure again on the shortened text.
    return { source: index === 0 ? 'description' : 'comment', text: prefix + text, ranges: ranges(prefix + text, list) }
  }
}

export function search(index: SearchIndex, query: string, options: { hideClosed?: boolean } = {}): Hit[] {
  const list = terms(query)
  if (!list.length) return []
  const hits: Hit[] = []
  for (const entry of index) {
    const closed = isClosed(entry.issue)
    if (closed && options.hideClosed) continue
    let tier: Tier | undefined
    if (matchesNumber(entry, list)) tier = 'number'
    else if (list.every(term => entry.title.includes(term))) tier = 'title'
    else if (list.every(term => entry.hay.includes(term))) tier = 'body'
    if (tier) hits.push({ issue: entry.issue, tier, closed, ...(tier === 'body' && { snippet: snippetOf(entry, list) }) })
  }
  const when = (issue: Issue) => String(issue.updated_at ?? issue.created_at)
  hits.sort((a, b) => Number(a.closed) - Number(b.closed) || tierOrder[a.tier] - tierOrder[b.tier]
    || when(b.issue).localeCompare(when(a.issue)) || b.issue.id.localeCompare(a.issue.id))
  return hits
}
