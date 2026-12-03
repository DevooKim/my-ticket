import { accountHeaders, currentAccount, meStore, readMe, setCurrentAccount, withAccount, type Me } from '../account'
import { countOutbox, deleteCache, enqueue, loadCache, openCache, removeOutbox, resetRows, saveBootstrap, saveChanges } from './cache'
import {
  applyChanges, isResync, makeRows, object, pingCursor, rebase, rejectionText, replay, rowID, sequence, settle, tables, toastPatch, uuid7,
  type Change, type Mutation, type Pending, type Result, type Row, type Rows, type Table,
} from './model'
import { leavePush } from '../push'
import { clearRecent } from '../recent'
import { RunEvents } from './run-events'
import { abandon, SilenceWatch } from './silence'

const lockKey = 'my-ticket:logged-out'
const storageError = '기기 저장소를 사용할 수 없습니다'

type Snapshot = {
  rows: Rows
  ready: boolean
  loginRequired: boolean
  online: boolean
  pending: number
  toast: string | undefined
  // A toast is a failure unless this says it only informs.
  toastInfo: boolean
}

class LoginRequired extends Error {}

async function json(path: string, signal: AbortSignal, body?: { mutations: Mutation[] }): Promise<unknown> {
  const response = await fetch(path, {
    cache: 'no-store',
    signal: AbortSignal.any([signal, AbortSignal.timeout(15_000)]),
    headers: { ...accountHeaders(), ...(body && { 'Content-Type': 'application/json' }) },
    ...(body && { method: 'POST', body: JSON.stringify(body) }),
  })
  if (response.status === 401) throw new LoginRequired()
  if (!response.ok) throw new Error(`HTTP ${response.status}`)
  return response.json()
}

function bootstrap(data: unknown) {
  if (!object(data) || !sequence(data.seq) || !object(data.rows)) throw new Error('Invalid bootstrap')
  const rows: Partial<Record<Table, Row[]>> = {}
  for (const table of tables) {
    const list = data.rows[table]
    if (!Array.isArray(list) || !list.every(object)) throw new Error('Invalid bootstrap rows')
    rows[table] = list
  }
  return { seq: data.seq, rows }
}

function readChange(data: unknown): Change | undefined {
  if (!object(data) || data.t !== 'change') return
  const entity = tables.find(table => table === data.entity)
  if (!entity || !sequence(data.seq) || typeof data.id !== 'string' ||
      (data.op !== 'put' && data.op !== 'delete') || !object(data.row) || rowID(entity, data.row) !== data.id) {
    throw new Error('Invalid change')
  }
  return { entity, seq: data.seq, id: data.id, op: data.op, row: data.row }
}

function readResults(data: unknown, sent: Mutation[]): Result[] {
  if (!object(data) || !Array.isArray(data.results) || data.results.length !== sent.length) throw new Error('Invalid results')
  return data.results.map((value: unknown, index): Result => {
    if (!object(value) || value.id !== sent[index]?.id || typeof value.id !== 'string') throw new Error('Invalid result')
    const { id, seq } = value
    if (value.ok === true && (seq === undefined || sequence(seq))) return { id, ok: true, seq }
    if (value.ok === false && typeof value.error === 'string') return { id, ok: false, error: value.error }
    throw new Error('Invalid result')
  })
}

export class LocalStore {
  private base = makeRows()
  private lastSeq: number | undefined
  private outbox = new Map<string, Pending>()
  private accepted = new Map<string, number>()
  private state: Snapshot = {
    rows: this.base, ready: false, loginRequired: localStorage.getItem(lockKey) !== null,
    online: false, pending: 0, toast: undefined, toastInfo: false,
  }
  private listeners = new Set<() => void>()
  private session = new AbortController()
  private db?: IDBDatabase
  private ws?: WebSocket
  private silence?: SilenceWatch
  private retry?: ReturnType<typeof setTimeout>
  private delay = 1000
  private sending = false
  private writes = Promise.resolve()
  readonly runEvents = new RunEvents({
    send: message => {
      if (this.ws?.readyState !== WebSocket.OPEN) return false
      this.ws.send(JSON.stringify(message))
      return true
    },
    page: (run, after) => json(`/api/runs/${encodeURIComponent(run)}/events?after=${after}`, this.session.signal),
  })

