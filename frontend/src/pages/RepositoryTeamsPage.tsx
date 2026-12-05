import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { apiErrorMessage, getAPI, postAPI, updateAPI } from '../api'
import type { components } from '../api.generated'

type Team = components['schemas']['RepositoryTeam']
type Role = components['schemas']['RepositoryTeamRole']
type Installation = components['schemas']['GitHubInstallation']
type Repository = components['schemas']['GitHubRepository']

export function RepositoryTeamsPage({ tenantId }: { tenantId: string }) {
  const cache = useQueryClient()
  const base = '/v1/tenants/' + encodeURIComponent(tenantId)
  const teamsPath = base + '/teams'
  const [teamId, setTeamId] = useState('')
  const [name, setName] = useState('')
  const teams = useQuery({
    queryKey: ['repository-teams', tenantId],
    queryFn: ({ signal }) => getAPI<components['schemas']['RepositoryTeamList']>(teamsPath, signal),
    retry: false,
  })
  const create = useMutation({
    mutationFn: (teamName: string) => postAPI<Team>(teamsPath, { name: teamName }),
    onSuccess: async (team) => {
      setName('')
      await cache.invalidateQueries({ queryKey: ['repository-teams', tenantId] })
      setTeamId(team.id)
    },
  })
  const selected = teams.data?.items.find((team) => team.id === teamId)
  return <section>
    <h2>リポジトリのチーム管理</h2>
    {teams.isPending && <p>読み込み中…</p>}
    {teams.error && <p role="alert">{apiErrorMessage(teams.error, 'チーム')}</p>}
    {teams.data && <>
      <form onSubmit={(event) => {
        event.preventDefault()
        if (name.trim()) create.mutate(name.trim())
      }}>
        <label>チーム名 <input value={name} onChange={(event) => setName(event.target.value)} maxLength={100} required /></label>
        <button disabled={create.isPending}>チームを作成</button>
      </form>
      {create.error && <p role="alert">{apiErrorMessage(create.error, 'チーム')}</p>}
      <label>編集するチーム <select value={teamId} onChange={(event) => setTeamId(event.target.value)}>
        <option value="">チームを選択</option>
        {teams.data.items.map((team) => <option key={team.id} value={team.id}>{team.name}</option>)}
      </select></label>
      {selected && <TeamSettings key={selected.id} base={base} team={selected} refreshTeams={async (deleted) => {
        if (deleted) setTeamId('')
        await cache.invalidateQueries({ queryKey: ['repository-teams', tenantId] })
      }} />}
    </>}
  </section>
}

