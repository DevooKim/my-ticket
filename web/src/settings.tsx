import { useState, type ReactNode } from 'react'
import { Link, Outlet, useLocation, useRouter } from '@tanstack/react-router'
import { goBack } from './nav-back'
import { Bell, Bot, Check, ChevronLeft, ChevronRight, Folder, KeyRound, Monitor, User } from 'lucide-react'
import { useMe } from './account'
import { Markdown } from './markdown'
import { usePhone } from './issue-ui'
import { usePush } from './push'
import { useNow } from './run-block'
import { runnerGroup } from './bot-runners'
import { useTokenList } from './settings-access'
import { AreaHead, Group, SettingsContext, useSettingsData } from './settings-ui'
import { setupSteps, setupVisible, type SetupStep } from './settings-steps'
import { store, useRows } from './store/hooks'
import { appVersion, releases } from './version'

type AreaPath = '/settings/projects' | '/settings/bots' | '/settings/runners' | '/settings/tokens' | '/settings/notifications' | '/settings/account'
type Area = { to: AreaPath; label: string; icon: typeof Folder }

// The settings areas in three groups: what the workspace holds, what runs the bots, and this device (MY-66).
export const areaGroups: readonly { label: string; areas: readonly Area[] }[] = [
  { label: '작업 공간', areas: [{ to: '/settings/projects', label: '프로젝트', icon: Folder }, { to: '/settings/bots', label: '봇', icon: Bot }] },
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
  const runners = useRows('runners')
  const now = useNow()
  const phone = usePhone()
  const group = runnerGroup(runners, now)
  return {
    '/settings/projects': projects.length,
    '/settings/bots': bots.length,
    '/settings/runners': phone
      ? group ? <><span className="led" data-on={group.state === 'connected' || undefined} data-state={group.state} aria-hidden="true" />{group.name} {group.text}</> : '없음'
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
        {/* Bot forms link back to their list. */}
        {phone && !index && !pathname.startsWith('/settings/bots/') && <BackLink pathname={pathname} />}
        <Outlet />
      </div>
    </div>
  </SettingsContext.Provider>
}

function BackLink({ pathname }: { pathname: string }) {
  const router = useRouter()
  const project = pathname.startsWith('/settings/projects/')
  const notes = pathname.replace(/\/+$/, '') === changelogPath
  const to = project ? '/settings/projects' : notes ? '/settings/account' : '/settings'
  return <button type="button" className="settings-back" onClick={() => goBack(router, to)}><ChevronLeft />{project ? '프로젝트' : notes ? '계정' : '설정'}</button>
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

// The name is a synced actor row, changed with account.update.
function AccountGroup() {
  const me = useMe()
  const actor = useRows('actors').find(item => item.id === me?.id)
  const saved = typeof actor?.name === 'string' ? actor.name : me?.name ?? ''
  const [name, setName] = useState<string>()
  const value = name ?? saved
  const dirty = name !== undefined && name.trim() !== saved && name.trim() !== ''
  if (!me) return null
  return <>
    <Group title="계정" dirty={dirty} onSave={async () => {
      if (await store.request('account.update', { name: value.trim() })) setName(undefined)
    }}>
      <div className="set-fields">
        <label className="set-field">이름<input className="field" value={value} maxLength={40} autoComplete="name" onChange={event => setName(event.target.value)} /></label>
      </div>
    </Group>
  </>
}

export function AccountSettings() {
  return <div className="settings-stack">
    <AreaHead title="계정" />
    <AccountGroup />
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