  getSnapshot = () => this.state
  subscribe = (listener: () => void) => {
    this.listeners.add(listener)
    return () => { this.listeners.delete(listener) }
  }

  private publish(next: Partial<Snapshot>, rowsChanged = false) {
    this.state = {
      ...this.state, ...toastPatch(next), pending: this.outbox.size,
      rows: rowsChanged ? replay(this.base, this.outbox.values()) : this.state.rows,
    }
    for (const listener of this.listeners) listener()
  }

  async start() {
    const { signal } = this.session
    if (this.state.loginRequired) return
    window.addEventListener('storage', event => {
      if (event.key === lockKey && event.newValue !== null) this.stop(true)
    }, { signal })
    window.addEventListener('offline', () => this.ws?.close(), { signal })
    // Regaining the network should not wait out the backoff timer.
    window.addEventListener('online', () => {
      if (this.retry === undefined) return
      clearTimeout(this.retry)
      this.retry = undefined
      this.delay = 1000
      void this.connect()
    }, { signal })
    try {
      const db = await openCache()
      if (signal.aborted) { db.close(); return }
      this.db = db
      db.onversionchange = () => this.stop(true)
      const { lastSeq, outbox, rows } = await loadCache(db)
      if (signal.aborted) return
      this.lastSeq = lastSeq
      this.base = makeRows(rows)
      this.outbox = new Map(outbox.map(entry => [entry.request.id, entry]))
      this.publish({ ready: lastSeq !== undefined }, true)
      void this.connect()
    } catch {
      if (!signal.aborted) this.publish({ toast: storageError })
    }
  }

  private reconnect() {
    if (this.session.signal.aborted || this.retry !== undefined) return
    this.publish({ online: false })
    this.retry = setTimeout(() => {
      this.retry = undefined
      void this.connect()
    }, this.delay)
    this.delay = Math.min(this.delay * 2, 30_000)
  }

