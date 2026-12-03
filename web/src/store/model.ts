import { currentAccount } from '../account'
export const tables = [
  'actors', 'bots', 'projects', 'project_members', 'run_settings', 'project_repos', 'issues', 'labels', 'issue_labels',
  'relations', 'comments', 'attachments', 'activities', 'runs', 'notices', 'runners', 'settings',
] as const

export type Table = typeof tables[number]
export type Row = Readonly<Record<string, unknown>>
export type Rows = Record<Table, ReadonlyMap<string, Row>>
export type Status = 'backlog' | 'todo' | 'in_progress' | 'in_review' | 'done' | 'canceled'
export type Issue = Row & {
  readonly id: string
  readonly project_id: string
  readonly number: number | null
  readonly title: string
  readonly status: Status
  readonly created_at: string
}
export type Comment = Row & { readonly id: string; readonly issue_id: string; readonly body: string }
export type Project = Row & { readonly id: string; readonly name: string; readonly key: string }
export type Mutation = { id: string; name: string; args: Row }
export type Pending = { request: Mutation; at: string }
export type Change = { seq: number; entity: Table; id: string; op: 'put' | 'delete'; row: Row }
export type Result = { id: string; ok: true; seq?: number } | { id: string; ok: false; error: string }

export function rowID(table: Table, row: Row): string {
  const id = row[table === 'bots' ? 'actor_id' : 'id']
  if (typeof id !== 'string') throw new Error('Missing row key')
  return id
}

export function makeRows(data: Partial<Record<Table, Row[]>> = {}): Rows {
  const rows = {} as Rows
  for (const table of tables) rows[table] = new Map(data[table]?.map(row => [rowID(table, row), row]))
  return rows
}

// mySetting is the account's row of a setting. Sync sends only the
// account's own settings (SPEC §7.6); the check stays for rows a device kept
// from before, and a row without an account is one from before settings had
// owners.
export function mySetting(settings: readonly Row[], key: string, account: string | null | undefined): Row | undefined {
  return settings.find(row => row.key === key && live(row) && row.account_id != null && (account == null || row.account_id === account))
}

export function mySettings(settings: readonly Row[], account: string | null | undefined): Row[] {
  return settings.filter(row => live(row) && row.account_id != null && (account == null || row.account_id === account))
}

// What a project's runs do after a bot finishes, when the account set nothing (SPEC §6.1).
export const runDefaults: Readonly<Record<string, unknown>> = { approve: true, test_cmd: null, deploy_cmd: null, push_after_merge: false }

// myRunSettings is the account's own run settings row for a project. Sync sends only the account's own (SPEC §7.6).
export function myRunSettings(rows: readonly Row[], project: string, account: string | null | undefined): Row | undefined {
  return rows.find(row => row.project_id === project && live(row) && (account == null || row.account_id === account))
}

export function live(row: Row | undefined): boolean {
  return row !== undefined && row.deleted_at == null
}

function replace(rows: Rows, write: (
  put: (table: Table, id: string, row: Row) => void,
  view: (table: Table) => ReadonlyMap<string, Row>,
) => void): Rows {
  const copies = new Map<Table, Map<string, Row>>()
  const view = (table: Table) => copies.get(table) ?? rows[table]
  write((table, id, row) => {
    let copy = copies.get(table)
    if (!copy) {
      copy = new Map(rows[table])
      copies.set(table, copy)
    }
    copy.set(id, row)
  }, view)
  return copies.size ? Object.assign({ ...rows }, Object.fromEntries(copies)) : rows
}

export function changeRow(change: Change): Row {
  return change.op === 'delete' && live(change.row) ? { ...change.row, deleted_at: true } : change.row
}

export function applyChanges(rows: Rows, changes: readonly Change[]): Rows {
  return replace(rows, put => {
    for (const change of changes) put(change.entity, change.id, changeRow(change))
  })
}

const optimisticTables = new Map<string, Table>([
  ['issue', 'issues'], ['comment', 'comments'], ['project', 'projects'], ['label', 'labels'], ['relation', 'relations'],
])

// Inbox items each request settles; the server closes the same ones.
function settledNotice(name: string, args: Row, notice: Row): boolean {
  if (notice.resolved_at != null) return false
  switch (name) {
    case 'notice.resolve': return notice.id === args.id
    case 'issue.approve': case 'issue.rework': return notice.type === 'review' && notice.issue_id === args.id
    case 'run.answer': return notice.type === 'question' && notice.run_id === args.id && !notice.in_terminal
    case 'run.retry': return notice.type === 'failed' && notice.run_id === args.id
  }
  return false
}

