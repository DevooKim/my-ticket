import { useState } from 'react'
import { createRoot } from 'react-dom/client'
import { createRootRoute, createRoute, createRouter, Link, lazyRouteComponent, RouterProvider } from '@tanstack/react-router'
import './index.css'
import './app.css'
import { store, useRows } from './store/hooks'
import { App } from './app'
import { Inbox, NoticeList } from './inbox'
import { IssueList } from './issue-list'
import { IssuesLayout } from './issues-layout'
import { Projects, ProjectView } from './projects'
import { Settings } from './project-settings'
import { registerServiceWorker } from './pwa'

function SearchPage() {
  const [query, setQuery] = useState('')
  return <div className="grid gap-4"><input className="field w-64 max-w-full" aria-label="이슈 검색" placeholder="이슈 검색" value={query} onChange={event => setQuery(event.target.value)} />{query.trim() && <IssueList key={query} query={query} />}</div>
}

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
const botsRoute = createRoute({ getParentRoute: () => rootRoute, path: '/bots', component: () => <p className="text-muted-foreground">봇 없음</p> })
const searchRoute = createRoute({ getParentRoute: () => rootRoute, path: '/search', component: SearchPage })
const settingsRoute = createRoute({ getParentRoute: () => rootRoute, path: '/settings', component: Settings })
const projectSettingsRoute = createRoute({ getParentRoute: () => rootRoute, path: '/settings/$projectId', component: () => <Settings projectId={projectSettingsRoute.useParams().projectId} /> })
const router = createRouter({ routeTree: rootRoute.addChildren([inboxRoute, issuesLayoutRoute.addChildren([issuesRoute, issueRoute]), projectsRoute, projectRoute, botsRoute, searchRoute, settingsRoute, projectSettingsRoute]), defaultViewTransition: matchMedia('(width < 768px) and (prefers-reduced-motion: no-preference)').matches, defaultNotFoundComponent: Inbox })

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}

const root = document.getElementById('root')
if (!root) throw new Error('Missing application root')
void store.start()
registerServiceWorker()
createRoot(root).render(<RouterProvider router={router} />)
