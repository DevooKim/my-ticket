import { createRoot } from 'react-dom/client'
import { createRootRoute, createRoute, createRouter, Link, lazyRouteComponent, redirect, RouterProvider } from '@tanstack/react-router'
import './index.css'
import './app.css'
import './runs.css'
import { store, useRows } from './store/hooks'
import { App } from './app'
import { Bots } from './bots'
import { BotPage, NewBotPage } from './bot-page'
import { Inbox, NoticeList } from './inbox'
import { IssuesLayout } from './issues-layout'
import { Projects, ProjectView } from './projects'
import { ProjectList, ProjectSettings } from './project-settings'
import { AccountSettings, ChangelogSettings, hashAreas, SettingsIndex, SettingsLayout } from './settings'
import { phoneQuery } from './issue-ui'
import { RunnerSettings, TokenSettings } from './settings-access'
import { AccountsSettings } from './settings-accounts'
import { BotSettings } from './settings-bots'
import { LabelSettings } from './settings-labels'
import { NotificationSettings } from './settings-push'
import { watchOpenUrl } from './push'
import { currentAccount } from './account'
import { initializeProfile, takeAccountQuery } from './profiles'
import { registerServiceWorker } from './pwa'
import { SearchPage } from './search-page'
import { viewTransition } from './transitions'

function ProjectPage() {
  const { projectId } = projectRoute.useParams()
  const project = useRows('projects').find(item => item.id === projectId)
  return project ? <ProjectView project={project} /> : <Link to="/projects">프로젝트</Link>
}

const rootRoute = createRootRoute({ component: App })
const inboxRoute = createRoute({ getParentRoute: () => rootRoute, path: '/', component: NoticeList })
const issuesLayoutRoute = createRoute({ getParentRoute: () => rootRoute, id: 'issues-layout', component: IssuesLayout })
const issuesRoute = createRoute({ getParentRoute: () => issuesLayoutRoute, path: '/issues' })
const issueRoute = createRoute({ getParentRoute: () => issuesLayoutRoute, path: '/issue/$ref', component: lazyRouteComponent(() => import('./issue-detail'), 'IssueDetail') })
const projectsRoute = createRoute({ getParentRoute: () => rootRoute, path: '/projects', component: Projects })
const projectRoute = createRoute({ getParentRoute: () => rootRoute, path: '/projects/$projectId', component: ProjectPage })
const botsRoute = createRoute({ getParentRoute: () => rootRoute, path: '/bots', component: Bots })
const searchRoute = createRoute({ getParentRoute: () => rootRoute, path: '/search', component: SearchPage })
// The app frame draws these two itself, logged in or not.
const loginRoute = createRoute({ getParentRoute: () => rootRoute, path: '/login', component: () => null })
const joinRoute = createRoute({ getParentRoute: () => rootRoute, path: '/join', component: () => null })
const resetRoute = createRoute({ getParentRoute: () => rootRoute, path: '/reset', component: () => null })
const settingsRoute = createRoute({ getParentRoute: () => rootRoute, path: '/settings', component: SettingsLayout })
const settingsIndexRoute = createRoute({
  getParentRoute: () => settingsRoute, path: '/', component: SettingsIndex,
  // Links from before the areas had their own addresses pointed at anchors on one long page.
  beforeLoad: ({ location }) => {
    const area = hashAreas[location.hash.replace(/^#/, '')]
    if (area) throw redirect({ to: area, replace: true })
    // The desktop keeps the area list beside every area, so its first screen is projects.
    if (!matchMedia(phoneQuery).matches) throw redirect({ to: '/settings/projects', replace: true })
  },
})
const settingsProjectsRoute = createRoute({
  getParentRoute: () => settingsRoute, path: 'projects',
  validateSearch: (search: Record<string, unknown>): { new?: true } => search.new === true || search.new === 'true' || search.new === '1' ? { new: true } : {},
  component: () => <ProjectList requested={settingsProjectsRoute.useSearch().new === true} />,
})
const settingsProjectRoute = createRoute({ getParentRoute: () => settingsRoute, path: 'projects/$projectId', component: () => <ProjectSettings projectId={settingsProjectRoute.useParams().projectId} /> })
const settingsBotsRoute = createRoute({ getParentRoute: () => settingsRoute, path: 'bots', component: BotSettings })
const newBotRoute = createRoute({
  getParentRoute: () => settingsRoute, path: 'bots/new', component: () => <NewBotPage from={newBotRoute.useSearch().from} />,
  validateSearch: (search: Record<string, unknown>): { from?: string } => typeof search.from === 'string' ? { from: search.from } : {},
})
const botSettingsRoute = createRoute({ getParentRoute: () => settingsRoute, path: 'bots/$botId', component: () => <BotPage botId={botSettingsRoute.useParams().botId} /> })
const settingsLabelsRoute = createRoute({ getParentRoute: () => settingsRoute, path: 'labels', component: LabelSettings })
const settingsRunnersRoute = createRoute({ getParentRoute: () => settingsRoute, path: 'runners', component: RunnerSettings })
const settingsTokensRoute = createRoute({ getParentRoute: () => settingsRoute, path: 'tokens', component: TokenSettings })
const settingsNotificationsRoute = createRoute({ getParentRoute: () => settingsRoute, path: 'notifications', component: NotificationSettings })
const settingsAccountRoute = createRoute({ getParentRoute: () => settingsRoute, path: 'account', component: AccountSettings })
const settingsAccountsRoute = createRoute({ getParentRoute: () => settingsRoute, path: 'accounts', component: AccountsSettings })
const settingsChangelogRoute = createRoute({ getParentRoute: () => settingsRoute, path: 'account/changelog', component: ChangelogSettings })
// The old project settings address, /settings/<project id>.
const legacyProjectSettingsRoute = createRoute({
  getParentRoute: () => settingsRoute, path: '$projectId',
  beforeLoad: ({ params }) => { throw redirect({ to: '/settings/projects/$projectId', params, replace: true }) },
})
const settingsTree = settingsRoute.addChildren([settingsIndexRoute, settingsProjectsRoute, settingsProjectRoute, settingsBotsRoute, newBotRoute, botSettingsRoute, settingsLabelsRoute,
  settingsRunnersRoute, settingsTokensRoute, settingsNotificationsRoute, settingsAccountRoute, settingsAccountsRoute, settingsChangelogRoute, legacyProjectSettingsRoute])
const router = createRouter({ routeTree: rootRoute.addChildren([inboxRoute, issuesLayoutRoute.addChildren([issuesRoute, issueRoute]), projectsRoute, projectRoute, botsRoute, searchRoute, loginRoute, joinRoute, resetRoute, settingsTree]), defaultViewTransition: viewTransition(), defaultNotFoundComponent: Inbox })

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}

const root = document.getElementById('root')
if (!root) throw new Error('Missing application root')
const requested = takeAccountQuery()
void initializeProfile(requested).then(profile => {
  if (location.pathname === '/login') return
  void store.start(profile)
  watchOpenUrl(() => store.getSnapshot().loginRequired || ['/join', '/reset'].includes(location.pathname) ? undefined : currentAccount(), path => router.history.push(path))
}).catch(() => {
  store.requireLogin()
  store.notify('기기 저장소를 사용할 수 없습니다')
})
registerServiceWorker()
createRoot(root).render(<RouterProvider router={router} />)
