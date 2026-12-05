import { QueryClient, QueryClientProvider, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { createRootRoute, createRoute, createRouter, Link, Outlet, RouterProvider, useNavigate } from '@tanstack/react-router'
import { createRoot } from 'react-dom/client'
import { useEffect, useState } from 'react'
import { auth, clearSession, logoutURL } from './auth'
import { APIError, apiErrorMessage, getAPI, postAPI } from './api'
import { boardColumn, boardColumns } from './board'
import { downloadWorkloadArtifact } from './artifacts'
import type { components } from './api.generated'
import { RepositoryTeamsPage } from './pages/RepositoryTeamsPage'
import './style.css'

function Layout() {
  const [logoutError, setLogoutError] = useState('')
  async function logout() {
    await queryClient.cancelQueries()
    queryClient.clear()
    await clearSession()
    try {
      window.location.assign(await logoutURL())
    } catch {
      setLogoutError('ローカルセッションを終了しました。認証サービスからログアウトできませんでした。')
    }
  }
  return <><header><strong>Hako</strong><span>Software Factory</span>{auth && <button onClick={() => void logout()}>ログアウト</button>}</header>{logoutError && <p role="alert">{logoutError}</p>}<main><Outlet /></main></>
}
const rootRoute = createRootRoute({ component: Layout })
const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  component: () => <section><h2>テナント</h2><TenantEntry /></section>,
})
function TenantEntry() {
  const [offset, setOffset] = useState(0)
  const result = useQuery({ queryKey: ['tenants', offset], queryFn: ({ signal }) => getAPI<components['schemas']['TenantList']>('/v1/tenants?limit=100&offset=' + offset, signal), retry: false })
  if (result.isPending) return <p>読み込み中…</p>
  if (result.error) return result.error instanceof APIError && result.error.status === 401 ? <Login /> : <section><p role="alert">{apiErrorMessage(result.error, 'テナント')}</p><button onClick={() => void result.refetch()}>再読み込み</button></section>
  return <>{result.data.items.length === 0 ? <p>テナントがありません。</p> : <ul>{result.data.items.map((tenant) => <li key={tenant.id}><strong>{tenant.name}</strong> ({tenant.role})　<Link to="/tenants/$tenantId/runs" params={{ tenantId: tenant.id }}>Run 一覧</Link>　<Link to="/tenants/$tenantId/runs/new" params={{ tenantId: tenant.id }}>設定プレビュー</Link>{result.data.team_management_enabled && (tenant.role === 'owner' || tenant.role === 'admin') && <>　<Link to="/tenants/$tenantId/teams" params={{ tenantId: tenant.id }}>チーム管理</Link></>}</li>)}</ul>}<button disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - 100))}>前へ</button>{' '}<button disabled={result.data.items.length < 100} onClick={() => setOffset(offset + 100)}>次へ</button></>
}
type Artifact = components['schemas']['WorkloadArtifact']
type Run = components['schemas']['WorkloadRun']
type RunList = components['schemas']['WorkloadRunList']
function Login() {
  const [error, setError] = useState('')
  if (!auth) return <p>認証設定がありません。管理者に問い合わせてください。</p>
  return <><button onClick={() => void auth?.signinRedirect({ state: { returnTo: window.location.pathname } }).catch(() => setError('ログインを開始できませんでした。'))}>ログイン</button><p role="alert">{error}</p></>
}
function Callback() {
  const [error, setError] = useState('')
  useEffect(() => {
    if (!auth) { setError('認証設定がありません。'); return }
    const callbackURL = window.location.href
    window.history.replaceState(null, '', window.location.pathname)
    void auth.signinRedirectCallback(callbackURL).then((user) => {
      const state = user.state as { returnTo?: unknown } | undefined
      const path = typeof state?.returnTo === 'string' && state.returnTo.startsWith('/') && !state.returnTo.startsWith('//') ? state.returnTo : '/'
      window.location.replace(path)
    }).catch(() => setError('ログインに失敗しました。'))
  }, [])
  return <section>{error || 'ログイン中…'}</section>
}
function Runs() {
  const { tenantId } = runsRoute.useParams()
  const [offset, setOffset] = useState(0)
  const [board, setBoard] = useState(false)
  const result = useQuery({ queryKey: ['runs', tenantId, offset], queryFn: ({ signal }) => getAPI<RunList>(`/v1/tenants/${encodeURIComponent(tenantId)}/workload-runs?kind=agent&limit=20&offset=${offset}`, signal), retry: false,
    refetchInterval: (query) => query.state.data?.items.some((run) => ['pending', 'queued', 'provisioning', 'running'].includes(run.state)) ? 10000 : false })
  if (result.isPending) return <section>読み込み中…</section>
  if (result.error) return <section>{result.error instanceof APIError && result.error.status === 401 ? <Login /> : <><p role="alert">{apiErrorMessage(result.error, 'Run')}</p><button onClick={() => void result.refetch()}>再読み込み</button></>}</section>
  const runs = result.data.items.filter((run) => run.kind === 'agent')
  return <section><h2>Run 一覧</h2><p>Coding Agent {result.data.total} 件中 {result.data.total === 0 ? 0 : offset + 1} 件目からのページ</p><button onClick={() => setBoard(!board)}>{board ? '一覧表示' : 'Kanban表示'}</button>
    {board ? <div className="board">{boardColumns.map((column) => <div className="board-column" key={column.title}><h3>{column.title}</h3>{runs.filter((run) => boardColumn(run.state) === column.title).map((run) => <article key={run.id}><Link to="/tenants/$tenantId/runs/$runId" params={{ tenantId, runId: run.id }}>{run.id}</Link>{run.github_repository_id && <p>Repository ID {run.github_repository_id}</p>}<p>{run.subprocess_type || 'direct'}</p><time>{run.updated_at}</time></article>)}</div>)}{runs.some((run) => boardColumn(run.state) === 'その他') && <div className="board-column"><h3>その他</h3>{runs.filter((run) => boardColumn(run.state) === 'その他').map((run) => <article key={run.id}><Link to="/tenants/$tenantId/runs/$runId" params={{ tenantId, runId: run.id }}>{run.id}</Link><p>{run.state}</p></article>)}</div>}</div> : runs.length === 0 ? <p>このページにCoding AgentのRunはありません。</p> : <ul>{runs.map((run) => <li key={run.id}><Link to="/tenants/$tenantId/runs/$runId" params={{ tenantId, runId: run.id }}>{run.id}</Link> — {run.state}</li>)}</ul>}
    <button disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - 20))}>前へ</button>{' '}<button disabled={offset + 20 >= result.data.total} onClick={() => setOffset(offset + 20)}>次へ</button></section>
}
function RunDetail() {
  const { tenantId, runId } = detailRoute.useParams()
  const cache = useQueryClient()
  const result = useQuery({ queryKey: ['run', tenantId, runId], queryFn: ({ signal }) => getAPI<Run>(`/v1/tenants/${encodeURIComponent(tenantId)}/workload-runs/${encodeURIComponent(runId)}`, signal), retry: false,
    refetchInterval: (query) => query.state.data && ['pending', 'queued', 'provisioning', 'running'].includes(query.state.data.state) ? 10000 : false })
  const cancel = useMutation({ mutationFn: () => postAPI<Run>(`/v1/tenants/${encodeURIComponent(tenantId)}/workload-runs/${encodeURIComponent(runId)}/cancel`),
    onSuccess: async () => {
      await Promise.all([
        cache.invalidateQueries({ queryKey: ['run', tenantId, runId] }),
        cache.invalidateQueries({ queryKey: ['runs', tenantId] }),
      ])
    } })
  const artifactDownload = useMutation({ mutationFn: (artifact: Artifact) => downloadWorkloadArtifact(tenantId, runId, artifact) })
  if (result.isPending) return <section>読み込み中…</section>
  if (result.error) return <section>{result.error instanceof APIError && result.error.status === 401 ? <Login /> : <><p role="alert">{apiErrorMessage(result.error, 'Run')}</p><button onClick={() => void result.refetch()}>再読み込み</button></>}</section>
  const cancellable = result.data.desired_state !== 'cancelled' && !['succeeded', 'failed', 'cancelled', 'timed_out'].includes(result.data.state)
  return <section><Link to="/tenants/$tenantId/runs" params={{ tenantId }}>Run一覧へ</Link><h2>{result.data.id}</h2><p>状態 {result.data.state}</p>{cancellable && <button disabled={cancel.isPending} onClick={() => cancel.mutate()}>{cancel.isPending ? 'キャンセル要求中…' : 'Runをキャンセル'}</button>}{cancel.isSuccess && <p role="status">キャンセルを受け付けました。状態を確認しています。</p>}{cancel.error && <p role="alert">{apiErrorMessage(cancel.error, 'キャンセル')}</p>}<p>Subprocess {result.data.subprocess_type || 'direct'}</p><p>更新 {result.data.updated_at}</p>{result.data.github_repository_id && <p>Repository ID {result.data.github_repository_id}</p>}{result.data.commit_sha && <p>Commit {result.data.commit_sha}</p>}{result.data.error_code && <p>エラー {result.data.error_code}</p>}<h3>成果物</h3>{result.data.artifacts?.length ? <ul>{result.data.artifacts.map((artifact) => <li key={artifact.id}>{artifact.kind} — {artifact.size_bytes} bytes — SHA-256 {artifact.sha256} <button disabled={artifactDownload.isPending} onClick={() => artifactDownload.mutate(artifact)}>ダウンロード</button></li>)}</ul> : <p>成果物はありません。</p>}{artifactDownload.error && <p role="alert">{apiErrorMessage(artifactDownload.error, '成果物')}</p>}{artifactDownload.isSuccess && <p role="status">成果物を検証してダウンロードしました。</p>}</section>
}
function RunPreview() {
  const { tenantId } = previewRoute.useParams()
  const navigate = useNavigate()
  const [installationId, setInstallationId] = useState('')
  const [repositoryId, setRepositoryId] = useState('')
  const [commitSHA, setCommitSHA] = useState('')
  const [task, setTask] = useState('')
  const [runtime, setRuntime] = useState('agentcore')
  const [agent, setAgent] = useState('hako-coding-agent')
  const [subprocess, setSubprocess] = useState('direct')
  const [copyStatus, setCopyStatus] = useState('')
  const [createAttempt, setCreateAttempt] = useState<{ key: string; fingerprint: string; body: components['schemas']['CodingAgentRunCreateRequest'] } | null>(null)
  const installations = useQuery({ queryKey: ['github-installations', tenantId],
    queryFn: ({ signal }) => getAPI<{ installations: components['schemas']['GitHubInstallation'][] }>(`/v1/tenants/${encodeURIComponent(tenantId)}/github/installations`, signal), retry: false })
  const repositories = useQuery({ queryKey: ['github-repositories', tenantId, installationId],
    queryFn: ({ signal }) => getAPI<{ repositories: components['schemas']['GitHubRepository'][] }>(
      `/v1/tenants/${encodeURIComponent(tenantId)}/github/installations/${encodeURIComponent(installationId)}/repositories`, signal),
    enabled: installationId !== '', retry: false })
  const capabilities = useQuery({ queryKey: ['coding-agent-capabilities', tenantId, installationId, repositoryId],
    queryFn: ({ signal }) => getAPI<components['schemas']['CodingAgentCapabilities']>(
      `/v1/tenants/${encodeURIComponent(tenantId)}/coding-agent/capabilities?installation_id=${encodeURIComponent(installationId)}&repository_id=${encodeURIComponent(repositoryId)}`, signal),
    enabled: installationId !== '' && repositoryId !== '', retry: false })
  const createRun = useMutation({ mutationFn: (attempt: NonNullable<typeof createAttempt>) => postAPI<Run>(
    `/v1/tenants/${encodeURIComponent(tenantId)}/coding-agent/runs`, attempt.body, attempt.key), onSuccess: async (run) => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['runs', tenantId] }),
    ])
    await navigate({ to: '/tenants/$tenantId/runs/$runId', params: { tenantId, runId: run.id } })
  } })
  const availableInstallations = installations.data?.installations.filter((item) => item.status === 'active' && !item.suspended) ?? []
  const availableRepositories = repositories.data?.repositories.filter((item) => item.factory_enabled) ?? []
  const selectedRepository = availableRepositories.find((item) => String(item.github_repository_id) === repositoryId)
  const selectedCombinationIsRunnable = capabilities.data?.enabled === true && capabilities.data.supported_combinations.some((item) =>
    item.runtime === runtime && item.agent === agent && item.subprocess === subprocess)
  const canCreateRun = selectedCombinationIsRunnable && /^([0-9a-f]{40})$/.test(commitSHA.trim()) && task.trim().length > 0 && task.trim().length <= 65536
  function submitRun() {
    const body: components['schemas']['CodingAgentRunCreateRequest'] = {
      github_installation_id: Number(installationId), github_repository_id: Number(repositoryId), commit_sha: commitSHA.trim(), task: task.trim(),
      runtime: runtime as components['schemas']['CodingAgentCombination']['runtime'],
      agent: agent as components['schemas']['CodingAgentCombination']['agent'],
      subprocess: subprocess as components['schemas']['CodingAgentCombination']['subprocess'],
    }
    const fingerprint = JSON.stringify(body)
    const attempt = createAttempt?.fingerprint === fingerprint ? createAttempt : { key: crypto.randomUUID(), fingerprint, body }
    setCreateAttempt(attempt)
    createRun.mutate(attempt)
  }
  useEffect(() => {
    if (!installationId && availableInstallations.length === 1) setInstallationId(String(availableInstallations[0]!.installation_id))
  }, [installationId, availableInstallations])
  const config = [
    `repository: ${JSON.stringify(selectedRepository ? `${selectedRepository.owner_login}/${selectedRepository.repository_name}` : '')}`,
    `github_installation_id: ${installationId || 'null'}`,
    `github_repository_id: ${repositoryId || 'null'}`,
    `runtime: ${runtime}`,
    `agent: ${agent}`,
    `subprocess: ${subprocess}`,
    `task: ${JSON.stringify(task)}`,
  ].join('\n')
  return <section>
    <h2>New Coding Agent</h2>
    <p>設定プレビュー</p>
    <label>GitHub Installation <select aria-label="GitHub Installation" value={installationId} onChange={(event) => { setInstallationId(event.target.value); setRepositoryId('') }}>
      <option value="">選択してください</option>{availableInstallations.map((item) => <option key={item.installation_id} value={item.installation_id}>{item.account_login} ({item.installation_id})</option>)}
    </select></label>
    {installations.error && <p role="alert">{installations.error instanceof APIError && installations.error.status === 401 ? 'ログインしてください。' : 'GitHub Installationを取得できません。設定または閲覧権限を確認してください。'}</p>}
    {installations.isPending && <p>GitHub Installationを読み込み中…</p>}
    {!installations.isPending && !installations.error && availableInstallations.length === 0 && <p>利用可能なGitHub Installationがありません。</p>}
    <label>Repository <select aria-label="Repository" value={repositoryId} disabled={!installationId || repositories.isPending || Boolean(repositories.error)} onChange={(event) => setRepositoryId(event.target.value)}>
      <option value="">選択してください</option>{availableRepositories.map((item) => <option key={item.github_repository_id} value={item.github_repository_id}>{item.owner_login}/{item.repository_name}</option>)}
    </select></label>
    {repositories.isPending && <p>Repositoryを読み込み中…</p>}
    {repositories.error && <p role="alert">{repositories.error instanceof APIError && repositories.error.status === 401 ? 'ログインしてください。' : 'Repositoryを取得できません。設定または閲覧権限を確認してください。'}</p>}
    {repositories.data && availableRepositories.length === 0 && <p>Agent Factoryが有効なRepositoryがありません。</p>}
    {installationId !== '' && repositoryId !== '' && capabilities.isPending && <p>実行可能なCoding Agent構成を確認中…</p>}
    {capabilities.error && <p role="alert">{capabilities.error instanceof APIError && capabilities.error.status === 401 ? 'ログインしてください。' : 'このRepositoryの実行可能な構成を確認できません。設定プレビューのみ利用できます。'}</p>}
    {capabilities.data && (capabilities.data.enabled
      ? <p aria-live="polite">実行可能: {capabilities.data.supported_combinations.map((item) => `${item.runtime} / ${item.agent} / ${item.subprocess}`).join(', ')}</p>
      : <p aria-live="polite">Coding Agent実行不可（{capabilities.data.reason}）。この画面は設定プレビューのみです。</p>)}
    <label>Task <textarea value={task} onChange={(event) => setTask(event.target.value)} /></label>
    <label>Commit SHA <input aria-label="Commit SHA" value={commitSHA} onChange={(event) => setCommitSHA(event.target.value)} placeholder="40文字のlowercase SHA" /></label>
    <label>Runtime <select value={runtime} onChange={(event) => setRuntime(event.target.value)}><option value="agentcore">AgentCore</option><option value="microvm">Lambda MicroVM</option></select></label>
    <label>Coding Agent <select value={agent} onChange={(event) => setAgent(event.target.value)}><option value="hako-coding-agent">Hako Coding Agent</option><option value="claude-code">Claude Code</option><option value="codex">Codex</option></select></label>
    <label>Subprocess <select value={subprocess} onChange={(event) => setSubprocess(event.target.value)}><option value="direct">Direct</option><option value="speckit">Spec Kit</option></select></label>
    {subprocess === 'speckit' && <p>Specify → 承認 → Clarify → Plan → Tasks → 承認 → Implement</p>}
    <h3>Generated Run Configuration</h3>
    <pre>{config}</pre>
    <button type="button" onClick={async () => {
      try {
        await navigator.clipboard.writeText(config)
        setCopyStatus('コピーしました')
      } catch {
        setCopyStatus('コピーできませんでした。設定を選択してコピーしてください。')
      }
    }}>設定をコピー</button>
    <p role="status">{copyStatus}</p>
    {createRun.error && <p role="alert">{apiErrorMessage(createRun.error, 'Coding Agent Run')}</p>}
    <button type="button" disabled={!canCreateRun || createRun.isPending} onClick={submitRun}>{createRun.isPending ? 'Runを作成中…' : 'Coding Agent Runを作成'}</button>
  </section>
}
const previewRoute = createRoute({ getParentRoute: () => rootRoute, path: '/tenants/$tenantId/runs/new', component: RunPreview })
const callbackRoute = createRoute({ getParentRoute: () => rootRoute, path: '/auth/callback', component: Callback })
const runsRoute = createRoute({ getParentRoute: () => rootRoute, path: '/tenants/$tenantId/runs', component: Runs })
const detailRoute = createRoute({ getParentRoute: () => rootRoute, path: '/tenants/$tenantId/runs/$runId', component: RunDetail })
const teamsRoute = createRoute({ getParentRoute: () => rootRoute, path: '/tenants/$tenantId/teams', component: function Teams() {
  const { tenantId } = teamsRoute.useParams()
  return <RepositoryTeamsPage key={tenantId} tenantId={tenantId} />
} })
const router = createRouter({
  routeTree: rootRoute.addChildren([indexRoute, previewRoute, callbackRoute, runsRoute, detailRoute, teamsRoute]),
  defaultNotFoundComponent: () => <p>ページが見つかりません。</p>,
  defaultErrorComponent: () => <p>画面の表示に失敗しました。</p>,
})
const queryClient = new QueryClient()
const root = document.getElementById('root')
if (!root) throw new Error('Root element is missing')
createRoot(root).render(<QueryClientProvider client={queryClient}><RouterProvider router={router} /></QueryClientProvider>)
