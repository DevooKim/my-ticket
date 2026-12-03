import { createRoot } from 'react-dom/client'
import { createRootRoute, createRoute, createRouter, Link, lazyRouteComponent, RouterProvider } from '@tanstack/react-router'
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
import { Settings } from './project-settings'
import { watchOpenUrl } from './push'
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
const settingsRoute = createRoute({ getParentRoute: () => rootRoute, path: '/settings', component: Settings })
const projectSettingsRoute = createRoute({ getParentRoute: () => rootRoute, path: '/settings/$projectId', component: () => <Settings projectId={projectSettingsRoute.useParams().projectId} /> })
const newBotRoute = createRoute({
  getParentRoute: () => rootRoute, path: '/settings/bots/new', component: () => <NewBotPage from={newBotRoute.useSearch().from} />,
  validateSearch: (search: Record<string, unknown>): { from?: string } => typeof search.from === 'string' ? { from: search.from } : {},
})
const botSettingsRoute = createRoute({ getParentRoute: () => rootRoute, path: '/settings/bots/$botId', component: () => <BotPage botId={botSettingsRoute.useParams().botId} /> })
const router = createRouter({ routeTree: rootRoute.addChildren([inboxRoute, issuesLayoutRoute.addChildren([issuesRoute, issueRoute]), projectsRoute, projectRoute, botsRoute, searchRoute, settingsRoute, projectSettingsRoute, newBotRoute, botSettingsRoute]), defaultViewTransition: viewTransition(), defaultNotFoundComponent: Inbox })

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}

const root = document.getElementById('root')
if (!root) throw new Error('Missing application root')
void store.start()
registerServiceWorker()
watchOpenUrl(path => router.history.push(path))
createRoot(root).render(<RouterProvider router={router} />)
