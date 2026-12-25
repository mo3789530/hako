import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { APIError, apiErrorMessage, getAPI } from '../api'
import { LoginPage } from './AuthPages'
import type { components } from '../api.generated'

export function TenantsPage() {
  const [offset, setOffset] = useState(0)
  const result = useQuery({
    queryKey: ['tenants', offset],
    queryFn: ({ signal }) =>
      getAPI<components['schemas']['TenantList']>('/v1/tenants?limit=100&offset=' + offset, signal),
    retry: false,
  })
  if (result.isPending) return <div className="loading-card">テナントを読み込み中…</div>
  if (result.error)
    return result.error instanceof APIError && result.error.status === 401 ? (
      <LoginPage apiUnauthorized={result.error.code === 'unauthorized'} />
    ) : (
      <section className="page-card">
        <p role="alert" className="notice notice-error">
          {apiErrorMessage(result.error, 'テナント')}
        </p>
        <button className="button button-secondary" onClick={() => void result.refetch()}>
          再読み込み
        </button>
      </section>
    )
  return (
    <div className="space-y-7">
      <div className="page-heading">
        <div>
          <span className="eyebrow">OVERVIEW</span>
          <h1>テナント</h1>
          <p>参加している開発環境を選択してください。</p>
        </div>
        <span className="heading-icon">⌂</span>
      </div>
      {result.data.items.length === 0 ? (
        <div className="empty-state">
          <span className="empty-icon">◇</span>
          <h2>テナントがありません</h2>
          <p>管理者から招待されると、ここに開発環境が表示されます。</p>
        </div>
      ) : (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {result.data.items.map((tenant) => (
            <article className="tenant-card" key={tenant.id}>
              <div className="flex items-start justify-between gap-4">
                <div className="flex min-w-0 items-center gap-3">
                  <span className="tenant-avatar">{tenant.name.slice(0, 1).toUpperCase()}</span>
                  <div className="min-w-0">
                    <h2 className="truncate">{tenant.name}</h2>
                    <p className="truncate font-mono text-xs text-slate-500">{tenant.id}</p>
                  </div>
                </div>
                <span className="role-pill">{tenant.role}</span>
              </div>
              <div className="mt-6 flex flex-wrap gap-2">
                <Link
                  className="button button-primary flex-1"
                  to="/tenants/$tenantId/runs"
                  params={{ tenantId: tenant.id }}
                >
                  Run 一覧 <span aria-hidden="true">→</span>
                </Link>
                <Link
                  className="button button-secondary"
                  to="/tenants/$tenantId/workspaces"
                  params={{ tenantId: tenant.id }}
                >
                  Workspace
                </Link>
                {result.data.team_management_enabled &&
                  (tenant.role === 'owner' || tenant.role === 'admin') && (
                    <Link
                      className="button button-secondary"
                      to="/tenants/$tenantId/teams"
                      params={{ tenantId: tenant.id }}
                    >
                      チーム
                    </Link>
                  )}
                <Link
                  className="button button-secondary"
                  to="/tenants/$tenantId/runs/new"
                  params={{ tenantId: tenant.id }}
                  aria-label={`${tenant.name}の設定プレビュー`}
                >
                  新規作成
                </Link>
              </div>
            </article>
          ))}
        </div>
      )}
      <div className="flex justify-end gap-2">
        <button
          className="button button-quiet"
          disabled={offset === 0}
          onClick={() => setOffset(Math.max(0, offset - 100))}
        >
          前へ
        </button>
        <button
          className="button button-quiet"
          disabled={result.data.items.length < 100}
          onClick={() => setOffset(offset + 100)}
        >
          次へ
        </button>
      </div>
    </div>
  )
}
