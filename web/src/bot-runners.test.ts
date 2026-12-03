import { expect, test } from 'vitest'
import { botGroups, botPlaces, byRegistration, missingADEs, runnersFor } from './bot-runners'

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