  private async connect() {
    const { signal } = this.session
    if (signal.aborted || !this.db) return
    if (!navigator.onLine) { this.reconnect(); return }
    try {
      if (this.lastSeq === undefined) {
        const { seq, rows } = bootstrap(await json('/api/sync/bootstrap', signal))
        if (signal.aborted) return
        await saveBootstrap(this.db, seq, rows)
        if (signal.aborted) return
        const { base, settled } = rebase(rows, seq, this.outbox, this.accepted)
        await removeOutbox(this.db, settled)
        if (signal.aborted) return
        this.lastSeq = seq
        this.base = base
        this.publish({ ready: true }, true)
      }
      const url = new URL(withAccount(`/api/sync/ws?since=${this.lastSeq}`), location.href)
      url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
      const ws = new WebSocket(url)
      this.ws = ws
      let opened = false
      this.silence?.stop()
      const silence = new SilenceWatch(() => {
        if (this.ws !== ws || signal.aborted) return
        // A dead connection may never fire onclose, so run the closed path here instead of waiting for it.
        abandon(ws)
        this.ws = undefined
        this.runEvents.socketClosed()
        this.reconnect()
      })
      this.silence = silence
      // Also covers a handshake that never completes.
      silence.touch()
      const inbox: Change[] = []
      // The furthest cursor a ping carried since the last write; it is saved after the changes before it.
      let through: number | undefined
      let batch: ReturnType<typeof setTimeout> | undefined
      // Set once the server said resync: this socket's later frames and its close are no longer acted on.
      let resyncing = false
      ws.onopen = () => {
        if (signal.aborted) return
        opened = true
        this.delay = 1000
        this.publish({ online: true })
        this.runEvents.socketOpened()
        void this.flush()
      }
      ws.onmessage = (event: MessageEvent<string>) => {
        if (signal.aborted || resyncing) return
        silence.touch()
        try {
          const data: unknown = JSON.parse(event.data)
          if (isResync(data)) {
            resyncing = true
            clearTimeout(batch)
            inbox.length = 0
            through = undefined
            silence.stop()
            if (this.ws === ws) this.ws = undefined
            this.runEvents.socketClosed()
            ws.close()
            void this.write(() => this.resync()).catch(() => {})
            return
          }
          this.runEvents.message(data)
          const cursor = pingCursor(data)
          const change = readChange(data)
          if (cursor !== undefined) through = Math.max(through ?? 0, cursor)
          else if (change) inbox.push(change)
          else return
          batch ??= setTimeout(() => {
            batch = undefined
            const changes = inbox.splice(0)
            const cursor = through
            through = undefined
            void this.write(async () => {
              if (this.ws === ws) await this.receive(changes, cursor)
            }).catch(() => {})
          }, 16)
        } catch {
          ws.close()
        }
      }
      ws.onclose = () => {
        silence.stop()
        if (signal.aborted || resyncing) return
        this.runEvents.socketClosed()
        this.reconnect()
        // Browsers do not expose the HTTP status of a failed WebSocket handshake.
        if (!opened) void json(`/api/sync/changes?since=${this.lastSeq}&limit=1`, signal).catch(error => {
          if (error instanceof LoginRequired && this.ws === ws) this.stop(true)
        })
      }
    } catch (error) {
      if (error instanceof LoginRequired) this.stop(true)
      else this.reconnect()
    }
  }

  // The account's view changed (SPEC §7.7): drop the rows and the cursor, keep the outbox, and connect again, which
  // starts with a bootstrap. The rows on screen stay until the bootstrap replaces them.
  private async resync() {
    if (!this.db) return
    try {
      await resetRows(this.db)
    } catch {
      // The rows left behind are replaced when the bootstrap is saved.
    }
    if (this.session.signal.aborted) return
    this.lastSeq = undefined
    this.delay = 1000
    void this.connect()
  }

  private write(operation: () => Promise<void>) {
    const run = this.writes.then(async () => {
      if (!this.session.signal.aborted) await operation()
    })
    this.writes = run.catch(() => {
      if (this.session.signal.aborted) return
      this.publish({ toast: storageError })
      // Do not checkpoint later frames from a stream whose earlier write failed.
      const failed = this.ws
      this.ws = undefined
      failed?.close()
    })
    return run
  }

  // receive saves changes and moves the cursor to the last of them, or to a ping's cursor past them.
  private async receive(changes: Change[], cursor?: number) {
    if (!this.db) return
    const fresh = changes.filter(change => change.seq > (this.lastSeq ?? -1))
    const last = Math.max(fresh.at(-1)?.seq ?? -1, cursor ?? -1)
    if (last <= (this.lastSeq ?? -1)) return
    const settled = [...this.accepted].filter(([, seq]) => seq <= last).map(([id]) => id)
    await saveChanges(this.db, fresh, last, settled)
    if (this.session.signal.aborted) return
    this.lastSeq = last
    this.base = applyChanges(this.base, fresh)
    settle(this.outbox, this.accepted, last)
    if (fresh.length || settled.length) this.publish({}, true)
  }

  async request(name: string, args: Row) {
    const id = uuid7()
    const entry = { request: { id, name, args: structuredClone(args) }, at: new Date().toISOString() }
    try {
      await this.write(async () => {
        if (!this.db || !this.state.ready) throw new Error('Store is not ready')
        await enqueue(this.db, entry)
        if (this.session.signal.aborted) return
        this.outbox.set(id, entry)
        this.publish({}, true)
      })
    } catch {
      return false
    }
    void this.flush()
    return !this.session.signal.aborted
  }

