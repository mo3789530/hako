import { expect, test } from '@playwright/test'

test('generates and copies a Spec Kit configuration', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await page.addInitScript(() => {
    sessionStorage.setItem('oidc.user:https://issuer.example.test:test-client', JSON.stringify({
      access_token: 'test-token', token_type: 'Bearer', expires_at: Math.floor(Date.now() / 1000) + 3600,
      profile: { sub: 'test-user' },
    }))
  })
  await page.route('**/v1/tenants/tenant-1/github/installations', (route) => route.fulfill({ json: { installations: [{
    tenant_id: 'tenant-1', installation_id: 77, account_login: 'example', status: 'active', suspended: false,
    requested_by: 'test-user', requested_at: '2026-11-29T00:00:00Z', updated_at: '2026-11-29T00:00:00Z',
  }] } }))
  await page.route('**/v1/tenants/tenant-1/github/installations/77/repositories', (route) => route.fulfill({ json: { repositories: [
    { tenant_id: 'tenant-1', installation_id: 77, github_repository_id: 88, owner_login: 'example', repository_name: 'payments', default_branch: 'main', factory_enabled: true, preview_enabled: false, actions_runner_enabled: false, synchronized_at: '2026-11-29T00:00:00Z' },
    { tenant_id: 'tenant-1', installation_id: 77, github_repository_id: 89, owner_login: 'example', repository_name: 'disabled', default_branch: 'main', factory_enabled: false, preview_enabled: false, actions_runner_enabled: false, synchronized_at: '2026-11-29T00:00:00Z' },
  ] } }))
  await page.goto('/tenants/tenant-1/runs/new')
  await expect(page.getByLabel('Subprocess')).toHaveValue('direct')
  await expect(page.getByLabel('GitHub Installation')).toHaveValue('77')
  await page.getByLabel('Repository').selectOption('88')
  await expect(page.getByLabel('Repository').locator('option')).toHaveCount(2)
  await page.getByLabel('Task').fill('Implement issue #123')
  await page.getByLabel('Subprocess').selectOption('speckit')
  await expect(page.getByText('Specify → 承認 → Clarify → Plan → Tasks → 承認 → Implement')).toBeVisible()
  await page.getByRole('button', { name: '設定をコピー' }).click()
  await expect(page.getByRole('status')).toHaveText('コピーしました')
  const clipboard = await page.evaluate(() => navigator.clipboard.readText())
  expect(clipboard).toContain('repository: "example/payments"')
  expect(clipboard).toContain('github_installation_id: 77')
  expect(clipboard).toContain('github_repository_id: 88')
  expect(clipboard).toContain('subprocess: speckit')
  expect(clipboard).toContain('task: "Implement issue #123"')
})

test('handles unknown routes', async ({ page }) => {
  await page.goto('/missing')
  await expect(page.getByText('ページが見つかりません。')).toBeVisible()
})
