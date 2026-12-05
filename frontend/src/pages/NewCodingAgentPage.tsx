import { Link, useNavigate } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { APIError, apiErrorMessage, getAPI, postAPI } from '../api'
import type { components } from '../api.generated'

type Run = components['schemas']['WorkloadRun']

export function NewCodingAgentPage({ tenantId }: { tenantId: string }) {
  const navigate = useNavigate()
  const cache = useQueryClient()
  const [installationId, setInstallationId] = useState('')
  const [repositoryId, setRepositoryId] = useState('')
  const [commitSHA, setCommitSHA] = useState('')
  const [task, setTask] = useState('')
  const [runtime, setRuntime] = useState('agentcore')
  const [agent, setAgent] = useState('hako-coding-agent')
  const [subprocess, setSubprocess] = useState('direct')
  const [copyStatus, setCopyStatus] = useState('')
  const [createAttempt, setCreateAttempt] = useState<{
    key: string
    fingerprint: string
    body: components['schemas']['CodingAgentRunCreateRequest']
  } | null>(null)
  const installations = useQuery({
    queryKey: ['github-installations', tenantId],
    queryFn: ({ signal }) =>
      getAPI<{ installations: components['schemas']['GitHubInstallation'][] }>(
        `/v1/tenants/${encodeURIComponent(tenantId)}/github/installations`,
        signal,
      ),
    retry: false,
  })
  const availableInstallations =
    installations.data?.installations.filter(
      (item) => item.status === 'active' && !item.suspended,
    ) ?? []
  const selectedInstallationId =
    installationId ||
    (availableInstallations.length === 1 ? String(availableInstallations[0]!.installation_id) : '')
  const repositories = useQuery({
    queryKey: ['github-repositories', tenantId, selectedInstallationId],
    queryFn: ({ signal }) =>
      getAPI<{ repositories: components['schemas']['GitHubRepository'][] }>(
        `/v1/tenants/${encodeURIComponent(tenantId)}/github/installations/${encodeURIComponent(selectedInstallationId)}/repositories`,
        signal,
      ),
    enabled: selectedInstallationId !== '',
    retry: false,
  })
  const capabilities = useQuery({
    queryKey: ['coding-agent-capabilities', tenantId, selectedInstallationId, repositoryId],
    queryFn: ({ signal }) =>
      getAPI<components['schemas']['CodingAgentCapabilities']>(
        `/v1/tenants/${encodeURIComponent(tenantId)}/coding-agent/capabilities?installation_id=${encodeURIComponent(selectedInstallationId)}&repository_id=${encodeURIComponent(repositoryId)}`,
        signal,
      ),
    enabled: selectedInstallationId !== '' && repositoryId !== '',
    retry: false,
  })
  const createRun = useMutation({
    mutationFn: (attempt: NonNullable<typeof createAttempt>) =>
      postAPI<Run>(
        `/v1/tenants/${encodeURIComponent(tenantId)}/coding-agent/runs`,
        attempt.body,
        attempt.key,
      ),
    onSuccess: async (run) => {
      await cache.invalidateQueries({ queryKey: ['runs', tenantId] })
      await navigate({ to: '/tenants/$tenantId/runs/$runId', params: { tenantId, runId: run.id } })
    },
  })
  const availableRepositories =
    repositories.data?.repositories.filter((item) => item.factory_enabled) ?? []
  const selectedRepository = availableRepositories.find(
    (item) => String(item.github_repository_id) === repositoryId,
  )
  const supported = capabilities.data?.supported_combinations ?? []
  const runnable =
    capabilities.data?.enabled === true &&
    supported.some(
      (item) => item.runtime === runtime && item.agent === agent && item.subprocess === subprocess,
    )
  const canCreateRun =
    runnable &&
    /^([0-9a-f]{40})$/.test(commitSHA.trim()) &&
    task.trim().length > 0 &&
    task.trim().length <= 65536

  function submitRun() {
    const body: components['schemas']['CodingAgentRunCreateRequest'] = {
      github_installation_id: Number(selectedInstallationId),
      github_repository_id: Number(repositoryId),
      commit_sha: commitSHA.trim(),
      task: task.trim(),
      runtime: runtime as components['schemas']['CodingAgentCombination']['runtime'],
      agent: agent as components['schemas']['CodingAgentCombination']['agent'],
      subprocess: subprocess as components['schemas']['CodingAgentCombination']['subprocess'],
    }
    const fingerprint = JSON.stringify(body)
    const attempt =
      createAttempt?.fingerprint === fingerprint
        ? createAttempt
        : { key: crypto.randomUUID(), fingerprint, body }
    setCreateAttempt(attempt)
    createRun.mutate(attempt)
  }

  const config = [
    `repository: ${JSON.stringify(selectedRepository ? `${selectedRepository.owner_login}/${selectedRepository.repository_name}` : '')}`,
    `github_installation_id: ${selectedInstallationId || 'null'}`,
    `github_repository_id: ${repositoryId || 'null'}`,
    `runtime: ${runtime}`,
    `agent: ${agent}`,
    `subprocess: ${subprocess}`,
    `task: ${JSON.stringify(task)}`,
  ].join('\n')

  return (
    <div className="space-y-6">
      <Link className="back-link" to="/tenants/$tenantId/runs" params={{ tenantId }}>
        ← Run 一覧へ戻る
      </Link>
      <div className="page-heading">
        <div>
          <span className="eyebrow">NEW EXECUTION</span>
          <h1>Coding Agentを作成</h1>
          <p>Repositoryと実行方法を設定してRunを作成します。</p>
        </div>
        <span className="heading-icon">＋</span>
      </div>
      <div className="grid items-start gap-6 lg:grid-cols-[minmax(0,1fr)_340px]">
        <section className="page-card space-y-7">
          <div className="form-section">
            <div className="form-section-heading">
              <span className="step-number">1</span>
              <div>
                <h2>Repository</h2>
                <p>Agent Factoryが有効なGitHub Repositoryを選びます。</p>
              </div>
            </div>
            <div className="mt-5 grid gap-4 sm:grid-cols-2">
              <label className="field-label">
                GitHub Installation
                <select
                  aria-label="GitHub Installation"
                  className="field-control"
                  value={selectedInstallationId}
                  onChange={(event) => {
                    setInstallationId(event.target.value)
                    setRepositoryId('')
                  }}
                >
                  <option value="">選択してください</option>
                  {availableInstallations.map((item) => (
                    <option key={item.installation_id} value={item.installation_id}>
                      {item.account_login} ({item.installation_id})
                    </option>
                  ))}
                </select>
              </label>
              <label className="field-label">
                Repository
                <select
                  aria-label="Repository"
                  className="field-control"
                  value={repositoryId}
                  disabled={
                    !selectedInstallationId || repositories.isPending || Boolean(repositories.error)
                  }
                  onChange={(event) => setRepositoryId(event.target.value)}
                >
                  <option value="">選択してください</option>
                  {availableRepositories.map((item) => (
                    <option key={item.github_repository_id} value={item.github_repository_id}>
                      {item.owner_login}/{item.repository_name}
                    </option>
                  ))}
                </select>
              </label>
            </div>
            {installations.isPending && (
              <p className="field-hint">GitHub Installationを読み込み中…</p>
            )}
            {installations.error && (
              <p role="alert" className="notice notice-error">
                {installations.error instanceof APIError && installations.error.status === 401
                  ? 'ログインしてください。'
                  : 'GitHub Installationを取得できません。設定または閲覧権限を確認してください。'}
              </p>
            )}
            {availableInstallations.length === 0 &&
              !installations.isPending &&
              !installations.error && (
                <p className="notice notice-info mt-4">
                  利用可能なGitHub Installationがありません。
                </p>
              )}
            {repositories.isPending && <p className="field-hint">Repositoryを読み込み中…</p>}
            {repositories.error && (
              <p role="alert" className="notice notice-error">
                {repositories.error instanceof APIError && repositories.error.status === 401
                  ? 'ログインしてください。'
                  : 'Repositoryを取得できません。設定または閲覧権限を確認してください。'}
              </p>
            )}
            {repositories.data && availableRepositories.length === 0 && (
              <p className="notice notice-info mt-4">
                Agent Factoryが有効なRepositoryがありません。
              </p>
            )}
          </div>
          <div className="form-section">
            <div className="form-section-heading">
              <span className="step-number">2</span>
              <div>
                <h2>タスク</h2>
                <p>Agentに依頼する内容と対象Commitを指定します。</p>
              </div>
            </div>
            <label className="field-label mt-5">
              Task
              <textarea
                className="field-control min-h-32 resize-y"
                value={task}
                onChange={(event) => setTask(event.target.value)}
                placeholder="例: issue #123 の認証エラーを修正してください"
              />
            </label>
            <label className="field-label mt-4">
              Commit SHA
              <input
                aria-label="Commit SHA"
                className="field-control font-mono"
                value={commitSHA}
                onChange={(event) => setCommitSHA(event.target.value)}
                placeholder="40文字のlowercase SHA"
              />
            </label>
          </div>
          <div className="form-section">
            <div className="form-section-heading">
              <span className="step-number">3</span>
              <div>
                <h2>実行構成</h2>
                <p>実行可能な組み合わせはサーバー側で判定されます。</p>
              </div>
            </div>
            <div className="mt-5 grid gap-4 sm:grid-cols-3">
              <label className="field-label">
                Runtime
                <select
                  className="field-control"
                  value={runtime}
                  onChange={(event) => setRuntime(event.target.value)}
                >
                  <option value="agentcore">AgentCore</option>
                  <option value="microvm">Lambda MicroVM</option>
                </select>
              </label>
              <label className="field-label">
                Coding Agent
                <select
                  className="field-control"
                  value={agent}
                  onChange={(event) => setAgent(event.target.value)}
                >
                  <option value="hako-coding-agent">Hako Coding Agent</option>
                  <option value="claude-code">Claude Code</option>
                  <option value="codex">Codex</option>
                </select>
              </label>
              <label className="field-label">
                Subprocess
                <select
                  className="field-control"
                  value={subprocess}
                  onChange={(event) => setSubprocess(event.target.value)}
                >
                  <option value="direct">Direct</option>
                  <option value="speckit">Spec Kit</option>
                </select>
              </label>
            </div>
            {selectedInstallationId && repositoryId && capabilities.isPending && (
              <p className="field-hint mt-3">実行可能な構成を確認中…</p>
            )}
            {capabilities.error && (
              <p role="alert" className="notice notice-error mt-3">
                {capabilities.error instanceof APIError && capabilities.error.status === 401
                  ? 'ログインしてください。'
                  : '実行可能な構成を確認できません。設定プレビューのみ利用できます。'}
              </p>
            )}
            {capabilities.data && (
              <p
                aria-live="polite"
                className={`notice mt-4 ${runnable ? 'notice-success' : 'notice-warning'}`}
              >
                {runnable
                  ? `実行可能: ${supported.map((item) => `${item.runtime} / ${item.agent} / ${item.subprocess}`).join(', ')}`
                  : `Coding Agent実行不可（${capabilities.data.reason}）。この画面は設定プレビューのみです。`}
              </p>
            )}
            {subprocess === 'speckit' && (
              <div className="mt-4 rounded-xl border border-indigo-100 bg-indigo-50/70 p-4">
                <p className="text-sm font-semibold text-indigo-950">Spec Kit ワークフロー</p>
                <div className="workflow-steps">
                  <span>Specify</span>
                  <i />
                  <span>承認</span>
                  <i />
                  <span>Clarify</span>
                  <i />
                  <span>Plan</span>
                  <i />
                  <span>Tasks</span>
                  <i />
                  <span>Implement</span>
                </div>
                <p className="mt-3 text-xs text-indigo-700">
                  Specify → 承認 → Clarify → Plan → Tasks → 承認 → Implement
                </p>
              </div>
            )}
          </div>
          {createRun.error && (
            <p role="alert" className="notice notice-error">
              {apiErrorMessage(createRun.error, 'Coding Agent Run')}
            </p>
          )}
          <div className="flex justify-end border-t border-slate-100 pt-5">
            <button
              className="button button-primary px-5"
              type="button"
              disabled={!canCreateRun || createRun.isPending}
              onClick={submitRun}
            >
              {createRun.isPending ? 'Runを作成中…' : 'Coding Agent Runを作成'}
            </button>
          </div>
        </section>
        <aside className="space-y-4 lg:sticky lg:top-24">
          <section className="preview-card">
            <span className="eyebrow">PREVIEW</span>
            <h2>Run Configuration</h2>
            <p>選択した内容を確認してコピーできます。</p>
            <pre>{config}</pre>
            <button
              className="button button-secondary w-full"
              type="button"
              onClick={async () => {
                try {
                  await navigator.clipboard.writeText(config)
                  setCopyStatus('コピーしました')
                } catch {
                  setCopyStatus('コピーできませんでした。設定を選択してコピーしてください。')
                }
              }}
            >
              設定をコピー
            </button>
            <p role="status" className="mt-2 min-h-5 text-center text-xs text-slate-500">
              {copyStatus}
            </p>
          </section>
          <div className="notice notice-info">
            この画面では、サーバーが許可した構成だけRunを作成できます。
          </div>
        </aside>
      </div>
    </div>
  )
}
