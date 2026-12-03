import { changeRow, rowID, tables, type Change, type Pending, type Row, type Table } from './model'

const legacyDatabase = 'my-ticket'
const database = (account: string) => `my-ticket:${account}`
const cursor = 'lastSeq'

export function result<T>(request: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    request.onsuccess = () => resolve(request.result)
    request.onerror = () => reject(request.error)
  })
}

export function committed(tx: IDBTransaction): Promise<void> {
  return new Promise((resolve, reject) => {
    tx.oncomplete = () => resolve()
    tx.onabort = () => reject(tx.error ?? new Error('IndexedDB transaction aborted'))
  })
}

// Version 2 (0.2.0): settings are kept by id, and project_members is new.
// Version 3 (0.3.0): run_settings is new.
// Version 4 (0.4.0): run_settings rows say approve instead of finish, and
// project_repos rows carry the default branch check.
// The rows of an older version are dropped and loaded again; requests waiting
// to be sent stay.
const version = 4

export async function openCache(account: string) {
  const request = indexedDB.open(database(account), version)
  request.onupgradeneeded = () => {
    const db = request.result
    const tx = request.transaction
    for (const table of tables) {
      if (!db.objectStoreNames.contains(table)) db.createObjectStore(table)
      else tx?.objectStore(table).clear()
    }
    if (!db.objectStoreNames.contains('meta')) db.createObjectStore('meta')
    else tx?.objectStore('meta').delete(cursor)
    if (!db.objectStoreNames.contains('outbox')) {
      db.createObjectStore('outbox', { autoIncrement: true }).createIndex('id', 'request.id', { unique: true })
    }
  }
  return result(request)
}

export function deleteCache(account: string) {
  return result(indexedDB.deleteDatabase(database(account)))
}

// Only the original administrator can inherit the old cache. The marker and copied
// requests commit together so an interrupted deletion cannot resurrect sent requests.
export async function migrateOutbox(account: string, admin: boolean, db: IDBDatabase) {
  if (!admin) return
  await navigator.locks.request(legacyDatabase, async () => {
    const request = indexedDB.open(legacyDatabase)
    request.onupgradeneeded = () => request.transaction?.abort()
    let existing: IDBDatabase
    try { existing = await result(request) } catch (error) {
      if (error instanceof DOMException && error.name === 'AbortError') return
      throw error
    }
    existing.close()
    // Force old v1/v2 tabs to close their handles before reading the final outbox.
    const old = await result(indexedDB.open(legacyDatabase, 3))
    try {
      if (old.objectStoreNames.contains('outbox')) {
        const entries: Pending[] = await result(old.transaction('outbox').objectStore('outbox').getAll())
        const tx = db.transaction(['meta', 'outbox'], 'readwrite')
        const meta = tx.objectStore('meta')
        const outbox = tx.objectStore('outbox')
        const imported = meta.get('legacyOutbox')
        imported.onsuccess = () => {
          if (imported.result) return
          for (const entry of entries) {
            const exists = outbox.index('id').getKey(entry.request.id)
            exists.onsuccess = () => { if (exists.result === undefined) outbox.add(entry) }
          }
          meta.put(true, 'legacyOutbox')
        }
        await committed(tx)
      }
    } finally { old.close() }
    await result(indexedDB.deleteDatabase(legacyDatabase))
    if (localStorage.getItem('mt.account') === account) localStorage.removeItem('mt.account')
    localStorage.removeItem('my-ticket:logged-out')
    localStorage.removeItem('my-ticket:recent-issues')
  })
}

export async function loadCache(db: IDBDatabase) {
  const tx = db.transaction([...tables, 'meta', 'outbox'])
  const seq = result<number | undefined>(tx.objectStore('meta').get(cursor))
  const pending = result<Pending[]>(tx.objectStore('outbox').getAll())
  const rows = Promise.all(tables.map(async table => [table, await result<Row[]>(tx.objectStore(table).getAll())] as const))
  const [lastSeq, outbox, entries] = await Promise.all([seq, pending, rows])
  return { lastSeq, outbox, rows: Object.fromEntries(entries) }
}

export function countOutbox(db: IDBDatabase) {
  return result(db.transaction('outbox').objectStore('outbox').count())
}

export function enqueue(db: IDBDatabase, entry: Pending) {
  const tx = db.transaction('outbox', 'readwrite')
  tx.objectStore('outbox').add(entry)
  return committed(tx)
}

function removePending(tx: IDBTransaction, ids: string[]) {
  const outbox = tx.objectStore('outbox')
  for (const id of ids) {
    const lookup = outbox.index('id').getKey(id)
    lookup.onsuccess = () => {
      if (lookup.result !== undefined) outbox.delete(lookup.result)
    }
  }
}

export function removeOutbox(db: IDBDatabase, ids: string[]) {
  if (!ids.length) return Promise.resolve()
  const tx = db.transaction('outbox', 'readwrite')
  removePending(tx, ids)
  return committed(tx)
}

// resetRows drops the rows and the cursor for a resync (SPEC §7.7). Requests waiting to be sent stay.
export function resetRows(db: IDBDatabase) {
  const tx = db.transaction([...tables, 'meta'], 'readwrite')
  for (const table of tables) tx.objectStore(table).clear()
  tx.objectStore('meta').delete(cursor)
  return committed(tx)
}

export function saveBootstrap(db: IDBDatabase, seq: number, rows: Partial<Record<Table, Row[]>>) {
  const tx = db.transaction([...tables, 'meta'], 'readwrite')
  const meta = tx.objectStore('meta')
  const prior = meta.get(cursor)
  prior.onsuccess = () => {
    if (prior.result >= seq) return
    for (const table of tables) {
      const store = tx.objectStore(table)
      store.clear()
      for (const row of rows[table] ?? []) store.put(row, rowID(table, row))
    }
    meta.put(seq, cursor)
  }
  return committed(tx)
}

export function saveChanges(db: IDBDatabase, changes: Change[], seq: number, settled: string[]) {
  const tx = db.transaction([...new Set(changes.map(change => change.entity)), 'meta', 'outbox'], 'readwrite')
  const meta = tx.objectStore('meta')
  const prior = meta.get(cursor)
  // A slower tab must not replace rows or the cursor already persisted by a faster tab.
  prior.onsuccess = () => {
    if (prior.result >= seq) return
    for (const change of changes) {
      if (change.seq > (prior.result ?? -1)) tx.objectStore(change.entity).put(changeRow(change), change.id)
    }
    meta.put(seq, cursor)
  }
  removePending(tx, settled)
  return committed(tx)
}
