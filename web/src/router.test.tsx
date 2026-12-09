import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router'
import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'
import { routeTree } from './router'
import type { Table } from './store/model'

const project = { id: 'p1', name: '문서', key: 'DOC', owner_id: 'a1' }
const fixtures: Partial<Record<Table, readonly object[]>> = {
  projects: [project],
  project_members: [{ id: 'm1', project_id: 'p1', actor_id: 'a1', role: 'owner' }, { id: 'm2', project_id: 'p1', actor_id: 'a2', role: 'member' }],
  actors: [{ id: 'b1', name: 'draft-bot', kind: 'bot' }],
  bots: [{ id: 'b1', actor_id: 'b1', ade: 'claude' }],
  labels: [{ id: 'l1', project_id: 'p1', name: '정리', color: 'blue' }, { id: 'l2', project_id: 'p2', name: '다른 라벨', color: 'red' }],
}
const { account } = vi.hoisted(() => ({ account: vi.fn(() => 'a1') }))
vi.mock('./account', async importOriginal => ({ ...await importOriginal<typeof import('./account')>(), currentAccount: account, useMe: () => undefined }))
vi.mock('./run-block', async importOriginal => ({ ...await importOriginal<typeof import('./run-block')>(), useNow: () => 0 }))
vi.mock('./pwa', async importOriginal => ({ ...await importOriginal<typeof import('./pwa')>(), useUpdateReady: () => false }))
vi.mock('./store/hooks', () => ({
  store: {},
  useRows: (table: Table) => fixtures[table] ?? [],
  useIssues: () => [],
  useBlockers: () => new Map(),
  useMySettings: () => [],
  useActor: () => undefined,
  useStore: () => ({ ready: true, online: true, pending: 0 }),
}))

async function load(url: string) {
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: [url] }) })
  await router.load()
  return router
}

async function render(url: string) {
  return renderToStaticMarkup(<RouterProvider router={await load(url)} />)
}

function activeLink(href: string) {
  return new RegExp(`<a[^>]*href="${href}"[^>]*data-status="active"`)
}

test.each(['/bots', '/settings/bots'] as const)('bot list, edit, create and copy stay under %s', async list => {
  const html = await render(list)
  expect(html).toContain(`href="${list}/b1"`)
  expect(html).toContain(`href="${list}/new"`)
  const edit = await render(`${list}/b1`)
  expect(edit).toContain('value="draft-bot"')
  expect(edit).toMatch(activeLink(list))
  expect(edit).toMatch(new RegExp(`<a[^>]*href="${list}"[^>]*>.*?봇</a>`))
  expect(await render(`${list}/new?from=b1`)).toContain('value="draft-bot-2"')
})

test('project settings keep the project selected and offer only its labels before archive', async () => {
  expect(await render('/projects/p1')).toContain('href="/projects/p1/settings"')
  const page = await render('/projects/p1/settings')
  expect(page).toMatch(activeLink('/projects/p1'))
  expect(page).toMatch(/class="set-crumb set-desktop"><a[^>]*href="\/projects\/p1"/)
  expect(page).toMatch(/>내 실행 설정<.*>공통<.*>라벨<.*>프로젝트 보관</)
  expect(page).toContain('정리 메뉴')
  expect(page).not.toContain('다른 라벨')
  const settings = await render('/settings/projects/p1')
  expect(settings).toMatch(activeLink('/settings/projects'))
  expect(settings).toMatch(/class="set-crumb set-desktop"><a[^>]*href="\/settings\/projects"/)
  expect(settings).toContain('정리 메뉴')
  expect(settings).not.toContain('href="/settings/labels"')
})

test('members can manage labels but accounts without a project role see locked fields', async () => {
  account.mockReturnValue('a2')
  try {
    expect(await render('/projects/p1/settings')).toContain('정리 메뉴')
    account.mockReturnValue('outside')
    const locked = await render('/projects/p1/settings')
    expect(locked).toMatch(/<input[^>]*placeholder="새 라벨 이름을 쓰고 Enter"[^>]*disabled/)
    expect(locked).toContain('>정리<')
    expect(locked).not.toContain('정리 메뉴')
  } finally {
    account.mockReturnValue('a1')
  }
})

test('there is no login, logout or account switching in the app', async () => {
  const home = await render('/')
  expect(home).not.toContain('워크스페이스 전환')
  const account = await render('/settings/account')
  expect(account).not.toContain('로그아웃')
  expect(account).not.toContain('비밀번호')
  expect(account).not.toContain('아이디')
  expect(await render('/settings')).not.toContain('계정 관리')
})

test.each([['/settings/labels', '/settings/projects'], ['/settings/p1', '/settings/projects/p1']])('%s redirects to %s', async (old, target) => {
  const result = (await load(old))._serverResult
  expect(result?.type === 'redirect' && result.redirect.headers.get('Location')).toBe(target)
})
