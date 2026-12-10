import { createRoot } from 'react-dom/client'
import { createRouter, RouterProvider } from '@tanstack/react-router'
import './index.css'
import './app.css'
import './runs.css'
import { store } from './store/hooks'
import { Inbox } from './inbox'
import { watchOpenUrl } from './push'
import { currentAccount } from './account'
import { initializeWorkspace, takeAccountQuery } from './workspaces'
import { registerServiceWorker } from './pwa'
import { routeTree } from './router'
import { viewTransition } from './transitions'

const router = createRouter({ routeTree, scrollRestoration: true, defaultViewTransition: viewTransition(), defaultNotFoundComponent: Inbox })

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}

const root = document.getElementById('root')
if (!root) throw new Error('Missing application root')
const requested = takeAccountQuery()
void initializeWorkspace(requested).then(workspace => {
  if (location.pathname === '/login') return
  void store.start(workspace)
  watchOpenUrl(() => store.getSnapshot().loginRequired || ['/join', '/reset'].includes(location.pathname) ? undefined : currentAccount(), path => router.history.push(path))
}).catch(() => {
  store.requireLogin()
  store.notify('기기 저장소를 사용할 수 없습니다')
})
registerServiceWorker()
createRoot(root).render(<RouterProvider router={router} />)
