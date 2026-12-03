import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, expect, test, vi } from 'vitest'
import { AssignFields } from './assign-fields'
import { MissingBots } from './model-fields'

let runners: Record<string, unknown>[] = []
let bots: Record<string, unknown>[] = []
const now = Date.parse('2026-12-03T10:00:00Z')

vi.mock('./store/hooks', () => ({
  useRows: (table: string) => table === 'runners' ? runners : table === 'bots' ? bots : [],
  store: { request: vi.fn(), notify: vi.fn() },
}))
vi.mock('./run-block', () => ({ useNow: () => now }))

const runner = (extra: Record<string, unknown>) => ({
  id: 'r1', name: 'mac', ades: '["pi","agy","claude"]', last_seen_at: '2026-12-03T09:59:50Z', models_at: '2026-12-03T09:55:00Z', ...extra,
})
const detected = JSON.stringify([
  { ade: 'pi', models: [{ id: 'acme/fast-1' }], efforts: ['low', 'high'] },
  { ade: 'agy', models: [{ id: 'gemini-4-neon-high' }], efforts: [] },
  { ade: 'claude', models: [], efforts: ['low'], error: 'claude: not found' },
])
const open = { actor_id: 'b1', model: null, effort: '' }
const fields = (ade: string, model: string, effort = '') => renderToStaticMarkup(
  <AssignFields bot={{ ...open, ade }} model={model} effort={effort} onModel={() => undefined} onEffort={() => undefined} />,
)

beforeEach(() => { runners = [runner({ models: detected })]; bots = [] })

test('model and effort come from the detected list, with the empty choice named as before', () => {
  const html = fields('pi', '')
  expect(html).toContain('aria-label="모델"')
  expect(html).toContain('모델은 실행할 때 선택')
  expect(html).toContain('aria-label="Effort"')
  expect(html).not.toContain('<input')
})

test('a value the list lacks is marked, one in the list is not', () => {
  expect(fields('pi', 'brand-new')).toContain('목록에 없음')
  expect(fields('pi', 'acme/fast-1')).not.toContain('목록에 없음')
})

test('an ADE without efforts shows no Effort field', () => {
  const html = fields('agy', 'gemini-4-neon-high')
  expect(html).toContain('aria-label="모델"')
  expect(html).not.toContain('Effort')
})

test('a failed detection leaves a text field and says it failed', () => {
  const html = fields('claude', '')
  expect(html).toContain('<input')
  expect(html).toContain('>감지 실패</span>')
  expect(html).toContain('title="claude: not found"')
})

test('before any runner reported, both fields are plain text', () => {
  runners = [runner({ models: '[]' })]
  const html = fields('pi', '')
  expect(html.match(/<input/g)).toHaveLength(2)
  expect(html).not.toContain('감지 실패')
})

test('suggests a bot for each ADE that no bot on the runner has', () => {
  // The claude bot on another runner does not count for this one.
  bots = [{ actor_id: 'b1', ade: 'claude', runner_id: 'r1' }, { actor_id: 'b2', ade: 'pi', runner_id: 'r2' }]
  const html = renderToStaticMarkup(<MissingBots runner={runner({})} />)
  expect(html).toContain('pi 봇 없음')
  expect(html).toContain('Antigravity 봇 없음')
  expect(html).not.toContain('Claude Code 봇 없음')
  expect(html).toContain('봇 만들기')
})

test("a bot's fields read only its own runner's list", () => {
  runners = [runner({ models: detected }), runner({ id: 'r2', name: 'home', models: JSON.stringify([{ ade: 'pi', models: [{ id: 'other/home-only' }], efforts: ['max'] }]) })]
  const on = (runnerId: string) => renderToStaticMarkup(
    <AssignFields bot={{ ...open, ade: 'pi', runner_id: runnerId }} model="acme/fast-1" effort="" onModel={() => undefined} onEffort={() => undefined} />,
  )
  expect(on('r1')).not.toContain('목록에 없음')
  expect(on('r2')).toContain('목록에 없음')
})
