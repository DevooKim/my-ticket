import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'
import { RunBlock } from './run-block'
import type { Table } from './store/model'

vi.mock('react', async importOriginal => ({
  ...await importOriginal<typeof import('react')>(),
  useSyncExternalStore: () => 0,
}))
vi.mock('./account', () => ({ currentAccount: () => 'viewer' }))
vi.mock('./sheet-history', () => ({ useSheetHistory: () => {} }))
vi.mock('./store/hooks', () => ({
  useActor: () => undefined,
  useIssues: () => [{ id: 'i1', project_id: 'p1' }],
  useRows: (table: Table) => table === 'projects' ? [{ id: 'p1', owner_id: 'viewer' }] : [],
  useRunLog: () => ({ events: [], loaded: true, failed: false }),
}))

test.each([['viewer', true], ['member', false]] as const)('a run owned by %s shows its record only to its bot owner', (owner_id, mine) => {
  const html = renderToStaticMarkup(<RunBlock defaultOpen
    run={{ id: 'r1', issue_id: 'i1', state: 'running', attempt: 1, started_at: '2026-01-01T00:00:00Z', pr_number: 1 }}
    bot={{ id: 'b1', kind: 'bot', name: 'worker', owner_id }} />)
  expect(html.includes('aria-label="실행 기록"')).toBe(mine)
  expect(html).toContain('PR #1')
  expect(html).toContain('실행 취소')
})
