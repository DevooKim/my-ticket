import { expect, test } from 'vitest'
import { botCopy, botCreate, botPatch, botValues, freeName, trimmed } from './bot-values'

const source = {
  actor_id: 'b1', runner_id: 'r1', ade: 'claude', model: 'opus', effort: 'high', role: 'orchestrator', scope: 'deploy', instructions: '하위 이슈로 나눈다', enabled: false,
}

test('a copy keeps the runner, ade, model, effort, role, scope and instructions of its source and takes a free name', () => {
  const copy = botCopy(source, 'claude-opus', ['claude-opus', 'Claude-Opus-2', 'me'])
  expect(copy).toEqual({ name: 'claude-opus-3', runner: 'r1', ade: 'claude', model: 'opus', effort: 'high', mode: '', role: 'orchestrator', scope: 'deploy', instructions: '하위 이슈로 나눈다' })
  // Creating it sends all of that, and the copy is on even though its source is off.
  expect(botCreate('b2', copy)).toEqual({
    id: 'b2', name: 'claude-opus-3', runner_id: 'r1', ade: 'claude', model: 'opus', effort: 'high', role: 'orchestrator', scope: 'deploy', instructions: '하위 이슈로 나눈다', enabled: true,
  })
})

test('free names count from 2 and ignore case', () => {
  expect(freeName('pi', [])).toBe('pi-2')
  expect(freeName('pi', ['PI-2', 'pi-3'])).toBe('pi-4')
})

test('a blank model or effort is left out of a new bot and sent as null when cleared on an old one', () => {
  const open = botValues({ ade: 'pi', model: null, effort: null }, ' pi ')
  expect(open).toEqual({ name: ' pi ', runner: '', ade: 'pi', model: '', effort: '', mode: '', role: 'worker', scope: 'commit', instructions: '' })
  expect(botCreate('b3', open)).toEqual({ id: 'b3', name: 'pi', ade: 'pi', role: 'worker', scope: 'commit', instructions: '', enabled: true })
  const saved = botValues(source, 'claude-opus')
  expect(botPatch(saved, { ...saved, model: '', effort: '' })).toEqual({ model: null, effort: null })
})

test('the patch holds only what changed, so an untouched form saves nothing', () => {
  const saved = botValues(source, 'claude-opus')
  expect(botPatch(saved, trimmed({ ...saved }))).toEqual({})
  expect(botPatch(saved, trimmed({ ...saved, name: ' renamed ', scope: 'commit', instructions: '' })))
    .toEqual({ name: 'renamed', scope: 'commit', instructions: '' })
})

test('a bot moves to another runner by its runner_id; no runner is never sent', () => {
  const saved = botValues(source, 'claude-opus')
  expect(botPatch(saved, { ...saved, runner: 'r2', ade: 'codex' })).toEqual({ runner_id: 'r2', ade: 'codex' })
  expect(botPatch(saved, { ...saved, runner: '' })).toEqual({})
})

test('a run mode goes as run_mode, and back to the default as null', () => {
  const saved = botValues({ ade: 'claude', run_mode: 'bypass' }, 'a')
  expect(saved.mode).toBe('bypass')
  expect(botPatch(saved, { ...saved, mode: '' })).toEqual({ run_mode: null })
  expect(botPatch({ ...saved, mode: '' }, saved)).toEqual({ run_mode: 'bypass' })
  expect(botCreate('b1', { ...saved, name: 'a' })).toMatchObject({ run_mode: 'bypass' })
  expect(botCreate('b2', { ...saved, mode: '', name: 'a' })).not.toHaveProperty('run_mode')
})