// A bot is two rows (its actor holds the name) keyed by the same ID, so it is replayed apart from the single-table kinds.
function replayBot(
  put: (table: Table, id: string, row: Row) => void, view: (table: Table) => ReadonlyMap<string, Row>,
  name: string, args: Row, id: string, at: string,
) {
  const bot = view('bots').get(id)
  const actor = view('actors').get(id)
  const without = (row: Row, ...keys: string[]) => Object.fromEntries(Object.entries(row).filter(([key]) => !keys.includes(key)))
  if (name === 'bot.create') {
    if (bot) return
    put('actors', id, { id, kind: 'bot', name: args.name })
    put('bots', id, { model: null, effort: null, ...without(args, 'id', 'name'), actor_id: id })
  } else if (bot && live(bot) && name === 'bot.update' && object(args.patch)) {
    put('bots', id, { ...bot, ...without(args.patch, 'name') })
    if (actor && typeof args.patch.name === 'string') put('actors', id, { ...actor, name: args.patch.name })
  } else if (bot && live(bot) && name === 'bot.delete') {
    put('bots', id, { ...bot, deleted_at: at })
    if (actor) put('actors', id, { ...actor, deleted_at: at })
  }
}

// issues.run_by as the server sets it (SPEC §8.2): the bot's owner allows a start by leaving their bot on a todo issue
// (sending todo, or assigning it); anyone else who changes what the bot reads takes it back. Mirrored so the row
// does not show "봇 주인이 시작해야 함" until the server answers.
export function runByAfter(prior: Row | undefined, next: Row, sent: Row, actors: ReadonlyMap<string, Row>, me: string | undefined): unknown {
  const assignee = typeof next.assignee_id === 'string' ? actors.get(next.assignee_id) : undefined
  const owner = assignee?.kind === 'bot' ? assignee.owner_id : undefined
  const allows = !prior || sent.status === 'todo' || typeof sent.assignee_id === 'string'
  if (me && owner === me && next.status === 'todo' && allows) return me
  if (!prior || prior.run_by == null) return prior?.run_by ?? null
  const changed = (field: string) => field in sent && (sent[field] ?? null) !== (prior[field] ?? null)
  if (changed('assignee_id')) return null
  if (owner !== me && ['title', 'description', 'status', 'assign_model', 'assign_effort'].some(changed)) return null
  return prior.run_by
}

