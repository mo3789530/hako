import { expect, test } from '@playwright/test'

test('an administrator creates a team and manages members and repository grants', async ({ page }) => {
  await page.addInitScript(() => {
    sessionStorage.setItem('oidc.user:https://issuer.example.test:test-client', JSON.stringify({
      access_token: 'test-token', token_type: 'Bearer',
      expires_at: Math.floor(Date.now() / 1000) + 3600, profile: { sub: 'test-owner' },
    }))
  })
  const team = { id: 'team_payments', name: '決済' }
  let created = false
  let member = false
  let grant = false
  await page.route('**/v1/tenants/tenant-1/teams', async (route) => {
    if (route.request().method() === 'POST') {
      expect(route.request().postDataJSON()).toEqual({ name: team.name })
      created = true
      return route.fulfill({ status: 201, json: team })
    }
    return route.fulfill({ json: { items: created ? [team] : [] } })
  })
  await page.route('**/teams/team_payments', (route) => {
    if (route.request().method() === 'PUT') {
      expect(route.request().postDataJSON()).toEqual({ name: '決済基盤' })
      team.name = '決済基盤'
    } else {
      expect(route.request().method()).toBe('DELETE')
      created = false
    }
    return route.fulfill({ status: 204 })
  })
  await page.route('**/teams/team_payments/members', (route) => route.fulfill({ json: { items: member ? ['usr_alice'] : [] } }))
  await page.route('**/teams/team_payments/members/usr_alice', (route) => {
    expect(['PUT', 'DELETE']).toContain(route.request().method())
    member = route.request().method() === 'PUT'
    return route.fulfill({ status: 204 })
  })
  await page.route('**/teams/team_payments/repositories', (route) => route.fulfill({
    json: { items: grant ? [{ installation_id: 77, repository_id: 88, role: 'operator' }] : [] },
  }))
  await page.route('**/teams/team_payments/repositories/77/88', (route) => {
    expect(['PUT', 'DELETE']).toContain(route.request().method())
    grant = route.request().method() === 'PUT'
    if (grant) expect(route.request().postDataJSON()).toEqual({ role: 'operator' })
    return route.fulfill({ status: 204 })
  })
  await page.route('**/github/installations', (route) => route.fulfill({
    json: { installations: [{ installation_id: 77, status: 'active', suspended: false, account_login: 'example' }] },
  }))
  await page.route('**/github/installations/77/repositories', (route) => route.fulfill({
    json: { repositories: [{ github_repository_id: 88, owner_login: 'example', repository_name: 'payments' }] },
  }))

  await page.goto('/tenants/tenant-1/teams')
  await page.getByLabel('チーム名').fill(team.name)
  await page.getByRole('button', { name: 'チームを作成' }).click()
  await page.getByLabel('HakoユーザーID').fill('usr_alice')
  await page.getByRole('button', { name: 'メンバーを追加' }).click()
  await expect(page.getByText('usr_alice')).toBeVisible()
  await page.getByLabel('GitHub Installation').selectOption('77')
  await page.getByLabel('リポジトリ', { exact: true }).selectOption('88')
  await page.getByLabel('権限', { exact: true }).selectOption('operator')
  await page.getByRole('button', { name: '権限を保存' }).click()
  await expect(page.getByText('77 / 88 — 閲覧と実行')).toBeVisible()
  await page.getByRole('button', { name: '権限を解除' }).click()
  await expect(page.getByText('77 / 88 — 閲覧と実行')).toHaveCount(0)
  await page.getByRole('button', { name: '所属を解除' }).click()
  await expect(page.getByText('usr_alice')).toHaveCount(0)
  await page.getByLabel('新しいチーム名').fill('決済基盤')
  await page.getByRole('button', { name: 'チーム名を変更' }).click()
  await expect(page.getByRole('heading', { name: '決済基盤' })).toBeVisible()
  await page.getByRole('button', { name: 'チームを削除' }).click()
  await page.getByRole('button', { name: '削除を実行' }).click()
  await expect(page.getByRole('heading', { name: '決済基盤' })).toHaveCount(0)
})

test('a tenant member cannot use the team administration page', async ({ page }) => {
  await page.addInitScript(() => {
    sessionStorage.setItem('oidc.user:https://issuer.example.test:test-client', JSON.stringify({
      access_token: 'test-token', token_type: 'Bearer',
      expires_at: Math.floor(Date.now() / 1000) + 3600, profile: { sub: 'test-member' },
    }))
  })
  await page.route('**/v1/tenants/tenant-1/teams', (route) => route.fulfill({ status: 404 }))
  await page.goto('/tenants/tenant-1/teams')
  await expect(page.getByRole('alert')).toContainText('アクセスできません')
  await expect(page.getByRole('button', { name: 'チームを作成' })).toHaveCount(0)
})
