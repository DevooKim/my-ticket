import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'
import { TokenSettings } from './settings-access'
import { SettingsContext, type Token } from './settings-ui'

vi.mock('./store/hooks', () => ({ useRows: () => [] }))
vi.mock('./sheet-history', () => ({ useSheetHistory: () => {} }))

test('manual, legacy MCP and named read-only tokens use plain text in the second line', () => {
  const longName = '<script>' + '가'.repeat(52)
  const tokens: Token[] = [
    { id: 'manual', actor_id: 'person' },
    { id: 'legacy', actor_id: 'person', scope: 'mcp' },
    { id: 'readonly', actor_id: 'person', scope: 'mcp:read', client_name: longName },
  ]
  const noop = async () => false
  const html = renderToStaticMarkup(
    <SettingsContext value={{ tokens, tokensFailed: false, reloadTokens: noop, push: { state: { kind: 'unsupported' }, enable: noop, disable: noop } }}>
      <TokenSettings />
    </SettingsContext>,
  )
  expect(html).toContain('class="set-sub">mt login 용</span>')
  expect(html).toContain('class="set-sub">MCP</span>')
  expect(html).toContain('class="set-sub">MCP · &lt;script&gt;' + '가'.repeat(52) + ' · 읽기 전용</span>')
  expect(html).not.toContain('<script>')
})
