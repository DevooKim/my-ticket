import { expect, test } from 'vitest'
import { botGroups, botPlaces, byRegistration, missingADEs, runnerGroup, runnerLines, runnersFor } from './bot-runners'

// The home server sorts first by name but was registered second.
const mac = { id: '0193a000-0000-7000-8000-000000000001', name: 'mac', ades: '["claude","pi","codex"]' }
const home = { id: '0193a000-0000-7000-8000-000000000002', name: 'home', ades: '["claude"]' }
const opus = { actor_id: 'a', ade: 'claude', runner_id: mac.id }
const orchestrator = { actor_id: 'b', ade: 'claude', runner_id: mac.id }
const server = { actor_id: 'c', ade: 'claude', runner_id: home.id }
const loose = { actor_id: 'd', ade: 'pi', runner_id: null }

test('runners come in the order they were registered', () => {
  expect(byRegistration([home, mac]).map(runner => runner.name)).toEqual(['mac', 'home'])
})

test('groups bots under their runner, with bots that have none last', () => {
  expect(botGroups([server, opus, orchestrator], [home, mac])).toEqual([
    { runner: mac, bots: [opus, orchestrator] },
    { runner: home, bots: [server] },
  ])
  expect(botGroups([loose], [])).toEqual([{ bots: [loose] }])
  // A runner without bots still has its place, so its missing ADEs can be offered.
  expect(botGroups([opus], [mac, home])).toEqual([{ runner: mac, bots: [opus] }, { runner: home, bots: [] }])
})

test('names a bot by its runner only when there are two runners or more', () => {
  expect(botPlaces([opus, server, loose], [mac]).size).toBe(0)
  expect([...botPlaces([opus, server, loose], [mac, home])]).toEqual([['a', 'mac'], ['c', 'home']])
})

test("a bot's choices come from its own runner", () => {
  expect(runnersFor([mac, home], home.id)).toEqual([home])
  expect(runnersFor([mac, home], null)).toEqual([mac, home])
  expect(runnersFor([mac], 'gone')).toEqual([])
})

test('offers bots per runner for the ADEs no bot there uses', () => {
  expect(missingADEs([opus, server], mac)).toEqual(['pi', 'codex'])
  expect(missingADEs([opus], home)).toEqual(['claude'])
})

const now = Date.parse('2026-12-03T10:00:00Z')
const seen = (name: string, at: string | null, id = name) => ({ id, name, tool: 'herdr', last_seen_at: at })
const on = '2026-12-03T09:59:30Z'
const gone = '2026-12-03T09:00:00Z'

test('the sidebar names each runner while there are three or fewer', () => {
  expect(runnerLines([], now)).toEqual([])
  expect(runnerLines([seen('mac', on)], now)).toMatchObject([{ name: 'mac', tool: 'herdr', state: 'connected', text: '연결됨' }])
  const two = runnerLines([seen('server', gone, 'b'), seen('mac', on, 'a')], now)
  expect(two).toMatchObject([{ name: 'mac', state: 'connected', text: '연결됨' }, { name: 'server', state: 'disconnected', text: '연결 끊김' }])
  expect(two.map(line => line.tool)).toEqual([undefined, undefined])
  expect(runnerLines([seen('a', on), seen('b', on), seen('c', null)], now)).toHaveLength(3)
})

test('four runners or more are one line that still says what is wrong', () => {
  const four = [seen('a', on), seen('b', on), seen('c', gone), seen('d', null)]
  expect(runnerLines(four, now)).toMatchObject([{ name: '러너 4개', state: 'disconnected', text: '연결 끊김 1개', detail: 'a 연결됨\nb 연결됨\nc 연결 끊김\nd 연결 대기' }])
  expect(runnerLines([seen('a', on), seen('b', on), seen('c', on), seen('d', null)], now)).toMatchObject([{ state: 'waiting', text: '연결 대기 1개' }])
  expect(runnerLines([seen('a', on), seen('b', on), seen('c', on), seen('d', on)], now)).toMatchObject([{ name: '러너 4개', state: 'connected', text: '연결됨' }])
})

test('the phone list sums up two runners the same way', () => {
  expect(runnerGroup([seen('mac', on)], now)).toMatchObject({ name: 'mac', text: '연결됨' })
  expect(runnerGroup([seen('a', on), seen('b', gone)], now)).toMatchObject({ name: '러너 2개', state: 'disconnected', text: '연결 끊김 1개' })
  expect(runnerGroup([seen('a', on), seen('b', on)], now)).toMatchObject({ name: '러너 2개', text: '연결됨' })
  expect(runnerGroup([], now)).toBeUndefined()
})
