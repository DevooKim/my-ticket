import { useState, type ReactNode } from 'react'
import { Link, Outlet, useLocation } from '@tanstack/react-router'
import { Bell, Bot, Check, ChevronLeft, ChevronRight, Folder, KeyRound, Monitor, Tag, User } from 'lucide-react'
import { Button } from './components/ui/button'
import { Markdown } from './markdown'
import { Confirm } from './confirm'
import { usePhone } from './issue-ui'
import { usePush } from './push'
import { useNow } from './run-block'
import { runnerState, runnerStateText } from './runs'
import { useTokenList } from './settings-access'
import { AreaHead, Group, SettingsContext, useSettingsData } from './settings-ui'
import { setupSteps, setupVisible, type SetupStep } from './settings-steps'
import { store, useRows, useStore } from './store/hooks'
import { appVersion, releases } from './version'

type AreaPath = '/settings/projects' | '/settings/bots' | '/settings/labels' | '/settings/runners' | '/settings/tokens' | '/settings/notifications' | '/settings/account'
type Area = { to: AreaPath; label: string; icon: typeof Folder }

// The settings areas in three groups: what the workspace holds, what runs the bots, and this device (MY-66).
export const areaGroups: readonly { label: string; areas: readonly Area[] }[] = [
  { label: '작업 공간', areas: [{ to: '/settings/projects', label: '프로젝트', icon: Folder }, { to: '/settings/bots', label: '봇', icon: Bot }, { to: '/settings/labels', label: '라벨', icon: Tag }] },
  { label: '실행', areas: [{ to: '/settings/runners', label: '러너', icon: Monitor }, { to: '/settings/tokens', label: 'API 토큰', icon: KeyRound }] },
  { label: '이 기기', areas: [{ to: '/settings/notifications', label: '알림', icon: Bell }, { to: '/settings/account', label: '계정', icon: User }] },
]

// Old links (`#bots`, `#runners` …) on /settings name an area by its anchor.
export const hashAreas: Readonly<Record<string, AreaPath>> = {
  projects: '/settings/projects', bots: '/settings/bots', runners: '/settings/runners', tokens: '/settings/tokens', notifications: '/settings/notifications',
}

// Release notes open under the account area, which stays highlighted on the desktop and is where the phone goes back to.
export const changelogPath = '/settings/account/changelog'

// The phone header names the open area; the desktop header always says 설정.
export function settingsTitle(pathname: string, projects: readonly { id: string; name: string }[]): string {
  if (pathname.replace(/\/+$/, '') === changelogPath) return '변경 내용'
  const project = /^\/settings\/projects\/([^/]+)/.exec(pathname)
  if (project) return projects.find(item => item.id === project[1])?.name ?? '프로젝트'
  return areaGroups.flatMap(group => group.areas).find(area => pathname === area.to || pathname.startsWith(`${area.to}/`))?.label ?? '설정'
}

// Counts in the desktop list and the current value on the phone list.
function useAreaValues(): Record<AreaPath, ReactNode> {
  const { push, tokens } = useSettingsData()
  const projects = useRows('projects').filter(project => project.archived_at == null)
  const bots = useRows('bots')
  const labels = useRows('labels')
  const runners = useRows('runners')
  const now = useNow()
  const phone = usePhone()
  const first = runners[0]
  const state = first && runnerState(first, now)
  return {
    '/settings/projects': projects.length,
    '/settings/bots': bots.length,
    '/settings/labels': labels.length,
    '/settings/runners': phone
      ? first && state ? <><span className="led" data-on={state === 'connected' || undefined} data-state={state} aria-hidden="true" />{String(first.name)} {runnerStateText[state]}</> : '없음'
      : runners.length,
    '/settings/tokens': tokens?.length,
    '/settings/notifications': phone && push.state.kind !== 'loading' ? push.state.kind === 'ready' && push.state.on ? '켜짐' : '꺼짐' : undefined,
    '/settings/account': undefined,
  }
}

export function SettingsLayout() {
  const push = usePush()
  const tokens = useTokenList()
  const phone = usePhone()
  const { pathname } = useLocation()
  const index = pathname.replace(/\/+$/, '') === '/settings'
  return <SettingsContext.Provider value={{ push, ...tokens }}>
    <div className="settings-layout">
      {!phone && <SettingsNav />}
      <div className="settings-main">
        {/* A bot's own screen has its own way back, to wherever it was opened from. */}
        {phone && !index && !pathname.startsWith('/settings/bots/') && <BackLink pathname={pathname} />}
        <Outlet />
      </div>
    </div>
  </SettingsContext.Provider>
}

