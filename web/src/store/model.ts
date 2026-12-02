export const tables = [
  'actors', 'bots', 'projects', 'project_repos', 'issues', 'labels', 'issue_labels',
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
  const id = row[table === 'bots' ? 'actor_id' : table === 'settings' ? 'key' : 'id']
  if (typeof id !== 'string') throw new Error('Missing row key')
  return id
}

export function makeRows(data: Partial<Record<Table, Row[]>> = {}): Rows {
  const rows = {} as Rows
  for (const table of tables) rows[table] = new Map(data[table]?.map(row => [rowID(table, row), row]))
  return rows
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

export function replay(base: Rows, pending: Iterable<Pending>): Rows {
  return replace(base, (put, view) => {
    for (const { request: { name, args }, at } of pending) {
      if (name === 'setting.set' && typeof args.key === 'string') {
        put('settings', args.key, { key: args.key, value: args.value })
        continue
      }
      const [kind = '', ...verb] = name.split('.')
      let action = verb.join('.')
      let table = optimisticTables.get(kind)
      const id = args.id
      if (!table || typeof id !== 'string') continue
      if (name === 'label.attach' || name === 'project.repo.set') {
        const label = name === 'label.attach'
        const fields = label ? ['issue_id', 'label_id'] : ['project_id', 'runner_id']
        const links = label ? 'issue_labels' : 'project_repos'
        const match = [...view(links).values()].find(row => fields.every(field => row[field] === args[field]))
        const key = match ? rowID(links, match) : id
        put(links, key, { ...args, id: key, deleted_at: null })
        continue
      }
      if (name === 'label.detach' || name === 'project.repo.remove') {
        table = name === 'label.detach' ? 'issue_labels' : 'project_repos'
        action = 'delete'
      }
      const patch = args.patch
      const prior = view(table).get(id)
      if (action === 'create' && !prior) {
        put(table, id, { ...(table === 'issues' ? { status: 'backlog', description: '', priority: 0, number: null } : {}), ...args, created_at: at })
      } else if (prior && live(prior)) {
        if (action === 'update' && object(patch)) {
          const moved = table === 'issues' && typeof patch.project_id === 'string' && patch.project_id !== prior.project_id
          put(table, id, { ...prior, ...patch, id, ...(moved && { number: null }) })
        } else if (action === 'delete') {
          put(table, id, { ...prior, deleted_at: at })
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

export function issueNumber(issue: Issue, project?: Project) {
  return issue.number == null ? 'LIB-…' : `${project?.key ?? 'LIB'}-${issue.number}`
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
