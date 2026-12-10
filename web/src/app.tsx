import { Suspense, lazy, useEffect, useMemo, useRef, useState } from 'react'
import { Link, Outlet, useLocation, useNavigate, useRouter } from '@tanstack/react-router'
import { Bot, ChevronLeft, CircleDot, Folder, Inbox, Plus, Search, Settings } from 'lucide-react'
import { Button } from './components/ui/button'
import { Mark } from './glyphs'
import { currentAccount } from './account'
import { refreshWorkspaces, touchWorkspace, updateInbox } from './workspaces'
import { ConnectionStatus, MutationToast, UpdatePrompt } from './session-ui'
import { ProjectName } from './issue-ui'
import { QuickCreate } from './quick-create'
import { NewProject } from './project-settings'
import { useRecordRecent } from './recent'
import { selectedId } from './selection'
import { settingsTitle } from './settings'
import { Shortcuts, type PaletteMode } from './shortcuts'
import { useInbox } from './inbox'
import { RunnerStatus } from './run-marks'
import { isWorkingRun } from './runs'
import { useIssues, useRows, useStore } from './store/hooks'
import { findIssue } from './store/model'
import { announced, useServerVersionWatch } from './version'
import { useEdgeBack } from './edge-back'
import { goBack } from './nav-back'

const CommandPalette = lazy(() => import('./command-palette').then(module => ({ default: module.CommandPalette })))
const ShortcutHelp = lazy(() => import('./shortcut-help').then(module => ({ default: module.ShortcutHelp })))

const tabs = [
  { to: '/', label: '확인함', icon: Inbox },
  { to: '/projects', label: '프로젝트', icon: Folder },
  { to: '/issues', label: '이슈', icon: CircleDot },
  { to: '/bots', label: '봇', icon: Bot },
] as const