function BackLink({ pathname }: { pathname: string }) {
  const project = pathname.startsWith('/settings/projects/')
  const notes = pathname.replace(/\/+$/, '') === changelogPath
  const to = project ? '/settings/projects' : notes ? '/settings/account' : '/settings'
  return <Link to={to} className="settings-back"><ChevronLeft />{project ? '프로젝트' : notes ? '계정' : '설정'}</Link>
}

function SettingsNav() {
  const values = useAreaValues()
  return <nav className="settings-nav" aria-label="설정">
    {areaGroups.map(group => <div key={group.label} className="grid gap-0.5">
      <h2>{group.label}</h2>
      {group.areas.map(({ to, label, icon: Icon }) => <Link key={to} to={to}><Icon />{label}{values[to] !== undefined && <span className="side-count">{values[to]}</span>}</Link>)}
    </div>)}
  </nav>
}

// Phone: the list of areas with their current values. The desktop is sent on to projects before this renders.
export function SettingsIndex() {
  const values = useAreaValues()
  return <div className="settings-stack">
    <SetupList />
    {areaGroups.map(group => <Group key={group.label} title={group.label}>
      {group.areas.map(({ to, label, icon: Icon }) => <Link key={to} to={to} className="set-row set-link"><Icon /><span className="set-grow">{label}</span>
        {values[to] !== undefined && <span className="set-value">{values[to]}</span>}<ChevronRight className="text-faint" /></Link>)}
    </Group>)}
  </div>
}

function stepLink(step: SetupStep) {
  if (step.id === 'runner') return { to: '/settings/runners' as const }
  if (step.id === 'project') return { to: '/settings/projects' as const, search: { new: true } }
  if (step.id === 'repo' && step.projectId) return { to: '/settings/projects/$projectId' as const, params: { projectId: step.projectId } }
  if (step.id === 'repo') return { to: '/settings/projects' as const }
  return { to: '/settings/notifications' as const }
}

// What a new install still needs before a bot can work; it leaves once everything is done.
export function SetupList({ className = '' }: { className?: string }) {
  const { push } = useSettingsData()
  const steps = setupSteps(useRows('runners'), useRows('projects'), useRows('project_repos'), push.state)
  if (!setupVisible(steps)) return null
  return <Group title="시작하기" className={className}>
    {steps.map((step, index) => <Link key={step.id} {...stepLink(step)} className="set-row set-link" data-done={step.done || undefined}>
      <span className="set-step" aria-hidden="true">{step.done ? <Check /> : index + 1}</span>
      <span className="set-grow">{step.label}</span>
      {step.done ? <span className="sr-only">완료</span> : <ChevronRight className="text-faint" />}
    </Link>)}
  </Group>
}

export function AccountSettings() {
  const { pending, online } = useStore()
  const [busy, setBusy] = useState(false)
  return <div className="settings-stack">
    <AreaHead title="계정" />
    <Group>
      <div className="set-row">
        <div className="set-grow"><span>로그아웃</span><span className="set-sub">이 기기에 받아 둔 데이터를 지웁니다.</span>
          {pending > 0 && <span className="set-sub" role="status">전송 대기 {pending}개</span>}
          {!online && <span className="set-sub">다시 연결 중</span>}
        </div>
        <Confirm title="로그아웃할까요?" confirmLabel="로그아웃" onConfirm={async () => {
          setBusy(true)
          await store.logout()
          setBusy(false)
        }} trigger={<Button type="button" variant="outline" className="mobile-control" disabled={busy || pending > 0}>로그아웃</Button>}>
          <p className="text-muted-foreground">이 기기의 알림 구독, 받아 둔 데이터, 최근 연 이슈 목록을 지웁니다.</p>
        </Confirm>
      </div>
    </Group>
    <Group>
      <div className="set-row"><span className="set-grow">버전</span><span className="set-value font-mono">{appVersion}</span></div>
      <Link to="/settings/account/changelog" className="set-row set-link"><span className="set-grow">변경 내용</span><ChevronRight className="text-faint" /></Link>
    </Group>
  </div>
}

const releaseDate = (date: string) => date.replace(/^(\d{4})-0?(\d+)-0?(\d+)$/, '$1년 $2월 $3일')

export function ChangelogSettings() {
  return <div className="settings-stack">
    <AreaHead title="변경 내용" />
    {releases.map(release => <Group key={release.version} title={release.version} extra={release.date && <span className="set-value">{releaseDate(release.date)}</span>}>
      <div className="set-row"><Markdown source={release.body} /></div>
    </Group>)}
    {!releases.length && <p className="set-row text-muted-foreground">변경 내용 없음</p>}
  </div>
}
