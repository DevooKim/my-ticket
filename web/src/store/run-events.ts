import { object, sequence } from './model'

export type RunEvent = { readonly n: number; readonly type: string; readonly body: string; readonly at: string }
export type RunLog = { readonly events: readonly RunEvent[]; readonly loaded: boolean; readonly failed: boolean
  // The newest terminal screen the runner relayed; it is never stored, so it is empty until the next one (SPEC §7.2).
  readonly screen: string }

export const emptyLog: RunLog = { events: [], loaded: false, failed: false, screen: '' }
const pageSize = 500
// Closed logs kept for a quick reopen; older ones are dropped so a long session does not hold every log it ever showed.
const idleLimit = 3

// Event ids are UUIDv7 and the first 48 bits are the write time in milliseconds.
export function uuid7Time(id: unknown): string | undefined {
  if (typeof id !== 'string' || !/^[0-9a-f]{8}-[0-9a-f]{4}-7/.test(id)) return undefined
  const time = Number.parseInt(id.slice(0, 8) + id.slice(9, 13), 16)
  return Number.isSafeInteger(time) ? new Date(time).toISOString() : undefined
}

export function readRunEvent(data: unknown, now = () => new Date().toISOString()): RunEvent | undefined {
  if (!object(data) || !sequence(data.n) || data.n < 1 || typeof data.type !== 'string' || typeof data.body !== 'string') return undefined
  return { n: data.n, type: data.type, body: data.body, at: uuid7Time(data.id) ?? now() }
}

// Events arrive in order; anything at or below the last known number is a replay.
export function appendEvents(events: readonly RunEvent[], incoming: readonly RunEvent[]): readonly RunEvent[] {
  let last = events.at(-1)?.n ?? 0
  const fresh: RunEvent[] = []
  for (const event of incoming) {
    if (event.n > last) {
      fresh.push(event)
      last = event.n
    }
  }
  return fresh.length ? events.concat(fresh) : events
}

type Entry = {
  log: RunLog
  users: number
  live: number
  // True once this socket has been told to watch; cleared when the socket closes.
  watching: boolean
  loading?: Promise<void>
  buffer: RunEvent[]
}

export type RunEventsWire = {
  // Returns false when the socket is not open.
  send: (message: object) => boolean
  page: (run: string, after: number) => Promise<unknown>
}

// Run events are not synced tables: they are fetched when a run is opened and
// then followed with watch messages on the sync socket.
export class RunEvents {
  private entries = new Map<string, Entry>()
  // Runs nobody has open, least recently closed first.
  private idle = new Set<string>()
  private listeners = new Set<() => void>()
  private flushTimer?: ReturnType<typeof setTimeout>

  constructor(private wire: RunEventsWire) {}

  subscribe = (listener: () => void) => {
    this.listeners.add(listener)
    return () => { this.listeners.delete(listener) }
  }

  get = (run: string): RunLog => this.entries.get(run)?.log ?? emptyLog

  private emit() {
    for (const listener of this.listeners) listener()
  }

  private entry(run: string): Entry {
    let entry = this.entries.get(run)
    if (!entry) {
      entry = { log: emptyLog, users: 0, live: 0, watching: false, buffer: [] }
      this.entries.set(run, entry)
    }
    return entry
  }

  private set(entry: Entry, log: Partial<RunLog>) {
    entry.log = { ...entry.log, ...log }
    this.emit()
  }

  // Follow a run while the caller keeps it open. `live` asks for new lines as they are written.
  open(run: string, live: boolean): () => void {
    const entry = this.entry(run)
    entry.users += 1
    this.idle.delete(run)
    if (live) entry.live += 1
    void this.load(run, entry)
    let released = false
    return () => {
      if (released) return
      released = true
      entry.users -= 1
      if (live) entry.live -= 1
      if (entry.live === 0 && entry.watching) this.unwatch(run, entry)
      if (entry.users === 0) this.close(run)
    }
  }

  private close(run: string) {
    this.idle.delete(run)
    this.idle.add(run)
    for (const old of this.idle) {
      if (this.idle.size <= idleLimit) break
      this.idle.delete(old)
      if (this.entries.get(old)?.users === 0) this.entries.delete(old)
    }
  }

  private async load(run: string, entry: Entry) {
    if (entry.loading) { await entry.loading; return }
    entry.loading = (async () => {
      try {
        // Reopening a cached run only needs the tail, and it also covers lines written while it was closed.
        for (;;) {
          const after = entry.log.events.at(-1)?.n ?? 0
          const data = await this.wire.page(run, after)
          const list = object(data) && Array.isArray(data.events) ? data.events : undefined
          if (!list) throw new Error('Invalid run events')
          const events = list.map(item => readRunEvent(item)).filter(event => event !== undefined)
          this.set(entry, { events: appendEvents(entry.log.events, events), loaded: true, failed: false })
          if (list.length < pageSize) break
        }
      } catch {
        this.set(entry, { loaded: entry.log.loaded, failed: true })
      }
    })()
    await entry.loading
    entry.loading = undefined
    if (entry.live > 0 && entry.log.loaded && !entry.log.failed) this.watch(run, entry)
  }

  private watch(run: string, entry: Entry) {
    if (entry.watching) return
    entry.watching = this.wire.send({ t: 'watch', run, after: entry.log.events.at(-1)?.n ?? 0 })
  }

  private unwatch(run: string, entry: Entry) {
    entry.watching = false
    this.wire.send({ t: 'unwatch', run })
  }

  // The sync socket opened or reopened: ask again, resuming after the last line we hold.
  socketOpened() {
    for (const [run, entry] of this.entries) {
      entry.watching = false
      if (entry.users > 0 && entry.log.failed) void this.load(run, entry)
      else if (entry.live > 0 && entry.log.loaded) this.watch(run, entry)
    }
  }

  socketClosed() {
    for (const entry of this.entries.values()) entry.watching = false
  }

  message(data: unknown) {
    if (object(data) && data.t === 'screen' && typeof data.run === 'string' && typeof data.body === 'string') {
      const entry = this.entries.get(data.run)
      if (entry && entry.log.screen !== data.body) this.set(entry, { screen: data.body })
      return
    }
    if (!object(data) || data.t !== 'run_event' || typeof data.run !== 'string') return
    const entry = this.entries.get(data.run)
    const event = readRunEvent(data)
    if (!entry || !event) return
    entry.buffer.push(event)
    // Coalesce bursts so a backlog of lines renders once.
    this.flushTimer ??= setTimeout(() => this.flush(), 16)
  }

  private flush() {
    this.flushTimer = undefined
    let changed = false
    for (const entry of this.entries.values()) {
      if (!entry.buffer.length) continue
      const events = appendEvents(entry.log.events, entry.buffer)
      entry.buffer = []
      if (events !== entry.log.events) {
        entry.log = { ...entry.log, events }
        changed = true
      }
    }
    if (changed) this.emit()
  }

  reset() {
    clearTimeout(this.flushTimer)
    this.flushTimer = undefined
    this.entries.clear()
    this.idle.clear()
    this.emit()
  }
}