export function replay(base: Rows, pending: Iterable<Pending>): Rows {
  return replace(base, (put, view) => {
    for (const { request: { id: requestID, name, args }, at } of pending) {
      if (name === 'setting.set' && typeof args.key === 'string') {
        // Settings are the account's own and the server names a new one (SPEC §6.1).
        const account = currentAccount() ?? null
        const match = mySetting([...view('settings').values()], args.key, account)
        const key = match ? rowID('settings', match) : requestID
        put('settings', key, { ...match, id: key, account_id: match?.account_id ?? account, key: args.key, value: args.value, deleted_at: null })
        continue
      }
      if (name === 'run_setting.set' && typeof args.project_id === 'string' && object(args.patch)) {
        // One row per project and account; the server names a new one (SPEC §6.1).
        const account = currentAccount() ?? null
        const match = [...view('run_settings').values()].find(row => row.project_id === args.project_id && (account == null || row.account_id === account))
        const key = match ? rowID('run_settings', match) : requestID
        const base = match && live(match) ? match : runDefaults
        put('run_settings', key, { ...base, ...args.patch, id: key, project_id: args.project_id, account_id: match?.account_id ?? account, deleted_at: null })
        continue
      }
      if (name.startsWith('notice.') || name === 'issue.approve' || name === 'issue.rework' || name === 'run.answer' || name === 'run.retry') {
        for (const [id, notice] of view('notices')) if (settledNotice(name, args, notice)) put('notices', id, { ...notice, resolved_at: at })
        continue
      }
      if (name.startsWith('bot.') && typeof args.id === 'string') {
        replayBot(put, view, name, args, args.id, at)
        continue
      }
      const [kind = '', ...verb] = name.split('.')
      let action = verb.join('.')
      let table = optimisticTables.get(kind)
      const id = args.id
      if (!table || typeof id !== 'string') continue
      if (name === 'label.attach') {
        const match = [...view('issue_labels').values()].find(row => row.issue_id === args.issue_id && row.label_id === args.label_id)
        const key = match ? rowID('issue_labels', match) : id
        put('issue_labels', key, { ...args, id: key, deleted_at: null })
        continue
      }
      if (name === 'project.repo.set') {
        // Same as the server: the request ID names the trust request, and a new path drops the old results.
        const { trust, ...fields } = args
        const match = [...view('project_repos').values()].find(row => row.project_id === args.project_id && row.runner_id === args.runner_id)
        const key = match ? rowID('project_repos', match) : id
        const kept = match && live(match) && match.path === args.path ? match : { trust: null, trust_at: null, trust_request: null }
        put('project_repos', key, {
          ...match, ...fields, id: key, deleted_at: null, trust: kept.trust ?? null, trust_at: kept.trust_at ?? null,
          trust_request: trust === true ? requestID : kept.trust_request ?? null,
        })
        continue
      }
      if (name === 'project.repo.trust') {
        const prior = view('project_repos').get(id)
        if (prior && live(prior)) put('project_repos', id, { ...prior, trust_request: requestID })
        continue
      }
      if (name === 'label.detach' || name === 'project.repo.remove') {
        table = name === 'label.detach' ? 'issue_labels' : 'project_repos'
        action = 'delete'
      }
      const patch = args.patch
      const prior = view(table).get(id)
      if (action === 'create' && !prior) {
        const row: Row = { ...(table === 'issues' ? { status: 'backlog', description: '', priority: 0, number: null } : {}), ...args, created_at: at }
        put(table, id, table === 'issues' ? { ...row, run_by: runByAfter(undefined, row, args, view('actors'), currentAccount()) } : row)
      } else if (prior && live(prior)) {
        if (action === 'update' && object(patch)) {
          const moved = table === 'issues' && typeof patch.project_id === 'string' && patch.project_id !== prior.project_id
          const row: Row = { ...prior, ...patch, id, ...(moved && { number: null }) }
          put(table, id, table === 'issues' ? { ...row, run_by: runByAfter(prior, row, patch, view('actors'), currentAccount()) } : row)
        } else if (action === 'delete') {
          put(table, id, { ...prior, deleted_at: at })
          // The server deletes sub-issues with their parent.
          if (table === 'issues') {
            for (const [childID, child] of view('issues')) if (child.parent_id === id && live(child)) put('issues', childID, { ...child, deleted_at: at })
          }
        } else if (table === 'projects' && (action === 'archive' || action === 'unarchive')) {
          put(table, id, { ...prior, archived_at: action === 'archive' ? at : null })
        }
      }
    }
  })
}

export function settle(pending: Map<string, Pending>, accepted: Map<string, number>, seq: number, result?: Result): string | undefined {
  if (result && pending.has(result.id)) {
    if (!result.ok) {
      pending.delete(result.id)
      return result.error
    }
    accepted.set(result.id, result.seq ?? 0)
  }
  for (const [id, through] of accepted) {
    if (through <= seq) {
      accepted.delete(id)
      pending.delete(id)
    }
  }
}

// rebase starts the device over from a bootstrap (SPEC §7.4, §7.7): its rows become the bootstrap's, so a row
// the account no longer sees is gone. Requests the server applied at or before the bootstrap's seq leave the outbox
// (their own change may never arrive, as for a project the account deleted); the rest stay to be sent. It answers
// the new rows and the requests that left.
export function rebase(rows: Partial<Record<Table, Row[]>>, seq: number, pending: Map<string, Pending>, accepted: Map<string, number>) {
  const settled = [...accepted].filter(([, through]) => through <= seq).map(([id]) => id)
  settle(pending, accepted, seq)
  return { base: makeRows(rows), settled }
}

// A sync socket message that is not a change: resync says the account's view changed and the device must start over.
export function isResync(data: unknown) {
  return object(data) && data.t === 'resync'
}

// The cursor a ping carries (SPEC §7.2): every change the account sees up to it has been sent before the ping, so
// the device may move past the ones it does not see.
export function pingCursor(data: unknown): number | undefined {
  return object(data) && data.t === 'ping' && sequence(data.seq) ? data.seq : undefined
}

export type Relation = Row & { readonly id: string; readonly issue_id: string; readonly other_id: string; readonly type: 'blocks' | 'related' }

