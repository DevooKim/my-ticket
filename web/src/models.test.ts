import { expect, test } from 'vitest'
import { adeChoices, adesWithoutBot, effortsFor, inList, runnerCatalogs } from './models'

const now = Date.parse('2026-12-03T10:00:00Z')
const catalog = (list: unknown) => JSON.stringify(list)

const mac = {
  id: 'r1', name: 'mac', last_seen_at: '2026-12-03T09:59:30Z', models_at: '2026-12-03T09:55:00Z',
  models: catalog([
    { ade: 'pi', models: [{ id: 'acme/fast-1' }, { id: 'acme/slow-1', label: 'Slow' }], efforts: ['low', 'high'] },
    { ade: 'agy', models: [{ id: 'gemini-4-neon-high', label: 'Gemini 4 Neon (High)' }], efforts: [] },
    { ade: 'codex', models: [], efforts: [], error: 'codex debug models: exit status 1' },
  ]),
}
const mini = {
  id: 'r2', name: 'mini', last_seen_at: '2026-12-01T00:00:00Z', models_at: '2026-12-01T00:00:00Z',
  models: catalog([{ ade: 'pi', models: [{ id: 'acme/slow-1' }, { id: 'other/big', efforts: ['max'] }], efforts: ['high', 'medium'] }]),
}

test('reads what a runner reported and ignores what is malformed', () => {
  expect(runnerCatalogs({ models: '' })).toEqual([])
  expect(runnerCatalogs({ models: 'not json' })).toEqual([])
  expect(runnerCatalogs({ models: '{"a":1}' })).toEqual([])
  expect(runnerCatalogs({ models: catalog([3, { ade: 4 }, { ade: 'pi', models: [{ id: '' }, { id: 'x' }, 'y'], efforts: ['low', 2] }]) }))
    .toEqual([{ ade: 'pi', models: [{ id: 'x' }], efforts: ['low'] }])
})

test('merges the runners that have an ADE and remembers which has each model', () => {
  const pi = adeChoices([mac, mini], 'pi', now)
  expect(pi.reported).toBe(true)
  expect(pi.models.map(model => [model.id, model.runners])).toEqual([['acme/fast-1', ['mac']], ['acme/slow-1', ['mac', 'mini']], ['other/big', ['mini']]])
  expect(pi.efforts).toEqual(['low', 'high', 'medium'])
  expect(pi.sources.map(source => [source.name, source.connected])).toEqual([['mac', true], ['mini', false]])
  expect(pi.sources[0]?.at).toBe(Date.parse('2026-12-03T09:55:00Z'))
})

test('an ADE without efforts has none to pick, and a model can carry its own', () => {
  const agy = adeChoices([mac, mini], 'agy', now)
  expect(agy.efforts).toEqual([])
  expect(agy.models[0]?.label).toBe('Gemini 4 Neon (High)')
  const pi = adeChoices([mac, mini], 'pi', now)
  expect(effortsFor(pi, 'other/big')).toEqual(['max'])
  expect(effortsFor(pi, 'acme/fast-1')).toEqual(['low', 'high', 'medium'])
  expect(effortsFor(pi, 'typed-by-hand')).toEqual(['low', 'high', 'medium'])
})

test('a failed detection leaves no models and says so; an ADE nobody reported on is not reported', () => {
  const codex = adeChoices([mac], 'codex', now)
  expect(codex.reported).toBe(true)
  expect(codex.models).toEqual([])
  expect(codex.sources[0]?.error).toContain('exit status 1')
  expect(adeChoices([mac], 'claude', now).reported).toBe(false)
  expect(adeChoices([{ id: 'r3', name: 'new', models: '[]' }], 'pi', now).reported).toBe(false)
})

test('knows whether a model is in the list', () => {
  const pi = adeChoices([mac], 'pi', now)
  expect(inList(pi, 'acme/fast-1')).toBe(true)
  expect(inList(pi, 'brand-new')).toBe(false)
})

test('offers a bot for each detected ADE that no bot uses', () => {
  expect(adesWithoutBot([{ ade: 'claude' }, { ade: 'pi' }], ['claude', 'pi', 'agy', 'codex'])).toEqual(['agy', 'codex'])
  expect(adesWithoutBot([], [])).toEqual([])
})
