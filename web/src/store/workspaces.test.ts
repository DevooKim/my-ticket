import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { IDBFactory } from 'fake-indexeddb'
import { listWorkspaces, rememberWorkspace, type Workspace } from '../workspaces'
import { pushRecent, readRecent } from '../recent'
import { committed, enqueue, loadCache, openCache, result, saveBootstrap } from './cache'
import { LocalStore } from './client'
import { tables, type Mutation } from './model'

const a: Workspace = { id: 'a', login: 'first', name: 'First', admin: true, color: '--brand', last_used_at: 1, expired: false, inbox: 0 }
const b: Workspace = { ...a, id: 'b', login: 'second', name: 'Second', admin: false }
const storage = () => {
  const data = new Map<string, string>()
  return { getItem: (key: string) => data.get(key) ?? null, setItem: (key: string, value: string) => data.set(key, value), removeItem: (key: string) => data.delete(key) }
}

class Socket {
  static OPEN = 1
  readyState = 0
  onopen?: () => void
  onclose?: () => void
  constructor(url: URL) {
    if (!url.searchParams.get('account')) throw new Error('Unscoped socket')
    queueMicrotask(() => { if (this.readyState === 0) { this.readyState = Socket.OPEN; this.onopen?.() } })
  }
  close() { this.readyState = 3; this.onclose?.() }
}

const sent: [string, string][] = []
const stores: LocalStore[] = []
let online: boolean
let replace: ReturnType<typeof vi.fn>

beforeEach(() => {
  sent.length = 0
  online = true
  replace = vi.fn()
  vi.stubGlobal('indexedDB', new IDBFactory())
  vi.stubGlobal('localStorage', storage())
  vi.stubGlobal('sessionStorage', storage())
  vi.stubGlobal('window', new EventTarget())
  vi.stubGlobal('location', { href: 'https://app.example.invalid/', replace })
  vi.stubGlobal('navigator', { get onLine() { return online }, locks: { request: async (_name: string, run: () => Promise<unknown>) => run() } })
  vi.stubGlobal('WebSocket', Socket)
  vi.stubGlobal('fetch', vi.fn(async (path: string, options: RequestInit) => {
    const account = new Headers(options.headers).get('X-MT-Account')
    if (!account) throw new Error('Unscoped request')
    if (path === '/api/mutations') {
      const { mutations }: { mutations: Mutation[] } = JSON.parse(String(options.body))
      sent.push(...mutations.map(mutation => [account, String(mutation.args.title)] as [string, string]))
      return Response.json({ results: mutations.map(({ id }) => ({ id, ok: true })) })
    }
    if (path === '/api/logout') return new Response(null, { status: 204 })
    return Response.json({ seq: 0, rows: Object.fromEntries(tables.map(table => [table, []])) })
  }))
})

afterEach(() => {
  for (const store of stores.splice(0)) store.requireLogin()
  vi.unstubAllGlobals()
})

async function start(workspace: Workspace) {
  const store = new LocalStore()
  stores.push(store)
  await store.start(workspace)
  await vi.waitFor(() => expect(store.getSnapshot().ready).toBe(true))
  return store
}

test('two open tabs create issues under their own account', async () => {
  const [tabA, tabB] = await Promise.all([start(a), start(b)])
  await tabA.request('issue.create', { id: 'issue-a', title: 'First' })
  await tabB.request('issue.create', { id: 'issue-b', title: 'Second' })
  await vi.waitFor(() => expect([...sent].sort()).toEqual([['a', 'First'], ['b', 'Second']]))
  tabA.requireLogin()
  expect(tabB.getSnapshot().online).toBe(true)
})

test('an offline request waits in A while B is online', async () => {
  const cached = await openCache(a.id)
  await saveBootstrap(cached, 0, {})
  cached.close()
  online = false
  const tabA = await start(a)
  expect(await tabA.request('issue.create', { id: 'issue-offline', title: 'Offline' })).toBe(true)
  tabA.requireLogin()

  online = true
  const tabB = await start(b)
  await tabB.request('issue.create', { id: 'issue-b', title: 'Second' })
  await vi.waitFor(() => expect(sent).toEqual([['b', 'Second']]))
  const returned = await start(a)
  await vi.waitFor(() => expect(returned.getSnapshot().pending).toBe(0))
  expect(sent).toEqual([['b', 'Second'], ['a', 'Offline']])
})

test.each([1, 2])('version %d of the legacy database migrates only its outbox to the first account', async version => {
  const request = indexedDB.open('my-ticket', version)
  request.onupgradeneeded = () => {
    request.result.createObjectStore('outbox', { autoIncrement: true }).createIndex('id', 'request.id', { unique: true })
    request.result.createObjectStore('issues')
  }
  const old = await result(request)
  await enqueue(old, { request: { id: 'trial', name: 'issue.create', args: { id: 'issue-old', title: 'Legacy' } }, at: '' })
  const tx = old.transaction('issues', 'readwrite')
  tx.objectStore('issues').put({ id: 'legacy-row', title: 'Old row' }, 'legacy-row')
  await committed(tx)
  old.close()
  await start(b)
  expect(sent).toEqual([])
  const tabA = await start(a)
  await vi.waitFor(() => expect(tabA.getSnapshot().pending).toBe(0))
  expect(tabA.getSnapshot().rows.issues.has('legacy-row')).toBe(false)
  expect(sent).toEqual([['a', 'Legacy']])
  expect((await indexedDB.databases()).map(db => db.name)).not.toContain('my-ticket')
})

test('logout checks other tabs’ pending writes and removes only its own data', async () => {
  await rememberWorkspace(a)
  await rememberWorkspace(b)
  const [tabA, tabB] = await Promise.all([start(a), start(b)])
  pushRecent('issue-a', a.id)
  pushRecent('issue-b', b.id)
  const otherA = await openCache(a.id)
  await enqueue(otherA, { request: { id: 'unseen', name: 'issue.create', args: { title: 'Waiting' } }, at: '' })
  await tabA.logout()
  expect(tabA.getSnapshot().toast).toBe('전송 대기 1개')
  const tx = otherA.transaction('outbox', 'readwrite')
  tx.objectStore('outbox').clear()
  await committed(tx)
  otherA.close()
  await tabA.logout()
  expect((await listWorkspaces()).map(workspace => workspace.id)).toEqual(['b'])
  expect((await indexedDB.databases()).map(db => db.name)).not.toContain('my-ticket:a')
  const cacheB = await openCache(b.id)
  expect((await loadCache(cacheB)).lastSeq).toBe(0)
  cacheB.close()
  expect(readRecent(a.id)).toEqual([])
  expect(readRecent(b.id)).toEqual(['issue-b'])
  expect(sessionStorage.getItem('mt.account')).toBe('b')
  expect(replace).toHaveBeenCalledWith('/')
  expect(tabB.getSnapshot().online).toBe(true)
})