// Same rule as the server's start check: a blocker only stops blocking once it is done.
export function openBlockers(relations: readonly Relation[], issues: readonly Issue[]): Map<string, Issue[]> {
  const byId = new Map(issues.map(issue => [issue.id, issue]))
  const blockers = new Map<string, Issue[]>()
  for (const relation of relations) {
    const blocker = byId.get(relation.issue_id)
    if (relation.type !== 'blocks' || !blocker || blocker.status === 'done' || !byId.has(relation.other_id)) continue
    const list = blockers.get(relation.other_id) ?? []
    blockers.set(relation.other_id, list)
    if (!list.includes(blocker)) list.push(blocker)
  }
  return blockers
}

// "선행 이슈 LIB-24" for an open issue with unfinished blockers (SPEC §10.6).
export function blockedText(issue: Issue, blockers: readonly Issue[] | undefined, projects: ReadonlyMap<string, Project>): string | undefined {
  if (!blockers?.length || issue.status === 'done' || issue.status === 'canceled') return undefined
  return `선행 이슈 ${blockers.map(blocker => issueNumber(blocker, projects.get(blocker.project_id))).join(', ')}`
}

const rejections = new Map([
  ['blocking relation would create a cycle', '서로 막는 관계는 만들 수 없습니다'],
  ['an issue cannot be related to itself', '자기 자신과는 관계를 만들 수 없습니다'],
  ['relation already exists', '이미 있는 관계입니다'],
  ['sub-issues cannot have sub-issues', '하위 이슈에는 하위 이슈를 만들 수 없습니다'],
  ["a sub-issue must stay in its parent's project", '하위 이슈는 상위 이슈와 같은 프로젝트에 있어야 합니다'],
  ['an issue with sub-issues cannot change its project', '하위 이슈가 있는 이슈는 프로젝트를 바꿀 수 없습니다'],
  ['cannot move an issue with an open run', '실행이 끝나지 않은 이슈는 프로젝트를 바꿀 수 없습니다'],
  ['an issue with sub-issues cannot become a sub-issue', '하위 이슈가 있는 이슈는 하위 이슈가 될 수 없습니다'],
  ['issue is not waiting for review', '확인 대기 중인 실행이 없습니다'],
  ['issue cannot start a run', '실행을 시작할 수 없습니다'],
  ['run is not waiting for an answer', '답변 대기 중이 아닙니다'],
  ['only the latest failed run can be retried', '마지막 실패한 실행만 재실행할 수 있습니다'],
  ['issue is not open', '열린 이슈가 아닙니다'],
  ['issue has no run', '실행이 없습니다'],
  ['pull request is not open yet', 'PR을 여는 중입니다'],
  ['cannot move a bot with an open run', '실행이 끝나지 않은 봇은 러너를 바꿀 수 없습니다'],
  ['notice not found', '확인함 항목이 없습니다'],
  ['invalid field value or reference', '값이 올바르지 않습니다'],
  ['id or unique field is already in use', '이미 사용 중인 값입니다'],
  ['path must be absolute', '저장소 경로는 /로 시작해야 합니다'],
  ['max_running must be a positive integer', '동시 실행은 1 이상이어야 합니다'],
  ['parent would create a cycle', '상위 이슈가 서로를 가리킬 수 없습니다'],
  ['assignment overrides require a bot', '모델과 Effort는 봇에만 지정할 수 있습니다'],
  ['cannot override a fixed bot model or effort', '봇에 정해진 모델과 Effort는 바꿀 수 없습니다'],
  ['github_repo is required to merge on GitHub', 'GitHub 저장소를 입력하세요'],
  // Accounts (0.2.0) and project members (0.3.0), SPEC §10.6.
  ['login is already in use', '이미 있는 아이디'],
  ['invalid login', '아이디는 영문 소문자, 숫자, - 2~31자입니다'],
  ['password too short', '비밀번호는 8자 이상입니다'],
  ['password too long', '값이 올바르지 않습니다'],
  ['wrong password', '비밀번호가 맞지 않습니다'],
  ['too many attempts', '로그인 시도가 너무 많습니다. 잠시 후 다시 시도하세요.'],
  ['link is invalid or expired', '링크가 만료되었거나 이미 사용되었습니다.'],
  ['account not found', '계정을 찾을 수 없습니다'],
  ['assignee must be a member or your bot', '멤버나 내 봇에게만 할당할 수 있습니다'],
  ['already a member', '이미 멤버입니다'],
  ['the owner cannot leave', '소유자는 나갈 수 없습니다. 먼저 소유자를 넘기세요'],
  ['label belongs to another project', '다른 프로젝트의 라벨입니다'],
  ['bot name is already in use', '이미 있는 이름'],
  ["reviewer must be a member or a member's bot", '멤버나 멤버의 봇만 확인자가 될 수 있습니다'],
  ["the bot's owner reviews its issues", '담당이 봇이면 봇 주인이 확인자입니다'],
  ['too many member lookups', '시도가 너무 많습니다. 잠시 후 다시 시도하세요.'],
  ["only the bot's owner can change the assignee during a run", '실행 중에는 봇 주인만 담당자를 바꿀 수 있습니다'],
  ['cannot change the assignee while finishing', '머지 중에는 담당자를 바꿀 수 없습니다'],
])

