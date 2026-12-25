import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { APIError, apiErrorMessage, getAPI } from '../api'
import { boardColumn, boardColumns } from '../board'
import type { components } from '../api.generated'
import { LoginPage } from './AuthPages'

type RunList = components['schemas']['WorkloadRunList']
type Run = components['schemas']['WorkloadRun']

export function RunsPage({ tenantId }: { tenantId: string }) {
  const [offset, setOffset] = useState(0)
  const [board, setBoard] = useState(false)
  const result = useQuery({
    queryKey: ['runs', tenantId, offset],
    queryFn: ({ signal }) =>
      getAPI<RunList>(
        `/v1/tenants/${encodeURIComponent(tenantId)}/workload-runs?kind=agent&limit=20&offset=${offset}`,
        signal,
      ),
    retry: false,
    refetchInterval: (query) =>
      query.state.data?.items.some((run) =>
        ['pending', 'queued', 'provisioning', 'running'].includes(run.state),
      )
        ? 10000
        : false,
  })
  if (result.isPending) return <div className="loading-card">Runを読み込み中…</div>
  if (result.error)
    return (
      <section className="page-card">
        {result.error instanceof APIError && result.error.status === 401 ? (
          <LoginPage apiUnauthorized={result.error.code === 'unauthorized'} />
        ) : (
          <>
            <p role="alert" className="notice notice-error">
              {apiErrorMessage(result.error, 'Run')}
            </p>
            <button className="button button-secondary" onClick={() => void result.refetch()}>
              再読み込み
            </button>
          </>
        )}
      </section>
    )
  const runs = result.data.items.filter((run) => run.kind === 'agent')
  return (
    <div className="space-y-7">
      <div className="page-heading">
        <div>
          <span className="eyebrow">CODING AGENT</span>
          <h1>Run 一覧</h1>
          <p>Agentの実行状態と最近の更新を確認します。</p>
        </div>
        <Link
          className="button button-primary"
          to="/tenants/$tenantId/runs/new"
          params={{ tenantId }}
        >
          ＋ 新しいRun
        </Link>
      </div>
      <section className="page-card">
        <div className="flex flex-wrap items-center justify-between gap-4 border-b border-slate-100 pb-5">
          <div>
            <h2 className="section-title">すべての実行</h2>
            <p className="mt-1 text-sm text-slate-500">
              全 {result.data.total} 件 · {result.data.total === 0 ? 0 : offset + 1} 件目から表示
            </p>
          </div>
          <div className="view-switch" aria-label="Run表示形式">
            <button className={board ? '' : 'active'} onClick={() => setBoard(false)}>
              一覧表示
            </button>
            <button className={board ? 'active' : ''} onClick={() => setBoard(true)}>
              Kanban表示
            </button>
          </div>
        </div>
        {!board && runs.length === 0 ? (
          <div className="empty-state compact">
            <span className="empty-icon">◷</span>
            <h2>Runはまだありません</h2>
            <p>このページにCoding AgentのRunはありません。</p>
            <p>新しいRunを作成すると、ここに進捗が表示されます。</p>
            <Link
              className="button button-primary mt-4"
              to="/tenants/$tenantId/runs/new"
              params={{ tenantId }}
            >
              Coding Agentを作成
            </Link>
          </div>
        ) : board ? (
          <div className="board-grid">
            {boardColumns.map((column) => (
              <div className="board-column" key={column.title}>
                <div className="mb-3 flex items-center justify-between">
                  <h3>{column.title}</h3>
                  <span className="count-pill">
                    {runs.filter((run) => boardColumn(run.state) === column.title).length}
                  </span>
                </div>
                <div className="space-y-3">
                  {runs
                    .filter((run) => boardColumn(run.state) === column.title)
                    .map((run) => (
                      <RunCard key={run.id} run={run} tenantId={tenantId} />
                    ))}
                </div>
              </div>
            ))}
            {runs.some((run) => boardColumn(run.state) === 'その他') && (
              <div className="board-column">
                <div className="mb-3 flex items-center justify-between">
                  <h3>その他</h3>
                  <span className="count-pill">
                    {runs.filter((run) => boardColumn(run.state) === 'その他').length}
                  </span>
                </div>
                <div className="space-y-3">
                  {runs
                    .filter((run) => boardColumn(run.state) === 'その他')
                    .map((run) => (
                      <RunCard key={run.id} run={run} tenantId={tenantId} />
                    ))}
                </div>
              </div>
            )}
          </div>
        ) : (
          <div className="divide-y divide-slate-100">
            {runs.map((run) => (
              <Link
                key={run.id}
                className="run-row"
                to="/tenants/$tenantId/runs/$runId"
                params={{ tenantId, runId: run.id }}
              >
                <span className="status-dot" data-state={run.state} />
                <span className="min-w-0 flex-1">
                  <strong className="block truncate font-mono text-sm">{run.id}</strong>
                  <span className="mt-1 block text-xs text-slate-500">
                    Repository {run.github_repository_id ?? '—'} · {run.subprocess_type || 'direct'}
                  </span>
                </span>
                <span className="status-pill" data-state={run.state}>
                  {run.state}
                </span>
                <time className="hidden text-xs text-slate-500 md:block">{run.updated_at}</time>
                <span className="text-slate-400">→</span>
              </Link>
            ))}
          </div>
        )}
        <div className="mt-5 flex justify-end gap-2 border-t border-slate-100 pt-4">
          <button
            className="button button-quiet"
            disabled={offset === 0}
            onClick={() => setOffset(Math.max(0, offset - 20))}
          >
            前へ
          </button>
          <button
            className="button button-quiet"
            disabled={offset + 20 >= result.data.total}
            onClick={() => setOffset(offset + 20)}
          >
            次へ
          </button>
        </div>
      </section>
    </div>
  )
}

function RunCard({ run, tenantId }: { run: Run; tenantId: string }) {
  return (
    <article className="run-card">
      <div className="flex items-center justify-between gap-2">
        <span className="status-pill" data-state={run.state}>
          {run.state}
        </span>
        <time className="text-[11px] text-slate-400">{run.updated_at}</time>
      </div>
      <Link
        className="mt-3 block truncate font-mono text-sm font-semibold text-slate-800 hover:text-indigo-700"
        to="/tenants/$tenantId/runs/$runId"
        params={{ tenantId, runId: run.id }}
      >
        {run.id}
      </Link>
      <p className="mt-2 text-xs text-slate-500">Repository ID {run.github_repository_id ?? '—'}</p>
      <span className="mt-3 inline-flex rounded-md bg-slate-100 px-2 py-1 text-[11px] font-medium text-slate-600">
        {run.subprocess_type || 'direct'}
      </span>
    </article>
  )
}