function TeamSettings({ base, team, refreshTeams }: { base: string; team: Team; refreshTeams: (deleted: boolean) => Promise<void> }) {
  const cache = useQueryClient()
  const path = base + '/teams/' + encodeURIComponent(team.id)
  const [teamName, setTeamName] = useState(team.name)
  const [confirmDelete, setConfirmDelete] = useState(false)
  const [userId, setUserId] = useState('')
  const [installationId, setInstallationId] = useState('')
  const [repositoryId, setRepositoryId] = useState('')
  const [role, setRole] = useState<Role>('viewer')
  const membersPath = path + '/members'
  const grantsPath = path + '/repositories'
  const members = useQuery({
    queryKey: [membersPath],
    queryFn: ({ signal }) => getAPI<components['schemas']['RepositoryTeamMemberList']>(membersPath, signal),
    retry: false,
  })
  const grants = useQuery({
    queryKey: [grantsPath],
    queryFn: ({ signal }) => getAPI<components['schemas']['RepositoryTeamGrantList']>(grantsPath, signal),
    retry: false,
  })
  const installations = useQuery({
    queryKey: [base, 'team-installations'],
    queryFn: ({ signal }) => getAPI<{ installations: Installation[] }>(base + '/github/installations', signal),
    retry: false,
  })
  const repositories = useQuery({
    queryKey: [base, 'team-repositories', installationId],
    queryFn: ({ signal }) => getAPI<{ repositories: Repository[] }>(base + '/github/installations/' + encodeURIComponent(installationId) + '/repositories', signal),
    enabled: installationId !== '',
    retry: false,
  })
  const changeMember = useMutation({
    mutationFn: ({ id, remove }: { id: string; remove: boolean }) => updateAPI(membersPath + '/' + encodeURIComponent(id), remove ? 'DELETE' : 'PUT'),
    onSuccess: async (_, change) => {
      if (!change.remove) setUserId('')
      await cache.invalidateQueries({ queryKey: [membersPath] })
    },
  })
  const changeTeam = useMutation({
    mutationFn: (name: string | null) => updateAPI(path, name === null ? 'DELETE' : 'PUT', name === null ? undefined : { name }),
    onSuccess: (_, name) => refreshTeams(name === null),
  })
  const changeGrant = useMutation({
    mutationFn: ({ installation, repository, grant }: { installation: string; repository: string; grant?: Role }) => updateAPI(
      grantsPath + '/' + encodeURIComponent(installation) + '/' + encodeURIComponent(repository),
      grant ? 'PUT' : 'DELETE',
      grant ? { role: grant } : undefined,
    ),
    onSuccess: () => cache.invalidateQueries({ queryKey: [grantsPath] }),
  })
  return <>
    <h3>{team.name}</h3>
    <form onSubmit={(event) => {
      event.preventDefault()
      if (teamName.trim()) changeTeam.mutate(teamName.trim())
    }}>
      <label>新しいチーム名 <input value={teamName} onChange={(event) => setTeamName(event.target.value)} maxLength={100} required /></label>
      <button disabled={changeTeam.isPending || teamName.trim() === team.name}>チーム名を変更</button>
    </form>
    {confirmDelete
      ? <div><p>チームを削除すると、所属とリポジトリ権限が解除されます。</p>
        <button disabled={changeTeam.isPending} onClick={() => changeTeam.mutate(null)}>削除を実行</button>{' '}
        <button disabled={changeTeam.isPending} onClick={() => setConfirmDelete(false)}>取消</button></div>
      : <button onClick={() => setConfirmDelete(true)}>チームを削除</button>}
    {changeTeam.error && <p role="alert">{apiErrorMessage(changeTeam.error, 'チーム')}</p>}
    <h4>メンバー</h4>
    <form onSubmit={(event) => {
      event.preventDefault()
      if (userId.trim()) changeMember.mutate({ id: userId.trim(), remove: false })
    }}>
      <label>HakoユーザーID <input value={userId} onChange={(event) => setUserId(event.target.value)} required /></label>
      <button disabled={changeMember.isPending}>メンバーを追加</button>
    </form>
    {(members.error || changeMember.error) && <p role="alert">{apiErrorMessage(members.error || changeMember.error, 'メンバー')}</p>}
    <ul>{members.data?.items.map((id) => <li key={id}>{id} <button disabled={changeMember.isPending} onClick={() => changeMember.mutate({ id, remove: true })}>所属を解除</button></li>)}</ul>

    <h4>リポジトリ権限</h4>
    <form onSubmit={(event) => {
      event.preventDefault()
      if (installationId && repositoryId) changeGrant.mutate({ installation: installationId, repository: repositoryId, grant: role })
    }}>
      <label>GitHub Installation <select value={installationId} onChange={(event) => {
        setInstallationId(event.target.value)
        setRepositoryId('')
      }} required>
        <option value="">Installationを選択</option>
        {installations.data?.installations.filter((item) => item.status === 'active' && !item.suspended).map((item) =>
          <option key={item.installation_id} value={item.installation_id}>{item.account_login}</option>)}
      </select></label>
      <label htmlFor="team-repository">リポジトリ</label>
      <select id="team-repository" value={repositoryId} onChange={(event) => setRepositoryId(event.target.value)} required>
        <option value="">リポジトリを選択</option>
        {repositories.data?.repositories.map((item) => <option key={item.github_repository_id} value={item.github_repository_id}>{item.owner_login}/{item.repository_name}</option>)}
      </select>
      <label htmlFor="team-repository-role">権限</label>
      <select id="team-repository-role" value={role} onChange={(event) => setRole(event.target.value === 'operator' ? 'operator' : 'viewer')}>
        <option value="viewer">閲覧</option>
        <option value="operator">閲覧と実行</option>
      </select>
      <button disabled={changeGrant.isPending || !repositoryId}>権限を保存</button>
    </form>
    {(installations.error || repositories.error || grants.error || changeGrant.error) &&
      <p role="alert">{apiErrorMessage(installations.error || repositories.error || grants.error || changeGrant.error, 'リポジトリ権限')}</p>}
    <ul>{grants.data?.items.map((item) => <li key={item.installation_id + ':' + item.repository_id}>
      {item.installation_id} / {item.repository_id} — {item.role === 'operator' ? '閲覧と実行' : '閲覧'}{' '}
      <button disabled={changeGrant.isPending} onClick={() => changeGrant.mutate({ installation: String(item.installation_id), repository: String(item.repository_id) })}>権限を解除</button>
    </li>)}</ul>
  </>
}
