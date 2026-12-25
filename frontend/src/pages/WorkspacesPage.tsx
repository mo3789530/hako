import { Link } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import type { FormEvent } from 'react'
import { APIError, apiErrorMessage, getAPI, postAPI } from '../api'
import type { components } from '../api.generated'
import { LoginPage } from './AuthPages'

type WorkspaceView = components['schemas']['WorkspaceView']
type WorkspaceList = components['schemas']['WorkspaceList']
type WorkspaceAction = components['schemas']['WorkspaceActionRequest']['action']

const transitionalStates = new Set(['pending', 'provisioning', 'suspending', 'deleting'])

const stateLabels: Record<string, string> = {
  pending: '受付済み',
  provisioning: '起動中',
  running: '実行中',
  suspending: '停止中',
  suspended: '停止',
  deleting: '削除中',
  deleted: '削除済み',
  failed: '失敗',
}

export function WorkspacesPage({ tenantId }: { tenantId: string }) {
  const cache = useQueryClient()
  const [offset, setOffset] = useState(0)
  const [name, setName] = useState('')
  const [notice, setNotice] = useState('')
  const [createAttempt, setCreateAttempt] = useState<{ name: string; key: string } | null>(null)
  const [actionAttempt, setActionAttempt] = useState<{
    workspaceId: string
    action: WorkspaceAction
    key: string
  } | null>(null)
  const workspaces = useQuery({
    queryKey: ['workspaces', tenantId, offset],
    queryFn: ({ signal }) =>
      getAPI<WorkspaceList>(
        `/v1/tenants/${encodeURIComponent(tenantId)}/workspaces?limit=20&offset=${offset}`,
        signal,
      ),
    retry: false,
    refetchInterval: (query) =>
      query.state.data?.items.some((item) => isWorkspaceTransitioning(item)) ? 2000 : false,
  })
  const createWorkspace = useMutation({
    mutationFn: (attempt: { name: string; key: string }) =>
      postAPI<components['schemas']['WorkspaceCreateAccepted']>(
        `/v1/tenants/${encodeURIComponent(tenantId)}/workspaces`,
        { name: attempt.name },
        attempt.key,
      ),
    onSuccess: async (result) => {
      setNotice(`${result.workspace.name} の起動を受け付けました。状態を更新しています。`)
      setName('')
      setCreateAttempt(null)
      await cache.invalidateQueries({ queryKey: ['workspaces', tenantId] })
    },
  })
  const requestAction = useMutation({
    mutationFn: (attempt: { workspaceId: string; action: WorkspaceAction; key: string }) =>
      postAPI<components['schemas']['WorkspaceActionAccepted']>(
        `/v1/tenants/${encodeURIComponent(tenantId)}/workspaces/${encodeURIComponent(attempt.workspaceId)}/actions`,
        { action: attempt.action },
        attempt.key,
      ),
    onSuccess: async (result) => {
      const actionLabel = actionLabels[result.operation_type]
      setNotice(
        `${result.workspace.workspace.name} の${actionLabel}を受け付けました。状態を更新しています。`,
      )
      setActionAttempt(null)
      await cache.invalidateQueries({ queryKey: ['workspaces', tenantId] })
    },
  })

  function submitCreate(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const trimmedName = name.trim()
    if (!trimmedName) return
    const attempt =
      createAttempt?.name === trimmedName
        ? createAttempt
        : { name: trimmedName, key: crypto.randomUUID() }
    setNotice('')
    setCreateAttempt(attempt)
    createWorkspace.mutate(attempt)
  }

  function submitAction(workspace: WorkspaceView, action: WorkspaceAction) {
    if (
      action === 'delete' &&
      !window.confirm(`「${workspace.workspace.name}」を削除しますか？この操作は取り消せません。`)
    )
      return
    const attempt =
      actionAttempt?.workspaceId === workspace.workspace.id && actionAttempt.action === action
        ? actionAttempt
        : { workspaceId: workspace.workspace.id, action, key: crypto.randomUUID() }
    setNotice('')
    setActionAttempt(attempt)
    requestAction.mutate(attempt)
  }

  if (workspaces.isPending) return <div className="loading-card">Workspace を読み込み中…</div>
  if (workspaces.error)
    return (
      <section className="page-card">
        {workspaces.error instanceof APIError && workspaces.error.status === 401 ? (
          <LoginPage apiUnauthorized={workspaces.error.code === 'unauthorized'} />
        ) : (
          <>
            <p role="alert" className="notice notice-error">
              {apiErrorMessage(workspaces.error, 'Workspace')}
            </p>
            <button className="button button-secondary" onClick={() => void workspaces.refetch()}>
              再読み込み
            </button>
          </>
        )}
      </section>
    )

  return (
    <div className="space-y-7">
      <Link className="back-link" to="/" aria-label="Tenant 一覧へ戻る">
        ← Tenant 一覧へ戻る
      </Link>
      <div className="page-heading">
        <div>
          <span className="eyebrow">WORKSPACE CONTROL</span>
          <h1>Workspace</h1>
          <p>開発用の実行環境を作成し、状態を管理します。</p>
        </div>
        <span className="heading-icon" aria-hidden="true">
          ▣
        </span>
      </div>

      {notice && (
        <p role="status" className="notice notice-success">
          {notice}
        </p>
      )}
      {createWorkspace.error && (
        <p role="alert" className="notice notice-error">
          {workspaceCreateError(createWorkspace.error)}
        </p>
      )}
      {requestAction.error && (
        <p role="alert" className="notice notice-error">
          {apiErrorMessage(requestAction.error, 'Workspace 操作')}
        </p>
      )}

      <section className="page-card">
        <div className="section-heading">
          <div>
            <span className="eyebrow">NEW WORKSPACE</span>
            <h2>新しい Workspace を起動</h2>
          </div>
        </div>
        <p className="mt-2 max-w-3xl text-sm leading-6 text-slate-500">
          Workspace は非同期で起動します。実行先は接続先 Control Plane の Resource Plane
          設定で決まります。
        </p>
        <form className="mt-5 flex flex-col gap-3 sm:flex-row" onSubmit={submitCreate}>
          <label className="field-label flex-1">
            Workspace 名
            <input
              className="field-control"
              value={name}
              onChange={(event) => {
                setName(event.target.value)
                setCreateAttempt(null)
              }}
              maxLength={128}
              required
              placeholder="例: dev-workspace"
            />
          </label>
          <button
            className="button button-primary mt-auto"
            disabled={!name.trim() || createWorkspace.isPending}
          >
            {createWorkspace.isPending ? '要求中…' : 'Workspace を起動'}
          </button>
        </form>
      </section>

      <section className="page-card">
        <div className="section-heading border-b border-slate-100 pb-5">
          <div>
            <h2 className="section-title">Workspace 一覧</h2>
            <p className="mt-1 text-sm text-slate-500">
              全 {workspaces.data.total} 件 · {workspaces.data.total === 0 ? 0 : offset + 1}{' '}
              件目から表示
            </p>
          </div>
          <button className="button button-secondary" onClick={() => void workspaces.refetch()}>
            更新
          </button>
        </div>
        {workspaces.data.items.length === 0 ? (
          <div className="empty-state compact">
            <span className="empty-icon" aria-hidden="true">
              ▣
            </span>
            <h2>Workspace はまだありません</h2>
            <p>名前を入力して、新しい開発環境を起動できます。</p>
          </div>
        ) : (
          <div className="divide-y divide-slate-100">
            {workspaces.data.items.map((item) => (
              <WorkspaceRow
                key={item.workspace.id}
                item={item}
                actionPending={requestAction.isPending}
                onAction={submitAction}
              />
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
            disabled={offset + 20 >= workspaces.data.total}
            onClick={() => setOffset(offset + 20)}
          >
            次へ
          </button>
        </div>
      </section>
    </div>
  )
}

function WorkspaceRow({
  item,
  actionPending,
  onAction,
}: {
  item: WorkspaceView
  actionPending: boolean
  onAction: (workspace: WorkspaceView, action: WorkspaceAction) => void
}) {
  const { workspace, status } = item
  const transitioning = isWorkspaceTransitioning(item)
  const canStart = status.observed_state === 'suspended' && !transitioning
  const canSuspend = status.observed_state === 'running' && !transitioning
  const canDelete = status.observed_state !== 'deleted' && !transitioning

  return (
    <article className="workspace-row">
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="truncate font-semibold text-slate-900">{workspace.name}</h3>
          <span className="workspace-status" data-state={status.observed_state}>
            {stateLabels[status.observed_state] ?? status.observed_state}
          </span>
          {status.desired_state !== status.observed_state && status.observed_state !== 'failed' && (
            <span className="text-xs text-slate-400">
              目標: {stateLabels[status.desired_state]}
            </span>
          )}
        </div>
        <p className="mt-1 truncate font-mono text-xs text-slate-500">{workspace.id}</p>
        <p className="mt-1 text-xs text-slate-500">
          Runtime {workspace.runtime_class} · {workspace.image}
        </p>
      </div>
      <div className="flex flex-wrap items-center justify-end gap-2">
        {canStart && (
          <button
            className="button button-secondary"
            disabled={actionPending}
            onClick={() => onAction(item, 'resume')}
          >
            再開
          </button>
        )}
        {canSuspend && (
          <button
            className="button button-secondary"
            disabled={actionPending}
            onClick={() => onAction(item, 'suspend')}
          >
            停止
          </button>
        )}
        {canDelete && (
          <button
            className="button button-danger"
            disabled={actionPending}
            onClick={() => onAction(item, 'delete')}
          >
            削除
          </button>
        )}
      </div>
    </article>
  )
}

function isWorkspaceTransitioning(item: WorkspaceView): boolean {
  return (
    transitionalStates.has(item.status.observed_state) ||
    (item.status.desired_state !== item.status.observed_state &&
      item.status.observed_state !== 'failed')
  )
}

const actionLabels: Record<WorkspaceAction, string> = {
  suspend: '停止',
  resume: '再開',
  delete: '削除',
}

function workspaceCreateError(error: unknown): string {
  if (!(error instanceof APIError)) return 'Workspace を起動できませんでした。'
  if (error.code === 'resource_plane_unavailable')
    return '起動可能な Resource Plane が見つかりません。ローカル実行基盤の設定と状態を確認してください。'
  if (error.code === 'workspace_provisioning_unavailable')
    return 'Workspace イメージが設定されていません。Control Plane の設定を確認してください。'
  if (error.code === 'workspace_name_conflict')
    return '同じ名前の Workspace がすでにあります。別の名前を指定してください。'
  return apiErrorMessage(error, 'Workspace')
}
