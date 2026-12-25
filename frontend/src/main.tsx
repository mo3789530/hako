import { QueryClientProvider } from '@tanstack/react-query'
import { createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router'
import { createRoot } from 'react-dom/client'
import { AppLayout } from './components/AppLayout'
import { queryClient } from './queryClient'
import { CallbackPage } from './pages/AuthPages'
import { NewCodingAgentPage } from './pages/NewCodingAgentPage'
import { RunDetailPage } from './pages/RunDetailPage'
import { RunsPage } from './pages/RunsPage'
import { TenantsPage } from './pages/TenantsPage'
import { RepositoryTeamsPage } from './pages/RepositoryTeamsPage'
import { WorkspacesPage } from './pages/WorkspacesPage'
import './style.css'

const rootRoute = createRootRoute({ component: AppLayout })
const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  component: TenantsPage,
})
const callbackRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/auth/callback',
  component: CallbackPage,
})
const runsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/tenants/$tenantId/runs',
  component: () => <RunsPage tenantId={runsRoute.useParams().tenantId} />,
})
const workspacesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/tenants/$tenantId/workspaces',
  component: () => <WorkspacesPage tenantId={workspacesRoute.useParams().tenantId} />,
})
const detailRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/tenants/$tenantId/runs/$runId',
  component: () => {
    const { tenantId, runId } = detailRoute.useParams()
    return <RunDetailPage tenantId={tenantId} runId={runId} />
  },
})
const previewRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/tenants/$tenantId/runs/new',
  component: () => <NewCodingAgentPage tenantId={previewRoute.useParams().tenantId} />,
})
const teamsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/tenants/$tenantId/teams',
  component: () => <RepositoryTeamsPage tenantId={teamsRoute.useParams().tenantId} />,
})

const router = createRouter({
  routeTree: rootRoute.addChildren([
    indexRoute,
    callbackRoute,
    runsRoute,
    workspacesRoute,
    detailRoute,
    previewRoute,
    teamsRoute,
  ]),
  defaultNotFoundComponent: () => (
    <section className="empty-state">
      <span className="empty-icon">?</span>
      <h1>ページが見つかりません。</h1>
      <p>URLを確認するか、Run一覧に戻ってください。</p>
      <a className="button button-primary mt-4" href="/">
        トップへ戻る
      </a>
    </section>
  ),
  defaultErrorComponent: () => (
    <section className="notice notice-error">画面の表示に失敗しました。</section>
  ),
})

const root = document.getElementById('root')
if (!root) throw new Error('Root element is missing')
createRoot(root).render(
  <QueryClientProvider client={queryClient}>
    <RouterProvider router={router} />
  </QueryClientProvider>,
)