// A toast is a failure unless its patch says it only informs, so a failure after an info toast is not drawn as one.
export function toastPatch<T extends { toast?: string; toastInfo?: boolean }>(next: T): T {
  return 'toast' in next && next.toastInfo === undefined ? { ...next, toastInfo: false } : next
}

export function rejectionText(error: string): string {
  const known = rejections.get(error)
  if (known) return known
  if (error.startsWith('only the reviewer can')) return '확인자만 할 수 있습니다'
  if (error.startsWith('only the project owner can')) return '소유자만 할 수 있습니다'
  if (error.startsWith("only the bot's owner can")) return '봇 주인만 할 수 있습니다'
  if (error.startsWith('only the author can')) return '쓴 사람만 할 수 있습니다'
  if (error.startsWith('row not found')) return '대상을 찾을 수 없습니다'
  if (error.startsWith('invalid ')) return '값이 올바르지 않습니다'
  if (error.startsWith('sub-issue bot runs on another runner')) return '하위 이슈는 상위 이슈 담당 봇과 같은 러너의 봇에게만 맡길 수 있습니다'
  if (error.startsWith('runner has no ADE: ')) return `러너에 ADE 없음: ${error.slice('runner has no ADE: '.length).split(' ')[0] ?? ''}`
  // Unknown reasons are server text that was never meant for the screen.
  return error.endsWith(' not found') ? '대상을 찾을 수 없습니다' : '서버가 거절했습니다'
}

export function issueNumber(issue: Issue, project?: Project) {
  return `${project?.key ?? 'LIB'}-${issue.number ?? '…'}`
}

// Issues without a server number (offline creates, project moves) are addressed by id until one arrives.
export function issueRef(issue: Issue, project?: Project) {
  return project && issue.number != null ? `${project.key}-${issue.number}` : issue.id
}

export function findIssue(issues: readonly Issue[], projects: readonly Project[], ref: string): Issue | undefined {
  const byId = issues.find(issue => issue.id === ref)
  if (byId) return byId
  const split = ref.lastIndexOf('-')
  const number = Number(ref.slice(split + 1))
  const key = ref.slice(0, split).toUpperCase()
  const project = projects.find(item => item.key.toUpperCase() === key)
  if (split < 1 || !project || !Number.isInteger(number)) return undefined
  return issues.find(issue => issue.project_id === project.id && issue.number === number)
}

// Short relative time for list rows: 2분, 1시간, 어제, 3일, 1주.
export function relativeTime(iso: string, now = Date.now()): string {
  const time = Date.parse(iso)
  if (Number.isNaN(time)) return ''
  const minutes = Math.floor(Math.max(0, now - time) / 60_000)
  if (minutes < 1) return '방금'
  if (minutes < 60) return `${minutes}분`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${hours}시간`
  const days = Math.floor(hours / 24)
  if (days < 2) return '어제'
  if (days < 7) return `${days}일`
  if (days < 30) return `${Math.floor(days / 7)}주`
  return days < 365 ? `${Math.floor(days / 30)}개월` : `${Math.floor(days / 365)}년`
}

export function object(value: unknown): value is Row {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

export function sequence(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0
}

export function uuid7(): string {
  const time = Date.now().toString(16).padStart(12, '0')
  const bytes = crypto.getRandomValues(new Uint8Array(10))
  const random = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
  const variant = (8 | (Number.parseInt(random.charAt(3), 16) & 3)).toString(16)
  return `${time.slice(0, 8)}-${time.slice(8)}-7${random.slice(0, 3)}-${variant}${random.slice(4, 7)}-${random.slice(7, 19)}`
}
