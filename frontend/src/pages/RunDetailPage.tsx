import { Link } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { APIError, apiErrorMessage, getAPI, postAPI } from '../api'
import { downloadWorkloadArtifact } from '../artifacts'
import type { components } from '../api.generated'
import { LoginPage } from './AuthPages'

type Run = components['schemas']['WorkloadRun']
type Artifact = components['schemas']['WorkloadArtifact']
type SubprocessStatus = components['schemas']['WorkloadSubprocessStatus']

export function RunDetailPage({ tenantId, runId }: { tenantId: string; runId: string }) {
  const cache = useQueryClient()
  const result = useQuery({
    queryKey: ['run', tenantId, runId],
    queryFn: ({ signal }) =>
      getAPI<Run>(
        `/v1/tenants/${encodeURIComponent(tenantId)}/workload-runs/${encodeURIComponent(runId)}`,
        signal,
      ),
    retry: false,
    refetchInterval: (query) =>
      query.state.data &&
      ['pending', 'queued', 'provisioning', 'running'].includes(query.state.data.state)
        ? 10000
        : false,
  })
  const subprocess = useQuery({
    queryKey: ['subprocess', tenantId, runId],
    queryFn: ({ signal }) =>
      getAPI<SubprocessStatus>(
        `/v1/tenants/${encodeURIComponent(tenantId)}/workload-runs/${encodeURIComponent(runId)}/subprocess`,
        signal,
      ),
    enabled: result.data?.kind === 'agent',
    retry: false,
    refetchInterval: (query) => (query.state.data?.state === 'running' ? 10000 : false),
  })
  const membership = useQuery({
    queryKey: ['membership', tenantId],
    queryFn: ({ signal }) =>
      getAPI<components['schemas']['TenantMembership']>(
        `/v1/tenants/${encodeURIComponent(tenantId)}/membership`,
        signal,
      ),
    enabled: result.data?.kind === 'agent',
    retry: false,
  })
  const refresh = async () =>
    Promise.all([
      cache.invalidateQueries({ queryKey: ['run', tenantId, runId] }),
      cache.invalidateQueries({ queryKey: ['runs', tenantId] }),
      cache.invalidateQueries({ queryKey: ['subprocess', tenantId, runId] }),
    ])
  const cancel = useMutation({
    mutationFn: () =>
      postAPI<Run>(
        `/v1/tenants/${encodeURIComponent(tenantId)}/workload-runs/${encodeURIComponent(runId)}/cancel`,
      ),
    onSuccess: refresh,
  })
  const decideApproval = useMutation({
    mutationFn: ({
      approvalId,
      decision,
      revision,
    }: {
      approvalId: string
      decision: 'approve' | 'reject'
      revision: number
    }) =>
      postAPI<components['schemas']['WorkloadSubprocessApprovalDecisionResponse']>(
        `/v1/tenants/${encodeURIComponent(tenantId)}/workload-runs/${encodeURIComponent(runId)}/subprocess/approvals/${encodeURIComponent(approvalId)}/decision`,
        { decision, expected_revision: revision },
      ),
    onSuccess: refresh,
  })
  const artifactDownload = useMutation({
    mutationFn: (artifact: Artifact) => downloadWorkloadArtifact(tenantId, runId, artifact),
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

  const run = result.data
  const cancellable =
    run.desired_state !== 'cancelled' &&
    !['succeeded', 'failed', 'cancelled', 'timed_out'].includes(run.state)
  const statusColor =
    run.state === 'succeeded'
      ? 'bg-emerald-100 text-emerald-800'
      : run.state === 'failed'
        ? 'bg-rose-100 text-rose-800'
        : 'bg-indigo-100 text-indigo-800'
  return (
    <div className="space-y-6">
      <Link className="back-link" to="/tenants/$tenantId/runs" params={{ tenantId }}>
        ← Run 一覧へ戻る
      </Link>
      <section className="detail-hero">
        <div className="flex flex-wrap items-start justify-between gap-5">
          <div>
            <span className="eyebrow">CODING AGENT RUN</span>
            <h1 className="mt-2 break-all font-mono text-xl sm:text-2xl">{run.id}</h1>
            <p className="mt-2 text-sm text-slate-500">
              Repository ID {run.github_repository_id ?? '—'} · {run.subprocess_type || 'direct'}
            </p>
          </div>
          <span className={`status-pill px-3 py-1.5 text-sm ${statusColor}`} data-state={run.state}>
            状態 {run.state}
          </span>
        </div>
        <div className="mt-7 grid gap-4 border-t border-slate-100 pt-5 sm:grid-cols-2 lg:grid-cols-4">
          <Metadata label="最終更新" value={run.updated_at} />
          <Metadata label="Commit" value={run.commit_sha || '—'} mono />
          <Metadata label="実行方式" value={run.subprocess_type || 'direct'} />
          <Metadata label="エラーコード" value={run.error_code || '—'} />
        </div>
        {cancellable && (
          <div className="mt-6">
            <button
              className="button button-danger"
              disabled={cancel.isPending}
              onClick={() => cancel.mutate()}
            >
              {cancel.isPending ? 'キャンセル要求中…' : 'Runをキャンセル'}
            </button>
          </div>
        )}
        {cancel.isSuccess && (
          <p role="status" className="notice notice-success mt-4">
            キャンセルを受け付けました。状態を確認しています。
          </p>
        )}
        {cancel.error && (
          <p role="alert" className="notice notice-error mt-4">
            {apiErrorMessage(cancel.error, 'キャンセル')}
          </p>
        )}
      </section>
      {run.kind === 'agent' && (
        <section className="page-card" aria-label="開発サブプロセス">
          <div className="section-heading">
            <div>
              <span className="eyebrow">WORKFLOW</span>
              <h2>開発サブプロセス</h2>
            </div>
            <span className="heading-icon">⌘</span>
          </div>
          {subprocess.isPending ? (
            <p className="muted-copy">進捗を読み込み中…</p>
          ) : subprocess.error ? (
            <>
              <p role="alert" className="notice notice-error">
                {apiErrorMessage(subprocess.error, 'サブプロセス進捗')}
              </p>
              <button
                className="button button-secondary mt-3"
                onClick={() => void subprocess.refetch()}
              >
                進捗を再読み込み
              </button>
            </>
          ) : subprocess.data.available ? (
            <>
              <p className="mt-5 rounded-lg bg-slate-50 px-3 py-2 text-sm font-medium text-slate-700">
                工程 {subprocess.data.current_step || '—'}
              </p>
              <div className="mt-5 grid gap-4 sm:grid-cols-2">
                <Metadata
                  label="Subprocess"
                  value={`${subprocess.data.subprocess.type} · v${subprocess.data.subprocess.version}`}
                />
                <Metadata label="状態" value={subprocess.data.state} />
                <Metadata
                  label="Snapshot revision"
                  value={String(subprocess.data.revision ?? '—')}
                />
              </div>
              {subprocess.data.approval && (
                <div className="approval-panel mt-5">
                  <div>
                    <span className="eyebrow text-amber-700">ACTION REQUIRED</span>
                    <h3>承認待ち</h3>
                    <p>
                      承認待ち: {subprocess.data.approval.summary} (revision{' '}
                      {subprocess.data.approval.revision})
                    </p>
                    <span className="mt-2 block text-xs text-slate-500">
                      Revision {subprocess.data.approval.revision}
                    </span>
                  </div>
                  {subprocess.data.state === 'waiting_approval' &&
                    ['owner', 'admin'].includes(membership.data?.role ?? '') && (
                      <div aria-label="Spec Kit承認操作" className="flex flex-wrap gap-2">
                        <button
                          className="button button-primary"
                          disabled={decideApproval.isPending}
                          onClick={() =>
                            decideApproval.mutate({
                              approvalId: subprocess.data.approval!.id,
                              decision: 'approve',
                              revision: subprocess.data.approval!.revision,
                            })
                          }
                        >
                          承認して再開
                        </button>
                        <button
                          className="button button-secondary"
                          disabled={decideApproval.isPending}
                          onClick={() =>
                            decideApproval.mutate({
                              approvalId: subprocess.data.approval!.id,
                              decision: 'reject',
                              revision: subprocess.data.approval!.revision,
                            })
                          }
                        >
                          却下して再開
                        </button>
                      </div>
                    )}
                </div>
              )}
              {decideApproval.error && (
                <p role="alert" className="notice notice-error mt-4">
                  {apiErrorMessage(decideApproval.error, '承認')}
                </p>
              )}
              {decideApproval.isSuccess && (
                <p role="status" className="notice notice-success mt-4">
                  承認結果を記録し、次の実行をキューに登録しました。
                </p>
              )}
              {subprocess.data.artifacts?.length ? (
                <ul className="mt-5 divide-y divide-slate-100">
                  {subprocess.data.artifacts.map((artifact) => (
                    <li
                      className="flex flex-wrap justify-between gap-2 py-3 text-sm"
                      key={artifact.id}
                    >
                      <span>{artifact.name}</span>
                      <span className="text-slate-500">
                        {artifact.kind} · {artifact.size_bytes} bytes
                      </span>
                    </li>
                  ))}
                </ul>
              ) : null}
            </>
          ) : (
            <p className="notice notice-info mt-5">サブプロセス進捗はまだ公開されていません。</p>
          )}
        </section>
      )}
      <section className="page-card">
        <div className="section-heading">
          <div>
            <span className="eyebrow">OUTPUT</span>
            <h2>成果物</h2>
          </div>
          <span className="count-pill">{run.artifacts?.length ?? 0}</span>
        </div>
        {run.artifacts?.length ? (
          <ul className="mt-4 divide-y divide-slate-100">
            {run.artifacts.map((artifact) => (
              <li
                className="flex flex-col gap-3 py-4 sm:flex-row sm:items-center sm:justify-between"
                key={artifact.id}
              >
                <div>
                  <p className="text-sm font-semibold text-slate-800">
                    {artifact.kind} — {artifact.size_bytes} bytes — SHA-256{' '}
                    <span className="break-all font-mono">{artifact.sha256}</span>
                  </p>
                </div>
                <button
                  className="button button-secondary"
                  disabled={artifactDownload.isPending}
                  onClick={() => artifactDownload.mutate(artifact)}
                >
                  ダウンロード
                </button>
              </li>
            ))}
          </ul>
        ) : (
          <p className="empty-inline">成果物はありません。</p>
        )}
        {artifactDownload.error && (
          <p role="alert" className="notice notice-error mt-4">
            {apiErrorMessage(artifactDownload.error, '成果物')}
          </p>
        )}
        {artifactDownload.isSuccess && (
          <p role="status" className="notice notice-success mt-4">
            成果物を検証してダウンロードしました。
          </p>
        )}
      </section>
    </div>
  )
}

function Metadata({
  label,
  value,
  mono = false,
}: {
  label: string
  value: string
  mono?: boolean
}) {
  return (
    <div className="min-w-0">
      <dt className="text-xs font-medium text-slate-500">{label}</dt>
      <dd
        className={`mt-1 truncate text-sm font-semibold text-slate-800 ${mono ? 'font-mono' : ''}`}
      >
        {value}
      </dd>
    </div>
  )
}