  private async flush() {
    const { signal } = this.session
    if (signal.aborted || this.ws?.readyState !== WebSocket.OPEN || this.sending) return
    this.sending = true
    try {
      while (!signal.aborted && this.ws?.readyState === WebSocket.OPEN) {
        const mutations = []
        for (const { request } of this.outbox.values()) {
          if (!this.accepted.has(request.id)) mutations.push(request)
          if (mutations.length === 100) break
        }
        if (!mutations.length) break
        const results = readResults(await json('/api/mutations', signal, { mutations }), mutations)
        await this.write(async () => {
          if (!this.db) return
          const seq = this.lastSeq ?? 0
          await removeOutbox(this.db, results.filter(result => !result.ok || (result.seq ?? 0) <= seq).map(result => result.id))
          if (signal.aborted) return
          const reasons = results.map(result => settle(this.outbox, this.accepted, seq, result)).filter(reason => reason !== undefined).map(rejectionText)
          this.publish(reasons.length ? { toast: reasons.join('\n') } : {}, true)
        })
      }
    } catch (error) {
      if (error instanceof LoginRequired) this.stop(true)
      else this.ws?.close()
    } finally {
      this.sending = false
    }
  }

  notify = (message: string, info = false) => this.publish({ toast: message, toastInfo: info })
  dismissToast = () => this.publish({ toast: undefined, toastInfo: false })

  private stop(loginRequired: boolean) {
    this.session.abort()
    clearTimeout(this.retry)
    this.silence?.stop()
    this.ws?.close()
    this.db?.close()
    this.outbox.clear()
    this.accepted.clear()
    this.base = makeRows()
    this.runEvents.reset()
    this.publish({ ready: false, online: false, loginRequired, toast: undefined }, true)
  }

  async logout() {
    // Other tabs queue into the same database, and this tab's memory does not know about it. Deleting the database
    // would drop what they have not sent.
    if (this.db) {
      try {
        const waiting = Math.max(this.outbox.size, await countOutbox(this.db))
        if (waiting > 0) {
          this.publish({ toast: `전송 대기 ${waiting}개` })
          return
        }
      } catch {
        this.publish({ toast: storageError })
        return
      }
    }
    // This needs the session, so it comes before the logout request.
    if (!await leavePush()) {
      this.publish({ toast: '로그아웃 실패' })
      return
    }
    try {
      const response = await fetch('/api/logout', { method: 'POST', headers: accountHeaders() })
      if (!response.ok) throw new Error('Logout failed')
    } catch {
      this.publish({ toast: '로그아웃 실패' })
      return
    }
    localStorage.setItem(lockKey, '1')
    clearRecent()
    this.stop(true)
    try {
      await deleteCache()
    } catch {
      this.publish({ toast: storageError })
    }
  }
}

export type SignIn = { me: Me } | { status: number; reason: string }

// POST /api/login {login, password}. The first account logs in with an empty login until it chooses one.
export async function login(name: string, password: string): Promise<SignIn> {
  const response = await fetch('/api/login', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ login: name, password }),
  })
  if (!response.ok) return { status: response.status, reason: (await response.text().catch(() => '')).trim() }
  const me = readMe(await response.json())
  if (!me) return { status: 500, reason: '' }
  await enterAccount(me)
  return { me }
}

// After a login or a new account this browser acts for that account. The data it holds belongs to the
// account it used before, so a different account starts from an empty device store.
export async function enterAccount(me: Me) {
  const previous = currentAccount()
  setCurrentAccount(me.id)
  meStore.set(me)
  localStorage.removeItem(lockKey)
  if (previous === undefined || previous === me.id) return
  clearRecent()
  try {
    await deleteCache()
  } catch {
    // A blocked delete leaves the old rows until the next sync replaces them.
  }
}