export function App() {
  const { ready, loginRequired, online, pending } = useStore()
  const [listVersion, setListVersion] = useState(0)
  const [createOpen, setCreateOpen] = useState(false)
  const [palette, setPalette] = useState<{ mode: PaletteMode; target?: string }>()
  const [help, setHelp] = useState(false)
  const projects = useRows('projects')
  const count = useInbox().length
  // The sidebar counts my bots' runs only (SPEC §10.2); the bots table holds mine alone.
  const myBots = useRows('bots')
  const working = useRows('runs').filter(run => isWorkingRun(run) && myBots.some(bot => bot.actor_id === run.bot_id)).length
  const { pathname } = useLocation()
  const navigate = useNavigate()
  const router = useRouter()
  const mainRef = useRef<HTMLElement>(null)
  useServerVersionWatch(online)
  const issues = useIssues()
  const projectTotals = useMemo(() => {
    const totals = new Map<string, number>()
    for (const issue of issues) totals.set(issue.project_id, (totals.get(issue.project_id) ?? 0) + 1)
    return totals
  }, [issues])
  const issueRef = pathname.startsWith('/issue/') ? decodeURIComponent(pathname.slice('/issue/'.length)) : undefined
  const openIssue = issueRef === undefined ? undefined : findIssue(issues, projects, issueRef)
  useRecordRecent(openIssue?.id)
  const [, , projectId] = pathname.startsWith('/projects/') ? pathname.split('/') : []
  const project = projects.find(item => item.id === (projectId ?? openIssue?.project_id))
  const projectForm = projectId !== undefined && pathname.replace(/\/$/, '') === `/projects/${projectId}/settings`
  const botForm = pathname.startsWith('/bots/') && pathname !== '/bots/'
  const newBot = pathname.replace(/\/$/, '') === '/bots/new'
  const title = pathname.startsWith('/settings') ? '설정' : pathname === '/search' ? '검색'
    : issueRef !== undefined ? '이슈' : tabs.find(tab => pathname === tab.to || pathname.startsWith(`${tab.to}/`))?.label ?? '확인함'
  const target = () => { const id = selectedId() ?? openIssue?.id; return issues.some(issue => issue.id === id) ? id : undefined }
  const openPalette = (mode: PaletteMode | undefined) => setPalette(mode && { mode, target: target() })
  useEdgeBack(pathname, mainRef, () => {
    if (projectForm && projectId) return goBack(router, '/projects/$projectId', { projectId })
    if (projectId) return goBack(router, '/projects')
    if (botForm) return goBack(router, '/bots')
    if (pathname.startsWith('/settings/projects/')) return goBack(router, '/settings/projects')
    if (pathname.startsWith('/settings/bots/')) return goBack(router, '/settings/bots')
    if (pathname.startsWith('/settings/account/')) return goBack(router, '/settings/account')
    if (pathname.startsWith('/settings/')) return goBack(router, '/settings')
    if (pathname === '/settings' || pathname === '/search') return goBack(router, '/')
    if (issueRef !== undefined) return goBack(router, project ? '/projects/$projectId' : '/issues', project ? { projectId: project.id } : undefined)
    goBack(router, '/')
  })
  useEffect(() => {
    // Fetch the palette and issue detail after first paint so navigation and Cmd+K open without a wait.
    if (!ready) return
    const timer = setTimeout(() => { void import('./command-palette'); void import('./shortcut-help'); void import('./issue-detail') }, 1500)
    return () => clearTimeout(timer)
  }, [ready])
  useEffect(() => {
    const refresh = () => { void refreshWorkspaces().catch(() => {}) }
    const visible = () => {
      if (document.visibilityState !== 'visible') return
      void touchWorkspace().catch(() => {})
      refresh()
    }
    const used = () => { void touchWorkspace().catch(() => {}) }
    refresh()
    const timer = setInterval(refresh, 60_000)
    document.addEventListener('visibilitychange', visible)
    window.addEventListener('focus', used)
    window.addEventListener('online', refresh)
    return () => {
      clearInterval(timer)
      document.removeEventListener('visibilitychange', visible)
      window.removeEventListener('focus', used)
      window.removeEventListener('online', refresh)
    }
  }, [])
  useEffect(() => {
    const id = currentAccount()
    if (id && ready && online) void updateInbox(id, count).catch(() => {})
  }, [count, online, ready])

  // The server answers every request without a credential as its owner; only a broken device store gets here.
  if (loginRequired) return <main className="login-layout"><div className="glass-panel login-panel">
    <div className="wordmark"><Mark />my-ticket</div>
    <p role="alert" className="text-destructive">서버에 연결할 수 없습니다</p>
    <Button size="lg" className="justify-self-end" onClick={() => location.reload()}>다시 시도</Button>
  </div><UpdatePrompt /><MutationToast /></main>
  return <div className="app-layout" data-detail={issueRef === undefined ? undefined : ''}>
    <aside className="app-sidebar bg-sidebar" data-slot="sidebar-inner">
      <Link className="wordmark" to="/"><Mark />my-ticket</Link>
      <nav aria-label="메뉴" className="side-links">
        {tabs.filter(tab => tab.to !== '/projects').map(({ to, label, icon: Icon }) => <Link key={to} to={to} activeOptions={{ exact: to !== '/bots' }}><Icon />{to === '/issues' ? '내 이슈' : label}{to === '/' && count > 0 && <span className="side-count" data-hot="">{count}</span>}{to === '/bots' && working > 0 && <span className="side-count">{working}</span>}</Link>)}
        <Link to="/search"><Search />검색<kbd className="kbd ml-auto">/</kbd></Link>
      </nav>
      <div className="side-projects">
        <div><Link to="/projects">프로젝트</Link><NewProject to="/projects/$projectId/settings" trigger={<Button size="icon" variant="ghost" aria-label="프로젝트 만들기"><Plus /></Button>} /></div>
        <nav className="side-links" aria-label="프로젝트">
          {projects.filter(item => item.archived_at == null).map(item => <Link key={item.id} to="/projects/$projectId" params={{ projectId: item.id }}><ProjectName project={item} /><span className="issue-key">{item.key}</span><span className="side-count">{projectTotals.get(item.id) ?? 0}</span></Link>)}
        </nav>
      </div>
      <div className="side-footer">
        <RunnerStatus />
        <ConnectionStatus />
        <nav className="side-links" aria-label="설정"><Link to="/settings"><Settings />설정</Link></nav>
      </div>
    </aside>
    <main ref={mainRef} className={`app-main ${pathname === '/issues' ? 'all-issues' : ''}`} data-settings={pathname.startsWith('/settings') || projectForm || botForm || undefined}>
      <header className="app-header">
        {projectForm && projectId && <Button type="button" size="icon-lg" variant="ghost" className="md:hidden" aria-label="프로젝트" onClick={() => goBack(router, '/projects/$projectId', { projectId })}><ChevronLeft /></Button>}
        {botForm && <Button type="button" size="icon-lg" variant="ghost" className="md:hidden" aria-label="봇" onClick={() => goBack(router, '/bots')}><ChevronLeft /></Button>}
        <h1>{project ? <><ProjectName project={project} /><span className="issue-key">{project.key}</span></>
          : pathname === '/issues' ? <><span className="hidden md:inline">내 이슈</span><span className="md:hidden">이슈</span></>
          : pathname.startsWith('/settings/') ? <><span className="hidden md:inline">설정</span><span className="truncate md:hidden">{settingsTitle(pathname, projects)}</span></> : projectForm ? '프로젝트 설정' : newBot ? '새 봇' : title}
          {pathname === '/' && count > 0 && <span className="font-mono text-[13px] text-brand md:hidden">{count}</span>}
        </h1>
        <div className="mobile-header-actions">
          <Button render={<Link to="/settings" />} nativeButton={false} size="icon-lg" variant="outline" aria-label="설정"><Settings /></Button>
          <Button render={<Link to="/search" />} nativeButton={false} size="icon-lg" variant="outline" aria-label="검색"><Search /></Button>
        </div>
        {ready && <QuickCreate open={createOpen} onOpenChange={setCreateOpen} preferredProject={project?.id} onCreated={() => setListVersion(version => version + 1)} trigger={<Button className="quick-trigger" aria-label="새 이슈"><Plus /><span>새 이슈</span><kbd className="kbd">C</kbd></Button>} />}
      </header>
      <div className="app-content">
        {ready && (!online || pending > 0) && <div className="mb-2 md:hidden"><ConnectionStatus /></div>}
        {ready ? <Outlet key={listVersion} /> : <p role="status" className="text-muted-foreground">연결 중</p>}
      </div>
    </main>
    <nav aria-label="하단 탭" className="glass-panel tabbar">
      {tabs.map(({ to, label, icon: Icon }) => <Link key={to} to={to} activeOptions={{ exact: to === '/' }}><Icon />{label}{to === '/' && count > 0 && <span className="tab-count">{count}</span>}</Link>)}
    </nav>
    <UpdatePrompt announce={announced} onOpenChangelog={() => void navigate({ to: '/settings/account/changelog' })} />
    <MutationToast />
    {ready && <Shortcuts paletteOpen={palette !== undefined} target={target} onCreate={() => setCreateOpen(true)} onPalette={openPalette} onHelp={() => setHelp(true)} />}
    <Suspense fallback={null}>
      {palette && <CommandPalette mode={palette.mode} target={palette.target} onMode={mode => setPalette({ mode, target: palette.target })} onClose={() => setPalette(undefined)} onCreate={() => setCreateOpen(true)} onHelp={() => setHelp(true)} />}
      {help && <ShortcutHelp onClose={() => setHelp(false)} />}
    </Suspense>
  </div>
}
